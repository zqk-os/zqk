package object

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewTemplateCmd_Structure(t *testing.T) {
	cmd := NewTemplateCmd()
	if cmd == nil {
		t.Fatal("expected NewTemplateCmd to return non-nil")
	}
	if cmd.Use == "" {
		t.Error("expected Use to be set")
	}
	if !strings.Contains(cmd.Long, "Canonical draft path") {
		t.Errorf("expected Long to mention Canonical draft path, got: %s", cmd.Long)
	}
}

func TestInProcess_Template_StdoutAndFile(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	// 1. Generate template to stdout for backlog_item
	out, err := executeObjectCommand(t, tempDir, provider, "template", "backlog_item")
	if err != nil {
		t.Fatalf("template backlog_item failed: %v", err)
	}
	if !strings.Contains(out, "kind: backlog_item") {
		t.Errorf("expected template output to contain 'kind: backlog_item', got:\n%s", out)
	}
	if !strings.Contains(out, "schema_version: \"2.0.0\"") {
		t.Errorf("expected schema_version 2.0.0, got:\n%s", out)
	}
	if !strings.Contains(out, "# Required fields") {
		t.Errorf("expected '# Required fields' in template output, got:\n%s", out)
	}

	// 2. Generate template with explicit stdout "-"
	outStdoutFlag, err := executeObjectCommand(t, tempDir, provider, "template", "backlog_item", "--output", "-")
	if err != nil {
		t.Fatalf("template backlog_item --output - failed: %v", err)
	}
	if !strings.Contains(outStdoutFlag, "kind: backlog_item") {
		t.Errorf("expected stdout flag template output to contain 'kind: backlog_item', got:\n%s", outStdoutFlag)
	}

	// 3. Generate template to file
	outFile := filepath.Join(tempDir, "bli_template.yaml")
	outFileMsg, err := executeObjectCommand(t, tempDir, provider, "template", "backlog_item", "--output", outFile)
	if err != nil {
		t.Fatalf("template backlog_item --output file failed: %v", err)
	}
	if !strings.Contains(outFileMsg, "Template written to:") {
		t.Errorf("expected success message with file path, got: %s", outFileMsg)
	}

	fileContent, err := fileutil.ReadFile(outFile)
	if err != nil {
		t.Fatalf("failed to read written template file: %v", err)
	}
	if !strings.Contains(string(fileContent), "kind: backlog_item") {
		t.Errorf("expected file to contain template YAML, got:\n%s", string(fileContent))
	}

	// 4. Error path: Output to unwritable path
	badOutFile := filepath.Join(tempDir, "nonexistent_dir", "sub", "cannot_write.yaml")
	_, errBadFile := executeObjectCommand(t, tempDir, provider, "template", "backlog_item", "--output", badOutFile)
	if errBadFile == nil {
		t.Errorf("expected error when writing template to unwritable directory path")
	}

	// 5. Error path: Invalid kind
	_, errInvalidKind := executeObjectCommand(t, tempDir, provider, "template", "nonexistent_kind_xyz")
	if errInvalidKind == nil {
		t.Errorf("expected error for nonexistent kind")
	}

	// 6. Test various kinds
	for _, kind := range []string{"goal", "priority_plan", "criteria", "milestone"} {
		kOut, kErr := executeObjectCommand(t, tempDir, provider, "template", kind)
		if kErr != nil {
			t.Errorf("template %s failed: %v", kind, kErr)
			continue
		}
		if !strings.Contains(kOut, "kind: "+kind) {
			t.Errorf("expected template for %s to contain 'kind: %s', got:\n%s", kind, kind, kOut)
		}
		if !strings.Contains(kOut, "schema_version: \"2.0.0\"") {
			t.Errorf("expected template for %s to contain schema_version 2.0.0", kind)
		}
	}
}

func TestWriteCommentBlock_Multiline(t *testing.T) {
	var b strings.Builder
	writeCommentBlock(&b, "First line\n\nThird line")
	res := b.String()
	expected := "# First line\n#\n# Third line\n"
	if res != expected {
		t.Errorf("expected comment block:\n%q\ngot:\n%q", expected, res)
	}
}

func TestGetPlaceholderValue_Comprehensive(t *testing.T) {
	// Status field with origin status
	val := getPlaceholderValue(&objects.FieldInfo{Name: "status", Type: "enum"}, "proposed")
	if val != "\"proposed\"" {
		t.Errorf("expected \"proposed\", got %s", val)
	}

	// Standard audit fields
	if getPlaceholderValue(&objects.FieldInfo{Name: objects.FieldKeyCreatedAt}, "") != "\"2026-01-01T00:00:00Z\"" {
		t.Error("unexpected created_at placeholder")
	}
	if getPlaceholderValue(&objects.FieldInfo{Name: objects.FieldKeyUpdatedAt}, "") != "\"2026-01-01T00:00:00Z\"" {
		t.Error("unexpected updated_at placeholder")
	}
	if !strings.Contains(getPlaceholderValue(&objects.FieldInfo{Name: objects.FieldKeyCreatedBy}, ""), "ACC-SYSTEM") {
		t.Error("unexpected created_by placeholder")
	}
	if !strings.Contains(getPlaceholderValue(&objects.FieldInfo{Name: objects.FieldKeyUpdatedBy}, ""), "ACC-SYSTEM") {
		t.Error("unexpected updated_by placeholder")
	}

	// Types
	cases := []struct {
		field    objects.FieldInfo
		expected string
	}{
		{objects.FieldInfo{Type: "string"}, "\"\""},
		{objects.FieldInfo{Type: "text"}, "\"\""},
		{objects.FieldInfo{Type: "integer"}, "0"},
		{objects.FieldInfo{Type: "number"}, "0"},
		{objects.FieldInfo{Type: "boolean"}, "false"},
		{objects.FieldInfo{Type: "list"}, "[]"},
		{objects.FieldInfo{Type: "map"}, "{}"},
		{objects.FieldInfo{Type: "object"}, "{}"},
		{objects.FieldInfo{Type: "enum", EnumValues: []string{"val1", "val2"}}, "\"val1\""},
		{objects.FieldInfo{Type: "enum"}, "\"\""},
		{objects.FieldInfo{Type: "reference", SemanticType: "requirement"}, "\"# requirement reference (e.g., requirement:ID-###)\""},
		{objects.FieldInfo{Type: "reference"}, "\"# reference (e.g., REF-ID-001)\""},
		{objects.FieldInfo{Type: "unknown_custom_type"}, "\"\""},
	}

	for _, tc := range cases {
		got := getPlaceholderValue(&tc.field, "")
		if got != tc.expected {
			t.Errorf("for type %s: expected %s, got %s", tc.field.Type, tc.expected, got)
		}
	}
}

func TestWriteFieldTemplate_Variations(t *testing.T) {
	var b strings.Builder

	// Status with all status values
	fStatus := objects.FieldInfo{
		Name:        "status",
		Type:        "enum",
		Description: "The status of the item",
		Required:    true,
	}
	writeFieldTemplate(&b, &fStatus, true, "draft", []string{"draft", "active", "completed"})
	res := b.String()
	if !strings.Contains(res, "Valid values: \"draft\", \"active\", \"completed\"") {
		t.Errorf("expected valid values in status field template, got:\n%s", res)
	}

	// Optional enum field
	b.Reset()
	fEnum := objects.FieldInfo{
		Name:        "priority",
		Type:        "enum",
		EnumValues:  []string{"p0", "p1", "p2"},
		Description: "Priority level",
		Required:    false,
	}
	writeFieldTemplate(&b, &fEnum, false, "", nil)
	res = b.String()
	if !strings.Contains(res, "[optional]") || !strings.Contains(res, "Valid values: \"p0\", \"p1\", \"p2\"") {
		t.Errorf("expected optional enum comments, got:\n%s", res)
	}

	// Field without description but with type (optional)
	b.Reset()
	fNoDesc := objects.FieldInfo{
		Name:     "custom_tag",
		Type:     "string",
		Required: false,
	}
	writeFieldTemplate(&b, &fNoDesc, false, "", nil)
	res = b.String()
	if !strings.Contains(res, "# (type: string) [optional]") {
		t.Errorf("expected type and optional tag, got:\n%s", res)
	}
}

func TestTemplate_OmitsEmptyOptionalReferenceFields(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	// 1. backlog_item: verify milestone_ref and owner_ref omitted
	out, err := executeObjectCommand(t, tempDir, provider, "template", "backlog_item")
	if err != nil {
		t.Fatalf("template backlog_item failed: %v", err)
	}
	// Verify optional reference fields are omitted from template when unset
	if strings.Contains(out, "milestone_ref:") {
		t.Errorf("expected optional milestone_ref to be omitted from template, got:\n%s", out)
	}
	if strings.Contains(out, "owner_ref:") {
		t.Errorf("expected optional owner_ref to be omitted from template, got:\n%s", out)
	}

	// 2. priority_plan: verify release_ref and team_configuration_ref omitted (CRIT-1793968589438914000-1a1e8231 / GH-944)
	planOut, err := executeObjectCommand(t, tempDir, provider, "template", "priority_plan")
	if err != nil {
		t.Fatalf("template priority_plan failed: %v", err)
	}
	if strings.Contains(planOut, "release_ref:") {
		t.Errorf("expected optional release_ref to be omitted from template, got:\n%s", planOut)
	}
	if strings.Contains(planOut, "team_configuration_ref:") {
		t.Errorf("expected optional team_configuration_ref to be omitted from template, got:\n%s", planOut)
	}
	if strings.Contains(planOut, `release_ref: ""`) {
		t.Errorf("release_ref must never scaffold as empty string: got:\n%s", planOut)
	}
	if strings.Contains(planOut, `team_configuration_ref: ""`) {
		t.Errorf("team_configuration_ref must never scaffold as empty string: got:\n%s", planOut)
	}
}

func TestTemplate_AgentTaskIncludesArtifacts(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	out, err := executeObjectCommand(t, tempDir, provider, "template", "agent_task")
	if err != nil {
		t.Fatalf("template agent_task failed: %v", err)
	}

	// Verify artifacts: [] appears uncommented under required fields for agent_task (Issue #935)
	if !strings.Contains(out, "artifacts: []") {
		t.Fatalf("expected template for agent_task to contain uncommented 'artifacts: []', got:\n%s", out)
	}

	// Verify artifacts is NOT commented out as optional
	if strings.Contains(out, "artifacts: # []") {
		t.Fatalf("expected artifacts not to be commented out as optional in agent_task template, got:\n%s", out)
	}
}

// Regression tests for #2704:
// - object create --dry-run runs the same ID validation as real create.
// - object template <kind> documents accepted ID prefixes in the header.
func TestInProcess_CreateDryRun_ValidatesIDFormat_GH2704(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	badFile := filepath.Join(tempDir, "bad-question.yaml")
	badYAML := "kind: question\nschema_version: \"2.0.0\"\nid: QST-EXAMPLE-001\ntitle: Bad Prefix Question\nquestion_text: Does dry-run validate IDs?\n"
	if err := fileutil.WriteFile(badFile, []byte(badYAML), 0o600); err != nil {
		t.Fatalf("write bad question yaml: %v", err)
	}

	_, err := executeObjectCommand(t, tempDir, provider, "create", "question", "--file", badFile, "--dry-run")
	if err == nil {
		t.Fatal("expected create --dry-run to reject invalid question ID QST-EXAMPLE-001")
	}
	if !strings.Contains(err.Error(), "invalid ID format") {
		t.Fatalf("expected invalid ID format error, got: %v", err)
	}

	goodFile := filepath.Join(tempDir, "good-question.yaml")
	goodYAML := "kind: question\nschema_version: \"2.0.0\"\nid: QUE-EXAMPLE-001\ntitle: Good Prefix Question\nquestion_text: Does dry-run accept QUE-?\n"
	if err := fileutil.WriteFile(goodFile, []byte(goodYAML), 0o600); err != nil {
		t.Fatalf("write good question yaml: %v", err)
	}

	out, err := executeObjectCommand(t, tempDir, provider, "create", "question", "--file", goodFile, "--dry-run")
	if err != nil {
		t.Fatalf("expected create --dry-run to accept valid question ID QUE-EXAMPLE-001, got: %v\noutput: %s", err, out)
	}
	if !strings.Contains(out, "Would create object") {
		t.Fatalf("expected dry-run output to report Would create object, got:\n%s", out)
	}
}

func TestInProcess_Template_DocumentsIDPrefixesAndPersonaFields_GH2704_GH2706(t *testing.T) {
	tempDir, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	// #2704: question template header documents accepted ID prefixes (QUE-)
	qOut, err := executeObjectCommand(t, tempDir, provider, "template", "question")
	if err != nil {
		t.Fatalf("template question failed: %v", err)
	}
	if !strings.Contains(qOut, "Accepted ID prefixes:") || !strings.Contains(qOut, "QUE-") {
		t.Errorf("expected question template header to document QUE- prefix, got:\n%s", qOut)
	}

	// #2706: persona template includes promotion-required and specialized ref fields
	pOut, err := executeObjectCommand(t, tempDir, provider, "template", "persona")
	if err != nil {
		t.Fatalf("template persona failed: %v", err)
	}
	for _, wantField := range []string{
		"agent_skill_refs:",
		"interaction_policy_refs:",
		"goal_refs:",
		"mission_refs:",
		"vocabulary_scheme_refs:",
	} {
		if !strings.Contains(pOut, wantField) {
			t.Errorf("expected persona template to list %s, got:\n%s", wantField, pOut)
		}
	}
	// #2706: header must accurately describe temp-file cleanup (tmp-* / tmp_*)
	if !strings.Contains(pOut, "tmp-") {
		t.Errorf("expected template header to clarify tmp-* / tmp_* cleanup rule, got:\n%s", pOut)
	}
}
