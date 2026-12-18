package traversal_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary & error-recovery suite for CRIT-1797590559141646000-7af85105 /
// SPEC-ZPARQL-INDEXED-QUERY-PLANNER (ERR_ZPARQL_CYCLIC_RECURSION_LIMIT).
// Proves fail-closed depth/cycle guards and O(K) inspection bounds vs N.

func TestPlannerBoundary_EmptyQuerySpecFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	planner := traversal.NewQueryPlanner(idx)

	_, err := planner.Plan(traversal.QuerySpec{})
	require.Error(t, err, "planner must reject specs lacking StartID and TargetKind")
	require.Contains(t, err.Error(), "StartID")
}

func TestTraversalBoundary_MissingStartNodeFailsClosed(t *testing.T) {
	ctx := context.Background()
	idx := traversal.NewGraphIndex()
	engine := traversal.NewTraversalEngine(idx)

	_, err := engine.Traverse(ctx, "MISSING-NODE", "depends_on", 4)
	require.Error(t, err)
	require.True(t, errors.Is(err, traversal.ErrNodeNotFound))
}

func TestTraversalBoundary_DepthExactLimitSucceedsOneOverFailsClosed(t *testing.T) {
	ctx := context.Background()
	idx := traversal.NewGraphIndex()

	// Linear chain of 5 nodes: depth hops 1..5 from the start.
	for i := 1; i <= 5; i++ {
		idx.AddNode(fmt.Sprintf("B-%d", i), "item", nil)
		if i > 1 {
			idx.AddEdge(fmt.Sprintf("B-%d", i-1), "child", fmt.Sprintf("B-%d", i))
		}
	}
	engine := traversal.NewTraversalEngine(idx)

	ok, err := engine.Traverse(ctx, "B-1", "child", 5)
	require.NoError(t, err, "depth equal to chain length must succeed")
	require.Equal(t, 5, len(ok.MatchedEntities))
	require.False(t, ok.CycleDetected)

	_, err = engine.Traverse(ctx, "B-1", "child", 4)
	require.Error(t, err)
	require.True(t, errors.Is(err, traversal.ErrCyclicRecursionExceeded))
	require.Contains(t, err.Error(), "ERR_ZPARQL_CYCLIC_RECURSION_LIMIT")
}

func TestTraversalBoundary_AbsoluteMaxDepthRejectedFailClosed(t *testing.T) {
	ctx := context.Background()
	idx := traversal.NewGraphIndex()
	idx.AddNode("ROOT", "item", nil)
	engine := traversal.NewTraversalEngine(idx)

	_, err := engine.Traverse(ctx, "ROOT", "child", traversal.AbsoluteTraversalMaxDepth+1)
	require.Error(t, err)
	require.True(t, errors.Is(err, traversal.ErrCyclicRecursionExceeded),
		"requested depth above absolute ceiling must fail closed with ERR_ZPARQL_CYCLIC_RECURSION_LIMIT")
	require.Contains(t, err.Error(), "ERR_ZPARQL_CYCLIC_RECURSION_LIMIT")
}

func TestTraversalBoundary_NonPositiveDepthDefaultsAndStillFailClosed(t *testing.T) {
	ctx := context.Background()
	idx := traversal.NewGraphIndex()

	// Chain longer than default max depth (16): 18 nodes → depth 18 exceeds default.
	const chainLen = 18
	for i := 1; i <= chainLen; i++ {
		idx.AddNode(fmt.Sprintf("DEF-%d", i), "item", nil)
		if i > 1 {
			idx.AddEdge(fmt.Sprintf("DEF-%d", i-1), "child", fmt.Sprintf("DEF-%d", i))
		}
	}
	engine := traversal.NewTraversalEngine(idx)

	_, err := engine.Traverse(ctx, "DEF-1", "child", 0)
	require.Error(t, err)
	require.True(t, errors.Is(err, traversal.ErrCyclicRecursionExceeded))
	require.True(t, strings.Contains(err.Error(), "ERR_ZPARQL_CYCLIC_RECURSION_LIMIT"))
}

func TestTraversalBoundary_CycleTerminatesWithOKBoundIndependentOfN(t *testing.T) {
	ctx := context.Background()
	idx := traversal.NewGraphIndex()

	const totalN = 8000
	for i := 1; i <= totalN; i++ {
		idx.AddNode(fmt.Sprintf("NOISE-%05d", i), "telemetry_record", map[string]any{"seq": i})
	}

	// 4-node cycle subgraph (K=4) embedded in N noise nodes.
	cycle := []string{"CYC-A", "CYC-B", "CYC-C", "CYC-D"}
	for _, id := range cycle {
		idx.AddNode(id, "item", nil)
	}
	for i := 0; i < len(cycle); i++ {
		idx.AddEdge(cycle[i], "next", cycle[(i+1)%len(cycle)])
	}

	engine := traversal.NewTraversalEngine(idx)
	result, err := engine.Traverse(ctx, "CYC-A", "next", 10)
	require.NoError(t, err, "cycle-safe mode must terminate without infinite loop")
	require.True(t, result.CycleDetected)
	require.Equal(t, len(cycle), len(result.MatchedEntities))

	const K = 4
	const complexityConstant = 10 // SPEC: C < 10 → ops <= C*K still proves O(K)
	require.LessOrEqual(t, result.OperationsCount, complexityConstant*K,
		"ops=%d must stay O(K) with C<%d; N=%d must not dominate",
		result.OperationsCount, complexityConstant, totalN)
	require.Less(t, float64(result.OperationsCount)/float64(totalN), 0.01,
		"inspection ratio vs N must stay negligible")
}

func TestTraversalBoundary_OKInspectionBoundVsLargeN(t *testing.T) {
	ctx := context.Background()
	idx := traversal.NewGraphIndex()

	const totalN = 12000
	for i := 1; i <= totalN; i++ {
		idx.AddNode(fmt.Sprintf("BULK-%05d", i), "noise", nil)
	}

	lineage := []string{"SEED", "HOP-1", "HOP-2"}
	for _, id := range lineage {
		idx.AddNode(id, "backlog_item", nil)
	}
	idx.AddEdge("SEED", "depends_on", "HOP-1")
	idx.AddEdge("HOP-1", "depends_on", "HOP-2")

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.Plan(traversal.QuerySpec{
		StartID:  "SEED",
		Relation: "depends_on",
		MaxDepth: 8,
	})
	require.NoError(t, err)
	require.True(t, plan.IndexSeekUsed, "boundary path must still select IndexSeek for concrete StartID")

	engine := traversal.NewTraversalEngine(idx)
	result, err := engine.Traverse(ctx, "SEED", "depends_on", 8)
	require.NoError(t, err)

	const K = 3
	require.Equal(t, K, len(result.MatchedEntities))
	require.LessOrEqual(t, result.OperationsCount, 10*K,
		"indexed traversal ops (%d) must remain O(K) vs N=%d", result.OperationsCount, totalN)
	require.Less(t, result.OperationsCount, totalN/100,
		"operations must be decoupled from full graph cardinality N")
}
