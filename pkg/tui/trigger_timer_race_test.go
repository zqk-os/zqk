package tui

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUIModel_TriggerScheduledJob_CloseCancelsPendingTimersAndSnapshotsRoot(t *testing.T) {
	tmpDir := t.TempDir()
	m := NewUIModel(tmpDir, "scheduler")

	// Schedule a delayed job and immediately mutate ProjectRoot to verify
	// ProjectRoot was snapshotted before the timer goroutine runs.
	require.True(t, m.TriggerScheduledJob("SCH-race-cancel", 5))
	assert.Contains(t, m.GetDynamicMessage(), "Scheduled [SCH-race-cancel] to trigger in 5 seconds")

	m.ProjectRoot = ""

	// Close must cancel pending timers cleanly and be idempotent.
	m.Close()
	m.Close()

	// Once closed, delayed scheduling must be refused.
	m.ProjectRoot = tmpDir
	assert.False(t, m.TriggerScheduledJob("SCH-after-close", 1))
	m.WaitPendingActions()
}

func TestUIModel_TriggerScheduledJob_DelayedCallbackFiresSafelyUnderRace(t *testing.T) {
	tmpDir := t.TempDir()
	m := NewUIModel(tmpDir, "scheduler")
	defer m.Close()

	require.True(t, m.TriggerScheduledJob("SCH-race-fire", 1))
	// Mutating ProjectRoot after scheduling must not race with the timer goroutine.
	m.ProjectRoot = ""

	require.Eventually(t, func() bool {
		msg := m.GetDynamicMessage()
		return msg != "" && msg != "⏳ Scheduled [SCH-race-fire] to trigger in 1 seconds..."
	}, 3*time.Second, 25*time.Millisecond, "delayed trigger callback should complete and update DynamicMessage")

	assert.Contains(t, m.GetDynamicMessage(), "SCH-race-fire")
}

func TestUIModel_NilReceiverSafety(t *testing.T) {
	var nilModel *UIModel
	assert.NotPanics(t, func() {
		nilModel.WaitPendingActions()
		nilModel.Close()
		nilModel.SetDynamicMessage("ignored")
	})
	assert.Equal(t, "", nilModel.GetDynamicMessage())
}
