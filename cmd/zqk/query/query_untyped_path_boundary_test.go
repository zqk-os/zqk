package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI boundary coverage for untyped MATCH hops
// (BLI-1797637816423518000-c87d5284 / PRI-1797637846862003000-d5c1eb27).

func untypedPathCLIBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("REQ-CLI-B1", "requirement", map[string]any{"id": "REQ-CLI-B1"})
	idx.AddNode("GOAL-CLI-B1", "goal", map[string]any{"id": "GOAL-CLI-B1"})
	idx.AddEdge("REQ-CLI-B1", "goal_refs", "GOAL-CLI-B1")
	return idx
}

func TestExecuteIndexedQuery_UntypedPathBoundaryHops(t *testing.T) {
	idx := untypedPathCLIBoundaryIndex()
	cases := []struct {
		name  string
		query string
		want  string
		field string
	}{
		{
			name:  "wildcard depth",
			query: `MATCH (r:requirement)-[*1..1]->(g:goal) RETURN g.id AS gid;`,
			field: "gid",
			want:  "GOAL-CLI-B1",
		},
		{
			name:  "incoming untyped",
			query: `MATCH (g:goal)<-[]-(r:requirement) RETURN r.id AS rid;`,
			field: "rid",
			want:  "REQ-CLI-B1",
		},
		{
			name:  "typed hop",
			query: `MATCH (r:requirement)-[:goal_refs]->(g:goal) RETURN g.id AS gid;`,
			field: "gid",
			want:  "GOAL-CLI-B1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ast, err := traversal.ParseZPARQL(tc.query)
			require.NoError(t, err)
			res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
			require.NoError(t, err)
			require.Equal(t, traversal.OpEdgeExpand, traversal.PlanScanRoot(plan).Type)
			require.Len(t, res.Rows, 1)
			require.Equal(t, tc.want, res.Rows[0][tc.field])
		})
	}
}

func TestParseZPARQL_CLIUntypedPathFailsClosed(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (r:requirement)-[]-(g:goal RETURN r.id;`)
	require.Error(t, err)
}
