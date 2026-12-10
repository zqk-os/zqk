package query

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestReadBoundedQueryInput_EnforcesMaxSize(t *testing.T) {
	t.Parallel()

	okStr, err := readBoundedQueryInput(strings.NewReader("MATCH (n) RETURN n"), "stdin")
	require.NoError(t, err)
	assert.Equal(t, "MATCH (n) RETURN n", okStr)

	oversized := strings.NewReader(strings.Repeat("a", maxQueryInputBytes+10))
	_, err = readBoundedQueryInput(oversized, "stdin")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum size")
}

func TestFormatVisualizer_ShortEdgesSliceDoesNotPanicAndDeterministicNodeValue(t *testing.T) {
	t.Parallel()

	// Pattern has 3 nodes but only 1 edge (malformed AST): must not panic with index out of range
	ast := &traversal.QueryAST{
		Patterns: []traversal.PathPattern{
			{
				Nodes: []traversal.NodePattern{
					{Variable: "a", Kind: "goal"},
					{Variable: "b", Kind: "requirement"},
					{Variable: "c", Kind: "backlog_item"},
				},
				Edges: []traversal.EdgePattern{
					{EdgeType: "requires", Direction: traversal.DirectionOutgoing},
				},
			},
		},
	}
	res := &traversal.QueryResult{
		Headers: []string{"a.z", "a.alpha"},
		Rows: []map[string]any{
			{"a.z": "Z-val", "a.alpha": "Alpha-val"},
		},
	}

	first := FormatVisualizer(res, ast)
	assert.Contains(t, first, "Alpha-val")
	assert.Contains(t, first, "[:related]")
	for i := 0; i < 15; i++ {
		assert.Equal(t, first, FormatVisualizer(res, ast))
	}
}

func TestPopulateIndexFromStorage_NilSafeAndExtractTargetKindsSorted(t *testing.T) {
	t.Parallel()

	require.NoError(t, PopulateIndexFromStorage(context.Background(), nil, nil))

	ast := &traversal.QueryAST{
		Patterns: []traversal.PathPattern{
			{
				Nodes: []traversal.NodePattern{
					{Variable: "z", Kind: "workstream"},
					{Variable: "a", Kind: "backlog_item"},
					{Variable: "m", Kind: "goal"},
				},
			},
		},
	}
	for i := 0; i < 15; i++ {
		assert.Equal(t, []string{"backlog_item", "goal", "workstream"}, extractTargetKinds(ast))
	}
}
