package agent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/objects"
)

// TestIsRecoverTaskStale_ProtectsHeldSiblingTasks_3510 verifies GH #3510:
// zqk agent recover <plan> must not treat an actively held sibling task as stale when its
// claimed_at is fresh or its checkin lease is unexpired, even if updated_at is older.
func TestIsRecoverTaskStale_ProtectsHeldSiblingTasks_3510(t *testing.T) {
	now := time.Now().UTC()

	// Case 1: updated_at is >1h old, but claimed_at is 5m ago -> NOT stale.
	recentlyClaimed := map[string]any{
		objects.FieldKeyID:        "ATK-HELD-1",
		objects.FieldKeyClaimedBy: "seat-worker-2",
		objects.FieldKeyUpdatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
		objects.FieldKeyClaimedAt: now.Add(-5 * time.Minute).Format(time.RFC3339),
	}
	require.False(t, isRecoverTaskStale("", recentlyClaimed, now), "fresh claimed_at must protect held task")

	// Case 2: active unexpired checkin lease -> NOT stale even if timestamps are old.
	root := t.TempDir()
	defer agentclaim.GetGlobalCheckinWriteQueue().FlushWait()
	require.NoError(t, agentclaim.ArmCheckin(root, "ATK-LEASED-1", "seat-worker-3", objects.KindAgentTask, 30*time.Minute))
	agentclaim.GetGlobalCheckinWriteQueue().FlushWait()
	leasedOld := map[string]any{
		objects.FieldKeyID:        "ATK-LEASED-1",
		objects.FieldKeyClaimedBy: "seat-worker-3",
		objects.FieldKeyUpdatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
		objects.FieldKeyClaimedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
	}
	require.False(t, isRecoverTaskStale(root, leasedOld, now), "active checkin lease must protect held task")

	// Case 3: both updated_at and claimed_at are >1h old and no checkin lease -> stale.
	trulyStale := map[string]any{
		objects.FieldKeyID:        "ATK-STALE-1",
		objects.FieldKeyClaimedBy: "seat-dead",
		objects.FieldKeyUpdatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
		objects.FieldKeyClaimedAt: now.Add(-90 * time.Minute).Format(time.RFC3339),
	}
	require.True(t, isRecoverTaskStale(root, trulyStale, now), "expired task with no lease must be recoverable")
}
