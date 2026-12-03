package agentprompt

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestClassifyWorkClass(t *testing.T) {
	t.Parallel()

	cef := ClassifyWorkClass(
		"CEF AGENT_AD W1_arch_specialist — L-ARCHITECTURE",
		"pipeline_ref=PIP-CEF-DIAMOND-REMEASURE-001\nFORBID: source edits\ndocs/quality/cef-runs/2026-09-03-AGENT_AD",
	)
	if cef != WorkClassDocsEval {
		t.Fatalf("got %q want docs_eval", cef)
	}
	if ClassifyWorkClass("fix pkg/scheduler/swarm_worker.go") != WorkClassCoding {
		t.Fatal("coding ATK must stay coding")
	}
	if !WorkClassDocsEval.IsDocsEval() || WorkClassCoding.IsDocsEval() {
		t.Fatal("IsDocsEval mismatch")
	}
	if !WorkClassReadOnly.IsReadOnly() || WorkClassCoding.IsReadOnly() || WorkClassDocsEval.IsReadOnly() {
		t.Fatal("IsReadOnly mismatch")
	}
	if got := WorkClassCoding.PromptCapabilities(); len(got) != 1 || got[0] != string(WorkClassCoding) {
		t.Fatalf("coding caps %v", got)
	}
	if got := WorkClassDocsEval.PromptCapabilities(); len(got) != 1 || got[0] != string(WorkClassDocsEval) {
		t.Fatalf("docs_eval caps %v", got)
	}
	if got := WorkClassReadOnly.PromptCapabilities(); len(got) != 1 || got[0] != string(WorkClassReadOnly) {
		t.Fatalf("read_only caps %v", got)
	}
	if got := WorkClass("").PromptCapabilities(); len(got) != 1 || got[0] != string(WorkClassCoding) {
		t.Fatalf("empty caps %v", got)
	}
}

func TestClassifyWorkClass_ReadOnlyMarkers(t *testing.T) {
	t.Parallel()

	readOnlyPrompts := []string{
		"Read-only QA audit of BLI-123. Do not modify kernel objects, files, or GitHub.",
		"Work item: BLI-xxx. Read-only QA audit: compare issue numbers. Do not modify kernel objects, files, or GitHub.",
		"Please perform a read only verification of the release artifacts",
		"Don't modify any files; inspect only and summarize findings.",
		"No modifications allowed — review only.",
		"No edits to source code, QA audit of PR #100",
		"Verify only: check if tests pass.",
		"Read-only: compare issue numbers across tracker and repo.",
		"Read-only check of release artifacts.",
		"Read-only inspection of auth logs.",
		"Audit only: check policy drift.",
	}
	for _, p := range readOnlyPrompts {
		if got := ClassifyWorkClass(p); got != WorkClassReadOnly {
			t.Errorf("ClassifyWorkClass(%q) = %q, want %q", p, got, WorkClassReadOnly)
		}
	}
}

func TestClassifyWorkClass_DoesNotDowngradeCodingWithScopeConstraints(t *testing.T) {
	t.Parallel()

	codingPrompts := []string{
		"Implement X in pkg/foo and add tests. Do not modify the public API.",
		"Fix the bug in foo.go; no edits to vendor/.",
		"Update handler.go; do not edit generated files.",
		"Add ReadOnly flag to config struct",
		"Implement readonly mode in pkg/config without breaking callers",
		"Refactor auth middleware; don't modify existing metrics",
		"Update parser; no modifications to wire format",
		"Build the read-only audit CLI subcommand",
		"Write unit tests for read-only verification",
		"Create a read-only review endpoint",
	}
	for _, p := range codingPrompts {
		if got := ClassifyWorkClass(p); got != WorkClassCoding {
			t.Errorf("ClassifyWorkClass(%q) = %q, want %q", p, got, WorkClassCoding)
		}
	}
}

func TestParseWorkClass(t *testing.T) {
	t.Parallel()

	cases := map[string]WorkClass{
		"coding":       WorkClassCoding,
		"CODE":         WorkClassCoding,
		"docs_eval":    WorkClassDocsEval,
		"docs-eval":    WorkClassDocsEval,
		"read_only":    WorkClassReadOnly,
		"read-only":    WorkClassReadOnly,
		"audit":        WorkClassReadOnly,
		"qa":           WorkClassReadOnly,
		"verification": WorkClassReadOnly,
		"":             "",
		"unknown":      "",
	}
	for raw, want := range cases {
		if got := ParseWorkClass(raw); got != want {
			t.Errorf("ParseWorkClass(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestIsSubagentReadOnly(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	agentsDir := filepath.Join(root, ".claude", "agents")
	if err := fileutil.EnsureDir(agentsDir); err != nil {
		t.Fatal(err)
	}

	qaAgent := "---\nname: zqk-qa\ndescription: \"QA Auditor\"\ntools: Read, Grep, Glob, Bash\n---\n\n# QA\n"
	engAgent := "---\nname: zqk-engineer\ndescription: \"Software Engineer\"\ntools: Read, Edit, Write, MultiEdit, Grep, Glob, Bash\n---\n\n# Engineer\n"
	yamlListRO := "---\nname: custom-inspector\ntools:\n  - Read\n  - Grep\n---\n"
	disallowedRO := "---\nname: custom-reviewer\ndisallowedTools: Edit, Write\n---\n"

	for name, body := range map[string]string{
		"zqk-qa.md":           qaAgent,
		"zqk-engineer.md":     engAgent,
		"custom-inspector.md": yamlListRO,
		"custom-reviewer.md":  disallowedRO,
	} {
		if err := fileutil.WriteStandardFile(filepath.Join(agentsDir, name), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}

	if !IsSubagentReadOnly(root, "zqk-qa") {
		t.Error("zqk-qa with Read, Grep, Glob, Bash must be read-only")
	}
	if IsSubagentReadOnly(root, "zqk-engineer") {
		t.Error("zqk-engineer with Edit, Write must NOT be read-only")
	}
	if !IsSubagentReadOnly(root, "custom-inspector") {
		t.Error("custom-inspector with YAML list Read, Grep must be read-only")
	}
	if !IsSubagentReadOnly(root, "custom-reviewer") {
		t.Error("custom-reviewer with disallowedTools Edit, Write must be read-only")
	}
	if IsSubagentReadOnly(root, "general-purpose") {
		t.Error("general-purpose must NOT be read-only")
	}
	if !IsSubagentReadOnly(root, "Explore") {
		t.Error("Explore built-in must be read-only")
	}
	if IsSubagentReadOnly(root, "../escape") {
		t.Error("path traversal must return false")
	}
}
