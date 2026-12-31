package lifecycle

import (
	"errors"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestIsBacklogItemPastPlanned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status string
		want   bool
	}{
		{"conceptual", false},
		{"originated", false},
		{"exploring", false},
		{"validated", false},
		{"planned", false},
		{"deferred", false},
		{"error", false},
		{"testing", true},
		{"in_progress", true},
		{"complete", true},
		{"archived", true},
		{"rejected", true},
	}
	for _, tc := range cases {
		if got := IsBacklogItemPastPlanned(tc.status); got != tc.want {
			t.Errorf("IsBacklogItemPastPlanned(%q) = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestInspectGroomingPlanDriftWithLookup(t *testing.T) {
	t.Parallel()
	objs := map[string]map[string]any{
		"BLI-PLANNED": {objects.FieldKeyID: "BLI-PLANNED", objects.FieldKeyKind: kindBacklogItem, objects.FieldKeyStatus: "planned", objects.FieldKeyPriorityPlanRef: "PRI-1"},
		"BLI-TESTING": {objects.FieldKeyID: "BLI-TESTING", objects.FieldKeyKind: kindBacklogItem, objects.FieldKeyStatus: "testing", objects.FieldKeyPriorityPlanRef: "PRI-1"},
		"BLI-DONE":    {objects.FieldKeyID: "BLI-DONE", objects.FieldKeyKind: kindBacklogItem, objects.FieldKeyStatus: "complete", objects.FieldKeyPriorityPlanRef: "PRI-1"},
		"BLI-STALE":   {objects.FieldKeyID: "BLI-STALE", objects.FieldKeyKind: kindBacklogItem, objects.FieldKeyStatus: "in_progress", objects.FieldKeyPriorityPlanRef: "PRI-OTHER"},
	}
	lookup := func(id string) (map[string]any, error) {
		o, ok := objs[id]
		if !ok {
			return nil, errors.New("not found")
		}
		return o, nil
	}

	// Planned-only + stale reverse-index entry -> no drift.
	d0 := InspectGroomingPlanDriftWithLookup("PRI-1", statusGrooming, []string{"BLI-PLANNED", "BLI-STALE"}, lookup)
	if d0.HasDrift {
		t.Fatalf("expected no drift for planned-only + stale ref, got %+v", d0)
	}

	// Testing + planned -> drift targeting in_progress.
	d1 := InspectGroomingPlanDriftWithLookup("PRI-1", statusGrooming, []string{"BLI-PLANNED", "BLI-TESTING"}, lookup)
	if !d1.HasDrift || d1.AllTerminal || d1.SuggestedTarget != statusInProgress {
		t.Fatalf("expected drift targeting in_progress, got %+v", d1)
	}

	// All terminal -> drift targeting complete.
	d2 := InspectGroomingPlanDriftWithLookup("PRI-1", statusGrooming, []string{"BLI-DONE"}, lookup)
	if !d2.HasDrift || !d2.AllTerminal || d2.SuggestedTarget != statusComplete {
		t.Fatalf("expected drift targeting complete, got %+v", d2)
	}

	// Non-grooming plan -> no drift.
	d3 := InspectGroomingPlanDriftWithLookup("PRI-1", statusActive, []string{"BLI-TESTING"}, lookup)
	if d3.HasDrift {
		t.Fatalf("expected no drift for active plan, got %+v", d3)
	}
}

func TestGroomingCatchUpToInProgress_SucceedsAndFailsClosed(t *testing.T) {
	t.Parallel()
	mockStore := newMockStorageProvider()
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	planID := "PRI-CATCHUP-TEST-1"
	bliID := "BLI-CATCHUP-TEST-1"
	wsID := "WKS-CATCHUP-TEST-1"
	perID := "PER-CATCHUP-TEST-1"

	mockStore.add(map[string]any{
		objects.FieldKeyID:             planID,
		objects.FieldKeyKind:           kindPriorityPlan,
		objects.FieldKeyTitle:          "Drifted grooming plan",
		objects.FieldKeyDescription:    "Plan with child already in testing.",
		objects.FieldKeyStatus:         statusGrooming,
		objects.FieldKeyActiveOrder:    1,
		objects.FieldKeyWorkstreamRefs: []string{wsID},
		objects.FieldKeyCreatedAt:      "2026-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy:      objects.DefaultSystemAccountID,
		objects.FieldKeyUpdatedAt:      "2026-01-01T00:00:00Z",
		objects.FieldKeyUpdatedBy:      objects.DefaultSystemAccountID,
	})
	mockStore.add(map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            kindBacklogItem,
		objects.FieldKeyTitle:           "Child in testing",
		objects.FieldKeyStatus:          "testing",
		objects.FieldKeyPriorityPlanRef: planID,
	})

	gv := validation.NewGoValidator()
	valOpts := &validation.ValidationOptions{
		ObjectLookup: func(id string) (map[string]any, error) {
			return mockStore.Read(ctx, secCtx, id)
		},
		ObjectStatusLookup: func(id string) (string, error) {
			obj, err := mockStore.Read(ctx, secCtx, id)
			if err != nil {
				return "", err
			}
			st, _ := obj[objects.FieldKeyStatus].(string)
			return st, nil
		},
		DependentsLookup: func(id string) []string {
			if id == planID {
				return []string{bliID}
			}
			return nil
		},
	}

	planObj, err := mockStore.Read(ctx, secCtx, planID)
	if err != nil {
		t.Fatalf("read plan: %v", err)
	}

	// Missing persona_refs / team_configuration_ref -> must fail closed.
	blockers, err := EvaluateGroomingCatchUpToInProgress(ctx, gv, planObj, valOpts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(blockers) == 0 {
		t.Fatal("expected blockers when persona_refs/team_configuration_ref missing")
	}

	// Add persona_refs -> evidence gates pass, catch-up succeeds and clears active_order.
	if err := mockStore.Update(ctx, secCtx, planID, map[string]any{
		objects.FieldKeyPersonaRefs: []string{perID},
	}); err != nil {
		t.Fatalf("update persona_refs: %v", err)
	}
	planObj, _ = mockStore.Read(ctx, secCtx, planID)
	blockers, err = EvaluateGroomingCatchUpToInProgress(ctx, gv, planObj, valOpts)
	if err != nil || len(blockers) != 0 {
		t.Fatalf("expected catch-up validation to pass, blockers=%v err=%v", blockers, err)
	}

	if err := ApplyGroomingCatchUpToInProgress(ctx, logging.NewEventLogger(ctx), mockStore, secCtx, planID); err != nil {
		t.Fatalf("ApplyGroomingCatchUpToInProgress failed: %v", err)
	}
	after, err := mockStore.Read(ctx, secCtx, planID)
	if err != nil {
		t.Fatalf("read plan after catch-up: %v", err)
	}
	if after[objects.FieldKeyStatus] != statusInProgress {
		t.Fatalf("status = %v, want %s", after[objects.FieldKeyStatus], statusInProgress)
	}
	if ao, hasOrder := after[objects.FieldKeyActiveOrder]; hasOrder && !storage.IsFieldUnset(ao) {
		t.Fatalf("expected active_order cleared, got %v", ao)
	}
}
