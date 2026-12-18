package query

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for EdgeExpand output actuals
// (BLI-1797611455502993000-058b2f27 / CRIT-1797611455502993000-1d657d0f).

func TestExpandOps_MissingMetricsOmitExpandRows(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpEdgeExpand,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		ExpandMetricsSet:  false,
		ProjectOutput:     1,
		ProjectElapsedMs:  0.2,
		ProjectMetricsSet: true,
		SeedCandidates:    4,
		SeedMetricsSet:    true,
	}
	ops := collectOperatorActuals(plan, 1, 1.0)
	require.Equal(t, "Project", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, "EdgeExpand", ops[1].OpType)
	require.Nil(t, ops[1].Rows, "EdgeExpand without recorded metrics must omit rows")
	require.Nil(t, ops[1].ElapsedMs)
	require.Equal(t, "KindScan", ops[2].OpType)
	require.NotNil(t, ops[2].Rows, "seed actuals remain when expansion metrics are missing")
	require.Equal(t, 4, *ops[2].Rows)
}

func TestExpandOps_NonScanEdgeExpandOmitsWithoutFabrication(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{
				seed,
				{Type: traversal.OpEdgeExpand},
			},
		},
		ExpandOutput:     9,
		ExpandElapsedMs:  0.4,
		ExpandMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 2, 0.75)
	require.Equal(t, "EdgeExpand", ops[2].OpType)
	require.Nil(t, ops[2].Rows, "non-scan EdgeExpand must omit even when metrics are set")
	require.Nil(t, ops[2].ElapsedMs)
}

func TestExpandOps_RecordedZeroExpandOutputSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpIndexSeek}},
		},
		ExpandOutput:     0,
		ExpandElapsedMs:  0.02,
		ExpandMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.0)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	data, err := json.Marshal(ops[0])
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasRows := raw["rows"]
	require.True(t, hasRows, "recorded zero EdgeExpand output must serialize rows:0")
}

func TestExpandOps_ProjectFilterAndSeedSurviveIndependentExpandMetrics(t *testing.T) {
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
		ExpandOutput:      6,
		ExpandElapsedMs:   0.3,
		ExpandMetricsSet:  true,
		ProjectOutput:     1,
		ProjectElapsedMs:  0.2,
		ProjectMetricsSet: true,
		FilterOutput:      3,
		FilterElapsedMs:   0.15,
		FilterMetricsSet:  true,
		SeedCandidates:    4,
		SeedMetricsSet:    true,
	}
	report := newExplainAnalyzeReport(plan, 1, 3.0)
	require.Equal(t, 1, report.RowsReturned)
	require.Equal(t, "Project", report.Operators[0].OpType)
	require.Equal(t, 1, *report.Operators[0].Rows)
	require.Equal(t, "Filter", report.Operators[1].OpType)
	require.Equal(t, 3, *report.Operators[1].Rows, "Filter keeps residual binding counts under Project")
	require.Equal(t, "EdgeExpand", report.Operators[2].OpType)
	require.Equal(t, 6, *report.Operators[2].Rows, "EdgeExpand uses expansion output independent of Project LIMIT")
	require.Equal(t, "KindScan", report.Operators[3].OpType)
	require.Equal(t, 4, *report.Operators[3].Rows, "seed candidates remain independent of expansion output")
}

func TestExpandOps_QueriesWithoutEdgesDoNotRecordExpandMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-E0", "backlog_item", map[string]any{"id": "BLI-E0"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item {id: "BLI-E0"}) RETURN b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.False(t, plan.ExpandMetricsSet)
	require.Equal(t, 1, len(res.Rows))

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	for _, op := range ops {
		require.NotEqual(t, "EdgeExpand", op.OpType)
	}
}

func TestExpandOps_ZeroMatchExpansionRecordsZeroOutput(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-E3", "backlog_item", map[string]any{"id": "BLI-E3"})
	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-E3"})-[:criteria_refs]->(c:criteria) RETURN b.id, c.id;`,
	)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.ExpandMetricsSet)
	require.Equal(t, 0, plan.ExpandOutput)
	require.Equal(t, 0, len(res.Rows))

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	var expand *OperatorActual
	for i := range ops {
		if ops[i].OpType == string(traversal.OpEdgeExpand) {
			expand = &ops[i]
		}
	}
	require.NotNil(t, expand)
	require.NotNil(t, expand.Rows)
	require.Equal(t, 0, *expand.Rows)
}
