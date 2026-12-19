package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Core fail-closed omit for Filter and SeedOperator actuals
// (BLI-1797616961477887500-21ddb940 / CRIT-1797616961477887000-037d13a3).

func TestFailClosedOps_OmitsFilterAndSeedWithoutRecordedMetrics(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpFilter, Children: []*traversal.PhysicalOperator{seed}},
			},
		},
	}
	ops := collectOperatorActuals(plan, 9, 2.0)
	require.Len(t, ops, 3)
	require.Equal(t, "Project", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "Project omits without recorded projection metrics")
	require.Equal(t, "Filter", ops[1].OpType)
	require.Nil(t, ops[1].Rows, "Filter omits without recorded binding metrics")
	require.Nil(t, ops[1].ElapsedMs)
	require.Equal(t, "KindScan", ops[2].OpType)
	require.Nil(t, ops[2].Rows, "SeedOperator omits without recorded seed metrics")
	require.Nil(t, ops[2].ElapsedMs)
}

func TestFailClosedOps_RecordedFilterAndSeedMetricsStillEmit(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{seed},
		},
		FilterOutput:     2,
		FilterElapsedMs:  0.4,
		FilterMetricsSet: true,
		SeedInspections:  5,
		SeedMetricsSet:   true,
	}
	ops := collectOperatorActuals(plan, 2, 1.0)
	require.Equal(t, "Filter", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 2, *ops[0].Rows)
	require.Equal(t, 0.4, *ops[0].ElapsedMs)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, 5, *ops[1].Rows)
}
