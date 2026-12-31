package validation

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestBacklogItemAdvancesPastPlannedFailClosedWhilePlanGroomingOrOriginated(t *testing.T) {
	t.Parallel()
	loader := objects.NewLifecycleLoader(filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir))
	lc, err := loader.LoadLifecycle(objects.KindBacklogItem)
	if err != nil || lc == nil {
		t.Fatalf("load backlog_item lifecycle: %v", err)
	}

	gv := NewGoValidator()
	edges := [][2]string{
		{"planned", "testing"},
		{"planned", objects.ObjectStatusInProgress},
		{"planned", objects.ObjectStatusComplete},
		{"testing", objects.ObjectStatusInProgress},
		{"testing", objects.ObjectStatusComplete},
		{objects.ObjectStatusInProgress, objects.ObjectStatusComplete},
	}

	for _, edge := range edges {
		from, to := edge[0], edge[1]
		var tr *objects.Transition
		for i := range lc.Transitions {
			if lc.Transitions[i].From == from && lc.Transitions[i].To == to {
				tr = &lc.Transitions[i]
				break
			}
		}
		if tr == nil {
			t.Fatalf("shipped backlog_item lifecycle missing transition %s->%s", from, to)
		}

		var planPrecond string
		for _, p := range tr.Preconditions {
			if strings.Contains(strings.ToLower(p), strings.ToLower(PrecondPriorityPlanRefExecutionFacing)) {
				planPrecond = p
				break
			}
		}
		if planPrecond == "" {
			t.Fatalf("transition %s->%s must declare %q precondition", from, to, PrecondPriorityPlanRefExecutionFacing)
		}

		for _, planStatus := range []string{objects.ObjectStatusGrooming, objects.ObjectStatusOriginated} {
			obj := map[string]any{
				objects.FieldKeyID:              "BLI-GUARD-1",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyStatus:          from,
				objects.FieldKeyPriorityPlanRef: "PRI-GUARD-1",
			}
			opts := &ValidationOptions{
				ObjectStatusLookup: func(id string) (string, error) {
					if id == "PRI-GUARD-1" {
						return planStatus, nil
					}
					return "", nil
				},
			}
			met, recognized := gv.EvaluatePrecondition(planPrecond, obj, opts)
			if !recognized {
				t.Fatalf("%s->%s precondition %q was not recognized", from, to, planPrecond)
			}
			if met {
				t.Fatalf("%s->%s must fail closed while priority_plan is %s", from, to, planStatus)
			}
			detail := gv.formatUnmetPreconditionDetailForOptions(planPrecond, obj, opts)
			if !strings.Contains(detail, "zqk object promote PRI-GUARD-1") {
				t.Fatalf("%s->%s detail = %q, want promote fix hint for PRI-GUARD-1", from, to, detail)
			}
		}

		for _, planStatus := range []string{objects.ObjectStatusActive, objects.ObjectStatusInProgress} {
			obj := map[string]any{
				objects.FieldKeyID:              "BLI-GUARD-1",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyStatus:          from,
				objects.FieldKeyPriorityPlanRef: "PRI-GUARD-1",
			}
			opts := &ValidationOptions{
				ObjectStatusLookup: func(id string) (string, error) {
					if id == "PRI-GUARD-1" {
						return planStatus, nil
					}
					return "", nil
				},
			}
			met, recognized := gv.EvaluatePrecondition(planPrecond, obj, opts)
			if !recognized || !met {
				t.Fatalf("%s->%s must allow execution-facing priority_plan %s (recognized=%v met=%v)", from, to, planStatus, recognized, met)
			}
		}
	}
}
