package object

import (
	stdctx "context"
	"fmt"
	"reflect"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func overlayProcessor(t *testing.T, projectRoot string, provider storage.ObjectStorageProvider) *cli.Processor {
	t.Helper()
	cmd := &cobra.Command{Use: "get"}
	setTestCLIContext(t, cmd, projectRoot, provider)
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("create processor: %v", err)
	}
	t.Cleanup(func() { _ = proc.Close() })
	return proc
}

func TestReferenceResolverOverlay_ResolvesNestedReferencesInProcess(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()

	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-OVL-001", "Overlay target"), objectStatusPlanned)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-OVL-002", "Second target", map[string]any{
		"criteria_refs": []string{"CRIT-BULK-001"},
	}), objectStatusPlanned)

	proc := overlayProcessor(t, projectRoot, provider)

	obj := map[string]any{
		"id":            "REQ-OVL-001",
		"criteria_refs": []any{"CRIT-BULK-001", ""},
		"related_ref":   "BLI-OVL-002",
		"typed_refs":    []string{"BLI-OVL-001", ""},
		"missing_ref":   "BLI-OVL-404",
		"numeric_ref":   42,
		"empty_ref":     "",
		"title":         "not a reference",
	}
	applyReferenceResolverOverlay(proc, obj, objectget.ReferenceResolverOverlayConfig{MaxDepth: 3})

	if obj["reference_resolver_overlay_applied"] != true {
		t.Fatalf("overlay was not applied: %#v", obj)
	}
	criteria, ok := obj["resolved_criteria_refs"].([]map[string]any)
	if !ok || len(criteria) != 1 || criteria[0][objects.FieldKeyID] != "CRIT-BULK-001" {
		t.Errorf("resolved_criteria_refs = %#v", obj["resolved_criteria_refs"])
	}
	related, ok := obj["resolved_related_ref"].([]map[string]any)
	if !ok || len(related) != 1 {
		t.Fatalf("resolved_related_ref = %#v", obj["resolved_related_ref"])
	}
	if related[0][objects.FieldKeyTitle] != "Second target" {
		t.Errorf("resolved related title = %v", related[0][objects.FieldKeyTitle])
	}
	nested, ok := related[0]["resolved_criteria_refs"].([]map[string]any)
	if !ok || len(nested) != 1 || nested[0][objects.FieldKeyID] != "CRIT-BULK-001" {
		t.Errorf("nested resolved criteria = %#v", related[0]["resolved_criteria_refs"])
	}
	typed, ok := obj["resolved_typed_refs"].([]map[string]any)
	if !ok || len(typed) != 1 || typed[0][objects.FieldKeyID] != "BLI-OVL-001" {
		t.Errorf("resolved_typed_refs = %#v", obj["resolved_typed_refs"])
	}
	missing, ok := obj["resolved_missing_ref"].([]map[string]any)
	if !ok || len(missing) != 1 || missing[0][objects.FieldKeyID] != "BLI-OVL-404" {
		t.Errorf("missing reference should still be listed by id: %#v", obj["resolved_missing_ref"])
	}
	if _, ok := missing[0][objects.FieldKeyTitle]; ok {
		t.Errorf("missing reference should not have a title: %#v", missing[0])
	}
	for _, key := range []string{"resolved_numeric_ref", "resolved_empty_ref", "resolved_title"} {
		if _, ok := obj[key]; ok {
			t.Errorf("%s should not be produced", key)
		}
	}

	restricted := map[string]any{
		"criteria_refs": []string{"CRIT-BULK-001"},
		"related_ref":   "BLI-OVL-001",
	}
	applyReferenceResolverOverlay(proc, restricted, objectget.ReferenceResolverOverlayConfig{
		ResolveFieldKeys: []string{"criteria_refs"},
		MaxDepth:         1,
	})
	if _, ok := restricted["resolved_criteria_refs"]; !ok {
		t.Errorf("selected field was not resolved: %#v", restricted)
	}
	if _, ok := restricted["resolved_related_ref"]; ok {
		t.Errorf("unselected field was resolved: %#v", restricted)
	}
	if restricted["reference_resolver_overlay_max_depth_reached"] != true {
		t.Errorf("depth 1 should report max depth reached: %#v", restricted)
	}

	capped := map[string]any{
		"criteria_refs": []string{"CRIT-BULK-001"},
		"related_ref":   "BLI-OVL-001",
		"other_ref":     "BLI-OVL-002",
	}
	applyReferenceResolverOverlay(proc, capped, objectget.ReferenceResolverOverlayConfig{
		MaxDepth:              2,
		MaxTotalUniqueIDs:     1,
		MaxTotalResolvedEntry: 1,
	})
	if capped["reference_resolver_overlay_capped"] != true {
		t.Errorf("limits should mark overlay as capped: %#v", capped)
	}

	disabled := map[string]any{"criteria_refs": []string{"CRIT-BULK-001"}}
	applyReferenceResolverOverlay(proc, disabled, objectget.ReferenceResolverOverlayConfig{Disabled: true})
	if _, ok := disabled["reference_resolver_overlay_applied"]; ok {
		t.Errorf("disabled overlay modified object: %#v", disabled)
	}

	noRefs := map[string]any{"title": "no references"}
	applyReferenceResolverOverlay(proc, noRefs, objectget.ReferenceResolverOverlayConfig{})
	if noRefs["reference_resolver_overlay_applied"] != true {
		t.Errorf("overlay without references should still be marked applied: %#v", noRefs)
	}
}

func TestReferenceResolverOverlay_CapsLargeReferenceLists(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	proc := overlayProcessor(t, projectRoot, provider)

	ids := make([]string, 0, maxReferenceResolverOverlayReads+5)
	for i := 0; i < maxReferenceResolverOverlayReads+5; i++ {
		ids = append(ids, fmt.Sprintf("BLI-MISSING-%03d", i))
	}
	obj := map[string]any{"many_refs": ids}
	applyReferenceResolverOverlay(proc, obj, objectget.ReferenceResolverOverlayConfig{MaxDepth: 1})
	resolved, ok := obj["resolved_many_refs"].([]map[string]any)
	if !ok || len(resolved) != len(ids) {
		t.Fatalf("resolved_many_refs length = %d, want %d", len(resolved), len(ids))
	}
	if obj["reference_resolver_overlay_capped"] != true {
		t.Errorf("more than %d references should mark the overlay capped", maxReferenceResolverOverlayReads)
	}

	stats := &referenceResolverOverlayStats{}
	resolveReferenceResolverOverlayRecursive(proc, map[string]any{"a_ref": "BLI-1"}, nil, 0,
		map[string]struct{}{}, map[string]struct{}{}, map[string]map[string]any{}, stats, 10, 10)
	if !stats.maxDepthReached {
		t.Error("zero remaining depth should record max depth reached")
	}
}

func TestExtractReferenceIDs_HandlesSupportedValueTypes(t *testing.T) {
	cases := []struct {
		in   any
		want []string
	}{
		{"BLI-1", []string{"BLI-1"}},
		{"", nil},
		{[]string{"A", "B"}, []string{"A", "B"}},
		{[]any{"A", "", 3, "B"}, []string{"A", "B"}},
		{7, nil},
	}
	for _, tc := range cases {
		if got := extractReferenceIDs(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("extractReferenceIDs(%#v) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
	if !isReferenceFieldKey("goal_ref") || !isReferenceFieldKey("goal_refs") || isReferenceFieldKey("reference") {
		t.Error("reference field key detection is incorrect")
	}
}
