package query

import (
	"context"
	"fmt"

	"github.com/zqk-os/zqk/pkg/traversal"
)

// PlanIndexedQuery compiles the ZPARQL AST through QueryPlanner without executing.
// Runtime seed/filter/project metrics stay unset so --explain remains plan-only.
func PlanIndexedQuery(idx *traversal.GraphIndex, ast *traversal.QueryAST) (*traversal.PhysicalPlan, error) {
	if idx == nil {
		idx = traversal.NewGraphIndex()
	}
	plan, err := traversal.NewQueryPlanner(idx).PlanAST(ast)
	if err != nil {
		return nil, fmt.Errorf("query planning failed: %w", err)
	}
	return plan, nil
}

// ExecuteIndexedQuery compiles the ZPARQL AST through QueryPlanner (IndexSeek/KindScan)
// then executes the physical plan against the graph index.
func ExecuteIndexedQuery(ctx context.Context, idx *traversal.GraphIndex, ast *traversal.QueryAST) (*traversal.QueryResult, *traversal.PhysicalPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if idx == nil {
		idx = traversal.NewGraphIndex()
	}
	plan, err := PlanIndexedQuery(idx, ast)
	if err != nil {
		return nil, nil, err
	}
	executor := traversal.NewQueryExecutor(idx)
	result, err := executor.ExecutePlanned(ctx, ast, plan)
	if err != nil {
		return nil, plan, err
	}
	if plan != nil {
		plan.SeedInspections = executor.LastSeedInspections()
		plan.SeedCandidates = executor.LastSeedCandidates()
		plan.SeedMetricsSet = true
		if executor.SeedElapsedSet() {
			plan.SeedElapsedMs = executor.LastSeedElapsedMs()
			plan.SeedElapsedSet = true
		}
		if executor.FilterMetricsSet() {
			plan.FilterInput = executor.LastFilterInput()
			plan.FilterOutput = executor.LastFilterOutput()
			plan.FilterElapsedMs = executor.LastFilterElapsedMs()
			plan.FilterMetricsSet = true
		}
		if executor.ProjectMetricsSet() {
			plan.ProjectOutput = executor.LastProjectOutput()
			plan.ProjectElapsedMs = executor.LastProjectElapsedMs()
			plan.ProjectMetricsSet = true
		}
		if executor.ExpandMetricsSet() {
			plan.ExpandInput = executor.LastExpandInput()
			plan.ExpandOutput = executor.LastExpandOutput()
			plan.ExpandElapsedMs = executor.LastExpandElapsedMs()
			plan.ExpandMetricsSet = true
		}
		if executor.SortMetricsSet() {
			plan.SortOutput = executor.LastSortOutput()
			plan.SortElapsedMs = executor.LastSortElapsedMs()
			plan.SortMetricsSet = true
		}
		if executor.LimitMetricsSet() {
			plan.LimitOutput = executor.LastLimitOutput()
			plan.LimitElapsedMs = executor.LastLimitElapsedMs()
			plan.LimitMetricsSet = true
		}
		if executor.DistinctMetricsSet() {
			plan.DistinctOutput = executor.LastDistinctOutput()
			plan.DistinctElapsedMs = executor.LastDistinctElapsedMs()
			plan.DistinctMetricsSet = true
		}
	}
	return result, plan, nil
}
