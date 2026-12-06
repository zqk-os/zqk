package scheduler

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestCapHeartbeat_Issue1861_ReviewStageHoldDiagnosticAndStageSpecificWake(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:       community.DefaultCAPGateVendor,
		AgentID:      "peer-agent-1",
		DispatchMode: community.CAPDispatchModeAgentFeed,
	})

	// Position CAP cycle at stage 5 (cap_stage_review).
	cycleFile := filepath.Join(root, paths.ProjectDataDir, "state", "cap_cycle")
	if err := fileutil.WriteDurableStandardFile(cycleFile, []byte("cap_stage_review\n")); err != nil {
		t.Fatalf("write cap_cycle: %v", err)
	}

	planID := "PRI-1861-REVIEW"
	mStorage := &mockCapStorage{
		listed: map[string][]map[string]any{
			objects.KindPriorityPlan: {
				{
					objects.FieldKeyID:     planID,
					objects.FieldKeyKind:   objects.KindPriorityPlan,
					objects.FieldKeyTitle:  "Review test plan",
					objects.FieldKeyStatus: objects.ObjectStatusInProgress,
				},
			},
			objects.KindBacklogItem: {
				{
					objects.FieldKeyID:              "BLI-1861-1",
					objects.FieldKeyKind:            objects.KindBacklogItem,
					objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
					objects.FieldKeyPriorityPlanRef: planID,
				},
			},
		},
	}

	var gotReq primaryorch.WakeRequest
	h := NewCapHeartbeatHandler(mStorage, root, nil)
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		gotReq = req
		return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
	}

	if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeDispatched {
		t.Fatalf("outcome = %q, want %q", ev.Outcome, CAPHeartbeatOutcomeDispatched)
	}
	if ev.Stage != "cap_stage_review" {
		t.Fatalf("stage = %q, want cap_stage_review", ev.Stage)
	}
	// Defect 1: hold must record actionable diagnostic in both StageHoldReason and Reason.
	if ev.StageHoldReason == "" || !strings.Contains(ev.StageHoldReason, "cap_review_result.json") {
		t.Fatalf("expected actionable stage_hold_reason naming cap_review_result.json, got %q", ev.StageHoldReason)
	}
	if !strings.Contains(ev.Reason, "stage held:") {
		t.Fatalf("expected reason to explain stage hold on dispatch, got %q", ev.Reason)
	}
	// Defect 2: wake text at review stage must NOT say "claim/orchestrate plan".
	if strings.Contains(gotReq.Message, "claim/orchestrate plan") {
		t.Fatalf("review stage wake message must not say claim/orchestrate plan, got %q", gotReq.Message)
	}
	if !strings.Contains(gotReq.Message, "stage=cap_stage_review") || !strings.Contains(gotReq.Message, "review & verify") {
		t.Fatalf("review stage wake message should include stage=cap_stage_review and review guidance, got %q", gotReq.Message)
	}
	if !strings.Contains(gotReq.Message, "hold=") {
		t.Fatalf("held wake message should include hold diagnostic, got %q", gotReq.Message)
	}
}

func TestCapHeartbeat_Issue1861_FullEightStageCycleWithReceiptsAndDefaultBudget(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:       community.DefaultCAPGateVendor,
		AgentID:      "peer-agent-1",
		DispatchMode: community.CAPDispatchModeAgentFeed,
	})

	// Default hourly budget must easily accommodate a full 8-stage cycle + wrap + retries.
	if got := resolveCAPHeartbeatMaxDispatchesPerHour(nil); got < 24 {
		t.Fatalf("defaultCAPHeartbeatMaxDispatchesPerHour = %d, want >= 24 so 8-stage cycles do not starve", got)
	}

	now := time.Now().UTC()
	mStorage := &mockCapStorage{
		byID: map[string]map[string]any{},
		listed: map[string][]map[string]any{
			objects.KindBacklogItem: {
				{
					objects.FieldKeyID:     "BLI-1861-CYCLE-1",
					objects.FieldKeyKind:   objects.KindBacklogItem,
					objects.FieldKeyStatus: objects.ObjectStatusPlanned,
				},
			},
		},
	}

	h := NewCapHeartbeatHandler(mStorage, root, nil)
	h.now = func() time.Time { return now }
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
	}

	stages := []string{
		"cap_stage_planning",
		"cap_stage_design",
		"cap_stage_grooming",
		"cap_stage_orchestrating",
		"cap_stage_review",
		"cap_stage_metrics",
		"cap_stage_self_improvement",
		"cap_stage_sentinel",
	}

	for i, stage := range stages {
		// Advance clock slightly so each artifact is strictly fresh after stage entry.
		now = now.Add(5 * time.Second)
		artID := "ATK-1861-" + stage
		mStorage.byID[artID] = map[string]any{
			objects.FieldKeyID:        artID,
			objects.FieldKeyKind:      objects.KindAgentTask,
			objects.FieldKeyStatus:    objects.ObjectStatusImplemented,
			objects.FieldKeyUpdatedAt: now.Add(time.Second).Format(time.RFC3339),
		}

		receiptPath := filepath.Join(root, paths.ProjectDataDir, "state", capStageReceiptFile)
		receiptBytes, err := json.Marshal(map[string]any{
			"stage":                     stage,
			"artifact_ids":              []string{artID},
			objects.FieldKeyCompletedAt: now.Add(time.Second).Format(time.RFC3339),
			objects.FieldKeySource:      "test_driver",
		})
		if err != nil {
			t.Fatalf("marshal receipt for %s: %v", stage, err)
		}
		if err := fileutil.WriteDurableStandardFile(receiptPath, receiptBytes); err != nil {
			t.Fatalf("write receipt for %s: %v", stage, err)
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute at stage %d (%s): %v", i+1, stage, err)
		}

		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeDispatched {
			t.Fatalf("stage %s outcome = %q (reason=%q), want %q", stage, ev.Outcome, ev.Reason, CAPHeartbeatOutcomeDispatched)
		}
		wantNext := stages[(i+1)%len(stages)]
		if ev.StageAdvancedTo != wantNext {
			t.Fatalf("stage %s: stage_advanced_to = %q, want %q (hold_reason=%q)", stage, ev.StageAdvancedTo, wantNext, ev.StageHoldReason)
		}
		if ev.StageHoldReason != "" {
			t.Fatalf("stage %s advanced cleanly but still recorded stage_hold_reason=%q", stage, ev.StageHoldReason)
		}
	}

	// After 8 advances, cycle wraps back to cap_stage_planning.
	if got := whatsnext.PeekCAPStage(root); got != "cap_stage_planning" {
		t.Fatalf("post-wrap stage = %q, want cap_stage_planning", got)
	}
}
