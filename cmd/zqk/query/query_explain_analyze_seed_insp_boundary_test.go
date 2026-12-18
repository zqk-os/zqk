package query

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for seed inspection actuals
// (BLI-1797606702744887000-d31c4ca8 / CRIT-1797606702744887000-14e65f69).

func TestSeedInsp_MissingMetricsFallsBackWithoutFabricatingZero(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root:           &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedMetricsSet: false,
	}
	ops := collectOperatorActuals(plan, 4, 1.25)
	require.Len(t, ops, 1)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 4, *ops[0].Rows, "without metrics, seed falls back to root rows")
	require.NotEqual(t, 0, *ops[0].Rows)
}

func TestSeedInsp_ZeroInspectionsEmittedWhenRecorded(t *testing.T) {
	t.Parallel()
	// Zero inspections is a real measurement (empty kind); emit 0 rather than omit.
	plan := &traversal.PhysicalPlan{
		Root:            &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedInspections: 0,
		SeedMetricsSet:  true,
	}
	ops := collectOperatorActuals(plan, 0, 0.1)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	data, err := json.Marshal(ops[0])
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasRows := raw["rows"]
	require.True(t, hasRows, "recorded zero inspections must still serialize rows:0")
}

func TestSeedInsp_RootAndEdgeExpandSurviveIndependentSeedMetrics(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpIndexSeek}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{seed, {Type: traversal.OpFilter}},
		},
		SeedInspections: 50,
		SeedCandidates:  1,
		SeedMetricsSet:  true,
	}
	report := newExplainAnalyzeReport(plan, 9, 2.0)
	require.Equal(t, 9, report.RowsReturned)
	require.Equal(t, "EdgeExpand", report.Operators[0].OpType)
	require.Nil(t, report.Operators[0].Rows, "EdgeExpand omits without recorded expansion metrics")
	require.Equal(t, "IndexSeek", report.Operators[1].OpType)
	require.Equal(t, 1, *report.Operators[1].Rows)
	require.Nil(t, report.Operators[2].Rows)
}
