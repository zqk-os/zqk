package agentprompt

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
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
		"Answer from the documentation only. Do not edit any file and do not run tests.",
		"Docs only lookup: explain how hooks work.",
		"Research only — summarize the architecture without editing files.",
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
	for _, utilType := range []string{"claude-code-guide", "web-fetch", "statusline-setup", "research"} {
		if !IsSubagentReadOnly(root, utilType) {
			t.Errorf("%q must be read-only", utilType)
		}
	}
	for _, utilType := range []string{"claude-code-guide", "web-fetch", "statusline-setup"} {
		if !IsReadOnlyUtilitySubagent(utilType) {
			t.Errorf("IsReadOnlyUtilitySubagent(%q) = false, want true", utilType)
		}
	}
	for _, nonUtil := range []string{"general-purpose", "claude", "Explore", "Plan", "zqk-engineer", ""} {
		if IsReadOnlyUtilitySubagent(nonUtil) {
			t.Errorf("IsReadOnlyUtilitySubagent(%q) = true, want false", nonUtil)
		}
	}
	for _, gen := range []string{"", "general-purpose", "claude", "General-Purpose", "Claude"} {
		if !IsGenericSubagent(gen) {
			t.Errorf("IsGenericSubagent(%q) = false, want true", gen)
		}
	}
	for _, nonGen := range []string{"zqk-engineer", "zqk-qa", "Explore", "Plan"} {
		if IsGenericSubagent(nonGen) {
			t.Errorf("IsGenericSubagent(%q) = true, want false", nonGen)
		}
	}
	if IsSubagentReadOnly(root, "../escape") {
		t.Error("path traversal must return false")
	}
}

func TestIsPersonaReadOnlyAndClassifyPersonaWorkClass(t *testing.T) {
	t.Parallel()

	readOnlyRefs := []string{
		"PER-COMMUNITY-QA-AUDITOR",
		"PER-SYSTEM-CODE-REVIEWER",
		"PER-SYSTEM-SECURITY-LINTER",
		"PER-SYSTEM-CONTEXT-COMPRESSOR",
		"qa",
		"auditor",
		"reviewer",
		"linter",
		"inspector",
		"verifier",
		"observer",
		"PER-CUSTOM-READ-ONLY",
	}
	for _, ref := range readOnlyRefs {
		if !IsPersonaReadOnly(ref, nil) {
			t.Errorf("IsPersonaReadOnly(%q, nil) = false, want true", ref)
		}
		if got := ClassifyPersonaWorkClass(ref, nil); got != WorkClassReadOnly {
			t.Errorf("ClassifyPersonaWorkClass(%q, nil) = %q, want %q", ref, got, WorkClassReadOnly)
		}
	}

	processAdminRefs := []string{
		"PER-COMMUNITY-TPM",
		"zqk-tpm",
		"tpm",
		"technical_program_manager",
	}
	for _, ref := range processAdminRefs {
		if !IsPersonaProcessAdmin(ref, nil) {
			t.Errorf("IsPersonaProcessAdmin(%q, nil) = false, want true", ref)
		}
		if IsPersonaReadOnly(ref, nil) {
			t.Errorf("IsPersonaReadOnly(%q, nil) = true, want false (TPM is process_admin, not read_only)", ref)
		}
		if got := ClassifyPersonaWorkClass(ref, nil); got != WorkClassProcessAdmin {
			t.Errorf("ClassifyPersonaWorkClass(%q, nil) = %q, want %q", ref, got, WorkClassProcessAdmin)
		}
	}

	nonReadOnlyRefs := []string{
		"",
		"PER-COMMUNITY-SOFTWARE-ENGINEER",
		"PER-COMMUNITY-CODE-CRAFTSMAN",
		"PER-DEFAULT-AGENT",
		"PER-DEFAULT-OPERATOR",
		"PER-DEVELOPER",
		"PER-INPROCESS-ENGINEER",
		"PER-WORKER",
	}
	for _, ref := range nonReadOnlyRefs {
		if IsPersonaReadOnly(ref, nil) {
			t.Errorf("IsPersonaReadOnly(%q, nil) = true, want false", ref)
		}
		if got := ClassifyPersonaWorkClass(ref, nil); got != "" {
			t.Errorf("ClassifyPersonaWorkClass(%q, nil) = %q, want empty", ref, got)
		}
	}

	// Loaded persona object structural signals
	cases := []struct {
		name      string
		ref       string
		obj       map[string]any
		wantRO    bool
		wantClass WorkClass
	}{
		{
			name:      "explicit work_class read_only",
			ref:       "PER-CUSTOM-001",
			obj:       map[string]any{"work_class": "read_only"},
			wantRO:    true,
			wantClass: WorkClassReadOnly,
		},
		{
			name:      "explicit work_class docs_eval",
			ref:       "PER-CUSTOM-002",
			obj:       map[string]any{"work_class": "docs_eval"},
			wantRO:    false,
			wantClass: WorkClassDocsEval,
		},
		{
			name:      "explicit work_class coding overrides qa name",
			ref:       "PER-QA-TEST-WRITER",
			obj:       map[string]any{"work_class": "coding"},
			wantRO:    false,
			wantClass: WorkClassCoding,
		},
		{
			name:      "explicit read_only bool true",
			ref:       "PER-CUSTOM-003",
			obj:       map[string]any{"read_only": true},
			wantRO:    true,
			wantClass: WorkClassReadOnly,
		},
		{
			name:      "explicit read_only bool false",
			ref:       "PER-COMMUNITY-QA-AUDITOR",
			obj:       map[string]any{"read_only": false},
			wantRO:    false,
			wantClass: "",
		},
		{
			name:      "read-only tools list",
			ref:       "PER-CUSTOM-004",
			obj:       map[string]any{"tools": []string{"Read", "Grep", "Glob", "Bash"}},
			wantRO:    true,
			wantClass: WorkClassReadOnly,
		},
		{
			name:      "mutating tools list",
			ref:       "PER-CUSTOM-005",
			obj:       map[string]any{"tools": []string{"Read", "Edit", "Write"}},
			wantRO:    false,
			wantClass: "",
		},
		{
			name:      "disallowedTools Edit and Write",
			ref:       "PER-CUSTOM-006",
			obj:       map[string]any{"disallowedTools": "Edit, Write"},
			wantRO:    true,
			wantClass: WorkClassReadOnly,
		},
		{
			name:      "read-only capabilities",
			ref:       "PER-CUSTOM-007",
			obj:       map[string]any{"capabilities": []string{"audit", "verification"}},
			wantRO:    true,
			wantClass: WorkClassReadOnly,
		},
		{
			name:      "mixed coding and audit capabilities stay non-readonly",
			ref:       "PER-CUSTOM-008",
			obj:       map[string]any{"capabilities": []string{"coding", "audit"}},
			wantRO:    false,
			wantClass: "",
		},
		{
			name:      "opaque ref with technical_program_manager role",
			ref:       "PER-CUSTOM-009",
			obj:       map[string]any{objects.FieldKeyRole: "technical_program_manager"},
			wantRO:    false,
			wantClass: WorkClassProcessAdmin,
		},
		{
			name:      "opaque ref with qa_auditor role",
			ref:       "PER-CUSTOM-010",
			obj:       map[string]any{objects.FieldKeyRole: "qa_auditor"},
			wantRO:    true,
			wantClass: WorkClassReadOnly,
		},
	}

	for _, tc := range cases {
		if got := IsPersonaReadOnly(tc.ref, tc.obj); got != tc.wantRO {
			t.Errorf("%s: IsPersonaReadOnly = %v, want %v", tc.name, got, tc.wantRO)
		}
		if got := ClassifyPersonaWorkClass(tc.ref, tc.obj); got != tc.wantClass {
			t.Errorf("%s: ClassifyPersonaWorkClass = %q, want %q", tc.name, got, tc.wantClass)
		}
	}
}
