package query

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
	"gopkg.in/yaml.v3"
)

// Fail-closed Filter input actuals
// (BLI-1797625633875968000-228f1b02 / CRIT-1797625633875968000-dccc4c26).

func TestFilterInput_MissingMetricsOmitRowsIn(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		FilterInput:      9,
		FilterOutput:     4,
		FilterMetricsSet: false,
	}
	ops := collectOperatorActuals(plan, 4, 1.0)
	require.Equal(t, "Filter", ops[0].OpType)
	require.Nil(t, ops[0].Rows)
	require.Nil(t, ops[0].RowsIn, "missing filter metrics must omit rows_in")
}

func TestFilterInput_RecordedZeroSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		FilterInput:      0,
		FilterOutput:     0,
		FilterElapsedMs:  0.02,
		FilterMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.0)
	require.NotNil(t, ops[0].RowsIn)
	require.Equal(t, 0, *ops[0].RowsIn)
	raw, err := json.Marshal(ops[0])
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	_, hasRowsIn := doc["rows_in"]
	require.True(t, hasRowsIn, "recorded zero Filter input must serialize rows_in:0")
}

func TestFilterInput_NonFilterOperatorsOmitRowsIn(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		ProjectOutput:     2,
		ProjectElapsedMs:  0.1,
		ProjectMetricsSet: true,
		SeedInspections:   2,
		SeedMetricsSet:    true,
		FilterInput:       7,
		FilterMetricsSet:  true,
	}
	ops := collectOperatorActuals(plan, 2, 1.0)
	require.Equal(t, "Project", ops[0].OpType)
	require.Nil(t, ops[0].RowsIn)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.Nil(t, ops[1].RowsIn)
}

func TestFilterInput_YAMLIncludesRowsInAndOmitsRuntimeCounters(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		FilterInput:      5,
		FilterOutput:     2,
		FilterElapsedMs:  0.3,
		FilterMetricsSet: true,
	}
	report := newExplainAnalyzeReport(plan, 2, 1.1)
	raw, err := yaml.Marshal(report)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	require.NotContains(t, doc, "filterinput")
	ops, ok := doc["operators"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, ops)
	op0, ok := ops[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "Filter", op0["op_type"])
	require.Equal(t, 5, op0["rows_in"])
	require.Equal(t, 2, op0["rows"])
}
