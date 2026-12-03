package object

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation"
)

func executeObjectCommandWithFormat(t *testing.T, projectRoot string, provider storage.ObjectStorageProvider, format cli.OutputFormat, args ...string) (string, error) {
	t.Helper()
	rootCmd := clitool.NewCommandBuilder("zqk").Build()
	if rootCmd.PersistentFlags().Lookup("format") == nil {
		rootCmd.PersistentFlags().String("format", string(format), "Output format")
	}
	objectCmd := NewObjectCmd()
	rootCmd.AddCommand(objectCmd)

	fullArgs := append([]string{"object"}, args...)
	rootCmd.SetArgs(fullArgs)

	var buf bytes.Buffer
	testCtx := setTestCLIContext(t, rootCmd, projectRoot, provider)
	if cliCtx := cli.GetContext(rootCmd); cliCtx != nil {
		cliCtx.Format = format
	}
	testCtx = pkgctx.WithCommandOutputWriter(testCtx, &buf)

	var propagate func(c *cobra.Command)
	propagate = func(c *cobra.Command) {
		c.SetContext(testCtx)
		c.SetOut(&buf)
		c.SetErr(&buf)
		for _, child := range c.Commands() {
			propagate(child)
		}
	}
	propagate(rootCmd)

	err := rootCmd.ExecuteContext(testCtx)
	return buf.String(), err
}

func TestApplyNamespaceBoundaries(t *testing.T) {
	tests := []struct {
		name          string
		federated     bool
		allNamespaces bool
		namespace     string
		filters       map[string]any
		wantFilter    any
		wantScope     string
		wantMode      string
		wantIsolation bool
	}{
		{
			name:          "default adds kernel and project_mgmt namespaces",
			federated:     false,
			namespace:     "",
			filters:       make(map[string]any),
			wantFilter:    map[string]any{"$in": defaultLocalNamespaces()},
			wantScope:     defaultNamespaceScopeLabel(),
			wantMode:      namespaceScopeModeDefault,
			wantIsolation: true,
		},
		{
			name:          "federated skips isolation",
			federated:     true,
			namespace:     "",
			filters:       make(map[string]any),
			wantFilter:    nil,
			wantScope:     "",
			wantMode:      namespaceScopeModeFederated,
			wantIsolation: false,
		},
		{
			name:          "all-namespaces alias skips isolation",
			allNamespaces: true,
			namespace:     "",
			filters:       make(map[string]any),
			wantFilter:    nil,
			wantScope:     "",
			wantMode:      namespaceScopeModeFederated,
			wantIsolation: false,
		},
		{
			name:          "explicit namespace flag overrides",
			federated:     false,
			namespace:     "tenant:sandbox",
			filters:       make(map[string]any),
			wantFilter:    "tenant:sandbox",
			wantScope:     "tenant:sandbox",
			wantMode:      namespaceScopeModeExplicit,
			wantIsolation: true,
		},
		{
			name:          "existing filter skips default",
			federated:     false,
			namespace:     "",
			filters:       map[string]any{objects.FieldKeyNamespaceID: "existing:ns"},
			wantFilter:    "existing:ns",
			wantScope:     "existing:ns",
			wantMode:      namespaceScopeModeFilter,
			wantIsolation: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().Bool("federated", false, "")
			cmd.Flags().Bool("all-namespaces", false, "")
			cmd.Flags().String("namespace", "", "")
			_ = cmd.Flags().Set("federated", "false")
			_ = cmd.Flags().Set("all-namespaces", "false")
			if tt.federated {
				_ = cmd.Flags().Set("federated", "true")
			}
			if tt.allNamespaces {
				_ = cmd.Flags().Set("all-namespaces", "true")
			}
			if tt.namespace != "" {
				_ = cmd.Flags().Set("namespace", tt.namespace)
			}

			scope := applyNamespaceBoundaries(cmd, tt.filters)

			got, hasFilter := tt.filters[objects.FieldKeyNamespaceID]
			if tt.wantFilter == nil {
				if hasFilter {
					t.Errorf("expected no namespace filter, got %v", got)
				}
			} else {
				if !hasFilter {
					t.Errorf("expected namespace filter %v, got none", tt.wantFilter)
				} else if !reflect.DeepEqual(got, tt.wantFilter) {
					t.Errorf("expected namespace filter %#v, got %#v", tt.wantFilter, got)
				}
			}
			if scope.Mode != tt.wantMode {
				t.Errorf("mode: got %q want %q", scope.Mode, tt.wantMode)
			}
			if scope.IsolationActive != tt.wantIsolation {
				t.Errorf("isolation: got %v want %v", scope.IsolationActive, tt.wantIsolation)
			}
			if scope.NamespaceScope != tt.wantScope {
				t.Errorf("scope.NamespaceScope: got %q want %q", scope.NamespaceScope, tt.wantScope)
			}
		})
	}
}

func TestAttachNamespaceScopeMeta(t *testing.T) {
	scope := NamespaceQueryScope{
		NamespaceScope:  validation.DefaultNamespaceKernel,
		Mode:            namespaceScopeModeDefault,
		IsolationActive: true,
	}
	hidden := 3
	scope.HiddenOutsideScope = &hidden
	meta := attachNamespaceScopeMeta(nil, scope)
	if meta[metaKeyNamespaceScope] != validation.DefaultNamespaceKernel {
		t.Fatalf("namespace_scope: %v", meta[metaKeyNamespaceScope])
	}
	if meta[metaKeyHiddenOutsideScope] != 3 {
		t.Fatalf("hidden_outside_scope: %v", meta[metaKeyHiddenOutsideScope])
	}
	line := formatNamespaceScopeTableLine(scope)
	if line == "" || line[:10] != "Namespace:" {
		t.Fatalf("table line: %q", line)
	}
	footer := formatHiddenOutsideScopeFooter(scope)
	if footer != "3 object(s) hidden outside scope (use --federated)" {
		t.Fatalf("footer: got %q", footer)
	}
}

func TestNamespaceScope_ProjectMgmtAndKernelVisibleAndCountMatchesList(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	type kindSeed struct {
		kind   string
		prefix string
		status string
	}
	seeds := []kindSeed{
		{kind: objects.KindCriteria, prefix: "CRIT-NS", status: "awaiting_verification"},
		{kind: objects.KindBacklogItem, prefix: "BLI-NS", status: objectStatusPlanned},
		{kind: objects.KindGoal, prefix: "GOAL-NS", status: objects.ObjectStatusActive},
		{kind: objects.KindRequirement, prefix: "REQ-NS", status: objects.ObjectStatusActive},
		{kind: objects.KindPriorityPlan, prefix: "PRI-NS", status: objects.ObjectStatusActive},
		{kind: objects.KindMilestone, prefix: "MIL-NS", status: "not_started"},
		{kind: objects.KindWorkstream, prefix: "WS-NS", status: objects.ObjectStatusActive},
	}

	namespaces := []struct {
		suffix string
		ns     string
	}{
		{suffix: "KERNEL", ns: validation.DefaultNamespaceKernel},
		{suffix: "PM", ns: validation.DefaultNamespaceProjectMgmt},
		{suffix: "FOREIGN", ns: "zqk:foreign"},
	}

	for _, s := range seeds {
		for _, n := range namespaces {
			id := fmt.Sprintf("%s-%s", s.prefix, n.suffix)
			obj := map[string]any{
				objects.FieldKeyID:            id,
				objects.FieldKeyKind:          s.kind,
				objects.FieldKeyTitle:         fmt.Sprintf("%s %s object", s.kind, n.suffix),
				objects.FieldKeyStatus:        s.status,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyNamespaceID:   n.ns,
			}
			if s.kind == objects.KindCriteria {
				obj["category"] = "acceptance"
			}
			storage.CreateCASVisible(t, provider, ctx, secCtx, obj, s.status)
		}
	}

	// Verify each kind: default scope includes both zqk:kernel and zqk:project_mgmt,
	// hides zqk:foreign, count == len(list), table output includes hidden footer,
	// --federated reveals all 3, and --namespace zqk:kernel isolates to 1.
	for _, s := range seeds {
		t.Run(s.kind, func(t *testing.T) {
			// 1. Default object list (JSON)
			listOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "list", s.kind)
			if err != nil {
				t.Fatalf("object list %s failed: %v\noutput: %s", s.kind, err, listOut)
			}
			var listPayload struct {
				Objects []map[string]any `json:"objects"`
				Meta    map[string]any   `json:"meta"`
			}
			if err := json.Unmarshal([]byte(listOut), &listPayload); err != nil {
				t.Fatalf("unmarshal list %s JSON: %v\nraw: %s", s.kind, err, listOut)
			}
			if len(listPayload.Objects) != 2 {
				t.Fatalf("%s default list: got %d objects, want 2 (kernel + project_mgmt)", s.kind, len(listPayload.Objects))
			}
			gotIDs := make(map[string]bool)
			for _, o := range listPayload.Objects {
				if id, ok := o[objects.FieldKeyID].(string); ok {
					gotIDs[id] = true
				}
			}
			if !gotIDs[s.prefix+"-KERNEL"] || !gotIDs[s.prefix+"-PM"] {
				t.Fatalf("%s default list missing expected IDs: got %v", s.kind, gotIDs)
			}
			if gotIDs[s.prefix+"-FOREIGN"] {
				t.Fatalf("%s default list leaked foreign namespace object", s.kind)
			}
			if hidden, ok := listPayload.Meta[metaKeyHiddenOutsideScope].(float64); !ok || int(hidden) != 1 {
				t.Fatalf("%s default list hidden_outside_scope: got %v, want 1", s.kind, listPayload.Meta[metaKeyHiddenOutsideScope])
			}

			// 2. Default object count (JSON) must match len(list)
			countOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "count", s.kind)
			if err != nil {
				t.Fatalf("object count %s failed: %v\noutput: %s", s.kind, err, countOut)
			}
			var countPayload struct {
				Count int            `json:"count"`
				Meta  map[string]any `json:"meta"`
			}
			if err := json.Unmarshal([]byte(countOut), &countPayload); err != nil {
				t.Fatalf("unmarshal count %s JSON: %v\nraw: %s", s.kind, err, countOut)
			}
			if countPayload.Count != len(listPayload.Objects) {
				t.Fatalf("%s count (%d) != len(list) (%d)", s.kind, countPayload.Count, len(listPayload.Objects))
			}

			// 3. Default object list (table) prints human-readable footer note
			tableOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatTable, "list", s.kind)
			if err != nil {
				t.Fatalf("object list %s table failed: %v", s.kind, err)
			}
			wantFooter := "1 object(s) hidden outside scope (use --federated)"
			if !strings.Contains(tableOut, wantFooter) {
				t.Fatalf("%s table output missing footer %q:\n%s", s.kind, wantFooter, tableOut)
			}

			// 4. --federated reveals foreign object and count == len(list) == 3
			fedListOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "list", s.kind, "--federated")
			if err != nil {
				t.Fatalf("object list %s --federated failed: %v", s.kind, err)
			}
			var fedListPayload struct {
				Objects []map[string]any `json:"objects"`
				Meta    map[string]any   `json:"meta"`
			}
			if err := json.Unmarshal([]byte(fedListOut), &fedListPayload); err != nil {
				t.Fatalf("unmarshal federated list %s: %v", s.kind, err)
			}
			if len(fedListPayload.Objects) != 3 {
				t.Fatalf("%s federated list: got %d objects, want 3", s.kind, len(fedListPayload.Objects))
			}

			fedCountOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "count", s.kind, "--federated")
			if err != nil {
				t.Fatalf("object count %s --federated failed: %v", s.kind, err)
			}
			var fedCountPayload struct {
				Count int `json:"count"`
			}
			if err := json.Unmarshal([]byte(fedCountOut), &fedCountPayload); err != nil {
				t.Fatalf("unmarshal federated count %s: %v", s.kind, err)
			}
			if fedCountPayload.Count != len(fedListPayload.Objects) {
				t.Fatalf("%s federated count (%d) != len(list) (%d)", s.kind, fedCountPayload.Count, len(fedListPayload.Objects))
			}

			// 5. Explicit --namespace zqk:kernel isolates strictly to 1 object for BOTH list and count
			nsListOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "list", s.kind, "--namespace", validation.DefaultNamespaceKernel)
			if err != nil {
				t.Fatalf("object list %s --namespace zqk:kernel failed: %v", s.kind, err)
			}
			var nsListPayload struct {
				Objects []map[string]any `json:"objects"`
			}
			if err := json.Unmarshal([]byte(nsListOut), &nsListPayload); err != nil {
				t.Fatalf("unmarshal explicit ns list %s: %v", s.kind, err)
			}
			nsCountOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "count", s.kind, "--namespace", validation.DefaultNamespaceKernel)
			if err != nil {
				t.Fatalf("object count %s --namespace zqk:kernel failed: %v", s.kind, err)
			}
			var nsCountPayload struct {
				Count int `json:"count"`
			}
			if err := json.Unmarshal([]byte(nsCountOut), &nsCountPayload); err != nil {
				t.Fatalf("unmarshal explicit ns count %s: %v", s.kind, err)
			}
			if len(nsListPayload.Objects) != 1 || nsCountPayload.Count != 1 {
				t.Fatalf("%s explicit --namespace zqk:kernel: list=%d count=%d, want 1/1", s.kind, len(nsListPayload.Objects), nsCountPayload.Count)
			}
		})
	}

	// Verify all-kinds list (table) also renders the hidden-outside-scope footer.
	allTableOut, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatTable, "list")
	if err != nil {
		t.Fatalf("object list all-kinds table failed: %v", err)
	}
	wantAllFooter := fmt.Sprintf("%d object(s) hidden outside scope (use --federated)", len(seeds))
	if !strings.Contains(allTableOut, wantAllFooter) {
		t.Fatalf("all-kinds table output missing footer %q:\n%s", wantAllFooter, allTableOut)
	}
}
