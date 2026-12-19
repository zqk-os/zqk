package query

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for Filter and SeedOperator omit-when-unavailable
// (BLI-1797616961477888000-caa45781 / CRIT-1797616961477888000-fbb7ab30).

func TestFailClosedOps_FilterRootWithoutMetricsOmitsRows(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpIndexSeek}},
		},
		FilterMetricsSet: false,
	}
	ops := collectOperatorActuals(plan, 7, 0.25)
	require.Equal(t, "Filter", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "root Filter without recorded metrics must omit rows")
	require.Nil(t, ops[0].ElapsedMs)
	require.Equal(t, "IndexSeek", ops[1].OpType)
	require.Nil(t, ops[1].Rows, "SeedOperator without recorded metrics must omit rows")
}

func TestFailClosedOps_RecordedZeroSeedInspectionsSerialize(t *testing.T) {
	t.Parallel()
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
	require.True(t, hasRows, "recorded zero seed inspections must serialize rows:0")
}

func TestFailClosedOps_MissingMetricsJSONOmitsRows(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
	}
	report := newExplainAnalyzeReport(plan, 4, 1.25)
	require.Equal(t, 4, report.RowsReturned)
	require.Equal(t, 1.25, report.ElapsedMs)
	require.Nil(t, report.Operators[0].Rows)
	require.Nil(t, report.Operators[1].Rows)
	data, err := json.Marshal(report.Operators[0])
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasRows := raw["rows"]
	_, hasElapsed := raw["elapsed_ms"]
	require.False(t, hasRows)
	require.False(t, hasElapsed)
}
