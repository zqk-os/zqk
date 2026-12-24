package scaffold

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// TestScaffold_ReferenceFieldOmission satisfies:
// 1. CRIT-1793968586969889000-ed911957 (Static/Doc Invariant): docs/guides/OBJECT_SCAFFOLDING_HYGIENE.md
// 2. CRIT-1793968589438914000-1a1e8231 (Operational Dynamic Proof): Optional reference fields omitted or [] in scaffolding
// 3. CRIT-1793968592146590000-f6148ecf (Negative Adversarial Boundary): Strict rejection of empty string references
func TestScaffold_ReferenceFieldOmission(t *testing.T) {
	t.Run("CRIT_DocumentationInvariant", testScaffoldDocumentationInvariant)
	t.Run("CRIT_NegativeValidation_RejectsEmptyScalarReference", testScaffoldRejectsEmptyScalarReference)
	t.Run("CRIT_NegativeValidation_RejectsEmptySliceReferenceEntries", testScaffoldRejectsEmptySliceReferenceEntries)
	t.Run("CRIT_PermitsOmittedOrEmptyArrayReferences", testScaffoldPermitsOmittedOrEmptyArrayReferences)
}

func validateScaffoldObject(t *testing.T, obj map[string]any, kind string) *validation.ValidationResult {
	t.Helper()
	gv := validation.NewGoValidator()
	res, err := gv.Validate(context.Background(), obj, kind, validation.DefaultValidationOptions())
	require.NoError(t, err)
	return res
}

func assertReferenceRuleRejected(t *testing.T, obj map[string]any, kind, field string, allowedRules ...string) {
	t.Helper()
	res := validateScaffoldObject(t, obj, kind)
	require.False(t, res.IsValid, "validation must fail for invalid reference field %s", field)
	for _, e := range res.Errors {
		if e.Field != field {
			continue
		}
		for _, rule := range allowedRules {
			if e.Rule == rule {
				return
			}
		}
	}
	require.Failf(t, "missing expected validation rule", "expected field=%s rules=%v, got errors=%v", field, allowedRules, res.Errors)
}

func assertNoEmptyReferenceError(t *testing.T, obj map[string]any, kind, label string) {
	t.Helper()
	res := validateScaffoldObject(t, obj, kind)
	for _, e := range res.Errors {
		require.NotEqual(t, "reference_not_empty", e.Rule, "no reference_not_empty error for %s: %v", label, e)
	}
}

func testScaffoldDocumentationInvariant(t *testing.T) {
	root := paths.FindNearestProjectRoot(".")
	require.NotEmpty(t, root, "project root must be found")

	guidePath := filepath.Join(root, "docs", "guides", "OBJECT_SCAFFOLDING_HYGIENE.md")
	data, err := fileutil.ReadFile(guidePath)
	require.NoError(t, err, "docs/guides/OBJECT_SCAFFOLDING_HYGIENE.md must exist")

	content := string(data)
	require.Contains(t, content, "Object Scaffolding Hygiene", "must contain title")
	require.Contains(t, content, "POL-DOC-001", "must cite documentation invariant")
	require.Contains(t, content, "team_configuration_ref", "must mention team_configuration_ref invariant")
	require.Contains(t, content, "release_ref", "must mention release_ref invariant")
	require.Contains(t, content, "reference_not_empty", "must document validation rule")

	readmePath := filepath.Join(root, "docs", "guides", "README.md")
	readmeData, err := fileutil.ReadFile(readmePath)
	require.NoError(t, err, "docs/guides/README.md must exist")
	require.Contains(t, string(readmeData), "OBJECT_SCAFFOLDING_HYGIENE.md", "README must index the guide")
}

func testScaffoldRejectsEmptyScalarReference(t *testing.T) {
	// Test A: priority_plan with empty release_ref
	assertReferenceRuleRejected(t, map[string]any{
		objects.FieldKeyID:            "PRI-1793968515974431000-test001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Test Plan with empty release_ref",
		objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"release_ref":                 "",
	}, objects.KindPriorityPlan, "release_ref", "reference_not_empty")

	// Test B: priority_plan with empty team_configuration_ref
	assertReferenceRuleRejected(t, map[string]any{
		objects.FieldKeyID:            "PRI-1793968515974431000-test002",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Test Plan with empty team_configuration_ref",
		objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"team_configuration_ref":      "",
	}, objects.KindPriorityPlan, "team_configuration_ref", "reference_not_empty", "datatype")

	// Test C: backlog_item with whitespace-only milestone_ref
	assertReferenceRuleRejected(t, map[string]any{
		objects.FieldKeyID:            "BLI-1793968515974431000-test003",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Test BLI with whitespace ref",
		objects.FieldKeyStatus:        objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"milestone_ref":               "   ",
	}, objects.KindBacklogItem, "milestone_ref", "reference_not_empty")
}

func testScaffoldRejectsEmptySliceReferenceEntries(t *testing.T) {
	// Test A: requirement with criteria_refs containing empty string
	assertReferenceRuleRejected(t, map[string]any{
		objects.FieldKeyID:            "REQ-1793968515974431000-test004",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Test REQ with empty crit entry",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"criteria_refs":               []string{""},
	}, objects.KindRequirement, "criteria_refs", "reference_not_empty")

	// Test B: slice containing both valid and empty string reference
	assertReferenceRuleRejected(t, map[string]any{
		objects.FieldKeyID:            "REQ-1793968515974431000-test005",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Test REQ with mixed crit entries",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"criteria_refs":               []any{"CRIT-VALID-001", "   "},
	}, objects.KindRequirement, "criteria_refs", "reference_not_empty")
}

func testScaffoldPermitsOmittedOrEmptyArrayReferences(t *testing.T) {
	// Test A: priority_plan with omitted release_ref and team_configuration_ref
	assertNoEmptyReferenceError(t, map[string]any{
		objects.FieldKeyID:             "PRI-1793968515974431000-test006",
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Test Clean Plan",
		objects.FieldKeyStatus:         objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyWorkstreamRefs: []string{"WS-001"},
	}, objects.KindPriorityPlan, "clean plan")

	// Test B: priority_plan with explicit null (nil) reference
	assertNoEmptyReferenceError(t, map[string]any{
		objects.FieldKeyID:             "PRI-1793968515974431000-test007",
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Test Plan with nil ref",
		objects.FieldKeyStatus:         objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyWorkstreamRefs: []string{"WS-001"},
		"release_ref":                  nil,
		"team_configuration_ref":       nil,
	}, objects.KindPriorityPlan, "nil ref")

	// Test C: empty array slice reference is valid
	assertNoEmptyReferenceError(t, map[string]any{
		objects.FieldKeyID:             "PRI-1793968515974431000-test008",
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Test Plan with empty slice",
		objects.FieldKeyStatus:         objects.ObjectStatusConceptual,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyWorkstreamRefs: []string{"WS-001"},
		"persona_refs":                 []string{},
	}, objects.KindPriorityPlan, "empty array")
}
