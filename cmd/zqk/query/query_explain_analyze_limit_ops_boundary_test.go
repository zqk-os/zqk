package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for Limit operator actuals
// (BLI-1797620381154147000-fc04ff0a / CRIT-1797620381154147000-6dd98cd9).

func TestLimitOps_MissingMetricsOmitLimitActuals(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpLimit,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpProject,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		LimitMetricsSet:   false,
		ProjectOutput:     2,
		ProjectElapsedMs:  0.3,
		ProjectMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 1, 1.0)
	require.Equal(t, "Limit", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "Limit without recorded metrics must omit rows")
	require.Nil(t, ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].Rows, "Project actuals remain when Limit metrics are missing")
	require.Equal(t, 2, *ops[1].Rows)
}

func TestLimitOps_RecordedZeroSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpLimit,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpProject}},
		},
		LimitOutput:     0,
		LimitElapsedMs:  0,
		LimitMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.25)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 0.0, *ops[0].ElapsedMs)
	raw := marshalOperatorActual(t, ops[0])
	_, hasRows := raw["rows"]
	elapsed, hasElapsed := raw["elapsed_ms"]
	require.True(t, hasRows, "recorded zero Limit output must serialize rows:0")
	require.True(t, hasElapsed, "recorded zero slice time must serialize elapsed_ms:0")
	require.Equal(t, 0.0, elapsed)
}

func executeLimitQuery(t *testing.T, idx *traversal.GraphIndex, query string) (*traversal.QueryResult, *traversal.PhysicalPlan) {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	return res, plan
}

func TestLimitOps_QueriesWithoutLimitDoNotRecordLimitMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-L4", "backlog_item", map[string]any{"id": "BLI-L4"})
	_, plan := executeLimitQuery(t, idx, `MATCH (b:backlog_item) RETURN b.id;`)
	require.False(t, plan.LimitMetricsSet)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
}

func TestLimitOps_ProjectRowsStayPreSliceAndElapsedIndependent(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-L5", "backlog_item", map[string]any{"id": "BLI-L5"})
	idx.AddNode("BLI-L6", "backlog_item", map[string]any{"id": "BLI-L6"})
	res, plan := executeLimitQuery(t, idx, `MATCH (b:backlog_item) RETURN b.id LIMIT 1;`)
	require.Equal(t, 1, len(res.Rows))
	require.Equal(t, 2, plan.ProjectOutput)
	require.Equal(t, 1, plan.LimitOutput)
	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Limit", ops[0].OpType)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].ElapsedMs)
	require.Equal(t, plan.ProjectElapsedMs, *ops[1].ElapsedMs)
	require.Equal(t, plan.LimitElapsedMs, *ops[0].ElapsedMs)
}

func TestLimitOps_FilterProjectAndSortSurviveUnderLimit(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-L7", "backlog_item", map[string]any{"id": "BLI-L7", "status": "active"})
	idx.AddNode("BLI-L8", "backlog_item", map[string]any{"id": "BLI-L8", "status": "done"})
	res, plan := executeLimitQuery(t, idx, `MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id ORDER BY b.id LIMIT 1;`)
	require.Equal(t, traversal.OpLimit, plan.Root.Type)
	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Limit", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, "Sort", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, "Project", ops[2].OpType)
	require.NotNil(t, ops[2].Rows)
	require.Equal(t, "Filter", ops[3].OpType)
	require.NotNil(t, ops[3].Rows)
	require.Equal(t, plan.FilterOutput, *ops[3].Rows)
}
