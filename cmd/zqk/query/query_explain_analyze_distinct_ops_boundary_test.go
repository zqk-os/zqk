package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for Distinct operator actuals
// (BLI-1797620656964244000-62c7cbce / CRIT-1797620656964244000-c5633e94).

func executeDistinctQuery(t *testing.T, idx *traversal.GraphIndex, query string) (*traversal.QueryResult, *traversal.PhysicalPlan) {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	return res, plan
}

func TestDistinctOps_MissingMetricsOmitDistinctActuals(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpDistinct,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpProject,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		DistinctMetricsSet: false,
		ProjectOutput:      2,
		ProjectElapsedMs:   0.3,
		ProjectMetricsSet:  true,
	}
	ops := collectOperatorActuals(plan, 1, 1.0)
	require.Equal(t, "Distinct", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "Distinct without recorded metrics must omit rows")
	require.Nil(t, ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].Rows, "Project actuals remain when Distinct metrics are missing")
	require.Equal(t, 2, *ops[1].Rows)
}

func TestDistinctOps_RecordedZeroSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpDistinct,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpProject}},
		},
		DistinctOutput:     0,
		DistinctElapsedMs:  0,
		DistinctMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.25)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 0.0, *ops[0].ElapsedMs)
	raw := marshalOperatorActual(t, ops[0])
	_, hasRows := raw["rows"]
	elapsed, hasElapsed := raw["elapsed_ms"]
	require.True(t, hasRows, "recorded zero Distinct output must serialize rows:0")
	require.True(t, hasElapsed, "recorded zero distinct time must serialize elapsed_ms:0")
	require.Equal(t, 0.0, elapsed)
}

func TestDistinctOps_QueriesWithoutDistinctDoNotRecordDistinctMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-D4", "backlog_item", map[string]any{"id": "BLI-D4"})
	_, plan := executeDistinctQuery(t, idx, `MATCH (b:backlog_item) RETURN b.id;`)
	require.False(t, plan.DistinctMetricsSet)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
}

func TestDistinctOps_ProjectRowsStayPreDistinctAndElapsedIndependent(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-D5", "backlog_item", map[string]any{"id": "BLI-D5", "status": "active"})
	idx.AddNode("BLI-D6", "backlog_item", map[string]any{"id": "BLI-D6", "status": "active"})
	res, plan := executeDistinctQuery(t, idx, `MATCH (b:backlog_item) RETURN DISTINCT b.status;`)
	require.Equal(t, 1, len(res.Rows))
	require.Equal(t, 2, plan.ProjectOutput)
	require.Equal(t, 1, plan.DistinctOutput)
	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Distinct", ops[0].OpType)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].ElapsedMs)
	require.Equal(t, plan.ProjectElapsedMs, *ops[1].ElapsedMs)
	require.Equal(t, plan.DistinctElapsedMs, *ops[0].ElapsedMs)
}

func TestDistinctOps_FilterProjectSortAndLimitSurviveUnderDistinctWrap(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-D7", "backlog_item", map[string]any{"id": "BLI-D7", "status": "active"})
	idx.AddNode("BLI-D8", "backlog_item", map[string]any{"id": "BLI-D8", "status": "done"})
	res, plan := executeDistinctQuery(t, idx, `MATCH (b:backlog_item) WHERE b.status = "active" RETURN DISTINCT b.id ORDER BY b.id LIMIT 1;`)
	require.Equal(t, traversal.OpLimit, plan.Root.Type)
	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Limit", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, "Sort", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, "Distinct", ops[2].OpType)
	require.NotNil(t, ops[2].Rows)
	require.Equal(t, "Project", ops[3].OpType)
	require.NotNil(t, ops[3].Rows)
	require.Equal(t, "Filter", ops[4].OpType)
	require.NotNil(t, ops[4].Rows)
	require.Equal(t, plan.FilterOutput, *ops[4].Rows)
}
