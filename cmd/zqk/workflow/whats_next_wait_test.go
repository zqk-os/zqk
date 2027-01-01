package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestWhatsNext_SkipsLiveWaitsAndSuppressesDrive(t *testing.T) {
	t.Setenv(zqkenv.Persona().Name(), "")
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	w, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-A",
		ConditionKind: agentfeed.WaitConditionJob,
		ClearedBy:     "ci",
		ExpiresAt:     now.Add(30 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	store := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyKind:   objects.KindPriorityPlan,
			objects.FieldKeyID:     "PRI-WAIT-1",
			objects.FieldKeyTitle:  "Wait Plan",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		plannedBLIForPlan("BLI-WAIT-A", "PRI-WAIT-1"),
		map[string]any{
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyID:              "BLI-WAIT-B",
			objects.FieldKeyStatus:          objects.ObjectStatusWaiting,
			objects.FieldKeyPriorityPlanRef: "PRI-WAIT-1",
			objects.FieldKeyTitle:           "Waiting BLI B",
		},
	)

	out := whatsNextOut{
		PriorityPlan:          &whatsNextPriorityPlan{ID: "PRI-WAIT-1", Title: "Wait Plan", Status: objects.ObjectStatusActive},
		BacklogCountsByStatus: countBacklogByStatus(context.Background(), store, "PRI-WAIT-1", nil),
	}
	applyWhatsNextLiveWaits(context.Background(), store, root, "PRI-WAIT-1", "worker-1", &out, now.Add(5*time.Minute))
	require.True(t, out.Waiting)
	require.Equal(t, agentInstructionWait, out.AgentInstruction)
	require.Equal(t, 0, out.BacklogCountsByStatus[objects.ObjectStatusPlanned])
	require.Contains(t, out.LiveWaitIDs, w.ID)

	compileWhatsNextDrive(&out, context.Background(), store, "", nil)
	require.Nil(t, out.GuidingStep)
}

func TestWhatsNext_ExpiredWaitDoesNotSkipItem(t *testing.T) {
	t.Setenv(zqkenv.Persona().Name(), "")
	root := t.TempDir()
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

	_, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
		SeatID:        "worker-1",
		ObjectID:      "BLI-WAIT-EXP",
		ConditionKind: agentfeed.WaitConditionDate,
		ClearedBy:     "scheduler",
		ExpiresAt:     now.Add(5 * time.Minute),
		Now:           now,
	})
	require.NoError(t, err)

	store := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyKind:   objects.KindPriorityPlan,
			objects.FieldKeyID:     "PRI-WAIT-2",
			objects.FieldKeyTitle:  "Expired Wait Plan",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		plannedBLIForPlan("BLI-WAIT-EXP", "PRI-WAIT-2"),
	)

	out := whatsNextOut{
		PriorityPlan:          &whatsNextPriorityPlan{ID: "PRI-WAIT-2", Title: "Expired Wait Plan", Status: objects.ObjectStatusActive},
		BacklogCountsByStatus: countBacklogByStatus(context.Background(), store, "PRI-WAIT-2", nil),
	}
	applyWhatsNextLiveWaits(context.Background(), store, root, "PRI-WAIT-2", "worker-1", &out, now.Add(10*time.Minute))
	require.False(t, out.Waiting)
	require.Equal(t, 1, out.BacklogCountsByStatus[objects.ObjectStatusPlanned])
	require.Empty(t, out.LiveWaitIDs)
}

func TestWhatsNext_BlockedPlanMentionsFeedWaitRegister(t *testing.T) {
	t.Setenv(zqkenv.Persona().Name(), "")
	store := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyKind:   objects.KindPriorityPlan,
			objects.FieldKeyID:     "PRI-WAIT-BLOCKED",
			objects.FieldKeyTitle:  "Blocked Plan",
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		plannedBLIForPlan("BLI-WAIT-BLK-1", "PRI-WAIT-BLOCKED"),
		openRiskBlocker("RSK-WAIT-BLK-1", "blocker", "open", []string{"BLI-WAIT-BLK-1"}),
	)
	out := whatsNextOut{
		PriorityPlan:          &whatsNextPriorityPlan{ID: "PRI-WAIT-BLOCKED", Title: "Blocked Plan", Status: objects.ObjectStatusActive},
		BacklogCountsByStatus: countBacklogByStatus(context.Background(), store, "PRI-WAIT-BLOCKED", nil),
	}
	compileWhatsNextDrive(&out, context.Background(), store, "", nil)
	require.NotNil(t, out.GuidingStep)
	require.True(t, strings.Contains(out.GuidingStep.GuidingStep, "feed wait register"),
		"expected guiding step to mention feed wait register, got: %q", out.GuidingStep.GuidingStep)
	require.True(t, strings.Contains(out.GuidingStep.CommandHint, "feed wait register"),
		"expected command hint to mention feed wait register, got: %q", out.GuidingStep.CommandHint)
}
