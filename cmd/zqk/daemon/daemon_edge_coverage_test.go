package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

type errTopInspector struct {
	err error
}

func (e *errTopInspector) InspectProcess(_ context.Context, _ int) (overseer.ProcessMetrics, error) {
	return overseer.ProcessMetrics{}, e.err
}

func (e *errTopInspector) CountTestProcesses(_ context.Context) (int, error) {
	return 0, e.err
}

func TestTopHelpers_NilAndErrorBranches(t *testing.T) {
	// 1. evaluateTopThresholds with nil snapshot returns nil
	assert.Nil(t, evaluateTopThresholds(nil, topOptions{maxRSSMB: 10, maxTestProcs: 1}))

	// 2. waitTopInterval with nil context and zero/negative interval returns nil immediately
	assert.NoError(t, waitTopInterval(nilContext, 0))
	assert.NoError(t, waitTopInterval(nilContext, -time.Millisecond))

	// 3. waitTopInterval with already-canceled context returns context.Canceled
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, waitTopInterval(canceledCtx, time.Second), context.Canceled)

	// 4. parseTopOptions flag-type mismatch error branches
	t.Run("InvalidMaxRSSFlagType", func(t *testing.T) {
		cmd := &cobra.Command{Use: "top"}
		cmd.Flags().String(topFlagMaxRSSMB, "bad", "")
		_, err := parseTopOptions(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), topFlagMaxRSSMB)
	})
	t.Run("InvalidMaxTestProcsFlagType", func(t *testing.T) {
		cmd := &cobra.Command{Use: "top"}
		cmd.Flags().String(topFlagMaxTestProcs, "bad", "")
		_, err := parseTopOptions(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), topFlagMaxTestProcs)
	})
	t.Run("InvalidCountFlagType", func(t *testing.T) {
		cmd := &cobra.Command{Use: "top"}
		cmd.Flags().String(topFlagCount, "bad", "")
		_, err := parseTopOptions(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), topFlagCount)
	})
	t.Run("InvalidIntervalFlagType", func(t *testing.T) {
		cmd := &cobra.Command{Use: "top"}
		cmd.Flags().String(topFlagInterval, "bad", "")
		_, err := parseTopOptions(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), topFlagInterval)
	})
}

func TestDaemonTop_PreCanceledAndInspectorError(t *testing.T) {
	projectRoot := setupTestProject(t)

	// 1. Pre-canceled context returns context.Canceled immediately
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := executeDaemonTopCmdWithCtx(t, ctx, projectRoot, &mockTopInspector{testProcs: 1})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)

	// 2. Inspector error propagates cleanly
	_, err = executeDaemonTopCmd(t, projectRoot, &errTopInspector{err: errors.New("ps probe failed")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "collect daemon resource telemetry")

	// 3. NaN / +Inf --max-rss-mb rejected
	_, err = executeDaemonTopCmd(t, projectRoot, &mockTopInspector{}, "--max-rss-mb", "NaN")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-negative finite number")

	_, err = executeDaemonTopCmd(t, projectRoot, &mockTopInspector{}, "--max-rss-mb", "+Inf")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-negative finite number")
}
