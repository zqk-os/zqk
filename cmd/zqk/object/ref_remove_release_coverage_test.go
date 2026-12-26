package object

import (
	stdctx "context"
	"reflect"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func refValues(v any) []string {
	return getRefSlice(map[string]any{"v": v}, nil, "v")
}

func TestRefCommandsReleaseCoverage_AddAndRemoveReferences(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)

	for _, id := range []string{"REQ-RCOV-001", "REQ-RCOV-002"} {
		storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          objects.KindRequirement,
			objects.FieldKeyTitle:         "Reference requirement " + id,
			objects.FieldKeyDescription:   "Requirement used by reference coverage",
			objects.FieldKeyStatus:        "complete",
			objects.FieldKeyCriteriaRefs:  []string{bulkFixtureCriteriaID},
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, "complete")
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-RCOV-001", "Reference source", map[string]any{
		objects.FieldKeyRequirementRefs: []string{},
	}), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-RCOV-002", "Related source", map[string]any{
		objects.FieldKeyRelatedObjectRefs: []string{},
	}), objectStatusPlanned)

	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "add", "BLI-RCOV-001", "REQ-RCOV-001", "REQ-RCOV-002"); err != nil {
		t.Fatalf("ref add failed: %v\n%s", err, out)
	}
	obj, err := provider.Read(stdctx.Background(), secCtx, "BLI-RCOV-001")
	if err != nil {
		t.Fatal(err)
	}
	if got := refValues(obj[objects.FieldKeyRequirementRefs]); len(got) != 2 {
		t.Errorf("requirement refs after add = %v", got)
	}

	if _, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-001"); err == nil || !strings.Contains(err.Error(), "must specify target ID") {
		t.Errorf("remove without targets = %v", err)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-001", "REQ-RCOV-001"); err != nil {
		t.Fatalf("remove target failed: %v\n%s", err, out)
	}
	obj, _ = provider.Read(stdctx.Background(), secCtx, "BLI-RCOV-001")
	if got := refValues(obj[objects.FieldKeyRequirementRefs]); !reflect.DeepEqual(got, []string{"REQ-RCOV-002"}) {
		t.Errorf("requirement refs after removing one target = %v", got)
	}

	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-001", "--kind", "requirement"); err != nil {
		t.Fatalf("remove by kind failed: %v\n%s", err, out)
	}
	obj, _ = provider.Read(stdctx.Background(), secCtx, "BLI-RCOV-001")
	if got := refValues(obj[objects.FieldKeyRequirementRefs]); len(got) != 0 {
		t.Errorf("requirement refs after removing by kind = %v", got)
	}

	if _, err := executeObjectCommand(t, projectRoot, provider, "ref", "add", "BLI-RCOV-001", "REQ-RCOV-001"); err != nil {
		t.Fatalf("re-add failed: %v", err)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-001", "--field", objects.FieldKeyRequirementRefs); err != nil {
		t.Fatalf("remove by field failed: %v\n%s", err, out)
	}
	obj, _ = provider.Read(stdctx.Background(), secCtx, "BLI-RCOV-001")
	if got := refValues(obj[objects.FieldKeyRequirementRefs]); len(got) != 0 {
		t.Errorf("requirement refs after removing by field = %v", got)
	}

	if _, err := executeObjectCommand(t, projectRoot, provider, "ref", "add", "BLI-RCOV-002", "REQ-RCOV-001", "--field", objects.FieldKeyRelatedObjectRefs); err != nil {
		t.Fatalf("add related reference failed: %v", err)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "ref", "add", "BLI-RCOV-001", "REQ-RCOV-002"); err != nil {
		t.Fatalf("add requirement failed: %v", err)
	}
	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-001", "--all"); err != nil {
		t.Fatalf("remove all failed: %v\n%s", err, out)
	}
	obj, _ = provider.Read(stdctx.Background(), secCtx, "BLI-RCOV-001")
	if got := refValues(obj[objects.FieldKeyRequirementRefs]); len(got) != 0 {
		t.Errorf("requirement refs after removing all = %v", got)
	}
	if plan, _ := obj[objects.FieldKeyPriorityPlanRef].(string); plan == bulkFixturePlanRef {
		t.Errorf("priority plan reference was not cleared: %q", plan)
	}

	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-002", "--kind", "requirement"); err != nil {
		t.Fatalf("remove related reference by kind failed: %v\n%s", err, out)
	}
	obj, _ = provider.Read(stdctx.Background(), secCtx, "BLI-RCOV-002")
	if got := refValues(obj[objects.FieldKeyRelatedObjectRefs]); len(got) != 0 {
		t.Errorf("related refs after removal by kind = %v", got)
	}

	if out, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-002", "REQ-RCOV-002"); err != nil {
		t.Errorf("remove unmatched reference = %v\n%s", err, out)
	} else if !strings.Contains(out, "No matching references") && out != "" {
		t.Logf("unmatched removal output: %s", out)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "ref", "remove", "BLI-RCOV-404", "--all"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("remove from missing source = %v", err)
	}
}

func TestRefHelpersReleaseCoverage_ResolveFieldsAndDetectCycles(t *testing.T) {
	if !isSliceVal([]any{"a"}) || !isSliceVal([]string{"a"}) || isSliceVal(nil) || isSliceVal("a") {
		t.Error("slice value detection is wrong")
	}
	if !isSliceField(nil, map[string]any{"custom": []any{}}, "custom") || !isSliceField(nil, nil, "thing_refs") || isSliceField(nil, nil, "thing_ref") {
		t.Error("slice field detection is wrong")
	}
	spec := &objects.Spec{ResolvedFields: map[string]any{"list_field": map[string]any{"type": "list"}}}
	if !isSliceField(spec, nil, "list_field") {
		t.Error("spec list field should be a slice")
	}
	specFields := &objects.Spec{Fields: map[string]any{"array_field": map[string]any{"type": "array"}}}
	if !isSliceField(specFields, nil, "array_field") {
		t.Error("spec array field should be a slice")
	}

	if got := getRefSlice(map[string]any{"f": []string{"a"}}, map[string]any{"f": []any{"b", 1}}, "f"); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("updated slice = %v", got)
	}
	if got := getRefSlice(map[string]any{"f": "scalar"}, nil, "f"); got != nil {
		t.Errorf("scalar slice = %v", got)
	}
	if got := getRefScalar(map[string]any{"f": "a"}, map[string]any{"f": "b"}, "f"); got != "b" {
		t.Errorf("updated scalar = %q", got)
	}
	if got := getRefScalar(map[string]any{}, nil, "f"); got != "" {
		t.Errorf("missing scalar = %q", got)
	}

	source := map[string]any{
		"priority_plan_ref":   "PRI-1",
		"criteria_refs":       []any{"CRIT-1"},
		"requirement_refs":    []string{"REQ-1"},
		"related_object_refs": []any{"REQ-2"},
	}
	if got := findInTypedRefFields(source, nil, "PRI-1"); got != "priority_plan_ref" {
		t.Errorf("scalar typed field = %q", got)
	}
	if got := findInTypedRefFields(source, nil, "CRIT-1"); got != "criteria_refs" {
		t.Errorf("any typed field = %q", got)
	}
	if got := findInTypedRefFields(source, map[string]any{"requirement_refs": []string{"REQ-9"}}, "REQ-9"); got != "requirement_refs" {
		t.Errorf("updated typed field = %q", got)
	}
	if got := findInTypedRefFields(source, nil, "REQ-2"); got != "" {
		t.Errorf("related refs should be ignored, got %q", got)
	}

	for targetKind, want := range map[string]string{
		"account":     "owner_ref",
		"persona":     "",
		"agent_skill": "",
		"unknown":     "",
	} {
		got, _ := resolveSpecificRefField(nil, map[string]any{"owner_ref": ""}, targetKind)
		if got != want {
			t.Errorf("specific field for %s = %q, want %q", targetKind, got, want)
		}
	}
	if _, _, err := resolveRefFieldForTarget(nil, map[string]any{"id": "X-1", "kind": "custom"}, "unknown", "Y-1"); err == nil || !strings.Contains(err.Error(), "no compatible reference field") {
		t.Errorf("incompatible reference = %v", err)
	}
	if field, isSlice, err := resolveRefFieldForTarget(nil, map[string]any{"related_object_refs": []any{}}, "unknown", "Y-1"); err != nil || field != objects.FieldKeyRelatedObjectRefs || !isSlice {
		t.Errorf("fallback related field = %q, %v, %v", field, isSlice, err)
	}

	if got := demoteUnlinkedChildStatus(objects.KindBacklogItem, "planned"); got == "" {
		t.Error("demoted backlog status should not be empty")
	}
	if got := demoteUnlinkedChildStatus(objects.KindGoal, "active"); got == "" {
		t.Error("demoted goal status should not be empty")
	}

	updates := map[string]any{"phase": "x"}
	cleanLegacyKeys(map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, "phase": "x"}, updates)
}
