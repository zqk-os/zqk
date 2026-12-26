package agentprompt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ContextScope controls the breadth of prepared agent context.
type ContextScope string

const (
	// ContextScopeNarrow produces a tightly scoped prompt with the compact base layer and direct policy refs.
	ContextScopeNarrow ContextScope = "narrow"
	// ContextScopeStandard is the default balanced breadth profile with policies, skills, and architectural invariants.
	ContextScopeStandard ContextScope = "standard"
	// ContextScopeBroad expands context to include surrounding workflows, active policies, ADRs, and deeper graph context.
	ContextScopeBroad ContextScope = "broad"
)

// ContextHashPrefix is the canonical prompt metadata prefix for the deterministic context fingerprint.
const ContextHashPrefix = "zqk_context_hash:"

// ParseContextScope parses a breadth profile name into a ContextScope.
// An empty string resolves to ContextScopeStandard.
func ParseContextScope(raw string) (ContextScope, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ContextScopeStandard):
		return ContextScopeStandard, true
	case string(ContextScopeNarrow):
		return ContextScopeNarrow, true
	case string(ContextScopeBroad):
		return ContextScopeBroad, true
	default:
		return "", false
	}
}

// NormalizeContextScope returns a valid ContextScope, defaulting to ContextScopeStandard.
func NormalizeContextScope(raw string) ContextScope {
	if scope, ok := ParseContextScope(raw); ok {
		return scope
	}
	return ContextScopeStandard
}

// ValidateContextScope validates a CLI or API scope/breadth value.
func ValidateContextScope(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if _, ok := ParseContextScope(raw); !ok {
		return fmt.Errorf("unsupported --scope %q: expected one of narrow, standard, broad", raw)
	}
	return nil
}

// ContextHashInput captures the deterministic metadata inputs for computing a prepared-context fingerprint.
type ContextHashInput struct {
	TaskID           string
	TaskTitle        string
	Scope            ContextScope
	PersonaID        string
	TargetAgent      string
	Host             string
	WorkClass        WorkClass
	RecommendedTier  string
	RecommendedModel string
	PolicyIDs        []string
}

// ComputeContextHash returns a deterministic 12-hex-character SHA-256 prefix over the assembled context metadata.
func ComputeContextHash(in ContextHashInput) string {
	scope := NormalizeContextScope(string(in.Scope))

	policySet := make(map[string]struct{}, len(in.PolicyIDs))
	sortedPolicies := make([]string, 0, len(in.PolicyIDs))
	for _, id := range in.PolicyIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, exists := policySet[trimmed]; !exists {
			policySet[trimmed] = struct{}{}
			sortedPolicies = append(sortedPolicies, trimmed)
		}
	}
	sort.Strings(sortedPolicies)

	var sb strings.Builder
	sb.WriteString("task_id=" + strings.TrimSpace(in.TaskID) + "\n")
	sb.WriteString("task_title=" + strings.TrimSpace(in.TaskTitle) + "\n")
	sb.WriteString("scope=" + string(scope) + "\n")
	sb.WriteString("persona_id=" + strings.TrimSpace(in.PersonaID) + "\n")
	sb.WriteString("target_agent=" + strings.TrimSpace(in.TargetAgent) + "\n")
	sb.WriteString("host=" + strings.TrimSpace(in.Host) + "\n")
	sb.WriteString("work_class=" + string(in.WorkClass) + "\n")
	sb.WriteString("recommended_tier=" + strings.TrimSpace(in.RecommendedTier) + "\n")
	sb.WriteString("recommended_model=" + strings.TrimSpace(in.RecommendedModel) + "\n")
	sb.WriteString("policies=" + strings.Join(sortedPolicies, ",") + "\n")

	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])[:12]
}

// ExtractContextHash extracts the context hash value from a rendered prepared prompt, if present.
func ExtractContextHash(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, ContextHashPrefix) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, ContextHashPrefix))
		}
	}
	return ""
}

// HasPreparedContextMarker reports whether prompt already carries prepared-context framing or a context hash.
func HasPreparedContextMarker(prompt string) bool {
	return strings.Contains(prompt, "# Orchestration Context") ||
		strings.Contains(prompt, "## Standing mandates") ||
		strings.Contains(prompt, ContextHashPrefix)
}

// BuildBaseStandardsSection constructs the kernel-owned Standards & Architecture Base Layer
// scaled to the requested breadth profile, work class, and project language/layout.
// Code-only standards (zqk Go packages, zqk-vet, alloc_size_overflow) are omitted for
// non-code work classes (docs_eval, read_only, planning, process_admin) and for non-Go
// projects that do not opt in (Issues #2757, #2718).
func BuildBaseStandardsSection(scope ContextScope, workClass WorkClass, projectRoot string) string {
	resolvedScope := NormalizeContextScope(string(scope))

	grepCmd := paths.CLIInvocation("grep --ast -f compact")
	newCmd := paths.CLIInvocation("new")
	updateCmd := paths.CLIInvocation("object update")
	promoteCmd := paths.CLIInvocation("object promote")

	var sb strings.Builder

	switch {
	case workClass.IsDocsEval():
		fmt.Fprintf(&sb, "## Document & Content Standards (scope: %s)\n", resolvedScope)
		sb.WriteString("- **Document Focus:** Author, edit, or evaluate documentation artifacts directly; code-change mandates and test-suite verification floors do not apply unless explicitly requested.\n")
		fmt.Fprintf(&sb, "- **CLI-Only CAS:** Never hand-edit `.zqk/process` YAML; query or update kernel objects strictly via `%s`, `%s`, or `%s`.\n", newCmd, updateCmd, promoteCmd)
		return paths.RewriteCanonicalCLIInvocations(sb.String())

	case workClass.IsPlanning() || workClass.IsProcessAdmin():
		fmt.Fprintf(&sb, "## Planning & Governance Standards (scope: %s)\n", resolvedScope)
		sb.WriteString("- **Non-Code Altitude:** Produce plans, proposals, requirements, or architecture decisions; do not edit application source files.\n")
		fmt.Fprintf(&sb, "- **CLI-Only CAS:** Never hand-edit `.zqk/process` YAML; mutate kernel objects strictly via `%s`, `%s`, or `%s` (subject to any parent `no_kernel_writes` constraint).\n", newCmd, updateCmd, promoteCmd)
		if resolvedScope == ContextScopeBroad {
			if adrs := discoverArchitectureDocs(projectRoot, 15); len(adrs) > 0 {
				sb.WriteString("\n### Architecture Decision Records (`docs/architecture/`)\n")
				for _, adr := range adrs {
					fmt.Fprintf(&sb, "- `%s`\n", adr)
				}
			}
		}
		return paths.RewriteCanonicalCLIInvocations(sb.String())

	case workClass.IsReadOnly():
		fmt.Fprintf(&sb, "## Read-Only Review & Inspection Standards (scope: %s)\n", resolvedScope)
		sb.WriteString("- **Read-Only Discipline:** Inspect code, docs, and kernel state without modifying source files, git state, or `.zqk/process` YAML.\n")
		fmt.Fprintf(&sb, "- **Search & Token Discipline:** Prefer `%s` for structural code search to preserve context budget.\n", grepCmd)
		if isZQKGoRepo(projectRoot) {
			sb.WriteString("- **Architecture & Safety Verification:** Check strict vendor-neutral core / thin adapter boundaries, overflow-safe Go idioms (zero `alloc_size_overflow`), and CLI-only CAS hygiene.\n")
		}
		return paths.RewriteCanonicalCLIInvocations(sb.String())
	}

	// Coding work class: scope language/repo-specific standards to the project.
	isGo := IsGoProject(projectRoot)
	isZQK := isZQKGoRepo(projectRoot)

	fmt.Fprintf(&sb, "## Coding Standards & Architecture Base Layer (scope: %s)\n", resolvedScope)
	fmt.Fprintf(&sb, "- **Search & Token Discipline:** Prefer `%s` over raw grep/find for structural code search.\n", grepCmd)
	appendBaseProjectStandards(&sb, isZQK, isGo)
	fmt.Fprintf(&sb, "- **CLI-Only CAS:** Never hand-edit `.zqk/process` YAML; mutate kernel objects strictly via `%s`, `%s`, or `%s`.\n", newCmd, updateCmd, promoteCmd)

	if resolvedScope == ContextScopeStandard || resolvedScope == ContextScopeBroad {
		sb.WriteString("- **Architectural Invariants:** Maintain clean module layering (core domain depends on interfaces/contracts, not host-specific formatting), check all errors explicitly, and keep concurrent work bounded and race-free.\n")
		sb.WriteString("- **Decisions & Documentation:** Author architectural changes under `docs/architecture/` and register them in the Knowledge Kernel.\n")
	}

	if resolvedScope == ContextScopeBroad {
		sb.WriteString("- **Surrounding Workflows & Dependency Context:** Account for cross-package contracts, upstream/downstream dependency links, and active governance policies before changing shared interfaces.\n")
		if adrs := discoverArchitectureDocs(projectRoot, 15); len(adrs) > 0 {
			sb.WriteString("\n### Architecture Decision Records (`docs/architecture/`)\n")
			for _, adr := range adrs {
				fmt.Fprintf(&sb, "- `%s`\n", adr)
			}
		}
	}

	return paths.RewriteCanonicalCLIInvocations(sb.String())
}

func appendBaseProjectStandards(sb *strings.Builder, isZQK, isGo bool) {
	if isZQK {
		sb.WriteString("- **Verification Floor:** Run the project's test suite (with `-race` where supported) and `zqk-vet ./...` before claiming completion.\n")
		sb.WriteString("- **Architecture & Safety:** Keep core packages (`pkg/scheduler/`, `pkg/workflow/`, `pkg/storage/`, `pkg/objects/`, `pkg/community/`) strictly vendor-neutral with thin host adapters; use overflow-safe idioms (zero `alloc_size_overflow` or security antipatterns).\n")
		return
	}
	if isGo {
		sb.WriteString("- **Verification Floor:** Run the project's Go test suite (`go test -race ./...` where supported) and linter before claiming completion.\n")
		sb.WriteString("- **Architecture & Safety:** Maintain clean package layering with explicit error checks and race-free bounded concurrency.\n")
		return
	}
	sb.WriteString("- **Verification Floor:** Run the project's test and lint suite before claiming completion.\n")
	sb.WriteString("- **Architecture & Safety:** Keep core modules cleanly layered with explicit error handling and safe resource lifecycle management.\n")
}

// isZQKGoRepo reports whether projectRoot is a Go repository containing ZQK's own
// core packages or zqk-vet analyzer (so zqk-specific Go standards are never injected
// into external C++/Python/TypeScript/other repositories).
func isZQKGoRepo(projectRoot string) bool {
	root := strings.TrimSpace(projectRoot)
	if root == "" || !IsGoProject(root) {
		return false
	}
	return fileutil.Exists(filepath.Join(root, "cmd", "zqk-vet")) ||
		fileutil.Exists(filepath.Join(root, "pkg", "scheduler"))
}

func discoverArchitectureDocs(projectRoot string, limit int) []string {
	root := strings.TrimSpace(projectRoot)
	if root == "" || limit <= 0 {
		return nil
	}
	archDir := filepath.Join(root, "docs", "architecture")
	entries, err := fileutil.ReadDir(archDir)
	if err != nil {
		return nil
	}

	var adrs []string
	var other []string
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if appledouble.SkipNameInReadDir(name) || strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		rel := filepath.ToSlash(filepath.Join("docs", "architecture", name))
		if strings.HasPrefix(strings.ToUpper(name), "ADR") {
			adrs = append(adrs, rel)
		} else {
			other = append(other, rel)
		}
	}
	sort.Strings(adrs)
	sort.Strings(other)
	combined := append(adrs, other...)
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined
}
