package object

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

// Namespace scope meta keys on list/count inventory payloads.
const (
	metaKeyNamespaceScope     = "namespace_scope"
	metaKeyNamespaceScopeMode = "namespace_scope_mode"
	metaKeyNamespaceIsolation = "namespace_isolation_active"
	metaKeyHiddenOutsideScope = "hidden_outside_scope"

	namespaceScopeModeDefault   = "default_kernel"
	namespaceScopeModeExplicit  = "explicit"
	namespaceScopeModeFederated = "federated"
	namespaceScopeModeFilter    = "filter"
)

// defaultLocalNamespaces returns the default project namespaces visible in
// standard inventory queries: both seeded kernel objects (zqk:kernel) and
// user-authored project management objects (zqk:project_mgmt).
func defaultLocalNamespaces() []string {
	kernel := validation.DefaultNamespaceKernel
	projectMgmt := validation.DefaultNamespaceProjectMgmt
	if projectMgmt == "" || projectMgmt == kernel {
		return []string{kernel}
	}
	return []string{kernel, projectMgmt}
}

// defaultNamespaceScopeLabel formats the default local namespace list for meta and table display.
func defaultNamespaceScopeLabel() string {
	return strings.Join(defaultLocalNamespaces(), ", ")
}

// NamespaceQueryScope describes how inventory commands scoped the query.
type NamespaceQueryScope struct {
	NamespaceScope     string // empty when federated
	Mode               string
	IsolationActive    bool
	HiddenOutsideScope *int // set when isolation hid objects (scoped vs unscoped)
}

// applyNamespaceBoundaries enforces workspace context isolation and returns the
// resulting scope for observable meta / table output.
func applyNamespaceBoundaries(cmd *cobra.Command, filters map[string]any) NamespaceQueryScope {
	scope := NamespaceQueryScope{
		Mode:            namespaceScopeModeDefault,
		IsolationActive: true,
		NamespaceScope:  defaultNamespaceScopeLabel(),
	}
	if filters == nil {
		return scope
	}

	federated := false
	if v, err := cmd.Flags().GetBool("federated"); err == nil && v {
		federated = true
	}
	if v, err := cmd.Flags().GetBool("all-namespaces"); err == nil && v {
		federated = true
	}
	if federated {
		scope.Mode = namespaceScopeModeFederated
		scope.IsolationActive = false
		scope.NamespaceScope = ""
		return scope
	}

	if ns, err := cmd.Flags().GetString("namespace"); err == nil && ns != "" {
		filters[objects.FieldKeyNamespaceID] = ns
		scope.Mode = namespaceScopeModeExplicit
		scope.NamespaceScope = ns
		scope.IsolationActive = true
		return scope
	}

	if existing, hasNamespace := filters[objects.FieldKeyNamespaceID]; hasNamespace {
		scope.Mode = namespaceScopeModeFilter
		if s, ok := existing.(string); ok {
			scope.NamespaceScope = s
		}
		scope.IsolationActive = true
		return scope
	}

	filters[objects.FieldKeyNamespaceID] = map[string]any{
		"$in": defaultLocalNamespaces(),
	}
	return scope
}

// attachNamespaceScopeMeta merges scope fields into a result meta map.
func attachNamespaceScopeMeta(meta map[string]any, scope NamespaceQueryScope) map[string]any {
	if meta == nil {
		meta = make(map[string]any)
	}
	meta[metaKeyNamespaceScopeMode] = scope.Mode
	meta[metaKeyNamespaceIsolation] = scope.IsolationActive
	if scope.NamespaceScope != "" {
		meta[metaKeyNamespaceScope] = scope.NamespaceScope
	}
	if scope.HiddenOutsideScope != nil {
		meta[metaKeyHiddenOutsideScope] = *scope.HiddenOutsideScope
	}
	return meta
}

// cloneFiltersWithoutNamespace returns a shallow copy of filters with namespace_id removed.
func cloneFiltersWithoutNamespace(filters map[string]any) map[string]any {
	unscoped := maps.Clone(filters)
	if unscoped == nil {
		unscoped = make(map[string]any)
	}
	delete(unscoped, objects.FieldKeyNamespaceID)
	return unscoped
}

// setHiddenOutsideScope records max(0, total-scopedCount) onto scope.
func setHiddenOutsideScope(scope *NamespaceQueryScope, total, scopedCount int) {
	hidden := total - scopedCount
	if hidden < 0 {
		hidden = 0
	}
	scope.HiddenOutsideScope = &hidden
}

func prepareHiddenOutsideScopeQuery(proc *cli.Processor, filters map[string]any, scope *NamespaceQueryScope) (map[string]any, bool) {
	if scope == nil {
		return nil, false
	}
	zero := 0
	if !scope.IsolationActive {
		scope.HiddenOutsideScope = &zero
		return nil, false
	}
	if proc == nil || proc.Storage() == nil {
		return nil, false
	}
	return cloneFiltersWithoutNamespace(filters), true
}

// enrichHiddenOutsideScope counts objects outside the applied namespace filter
// when isolation is active. Best-effort; errors leave HiddenOutsideScope unset.
func enrichHiddenOutsideScope(proc *cli.Processor, kind string, filters map[string]any, scopedCount int, scope *NamespaceQueryScope) {
	if kind == "" {
		return
	}
	unscoped, ok := prepareHiddenOutsideScopeQuery(proc, filters, scope)
	if !ok {
		return
	}
	total, err := proc.Storage().Count(proc.OperationContext(), proc.SecurityContext(), storage.ListFilter{
		Kind:    kind,
		Filters: unscoped,
	})
	if err != nil {
		return
	}
	setHiddenOutsideScope(scope, total, scopedCount)
}

// enrichHiddenOutsideScopeAllKinds counts objects outside the applied namespace
// filter across multiple kinds when isolation is active.
func enrichHiddenOutsideScopeAllKinds(proc *cli.Processor, kinds []string, filters map[string]any, scopedCount int, elevated bool, scope *NamespaceQueryScope) {
	unscoped, ok := prepareHiddenOutsideScopeQuery(proc, filters, scope)
	if !ok {
		return
	}

	total := 0
	for _, kind := range kinds {
		if ShouldSkipInternalKind(kind, elevated) {
			continue
		}
		n, err := proc.Storage().Count(proc.OperationContext(), proc.SecurityContext(), storage.ListFilter{
			Kind:    kind,
			Filters: unscoped,
		})
		if err != nil {
			continue
		}
		total += n
	}
	setHiddenOutsideScope(scope, total, scopedCount)
}

// formatNamespaceScopeTableLine returns a human table line for the active scope.
func formatNamespaceScopeTableLine(scope NamespaceQueryScope) string {
	if scope.Mode == namespaceScopeModeFederated {
		return "Namespace: (federated — all namespaces)"
	}
	ns := scope.NamespaceScope
	if ns == "" {
		ns = defaultNamespaceScopeLabel()
	}
	line := "Namespace: " + ns
	if scope.HiddenOutsideScope != nil && *scope.HiddenOutsideScope > 0 {
		line += fmt.Sprintf(" (hiding %s outside scope)", strconv.Itoa(*scope.HiddenOutsideScope))
	}
	return line
}

// formatHiddenOutsideScopeFooter returns a human-readable footer note when
// namespace isolation hid one or more objects, or empty string otherwise.
func formatHiddenOutsideScopeFooter(scope NamespaceQueryScope) string {
	if scope.HiddenOutsideScope == nil || *scope.HiddenOutsideScope <= 0 {
		return ""
	}
	return fmt.Sprintf("%d object(s) hidden outside scope (use --federated)", *scope.HiddenOutsideScope)
}

func scopedCountFromMeta(meta map[string]any) int {
	if meta == nil {
		return 0
	}
	if n, ok := meta["total_count"].(int); ok {
		return n
	}
	return 0
}

func namespaceScopeFromMeta(meta map[string]any) (NamespaceQueryScope, bool) {
	if meta == nil {
		return NamespaceQueryScope{}, false
	}
	mode, _ := meta[metaKeyNamespaceScopeMode].(string)
	if mode == "" {
		return NamespaceQueryScope{}, false
	}
	scope := NamespaceQueryScope{Mode: mode}
	scope.NamespaceScope, _ = meta[metaKeyNamespaceScope].(string)
	scope.IsolationActive, _ = meta[metaKeyNamespaceIsolation].(bool)
	if h, ok := meta[metaKeyHiddenOutsideScope].(int); ok {
		scope.HiddenOutsideScope = &h
	}
	return scope, true
}
