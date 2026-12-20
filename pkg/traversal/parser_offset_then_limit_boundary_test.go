package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for OFFSET before LIMIT
// (BLI-1797646427288302000-111114a6 / PRI-1797646447143822000-9b67dcab).

const (
	boundaryLimitThenOffsetStillParses  = "limit then offset still parses"
	boundaryNegativeOffsetBeforeLimit   = "negative offset before limit rejected"
	boundaryNonPositiveLimitAfterOffset = "non-positive limit after offset rejected"
	boundaryMissingLimitAfterOffset     = "missing limit after offset rejected"
	boundaryDuplicateLimitAfterOffset   = "duplicate limit after offset rejected"
)

func offsetThenLimitBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OTLB-1", "goal", map[string]any{"id": "GOAL-OTLB-1"})
	idx.AddNode("GOAL-OTLB-2", "goal", map[string]any{"id": "GOAL-OTLB-2"})
	idx.AddNode("GOAL-OTLB-3", "goal", map[string]any{"id": "GOAL-OTLB-3"})
	return idx
}

func executeBoundaryQuery(t *testing.T, query string) *traversal.QueryResult {
	t.Helper()
	idx := offsetThenLimitBoundaryIndex()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func TestParseZPARQL_OffsetThenLimitBoundaries(t *testing.T) {
	t.Run(boundaryLimitThenOffsetStillParses, func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id LIMIT 2 OFFSET 1;`)
		require.NoError(t, err)
		require.Equal(t, 2, ast.Limit)
		require.Equal(t, 1, ast.Offset)
	})
	t.Run(boundaryNegativeOffsetBeforeLimit, func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET -1 LIMIT 2;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "OFFSET")
	})
	t.Run(boundaryNonPositiveLimitAfterOffset, func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1 LIMIT 0;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "LIMIT")
	})
	t.Run(boundaryMissingLimitAfterOffset, func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1 LIMIT;`)
		require.Error(t, err)
	})
	t.Run(boundaryDuplicateLimitAfterOffset, func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1 LIMIT 2 LIMIT 1;`)
		require.Error(t, err)
	})
}

func TestExecute_OffsetThenLimitBoundaries(t *testing.T) {
	pastEnd := executeBoundaryQuery(t, `MATCH (g:goal) RETURN g.id AS id ORDER BY g.id OFFSET 9 LIMIT 2;`)
	require.Empty(t, pastEnd.Rows)

	skipped := executeBoundaryQuery(t, `MATCH (g:goal) RETURN g.id AS id ORDER BY g.id SKIP 1 LIMIT 1;`)
	require.Equal(t, []string{"GOAL-OTLB-2"}, []string{skipped.Rows[0]["id"].(string)})
}
