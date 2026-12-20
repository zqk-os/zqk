package steward

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestDaemon_NilGuardsAndBoundedHistory(t *testing.T) {
	var nilDaemon *Daemon
	_, err := nilDaemon.ExecuteSweep(context.Background())
	assert.ErrorIs(t, err, ErrInvalidConfiguration)

	// Zero-value Daemon with nil monitor and nil ctx must not panic.
	zeroDaemon := &Daemon{}
	res, err := zeroDaemon.ExecuteSweep(nilContext)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, MinimumShovelReadyRunway, res.Runway.TargetBuffer)

	// Sweep history must remain bounded at maxSweepHistory.
	for i := 0; i < maxSweepHistory+10; i++ {
		_, err := zeroDaemon.ExecuteSweep(context.Background())
		require.NoError(t, err)
	}
	assert.Len(t, zeroDaemon.sweepHistory, maxSweepHistory)
}

func TestRunwayMonitor_NilAndDefensivePlanCopy(t *testing.T) {
	var nilMonitor *RunwayMonitor
	plans := []PriorityPlanSummary{{ID: "PRI-1", Status: "active", ShovelReady: true}}
	status, signals := nilMonitor.EvaluateRunway(plans)
	assert.Equal(t, MinimumShovelReadyRunway, status.TargetBuffer)
	assert.True(t, status.IsStarvationRisk)
	assert.Len(t, signals, 1)

	plans[0].ID = "MUTATED"
	assert.Equal(t, "PRI-1", status.ActivePlans[0].ID)
}
