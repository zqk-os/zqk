package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Core SeedOperator elapsed_ms attribution from seed selection
// (BLI-1797616973134221500-52d7e2e9 / CRIT-1797616973134221000-2f70698f).

func TestSeedElapsed_UsesRecordedSeedSelectionTime(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root:            &traversal.PhysicalOperator{Type: traversal.OpKindScan},
		SeedInspections: 3,
		SeedMetricsSet:  true,
		SeedElapsedMs:   0.12,
		SeedElapsedSet:  true,
	}
	ops := collectOperatorActuals(plan, 1, 9.0)
	require.Len(t, ops, 1)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 3, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 0.12, *ops[0].ElapsedMs)
	require.NotEqual(t, 9.0, *ops[0].ElapsedMs, "SeedOperator elapsed_ms must not copy root wall clock")
}

func TestSeedElapsed_IndependentOfFilterExpandAndProjectClocks(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{
				Type: traversal.OpFilter,
				Children: []*traversal.PhysicalOperator{{
					Type:     traversal.OpEdgeExpand,
					Children: []*traversal.PhysicalOperator{seed},
				}},
			}},
		},
		SeedCandidates:    4,
		SeedMetricsSet:    true,
		SeedElapsedMs:     0.12,
		SeedElapsedSet:    true,
		FilterOutput:      3,
		FilterElapsedMs:   0.15,
		FilterMetricsSet:  true,
		ExpandOutput:      6,
		ExpandElapsedMs:   0.3,
		ExpandMetricsSet:  true,
		ProjectOutput:     1,
		ProjectElapsedMs:  0.2,
		ProjectMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 1, 3.0)
	require.Equal(t, "Project", ops[0].OpType)
	require.Equal(t, 0.2, *ops[0].ElapsedMs)
	require.Equal(t, "Filter", ops[1].OpType)
	require.Equal(t, 0.15, *ops[1].ElapsedMs)
	require.Equal(t, "EdgeExpand", ops[2].OpType)
	require.Equal(t, 0.3, *ops[2].ElapsedMs)
	require.Equal(t, "KindScan", ops[3].OpType)
	require.NotNil(t, ops[3].ElapsedMs)
	require.Equal(t, 0.12, *ops[3].ElapsedMs)
	require.NotEqual(t, *ops[0].ElapsedMs, *ops[3].ElapsedMs)
	require.NotEqual(t, *ops[1].ElapsedMs, *ops[3].ElapsedMs)
	require.NotEqual(t, *ops[2].ElapsedMs, *ops[3].ElapsedMs)
}

func TestExecuteIndexedQuery_RecordsSeedElapsedOnPlan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-SEED-ELAPSED-1", "backlog_item", map[string]any{"id": "BLI-SEED-ELAPSED-1"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, plan)
	require.True(t, plan.SeedMetricsSet)
	require.True(t, plan.SeedElapsedSet)
	require.GreaterOrEqual(t, plan.SeedElapsedMs, 0.0)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	var seed *OperatorActual
	for i := range ops {
		if ops[i].OpType == string(traversal.OpKindScan) || ops[i].OpType == string(traversal.OpIndexSeek) {
			seed = &ops[i]
			break
		}
	}
	require.NotNil(t, seed)
	require.NotNil(t, seed.ElapsedMs)
	require.Equal(t, plan.SeedElapsedMs, *seed.ElapsedMs)
}
