package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestSeedOperatorRows_PrefersInspectionsWhenMetricsSet(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root:            &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedInspections: 42,
		SeedCandidates:  7,
		SeedMetricsSet:  true,
	}
	require.Equal(t, 42, seedOperatorRows(plan, 3))
}

func TestSeedOperatorRows_PrefersCandidatesForEdgeExpandRoot(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpIndexSeek},
			},
		},
		SeedInspections: 9,
		SeedCandidates:  2,
		SeedMetricsSet:  true,
	}
	require.Equal(t, 2, seedOperatorRows(plan, 100))
}

func TestSeedOperatorRows_FallsBackToRootWithoutMetrics(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{Root: &traversal.PhysicalOperator{Type: traversal.OpKindScan}}
	require.Equal(t, 11, seedOperatorRows(plan, 11))
	require.Equal(t, 5, seedOperatorRows(nil, 5))
}

func TestCollectOperatorActuals_UsesSeedInspectionMetrics(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{seed},
		},
		SeedInspections: 8,
		SeedCandidates:  3,
		SeedMetricsSet:  true,
	}
	ops := collectOperatorActuals(plan, 1, 0.5)
	require.Equal(t, "EdgeExpand", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "EdgeExpand omits without recorded expansion metrics")
	require.Equal(t, "KindScan", ops[1].OpType)
	require.Equal(t, 3, *ops[1].Rows, "seed uses candidates under EdgeExpand")
}

func TestExecuteIndexedQuery_RecordsSeedMetricsOnPlan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-SEED-1", "backlog_item", map[string]any{"id": "BLI-SEED-1"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, plan)
	require.True(t, plan.SeedMetricsSet)
	require.Greater(t, plan.SeedInspections, 0)
	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.NotEmpty(t, ops)
	require.Equal(t, plan.SeedInspections, *ops[0].Rows)
}
