package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCountBacklogByStatus_OpenBlockerExcludesShovelReady_Issue3677(t *testing.T) {
	store := newMemoryWorkflowStore(
		plannedBLIForPlan("BLI-3677-A", "PRI-3677"),
		plannedBLIForPlan("BLI-3677-B", "PRI-3677"),
		openRiskBlocker("RSK-3677-OPEN", "blocker", "open", []string{"BLI-3677-A", "BLI-3677-B"}),
	)
	counts := countBacklogByStatus(context.Background(), store, "PRI-3677", nil)
	if counts["planned"] != 0 {
		t.Fatalf("open blocker must exclude planned items from shovel-ready count, got %v", counts)
	}
}

func TestCountBacklogByStatus_ResolvedBlockerDoesNotSuppress_Issue3677(t *testing.T) {
	store := newMemoryWorkflowStore(
		plannedBLIForPlan("BLI-3677-C", "PRI-3677"),
		openRiskBlocker("RSK-3677-DONE", "blocker", "implemented", []string{"BLI-3677-C"}),
	)
	counts := countBacklogByStatus(context.Background(), store, "PRI-3677", nil)
	if counts["planned"] != 1 {
		t.Fatalf("resolved blocker must not suppress planned items, got %v", counts)
	}
}

func TestCompileWhatsNextDrive_OpenBlockerNamesBlocker_Issue3677(t *testing.T) {
	t.Setenv(zqkenv.Persona().Name(), "")
	store := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyKind:   objects.KindPriorityPlan,
			objects.FieldKeyID:     "PRI-3677",
			objects.FieldKeyTitle:  "Blocked plan",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		plannedBLIForPlan("BLI-3677-A", "PRI-3677"),
		plannedBLIForPlan("BLI-3677-B", "PRI-3677"),
		openRiskBlocker("RSK-3677-OPEN", "blocker", "open", []string{"BLI-3677-A", "BLI-3677-B"}),
	)
	out := whatsNextOut{
		PriorityPlan:          &whatsNextPriorityPlan{ID: "PRI-3677", Title: "Blocked plan", Status: objects.ObjectStatusActive},
		BacklogCountsByStatus: countBacklogByStatus(context.Background(), store, "PRI-3677", nil),
	}
	compileWhatsNextDrive(&out, context.Background(), store, "", nil)
	if out.GuidingStep == nil {
		t.Fatal("expected guiding step when planned items sit under an open blocker")
	}
	step := out.GuidingStep.GuidingStep
	if strings.Contains(step, "Shovel-ready batch detected") {
		t.Fatalf("blocked items must not be reported shovel-ready: %q", step)
	}
	if strings.Contains(out.GuidingStep.CommandHint, "swarm-init") {
		t.Fatalf("must not suggest swarm-init for blocked items, hint=%q", out.GuidingStep.CommandHint)
	}
	if !strings.Contains(step, "RSK-3677-OPEN") {
		t.Fatalf("guiding step must name the open blocker, got %q", step)
	}
}

func plannedBLIForPlan(id, planID string) map[string]any {
	return map[string]any{
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyID:              id,
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeyTitle:           "Planned item " + id,
	}
}

func openRiskBlocker(id, riskType, status string, bliIDs []string) map[string]any {
	return map[string]any{
		objects.FieldKeyKind:            objects.KindRiskBlocker,
		objects.FieldKeyID:              id,
		objects.FieldKeyTitle:           "Waiting on outside event",
		objects.FieldKeyStatus:          status,
		objects.FieldKeyRiskType:        riskType,
		objects.FieldKeyAffectedItems:   bliIDs,
		objects.FieldKeyBacklogItemRefs: bliIDs,
	}
}
