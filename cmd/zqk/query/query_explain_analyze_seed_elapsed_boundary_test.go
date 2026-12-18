package query

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for SeedOperator elapsed_ms attribution
// (BLI-1797616973134222000-333d5e46 / CRIT-1797616973134222000-61247bda).

func TestSeedElapsed_MissingTimingOmitsElapsedWithoutCopyingRoot(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root:            &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedInspections: 5,
		SeedMetricsSet:  true,
		SeedElapsedSet:  false,
		SeedElapsedMs:   9.0,
	}
	ops := collectOperatorActuals(plan, 2, 9.0)
	require.Len(t, ops, 1)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 5, *ops[0].Rows)
	require.Nil(t, ops[0].ElapsedMs, "missing seed timing must omit SeedOperator elapsed_ms")
	raw := marshalOperatorActual(t, ops[0])
	_, hasElapsed := raw["elapsed_ms"]
	require.False(t, hasElapsed)
}

func TestSeedElapsed_RecordedZeroSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root:            &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedInspections: 0,
		SeedMetricsSet:  true,
		SeedElapsedMs:   0,
		SeedElapsedSet:  true,
	}
	ops := collectOperatorActuals(plan, 0, 1.25)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 0.0, *ops[0].ElapsedMs)
	raw := marshalOperatorActual(t, ops[0])
	elapsed, hasElapsed := raw["elapsed_ms"]
	require.True(t, hasElapsed, "recorded zero seed time must serialize elapsed_ms:0")
	require.Equal(t, 0.0, elapsed)
}

func TestSeedElapsed_RootStatsSurviveWhenSeedTimingMissing(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root:           &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedMetricsSet: true,
		SeedElapsedSet: false,
	}
	report := newExplainAnalyzeReport(plan, 4, 1.25)
	require.Equal(t, 4, report.RowsReturned)
	require.Equal(t, 1.25, report.ElapsedMs)
	require.Nil(t, report.Operators[0].ElapsedMs)
}

func TestSeedElapsed_FilterElapsedStaysIndependentWhenSeedTimingPresent(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{seed},
		},
		SeedInspections:  8,
		SeedMetricsSet:   true,
		SeedElapsedMs:    0.07,
		SeedElapsedSet:   true,
		FilterOutput:     2,
		FilterElapsedMs:  0.4,
		FilterMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 2, 1.0)
	require.Equal(t, "Filter", ops[0].OpType)
	require.Equal(t, 0.4, *ops[0].ElapsedMs)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.Equal(t, 0.07, *ops[1].ElapsedMs)
	require.NotEqual(t, *ops[0].ElapsedMs, *ops[1].ElapsedMs)
}

func marshalOperatorActual(t *testing.T, op OperatorActual) map[string]any {
	t.Helper()
	data, err := json.Marshal(op)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	return raw
}
