package verification

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEngine_NilReceiverAndNilContextAndZeroTimeout(t *testing.T) {
	var nilEngine *Engine
	_, err := nilEngine.Execute(context.Background(), &ExecutionOrganizer{
		TestCaseID: "TST-1",
		Mode:       TopologySequential,
		Stages:     []VerificationStage{{ID: "s1"}, {ID: "s2"}},
	})
	assert.Error(t, err)

	// Zero-value Engine should fall back to defaultStageTimeout (not 0s instant deadline)
	// and handle nil ctx without panicking.
	zeroEngine := &Engine{}
	report, err := zeroEngine.Execute(nil, &ExecutionOrganizer{
		TestCaseID: "TST-2",
		Mode:       TopologySequential,
		Stages: []VerificationStage{
			{
				ID: "s1",
				Verify: func(ctx context.Context) error {
					return ctx.Err()
				},
			},
			{
				ID: "s2",
				Verify: func(ctx context.Context) error {
					return ctx.Err()
				},
			},
		},
	})
	require.NoError(t, err)
	assert.True(t, report.Passed)
	assert.Len(t, report.StageResults, 2)
}
