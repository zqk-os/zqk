package compose

import (
	"errors"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestBacklogItemTransitionOverlay_BlocksPastPlannedWhilePlanGroomingOrOriginated(t *testing.T) {
	t.Parallel()
	rules := backlogItemTransitionOverlay()
	var execRule, completeRule Rule
	for _, r := range rules {
		switch r.ID {
		case "bli_in_progress_requires_execution_facing_plan":
			execRule = r
		case "bli_complete_refuses_unsealed_plan":
			completeRule = r
		}
	}
	if execRule.ID == "" || completeRule.ID == "" {
		t.Fatalf("expected both bli_in_progress_requires_execution_facing_plan and bli_complete_refuses_unsealed_plan")
	}

	ctx := pkgctx.NewSystemContext()
	for _, bliStatus := range []string{"testing", objects.ObjectStatusInProgress} {
		for _, planStatus := range []string{objects.ObjectStatusGrooming, objects.ObjectStatusOriginated} {
			obj := map[string]any{
				objects.FieldKeyID:              "BLI-OVL-1",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyStatus:          bliStatus,
				objects.FieldKeyPriorityPlanRef: "PRI-OVL-1",
			}
			lookup := func(id string) (map[string]any, error) {
				if id == "PRI-OVL-1" {
					return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: planStatus}, nil
				}
				return nil, errors.New("not found")
			}
			errs := evalRefusePlanStatus(ctx, obj, lookup, execRule.Config)
			if len(errs) == 0 {
				t.Fatalf("expected %s BLI to be blocked when plan is %s", bliStatus, planStatus)
			}
			if !strings.Contains(errs[0].Message, "zqk object promote PRI-OVL-1") {
				t.Fatalf("expected promote fix hint, got %q", errs[0].Message)
			}
		}
	}

	for _, planStatus := range []string{objects.ObjectStatusGrooming, objects.ObjectStatusOriginated, objects.ObjectStatusConceptual} {
		obj := map[string]any{
			objects.FieldKeyID:              "BLI-OVL-2",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyStatus:          objects.ObjectStatusComplete,
			objects.FieldKeyPriorityPlanRef: "PRI-OVL-2",
		}
		lookup := func(id string) (map[string]any, error) {
			if id == "PRI-OVL-2" {
				return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: planStatus}, nil
			}
			return nil, errors.New("not found")
		}
		errs := evalRefusePlanStatus(ctx, obj, lookup, completeRule.Config)
		if len(errs) == 0 {
			t.Fatalf("expected complete BLI to be blocked when plan is %s", planStatus)
		}
		if !strings.Contains(errs[0].Message, "zqk object promote PRI-OVL-2") {
			t.Fatalf("expected promote fix hint, got %q", errs[0].Message)
		}
	}

	for _, allowedPlan := range []string{objects.ObjectStatusActive, objects.ObjectStatusInProgress, objects.ObjectStatusComplete} {
		obj := map[string]any{
			objects.FieldKeyID:              "BLI-OVL-3",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyStatus:          objects.ObjectStatusComplete,
			objects.FieldKeyPriorityPlanRef: "PRI-OVL-3",
		}
		lookup := func(id string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: allowedPlan}, nil
		}
		if errs := evalRefusePlanStatus(ctx, obj, lookup, completeRule.Config); len(errs) != 0 {
			t.Fatalf("expected complete BLI to be allowed when plan is %s, got %+v", allowedPlan, errs)
		}
	}
}
