package traversal

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/objects"
)

// QueryResult holds tabular result data from a ZPARQL query execution.
type QueryResult struct {
	Headers []string         `json:"headers"`
	Rows    []map[string]any `json:"rows"`
	Total   int              `json:"total"`
}

// QueryExecutor executes a parsed QueryAST against an in-memory GraphIndex.
type QueryExecutor struct {
	index                 *GraphIndex
	lastPlan              *PhysicalPlan
	lastSeedInspections   int
	lastSeedCandidates    int
	lastSeedElapsedMs     float64
	lastSeedElapsedSet    bool
	lastFilterInput       int
	lastFilterOutput      int
	lastFilterElapsedMs   float64
	lastFilterSet         bool
	lastProjectOutput     int
	lastProjectElapsedMs  float64
	lastProjectSet        bool
	lastExpandInput       int
	lastExpandOutput      int
	lastExpandElapsedMs   float64
	lastExpandSet         bool
	lastSortOutput        int
	lastSortElapsedMs     float64
	lastSortSet           bool
	lastLimitOutput       int
	lastLimitElapsedMs    float64
	lastLimitSet          bool
	lastDistinctOutput    int
	lastDistinctElapsedMs float64
	lastDistinctSet       bool
	unwindVariable        string
	explicitAccess        explicitEphemeralAccess
}

// NewQueryExecutor creates an executor over a GraphIndex.
func NewQueryExecutor(idx *GraphIndex) *QueryExecutor {
	return &QueryExecutor{index: idx}
}

// LastPlan returns the physical plan compiled for the most recent Execute call.
func (e *QueryExecutor) LastPlan() *PhysicalPlan {
	return e.lastPlan
}

// LastSeedInspections returns how many seed nodes were inspected during the
// most recent KindScan/IndexSeek candidate selection.
func (e *QueryExecutor) LastSeedInspections() int {
	return e.lastSeedInspections
}

// LastSeedCandidates returns how many seeds survived pushed predicates and
// entered EdgeExpand during the most recent path match.
func (e *QueryExecutor) LastSeedCandidates() int {
	return e.lastSeedCandidates
}

// LastSeedElapsedMs returns wall time spent in KindScan/IndexSeek seed selection.
func (e *QueryExecutor) LastSeedElapsedMs() float64 {
	return e.lastSeedElapsedMs
}

// SeedElapsedSet reports whether seed selection timing was recorded.
func (e *QueryExecutor) SeedElapsedSet() bool {
	return e.lastSeedElapsedSet
}

// LastFilterInput returns bindings entering residual WHERE evaluation.
func (e *QueryExecutor) LastFilterInput() int {
	return e.lastFilterInput
}

// LastFilterOutput returns bindings surviving residual WHERE evaluation.
func (e *QueryExecutor) LastFilterOutput() int {
	return e.lastFilterOutput
}

// LastFilterElapsedMs returns wall time spent in residual WHERE evaluation.
func (e *QueryExecutor) LastFilterElapsedMs() float64 {
	return e.lastFilterElapsedMs
}

// FilterMetricsSet reports whether residual WHERE filter counts were recorded.
func (e *QueryExecutor) FilterMetricsSet() bool {
	return e.lastFilterSet
}

// LastProjectOutput returns rows after RETURN projection, before DISTINCT and LIMIT/OFFSET.
func (e *QueryExecutor) LastProjectOutput() int {
	return e.lastProjectOutput
}

// LastProjectElapsedMs returns wall time spent in RETURN projection.
func (e *QueryExecutor) LastProjectElapsedMs() float64 {
	return e.lastProjectElapsedMs
}

// ProjectMetricsSet reports whether projection output counts were recorded.
func (e *QueryExecutor) ProjectMetricsSet() bool {
	return e.lastProjectSet
}

// LastExpandInput returns seed paths entering EdgeExpand.
func (e *QueryExecutor) LastExpandInput() int {
	return e.lastExpandInput
}

// LastExpandOutput returns paths surviving relationship expansion.
func (e *QueryExecutor) LastExpandOutput() int {
	return e.lastExpandOutput
}

// LastExpandElapsedMs returns wall time spent in EdgeExpand.
func (e *QueryExecutor) LastExpandElapsedMs() float64 {
	return e.lastExpandElapsedMs
}

// ExpandMetricsSet reports whether EdgeExpand output counts were recorded.
func (e *QueryExecutor) ExpandMetricsSet() bool {
	return e.lastExpandSet
}

// LastSortOutput returns rows after ORDER BY sorting.
func (e *QueryExecutor) LastSortOutput() int {
	return e.lastSortOutput
}

// LastSortElapsedMs returns wall time spent in ORDER BY sorting.
func (e *QueryExecutor) LastSortElapsedMs() float64 {
	return e.lastSortElapsedMs
}

// SortMetricsSet reports whether ORDER BY sort counts were recorded.
func (e *QueryExecutor) SortMetricsSet() bool {
	return e.lastSortSet
}

// LastLimitOutput returns rows after LIMIT/OFFSET slicing.
func (e *QueryExecutor) LastLimitOutput() int {
	return e.lastLimitOutput
}

// LastLimitElapsedMs returns wall time spent in LIMIT/OFFSET slicing.
func (e *QueryExecutor) LastLimitElapsedMs() float64 {
	return e.lastLimitElapsedMs
}

// LimitMetricsSet reports whether LIMIT/OFFSET slice counts were recorded.
func (e *QueryExecutor) LimitMetricsSet() bool {
	return e.lastLimitSet
}

// LastDistinctOutput returns rows after RETURN DISTINCT deduplication.
func (e *QueryExecutor) LastDistinctOutput() int {
	return e.lastDistinctOutput
}

// LastDistinctElapsedMs returns wall time spent in RETURN DISTINCT.
func (e *QueryExecutor) LastDistinctElapsedMs() float64 {
	return e.lastDistinctElapsedMs
}

// DistinctMetricsSet reports whether DISTINCT counts were recorded.
func (e *QueryExecutor) DistinctMetricsSet() bool {
	return e.lastDistinctSet
}

func formatHeaderName(ret ProjectionItem) string {
	if ret.Alias != "" {
		return ret.Alias
	}
	if ret.Property != "" {
		return fmt.Sprintf("%s.%s", ret.Variable, ret.Property)
	}
	if ret.Variable != "" {
		return ret.Variable
	}
	return ret.Expression
}

func buildHeaders(returns []ProjectionItem) []string {
	headers := make([]string, 0, len(returns))
	seen := make(map[string]int, len(returns))
	for _, ret := range returns {
		header := formatHeaderName(ret)
		headers = append(headers, header)
		seen[header]++
	}
	// An unaliased aggregate that shares its header with another column, as in
	// RETURN p.status, count(p.status), is renamed so neither value is lost.
	for i, ret := range returns {
		if ret.Aggregate != "" && ret.Alias == "" && seen[headers[i]] > 1 {
			headers[i] = strings.ToLower(ret.Aggregate) + "(" + ret.Expression + ")"
		}
	}
	return headers
}

func (e *QueryExecutor) solvePathPatterns(ctx context.Context, patterns []PathPattern) ([]map[string]string, error) {
	var allBindings []map[string]string
	for i, pattern := range patterns {
		patternBindings, err := e.matchPathPattern(ctx, pattern)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			allBindings = patternBindings
		} else {
			allBindings = joinBindings(allBindings, patternBindings)
		}
		if len(allBindings) == 0 {
			break
		}
	}
	return allBindings, nil
}

func (e *QueryExecutor) filterBindings(ctx context.Context, bindings []map[string]string, where Expr) ([]map[string]string, error) {
	filtered := make([]map[string]string, 0, len(bindings))
	for _, b := range bindings {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		if where != nil {
			matched, err := e.evaluateExpr(b, where)
			if err != nil {
				return nil, err
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, b)
	}
	return filtered, nil
}

func (e *QueryExecutor) projectRows(filtered []map[string]string, returns []ProjectionItem, headers []string, with []ProjectionItem) ([]map[string]any, error) {
	hasAggregates := false
	for _, ret := range returns {
		if ret.Aggregate != "" {
			hasAggregates = true
			break
		}
	}
	if hasAggregates {
		return e.projectGroupedAggregates(filtered, returns, headers, with)
	}
	outputRows := make([]map[string]any, 0, len(filtered))
	for _, b := range filtered {
		row := make(map[string]any, len(returns))
		for i, ret := range returns {
			val, err := e.resolveReturnValue(b, ret, with)
			if err != nil {
				return nil, err
			}
			row[headers[i]] = val
		}
		outputRows = append(outputRows, row)
	}
	return outputRows, nil
}

func sliceRows(outputRows []map[string]any, offset, limit int) []map[string]any {
	total := len(outputRows)
	start := offset
	if start > total {
		start = total
	}
	end := total
	if limit > 0 && start+limit < total {
		end = start + limit
	}
	return outputRows[start:end]
}

// Execute compiles a physical plan via QueryPlanner then runs it against the GraphIndex.
func (e *QueryExecutor) Execute(ctx context.Context, ast *QueryAST) (*QueryResult, error) {
	if ast == nil {
		return nil, fmt.Errorf("nil QueryAST")
	}

	planner := NewQueryPlanner(e.index)
	plan, err := planner.PlanAST(ast)
	if err != nil {
		return nil, fmt.Errorf("query planning failed: %w", err)
	}
	e.lastPlan = plan

	return e.ExecutePlanned(ctx, ast, plan)
}

// ExecutePlanned runs a ZPARQL AST using a precomputed physical plan for seed selection.
func (e *QueryExecutor) ExecutePlanned(ctx context.Context, ast *QueryAST, plan *PhysicalPlan) (*QueryResult, error) {
	if ast == nil {
		return nil, fmt.Errorf("nil QueryAST")
	}
	if plan != nil {
		e.lastPlan = plan
	}
	e.explicitAccess = collectExplicitEphemeralAccess(ast)

	if len(ast.Union) > 0 {
		return e.executeUnion(ctx, ast, plan)
	}
	if ast.Unwind != nil && len(ast.Patterns) == 0 {
		return e.executeUnwind(ast), nil
	}
	e.unwindVariable = ""
	if ast.Unwind != nil {
		e.unwindVariable = ast.Unwind.Variable
	}

	e.resetExecutionMetrics()

	allBindings, err := e.solvePathPatterns(ctx, ast.Patterns)
	if err != nil {
		return nil, err
	}

	optionalBindings, err := e.applyOptionalPatterns(ctx, allBindings, ast.OptionalPatterns)
	if err != nil {
		return nil, err
	}
	filterStart := time.Now()
	filteredBindings, err := e.filterBindings(ctx, optionalBindings, ast.Where)
	if err != nil {
		return nil, err
	}
	if ast.Where != nil {
		e.lastFilterInput = len(optionalBindings)
		e.lastFilterOutput = len(filteredBindings)
		e.lastFilterElapsedMs = float64(time.Since(filterStart).Microseconds()) / 1000.0
		e.lastFilterSet = true
	}
	if ast.Unwind != nil {
		filteredBindings = unwindMatchBindings(filteredBindings, ast.Unwind)
	}

	projectStart := time.Now()
	headers := buildHeaders(ast.Returns)
	outputRows, err := e.projectRows(filteredBindings, ast.Returns, headers, ast.With)
	if err != nil {
		return nil, err
	}
	projectedRows := len(outputRows)
	sliced := e.applyPostProjectionStages(ast, headers, outputRows, projectedRows, projectStart)

	return &QueryResult{
		Headers: headers,
		Rows:    sliced,
		Total:   len(outputRows),
	}, nil
}

func (e *QueryExecutor) resetExecutionMetrics() {
	e.lastExpandSet = false
	e.lastExpandInput = 0
	e.lastExpandOutput = 0
	e.lastExpandElapsedMs = 0
	e.lastSortSet = false
	e.lastSortOutput = 0
	e.lastSortElapsedMs = 0
	e.lastLimitSet = false
	e.lastLimitOutput = 0
	e.lastLimitElapsedMs = 0
	e.lastDistinctSet = false
	e.lastDistinctOutput = 0
	e.lastDistinctElapsedMs = 0
	e.lastSeedElapsedMs = 0
	e.lastSeedElapsedSet = false
	e.lastFilterSet = false
	e.lastFilterInput = 0
	e.lastFilterOutput = 0
	e.lastFilterElapsedMs = 0
	e.lastProjectSet = false
	e.lastProjectOutput = 0
	e.lastProjectElapsedMs = 0
}

func (e *QueryExecutor) applyPostProjectionStages(ast *QueryAST, headers []string, outputRows []map[string]any, projectedRows int, projectStart time.Time) []map[string]any {
	if len(ast.Returns) > 0 && ast.Returns[0].Distinct {
		distinctStart := time.Now()
		outputRows = deduplicateRows(outputRows, headers)
		e.lastDistinctOutput = len(outputRows)
		e.lastDistinctElapsedMs = float64(time.Since(distinctStart).Microseconds()) / 1000.0
		e.lastDistinctSet = true
	}

	if len(ast.OrderBy) > 0 {
		sortStart := time.Now()
		e.sortRows(outputRows, ast.OrderBy, headers)
		e.lastSortOutput = len(outputRows)
		e.lastSortElapsedMs = float64(time.Since(sortStart).Microseconds()) / 1000.0
		e.lastSortSet = true
	}

	limitStart := time.Now()
	sliced := sliceRows(outputRows, ast.Offset, ast.Limit)
	if ast.Limit > 0 || ast.Offset > 0 {
		e.lastLimitOutput = len(sliced)
		e.lastLimitElapsedMs = float64(time.Since(limitStart).Microseconds()) / 1000.0
		e.lastLimitSet = true
	}
	if len(ast.Returns) > 0 {
		e.lastProjectOutput = projectedRows
		elapsed := float64(time.Since(projectStart).Microseconds()) / 1000.0
		if e.lastDistinctSet {
			elapsed -= e.lastDistinctElapsedMs
		}
		if e.lastSortSet {
			elapsed -= e.lastSortElapsedMs
		}
		if e.lastLimitSet {
			elapsed -= e.lastLimitElapsedMs
		}
		if elapsed < 0 {
			elapsed = 0
		}
		e.lastProjectElapsedMs = elapsed
		e.lastProjectSet = true
	}
	return sliced
}

func (e *QueryExecutor) executeUnwind(ast *QueryAST) *QueryResult {
	headers := buildHeaders(ast.Returns)
	rows := make([]map[string]any, 0, len(ast.Unwind.List))
	for _, item := range ast.Unwind.List {
		row := make(map[string]any, len(ast.Returns))
		for i, ret := range ast.Returns {
			if ret.IsLiteral {
				row[headers[i]] = ret.Literal
				continue
			}
			if ret.Variable == ast.Unwind.Variable && ret.Property == "" {
				row[headers[i]] = item
				continue
			}
			row[headers[i]] = nil
		}
		rows = append(rows, row)
	}
	if len(ast.Returns) > 0 && ast.Returns[0].Distinct {
		rows = deduplicateRows(rows, headers)
	}
	if len(ast.OrderBy) > 0 {
		e.sortRows(rows, ast.OrderBy, headers)
	}
	sliced := sliceRows(rows, ast.Offset, ast.Limit)
	return &QueryResult{
		Headers: headers,
		Rows:    sliced,
		Total:   len(rows),
	}
}

func (e *QueryExecutor) executeUnion(ctx context.Context, ast *QueryAST, plan *PhysicalPlan) (*QueryResult, error) {
	head := *ast
	head.Union = nil
	left, err := e.ExecutePlanned(ctx, &head, plan)
	if err != nil {
		return nil, err
	}
	rows := append([]map[string]any{}, left.Rows...)
	for _, arm := range ast.Union {
		right, err := e.Execute(ctx, arm)
		if err != nil {
			return nil, err
		}
		if len(left.Headers) != len(right.Headers) {
			return nil, fmt.Errorf("UNION arms must return the same headers")
		}
		for i, header := range left.Headers {
			if right.Headers[i] != header {
				return nil, fmt.Errorf("UNION arms must return the same headers")
			}
		}
		rows = append(rows, right.Rows...)
	}
	unique := deduplicateRows(rows, left.Headers)
	return &QueryResult{
		Headers: left.Headers,
		Rows:    unique,
		Total:   len(unique),
	}, nil
}

func cloneBinding(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func mergeBinding(left, right map[string]string) map[string]string {
	merged := cloneBinding(left)
	for k, v := range right {
		merged[k] = v
	}
	return merged
}

func (e *QueryExecutor) applyOptionalPatterns(ctx context.Context, bindings []map[string]string, patterns []PathPattern) ([]map[string]string, error) {
	out := bindings
	for _, pattern := range patterns {
		next := make([]map[string]string, 0, len(out))
		for _, left := range out {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
			matches, err := e.matchOptionalFromBinding(ctx, left, pattern)
			if err != nil {
				return nil, err
			}
			if len(matches) == 0 {
				next = append(next, cloneBinding(left))
				continue
			}
			for _, match := range matches {
				next = append(next, mergeBinding(left, match))
			}
		}
		out = next
	}
	return out, nil
}

func (e *QueryExecutor) matchOptionalFromBinding(ctx context.Context, left map[string]string, p PathPattern) ([]map[string]string, error) {
	if len(p.Nodes) == 0 {
		return nil, nil
	}
	start := p.Nodes[0]
	var candidates []string
	if start.Variable != "" {
		if bound, ok := left[start.Variable]; ok {
			if e.nodeMatches(bound, start) {
				candidates = []string{bound}
			}
		} else {
			candidates = e.findCandidateNodes(start)
		}
	} else {
		candidates = e.findCandidateNodes(start)
	}

	var currentPaths [][]string
	for _, c := range candidates {
		currentPaths = append(currentPaths, []string{c})
	}
	for i := 0; i < len(p.Edges); i++ {
		edge := p.Edges[i]
		targetPattern := p.Nodes[i+1]
		var nextPaths [][]string
		for _, path := range currentPaths {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
			currID := path[len(path)-1]
			reachable := e.traverseEdge(currID, edge)
			for _, targetID := range reachable {
				if e.nodeMatches(targetID, targetPattern) {
					newPath := append(append([]string(nil), path...), targetID)
					nextPaths = append(nextPaths, newPath)
				}
			}
		}
		currentPaths = nextPaths
		if len(currentPaths) == 0 {
			break
		}
	}

	bindings := pathBindings(p, currentPaths)
	return bindings, nil
}

func (e *QueryExecutor) matchPathPattern(ctx context.Context, p PathPattern) ([]map[string]string, error) {
	if len(p.Nodes) == 0 {
		return nil, nil
	}

	// Find candidate nodes for first node pattern, applying plan-pushed Filters
	// and PushdownPredicates so non-matching seeds never enter EdgeExpand.
	firstNodePattern := mergeNodePatternFilters(p.Nodes[0], seedFiltersFromPlan(e.lastPlan))
	candidates := e.findCandidateNodesWithPredicates(firstNodePattern, seedPushdownPredicatesFromPlan(e.lastPlan))
	e.lastSeedCandidates = len(candidates)

	var currentPaths [][]string
	for _, c := range candidates {
		currentPaths = append(currentPaths, []string{c})
	}

	expandStart := time.Now()
	expandInput := len(currentPaths)
	// Traverse edges sequentially
	for i := 0; i < len(p.Edges); i++ {
		edge := p.Edges[i]
		targetPattern := p.Nodes[i+1]
		var nextPaths [][]string

		for _, path := range currentPaths {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
			currID := path[len(path)-1]

			// Traverse edge up to max_depth
			reachable := e.traverseEdge(currID, edge)
			for _, targetID := range reachable {
				// Check target node constraints
				if e.nodeMatches(targetID, targetPattern) {
					newPath := append(append([]string(nil), path...), targetID)
					nextPaths = append(nextPaths, newPath)
				}
			}
		}
		currentPaths = nextPaths
		if len(currentPaths) == 0 {
			break
		}
	}
	if len(p.Edges) > 0 {
		e.lastExpandInput += expandInput
		e.lastExpandOutput += len(currentPaths)
		e.lastExpandElapsedMs += float64(time.Since(expandStart).Microseconds()) / 1000.0
		e.lastExpandSet = true
	}

	// Convert paths to bindings map
	bindings := pathBindings(p, currentPaths)

	return bindings, nil
}

func (e *QueryExecutor) findCandidateNodes(pattern NodePattern) []string {
	return e.findCandidateNodesWithPredicates(pattern, nil)
}

func (e *QueryExecutor) findCandidateNodesWithPredicates(pattern NodePattern, preds []PushdownPredicate) []string {
	seedStart := time.Now()
	e.lastSeedInspections = 0
	e.lastSeedElapsedMs = 0
	e.lastSeedElapsedSet = false
	defer func() {
		e.lastSeedElapsedMs = float64(time.Since(seedStart).Microseconds()) / 1000.0
		e.lastSeedElapsedSet = true
	}()

	// IndexSeek: exact id filter resolves in O(1) via primary key lookup.
	if idVal, ok := pattern.Filters["id"]; ok {
		if startID, ok := idVal.(string); ok && startID != "" {
			e.lastSeedInspections = 1
			if e.nodeMatches(startID, pattern) && e.nodeMatchesSeedPredicates(startID, preds) {
				return []string{startID}
			}
			return nil
		}
	}

	var candidates []string
	if pattern.Kind != "" {
		// KindScan: inverted kind index O(K) rather than full graph O(N).
		candidates = e.index.GetNodesByKind(pattern.Kind)
	} else {
		candidates = e.index.GetAllNodeIDs()
	}

	var matched []string
	for _, id := range candidates {
		e.lastSeedInspections++
		if e.nodeMatches(id, pattern) && e.nodeMatchesSeedPredicates(id, preds) {
			matched = append(matched, id)
		}
	}
	return matched
}

func seedPushdownPredicatesFromPlan(plan *PhysicalPlan) []PushdownPredicate {
	op := SeedOperator(plan)
	if op == nil {
		return nil
	}
	return op.PushdownPredicates
}

func (e *QueryExecutor) nodeMatchesSeedPredicates(nodeID string, preds []PushdownPredicate) bool {
	if len(preds) == 0 {
		return true
	}
	node, exists := e.index.GetNode(nodeID)
	if !exists {
		return false
	}
	return NodeMatchesPushdownPredicates(node, preds)
}

func seedFiltersFromPlan(plan *PhysicalPlan) map[string]any {
	op := SeedOperator(plan)
	if op == nil {
		return nil
	}
	return op.Filters
}

func mergeNodePatternFilters(pattern NodePattern, extra map[string]any) NodePattern {
	if len(extra) == 0 {
		return pattern
	}
	merged := copyFilters(pattern.Filters)
	if merged == nil {
		merged = make(map[string]any, len(extra))
	}
	for k, v := range extra {
		if _, exists := merged[k]; !exists {
			merged[k] = v
		}
	}
	out := pattern
	out.Filters = merged
	return out
}

func (e *QueryExecutor) nodeMatches(nodeID string, pattern NodePattern) bool {
	node, exists := e.index.GetNode(nodeID)
	if !exists {
		return false
	}
	if pattern.Kind != "" {
		k := objects.GetString(node, "kind")
		if !strings.EqualFold(k, pattern.Kind) {
			return false
		}
	} else if e.excludesEphemeralNode(nodeID, node, pattern) {
		return false
	}
	for k, expected := range pattern.Filters {
		actual, ok := node[k]
		if !ok || actual == nil || expected == nil || !valuesEqual(actual, expected) {
			return false
		}
	}
	return true
}

func (e *QueryExecutor) traverseEdge(startID string, edge EdgePattern) []string {
	results := make(map[string]bool)
	visitedGlobal := make(map[string]bool)

	type step struct {
		id    string
		depth int
	}

	queue := []step{{id: startID, depth: 0}}
	visitedGlobal[startID] = true

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		if curr.depth >= edge.MaxDepth {
			continue
		}

		var neighbors []string
		rel := hopRelation(edge.EdgeType)
		switch edge.Direction {
		case DirectionOutgoing:
			neighbors = e.index.GetOutEdges(curr.id, rel)
		case DirectionIncoming:
			neighbors = e.index.GetInEdges(curr.id, rel)
		case DirectionUndirected:
			out := e.index.GetOutEdges(curr.id, rel)
			in := e.index.GetInEdges(curr.id, rel)
			combined := make(map[string]bool)
			for _, n := range out {
				combined[n] = true
			}
			for _, n := range in {
				combined[n] = true
			}
			for n := range combined {
				neighbors = append(neighbors, n)
			}
		}

		for _, nID := range neighbors {
			nextDepth := curr.depth + 1
			if nextDepth >= edge.MinDepth && nextDepth <= edge.MaxDepth {
				results[nID] = true
			}
			if !visitedGlobal[nID] && nextDepth < edge.MaxDepth {
				visitedGlobal[nID] = true
				queue = append(queue, step{id: nID, depth: nextDepth})
			}
		}
	}

	out := make([]string, 0, len(results))
	for id := range results {
		out = append(out, id)
	}
	return out
}

func joinBindings(a, b []map[string]string) []map[string]string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}

	// Discover shared join keys between the two binding sets.
	var commonKeys []string
	firstA, firstB := a[0], b[0]
	for k := range firstA {
		if _, ok := firstB[k]; ok {
			commonKeys = append(commonKeys, k)
		}
	}

	// If no common keys, perform Cartesian product.
	if len(commonKeys) == 0 {
		var joined []map[string]string
		for _, rowA := range a {
			for _, rowB := range b {
				merged := make(map[string]string, len(rowA))
				for k, v := range rowA {
					merged[k] = v
				}
				for k, v := range rowB {
					merged[k] = v
				}
				joined = append(joined, merged)
			}
		}
		return joined
	}

	// Indexed Hash-Join (F-PERF-002):
	// Build hash index on the smaller binding set, then probe with the larger set.
	buildSet, probeSet := a, b
	if len(a) > len(b) {
		buildSet, probeSet = b, a
	}

	hashKey := func(row map[string]string) string {
		if len(commonKeys) == 1 {
			return row[commonKeys[0]]
		}
		var sb strings.Builder
		for _, k := range commonKeys {
			sb.WriteString(row[k])
			sb.WriteByte(0)
		}
		return sb.String()
	}

	index := make(map[string][]map[string]string, len(buildSet))
	for _, row := range buildSet {
		key := hashKey(row)
		index[key] = append(index[key], row)
	}

	var joined []map[string]string
	for _, probeRow := range probeSet {
		key := hashKey(probeRow)
		matches := index[key]
		for _, buildRow := range matches {
			merged := make(map[string]string, len(buildRow))
			for k, v := range buildRow {
				merged[k] = v
			}
			for k, v := range probeRow {
				merged[k] = v
			}
			joined = append(joined, merged)
		}
	}
	return joined
}

func (e *QueryExecutor) evaluateExpr(bindings map[string]string, expr Expr) (bool, error) {
	result, err := e.evaluateExprTruth(bindings, expr)
	if err != nil {
		return false, err
	}
	return result == truthTrue, nil
}

// truthValue is the three-valued result of a predicate. An unavailable binding
// makes a comparison involving a right-hand reference unknown, so negation
// cannot turn that missing binding into a matching row.
type truthValue int

const (
	truthFalse truthValue = iota
	truthTrue
	truthUnknown
)

func truthFromBool(value bool) truthValue {
	if value {
		return truthTrue
	}
	return truthFalse
}

func (e *QueryExecutor) evaluateExprTruth(bindings map[string]string, expr Expr) (truthValue, error) {
	return e.evaluateExprTruthWithScope(bindings, nil, expr)
}

func (e *QueryExecutor) evaluateExprTruthWithScope(bindings map[string]string, scope map[string]any, expr Expr) (truthValue, error) {
	switch x := expr.(type) {
	case ComparisonExpr:
		return e.evaluateComparisonTruthWithScope(bindings, scope, x)
	case BetweenExpr:
		return e.evaluateBetweenTruthWithScope(bindings, scope, x)
	case *ListPredicateExpr:
		if x == nil {
			return truthUnknown, nil
		}
		return e.evaluateListPredicateTruth(bindings, scope, x)
	case ListPredicateExpr:
		return e.evaluateListPredicateTruth(bindings, scope, &x)
	case LogicalExpr:
		return e.evaluateLogicalTruthWithScope(bindings, scope, x)
	case NotExpr:
		return e.evaluateNotTruthWithScope(bindings, scope, x)
	case ExistsExpr:
		subBindings, err := e.matchPathPattern(context.Background(), x.Pattern)
		if err != nil {
			return truthFalse, err
		}
		joined := joinBindings([]map[string]string{bindings}, subBindings)
		return truthFromBool(len(joined) > 0), nil
	}

	return truthFalse, fmt.Errorf("unsupported expression type %T", expr)
}

func (e *QueryExecutor) resolveOperandWithScope(bindings map[string]string, scope map[string]any, prop PropertyRef, sf *ScalarFuncExpr) (any, bool, error) {
	if sf != nil {
		val, err := e.evaluateScalarFunc(bindings, scope, sf)
		return val, true, err
	}
	if scope != nil {
		if val, inScope := scope[prop.Variable]; inScope {
			if prop.Field == "" {
				return val, true, nil
			}
			if m, ok := val.(map[string]any); ok {
				return m[prop.Field], true, nil
			}
			if idStr, ok := val.(string); ok {
				if node, exists := e.index.GetNode(idStr); exists {
					return node[prop.Field], true, nil
				}
			}
			return nil, false, nil
		}
	}
	nodeID, ok := bindings[prop.Variable]
	if !ok || nodeID == "" {
		return nil, false, nil
	}
	node, ok := e.index.GetNode(nodeID)
	if !ok {
		return nil, false, nil
	}
	if prop.Field == "" {
		return node, true, nil
	}
	return node[prop.Field], true, nil
}

func (e *QueryExecutor) resolveRightRefWithScope(bindings map[string]string, scope map[string]any, ref PropertyRef) (any, bool) {
	if scope != nil {
		if val, inScope := scope[ref.Variable]; inScope {
			if ref.Field == "" {
				return val, true
			}
			if m, ok := val.(map[string]any); ok {
				return m[ref.Field], true
			}
			if idStr, ok := val.(string); ok {
				if node, exists := e.index.GetNode(idStr); exists {
					return node[ref.Field], true
				}
			}
			return nil, false
		}
	}
	return e.resolveRightHandReference(bindings, ref)
}

func (e *QueryExecutor) evaluateComparisonTruthWithScope(bindings map[string]string, scope map[string]any, x ComparisonExpr) (truthValue, error) {
	unresolved := truthFalse
	if x.RightRef != nil || isOrderingOp(x.Op) || x.Op == OpNotIn {
		unresolved = truthUnknown
	}
	if x.Scalar == nil && x.RightRef != nil && bindings[x.Property.Variable] == "" {
		if scope == nil {
			return unresolved, nil
		}
		if _, inScope := scope[x.Property.Variable]; !inScope {
			return unresolved, nil
		}
	}
	actualVal, bound, err := e.resolveOperandWithScope(bindings, scope, x.Property, x.Scalar)
	if err != nil {
		return truthFalse, err
	}
	if !bound {
		return unresolved, nil
	}
	expected := x.Value
	if x.RightRef != nil {
		resolved, refBound := e.resolveRightRefWithScope(bindings, scope, *x.RightRef)
		if !refBound {
			return truthUnknown, nil
		}
		expected = resolved
	}
	if x.Op == OpNotIn {
		if actualVal == nil {
			return truthUnknown, nil
		}
		matched, err := compareValues(actualVal, OpNotIn, expected)
		if err != nil {
			return truthFalse, err
		}
		return truthFromBool(matched), nil
	}
	if isOrderingOp(x.Op) {
		return orderingTruth(actualVal, x.Op, expected), nil
	}
	if (actualVal == nil || expected == nil) && (requiresStringOperand(x.Op) || x.Op == OpEq || x.Op == OpNotEq) {
		return truthUnknown, nil
	}
	matched, err := compareValues(actualVal, x.Op, expected)
	return truthFromBool(matched), err
}

func (e *QueryExecutor) evaluateBetweenTruthWithScope(bindings map[string]string, scope map[string]any, x BetweenExpr) (truthValue, error) {
	actualVal, bound, err := e.resolveOperandWithScope(bindings, scope, x.Property, x.Scalar)
	if err != nil {
		return truthFalse, err
	}
	if !bound || actualVal == nil {
		return truthUnknown, nil
	}
	lowVal := x.Low
	if x.LowRef != nil {
		resolved, refBound := e.resolveRightRefWithScope(bindings, scope, *x.LowRef)
		if !refBound {
			return truthUnknown, nil
		}
		lowVal = resolved
	}
	highVal := x.High
	if x.HighRef != nil {
		resolved, refBound := e.resolveRightRefWithScope(bindings, scope, *x.HighRef)
		if !refBound {
			return truthUnknown, nil
		}
		highVal = resolved
	}
	lowTruth := orderingTruth(actualVal, OpGte, lowVal)
	highTruth := orderingTruth(actualVal, OpLte, highVal)
	var res truthValue
	switch {
	case lowTruth == truthFalse || highTruth == truthFalse:
		res = truthFalse
	case lowTruth == truthUnknown || highTruth == truthUnknown:
		res = truthUnknown
	default:
		res = truthTrue
	}
	if x.Negated {
		switch res {
		case truthTrue:
			return truthFalse, nil
		case truthFalse:
			return truthTrue, nil
		default:
			return truthUnknown, nil
		}
	}
	return res, nil
}

func (e *QueryExecutor) evaluateLogicalTruthWithScope(bindings map[string]string, scope map[string]any, x LogicalExpr) (truthValue, error) {
	switch strings.ToUpper(x.Op) {
	case "AND":
		return e.evaluateAndTruthWithScope(bindings, scope, x)
	case "OR":
		return e.evaluateOrTruthWithScope(bindings, scope, x)
	case "XOR":
		return e.evaluateXorTruthWithScope(bindings, scope, x)
	default:
		return truthFalse, fmt.Errorf("unknown logical operator %s", x.Op)
	}
}

func (e *QueryExecutor) evaluateAndTruthWithScope(bindings map[string]string, scope map[string]any, x LogicalExpr) (truthValue, error) {
	leftMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Left)
	if err != nil || leftMatch == truthFalse {
		return truthFalse, err
	}
	rightMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Right)
	if err != nil {
		return truthFalse, err
	}
	if rightMatch == truthFalse {
		return truthFalse, nil
	}
	if leftMatch == truthUnknown || rightMatch == truthUnknown {
		return truthUnknown, nil
	}
	return truthTrue, nil
}

func (e *QueryExecutor) evaluateOrTruthWithScope(bindings map[string]string, scope map[string]any, x LogicalExpr) (truthValue, error) {
	leftMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Left)
	if err != nil {
		return truthFalse, err
	}
	if leftMatch == truthTrue {
		return truthTrue, nil
	}
	rightMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Right)
	if err != nil {
		return truthFalse, err
	}
	if rightMatch == truthTrue {
		return truthTrue, nil
	}
	if leftMatch == truthUnknown || rightMatch == truthUnknown {
		return truthUnknown, nil
	}
	return truthFalse, nil
}

func (e *QueryExecutor) evaluateXorTruthWithScope(bindings map[string]string, scope map[string]any, x LogicalExpr) (truthValue, error) {
	leftMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Left)
	if err != nil {
		return truthFalse, err
	}
	rightMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Right)
	if err != nil {
		return truthFalse, err
	}
	if leftMatch == truthUnknown || rightMatch == truthUnknown {
		return truthUnknown, nil
	}
	return truthFromBool(leftMatch != rightMatch), nil
}

func (e *QueryExecutor) evaluateNotTruthWithScope(bindings map[string]string, scope map[string]any, x NotExpr) (truthValue, error) {
	innerMatch, err := e.evaluateExprTruthWithScope(bindings, scope, x.Inner)
	if err != nil {
		return truthFalse, err
	}
	switch innerMatch {
	case truthUnknown:
		return truthUnknown, nil
	case truthTrue:
		return truthFalse, nil
	default:
		return truthTrue, nil
	}
}

func compareValues(actual any, op ComparisonOp, expected any) (bool, error) {
	switch op {
	case OpEq:
		return valuesEqual(actual, expected), nil
	case OpNotEq:
		return !valuesEqual(actual, expected), nil
	case OpContains:
		return compareStringAffix(actual, expected, OpContains, strings.Contains)
	case OpStartsWith:
		return compareStringAffix(actual, expected, OpStartsWith, strings.HasPrefix)
	case OpEndsWith:
		return compareStringAffix(actual, expected, OpEndsWith, strings.HasSuffix)
	case OpRegex:
		return compareRegex(actual, expected)
	case OpLike:
		return compareLike(actual, expected)
	case OpIsNull:
		return actual == nil, nil
	case OpIsNotNull:
		return actual != nil, nil
	case OpIsEmpty:
		return isEmptyValue(actual), nil
	case OpIsNotEmpty:
		return !isEmptyValue(actual), nil
	case OpIn:
		return valueInList(actual, expected, OpIn)
	case OpNotIn:
		matched, err := valueInList(actual, expected, OpNotIn)
		if err != nil {
			return false, err
		}
		return !matched, nil
	case OpLt, OpLte, OpGt, OpGte:
		return orderingTruth(actual, op, expected) == truthTrue, nil
	}
	return false, nil
}

func valueInList(actual, expected any, op ComparisonOp) (bool, error) {
	switch expList := expected.(type) {
	case []any:
		for _, item := range expList {
			if valuesEqual(actual, item) {
				return true, nil
			}
		}
		return false, nil
	case []string:
		actStr := fmt.Sprintf("%v", actual)
		for _, item := range expList {
			if actStr == item {
				return true, nil
			}
		}
		return false, nil
	default:
		return false, fmt.Errorf("%s operator requires list literal", op)
	}
}

func (e *QueryExecutor) resolveScalarArg(bindings map[string]string, scope map[string]any, arg ScalarFuncArg) (any, error) {
	if arg.Nested != nil {
		return e.evaluateScalarFunc(bindings, scope, arg.Nested)
	}
	if arg.IsLiteral {
		return arg.Literal, nil
	}
	val, _, err := e.resolveOperandWithScope(bindings, scope, PropertyRef{Variable: arg.Variable, Field: arg.Property}, nil)
	return val, err
}

func (e *QueryExecutor) evaluateScalarFunc(bindings map[string]string, scope map[string]any, sf *ScalarFuncExpr) (any, error) {
	if sf == nil {
		return nil, nil
	}
	argVal, err := e.resolveScalarArg(bindings, scope, sf.Arg)
	if err != nil {
		return nil, err
	}
	if argVal == nil {
		return nil, nil
	}
	switch sf.Name {
	case "toLower":
		s, ok := argVal.(string)
		if !ok {
			return nil, fmt.Errorf("toLower requires a string operand, got %T", argVal)
		}
		return strings.ToLower(s), nil
	case "toUpper":
		s, ok := argVal.(string)
		if !ok {
			return nil, fmt.Errorf("toUpper requires a string operand, got %T", argVal)
		}
		return strings.ToUpper(s), nil
	case "trim":
		s, ok := argVal.(string)
		if !ok {
			return nil, fmt.Errorf("trim requires a string operand, got %T", argVal)
		}
		return strings.TrimSpace(s), nil
	case "size":
		switch v := argVal.(type) {
		case string:
			return utf8.RuneCountInString(v), nil
		case []any:
			return len(v), nil
		case []string:
			return len(v), nil
		case map[string]any:
			return len(v), nil
		default:
			rv := reflect.ValueOf(argVal)
			switch rv.Kind() {
			case reflect.Slice, reflect.Array, reflect.Map:
				return rv.Len(), nil
			default:
				return nil, fmt.Errorf("size requires a list, string, or map operand, got %T", argVal)
			}
		}
	default:
		return nil, fmt.Errorf("unsupported scalar function %q", sf.Name)
	}
}

func listToAnySlice(val any, kind string) ([]any, error) {
	switch v := val.(type) {
	case []any:
		return v, nil
	case []string:
		out := make([]any, len(v))
		for i, s := range v {
			out[i] = s
		}
		return out, nil
	default:
		rv := reflect.ValueOf(val)
		if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
			out := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = rv.Index(i).Interface()
			}
			return out, nil
		}
		return nil, fmt.Errorf("%s requires a list operand, got %T", strings.ToLower(kind), val)
	}
}

func (e *QueryExecutor) evaluateListPredicateTruth(bindings map[string]string, scope map[string]any, lp *ListPredicateExpr) (truthValue, error) {
	if lp == nil {
		return truthUnknown, nil
	}
	listVal, err := e.resolveScalarArg(bindings, scope, lp.List)
	if err != nil {
		return truthFalse, err
	}
	if listVal == nil {
		return truthUnknown, nil
	}
	items, err := listToAnySlice(listVal, lp.Kind)
	if err != nil {
		return truthFalse, err
	}
	innerScope := maps.Clone(scope)
	if innerScope == nil {
		innerScope = make(map[string]any, 1)
	}
	trueCount := 0
	unknownCount := 0
	for _, elem := range items {
		innerScope[lp.Variable] = elem
		tv, err := e.evaluateExprTruthWithScope(bindings, innerScope, lp.Where)
		if err != nil {
			return truthFalse, err
		}
		switch tv {
		case truthTrue:
			trueCount++
		case truthUnknown:
			unknownCount++
		}
	}
	switch lp.Kind {
	case "ANY":
		if trueCount > 0 {
			return truthTrue, nil
		}
		if unknownCount > 0 {
			return truthUnknown, nil
		}
		return truthFalse, nil
	case "ALL":
		if trueCount == len(items) {
			return truthTrue, nil
		}
		if trueCount+unknownCount == len(items) {
			return truthUnknown, nil
		}
		return truthFalse, nil
	case "NONE":
		if trueCount > 0 {
			return truthFalse, nil
		}
		if unknownCount > 0 {
			return truthUnknown, nil
		}
		return truthTrue, nil
	case "SINGLE":
		if trueCount > 1 {
			return truthFalse, nil
		}
		if unknownCount > 0 {
			return truthUnknown, nil
		}
		return truthFromBool(trueCount == 1), nil
	default:
		return truthFalse, fmt.Errorf("unsupported list predicate %q", lp.Kind)
	}
}

func compareStringAffix(actual, expected any, op ComparisonOp, match func(string, string) bool) (bool, error) {
	actualStr, actualOK := actual.(string)
	expectedStr, expectedOK := expected.(string)
	if !actualOK || !expectedOK {
		return false, fmt.Errorf("%s requires string operands", op)
	}
	return match(actualStr, expectedStr), nil
}

func isEmptyValue(actual any) bool {
	if actual == nil {
		return true
	}
	switch v := actual.(type) {
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case []string:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

func compareRegex(actual, expected any) (bool, error) {
	actualStr, actualOK := actual.(string)
	expectedStr, expectedOK := expected.(string)
	if !actualOK || !expectedOK {
		return false, fmt.Errorf("%s requires string operands", OpRegex)
	}
	re, err := regexp.Compile("^(?:" + expectedStr + ")$")
	if err != nil {
		return false, fmt.Errorf("%s invalid pattern: %w", OpRegex, err)
	}
	return re.MatchString(actualStr), nil
}

func compareLike(actual, expected any) (bool, error) {
	actualStr, actualOK := actual.(string)
	expectedStr, expectedOK := expected.(string)
	if !actualOK || !expectedOK {
		return false, fmt.Errorf("%s requires string operands", OpLike)
	}
	re, err := regexp.Compile(likePatternToRegex(expectedStr))
	if err != nil {
		return false, fmt.Errorf("%s invalid pattern: %w", OpLike, err)
	}
	return re.MatchString(actualStr), nil
}

func likePatternToRegex(pattern string) string {
	var b strings.Builder
	b.WriteString("^(?s:")
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '\\':
			if i+1 < len(runes) {
				i++
				b.WriteString(regexp.QuoteMeta(string(runes[i])))
			} else {
				b.WriteString(regexp.QuoteMeta(`\`))
			}
		case '%':
			b.WriteString(".*")
		case '_':
			b.WriteByte('.')
		default:
			b.WriteString(regexp.QuoteMeta(string(runes[i])))
		}
	}
	b.WriteString(")$")
	return b.String()
}

func valuesEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}

func isOrderingOp(op ComparisonOp) bool {
	return op == OpLt || op == OpLte || op == OpGt || op == OpGte
}

// orderingTruth is unknown, never false, when an operand is null or the operands
// share no ordered domain, so NOT cannot turn an unset field into a match.
func orderingTruth(actual any, op ComparisonOp, expected any) truthValue {
	order, ok := orderValues(actual, expected)
	if !ok {
		return truthUnknown
	}
	switch op {
	case OpLt:
		return truthFromBool(order < 0)
	case OpLte:
		return truthFromBool(order <= 0)
	case OpGt:
		return truthFromBool(order > 0)
	case OpGte:
		return truthFromBool(order >= 0)
	}
	return truthUnknown
}

// orderValues compares two non-null operands of one ordered domain: instants
// (timestamp strings included), numbers (numeric strings included), booleans,
// or strings. Any other pairing is incomparable.
func orderValues(a, b any) (int, bool) {
	if a == nil || b == nil {
		return 0, false
	}
	if aTime, ok := orderingInstant(a); ok {
		if bTime, ok := orderingInstant(b); ok {
			return aTime.Compare(bTime), true
		}
	}
	if aNum, ok := orderingNumber(a); ok {
		if bNum, ok := orderingNumber(b); ok {
			return cmp.Compare(aNum, bNum), true
		}
	}
	if aBool, ok := a.(bool); ok {
		if bBool, ok := b.(bool); ok {
			return compareBools(aBool, bBool), true
		}
		return 0, false
	}
	aStr, aOK := a.(string)
	bStr, bOK := b.(string)
	if aOK && bOK {
		return strings.Compare(aStr, bStr), true
	}
	return 0, false
}

func compareBools(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// orderingInstant accepts time.Time values, RFC3339 strings with any offset or
// fractional seconds, and date-only strings, which denote midnight UTC.
func orderingInstant(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		if len(t) < len(time.DateOnly) || t[4] != '-' {
			return time.Time{}, false
		}
		layout := time.RFC3339Nano
		if len(t) == len(time.DateOnly) {
			layout = time.DateOnly
		}
		parsed, err := time.Parse(layout, t)
		return parsed, err == nil
	}
	return time.Time{}, false
}

// orderingNumber accepts numeric kinds and strings that parse completely as a
// finite number.
func orderingNumber(v any) (float64, bool) {
	if s, ok := v.(string); ok {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	rv := reflect.ValueOf(v)
	switch {
	case rv.CanInt():
		return float64(rv.Int()), true
	case rv.CanUint():
		return float64(rv.Uint()), true
	case rv.CanFloat():
		return rv.Float(), true
	}
	return 0, false
}

func lookupWithProjection(with []ProjectionItem, name string) (ProjectionItem, bool) {
	for _, item := range with {
		bound := item.Variable
		if item.Alias != "" {
			bound = item.Alias
		}
		if bound == name {
			return item, true
		}
	}
	return ProjectionItem{}, false
}

func (e *QueryExecutor) resolveReturnValue(b map[string]string, ret ProjectionItem, with []ProjectionItem) (any, error) {
	if ret.IsLiteral {
		return ret.Literal, nil
	}
	if ret.Case != nil {
		return e.resolveCaseValue(b, ret.Case), nil
	}
	if ret.Coalesce != nil {
		return e.resolveCoalesceValue(b, ret.Coalesce), nil
	}
	if ret.Scalar != nil {
		return e.evaluateScalarFunc(b, nil, ret.Scalar)
	}
	if ret.ListPredicate != nil {
		tv, err := e.evaluateListPredicateTruth(b, nil, ret.ListPredicate)
		if err != nil {
			return nil, err
		}
		if tv == truthUnknown {
			return nil, nil
		}
		return tv == truthTrue, nil
	}
	if ret.Property == "" && ret.Aggregate == "" {
		if item, ok := lookupWithProjection(with, ret.Variable); ok {
			return e.resolveProjectionValue(b, item), nil
		}
	}
	return e.resolveProjectionValue(b, ret), nil
}

func (e *QueryExecutor) resolveCoalesceValue(b map[string]string, c *CoalesceExpr) any {
	if c == nil {
		return nil
	}
	for _, arg := range c.Args {
		var val any
		if arg.IsLiteral {
			val = arg.Literal
		} else {
			val = e.resolveProjectionValue(b, ProjectionItem{Variable: arg.Variable, Property: arg.Property})
		}
		if val != nil {
			return val
		}
	}
	return nil
}

func (e *QueryExecutor) resolveCaseValue(b map[string]string, c *CaseExpr) any {
	if c == nil {
		return nil
	}
	matched, err := e.evaluateExpr(b, c.When)
	if err != nil {
		return nil
	}
	if matched {
		return c.Then
	}
	return c.Else
}

func unwindMatchBindings(bindings []map[string]string, unwind *UnwindClause) []map[string]string {
	if unwind == nil || len(unwind.List) == 0 {
		return bindings
	}
	out := make([]map[string]string, 0)
	for _, binding := range bindings {
		for _, item := range unwind.List {
			cloned := maps.Clone(binding)
			if cloned == nil {
				cloned = make(map[string]string)
			}
			cloned[unwind.Variable] = unwindLiteralString(item)
			out = append(out, cloned)
		}
	}
	return out
}

func unwindLiteralString(item any) string {
	if item == nil {
		return ""
	}
	if s, ok := item.(string); ok {
		return s
	}
	return fmt.Sprint(item)
}

func (e *QueryExecutor) resolveProjectionValue(b map[string]string, ret ProjectionItem) any {
	if ret.IsLiteral {
		return ret.Literal
	}
	if e.unwindVariable != "" && ret.Variable == e.unwindVariable && ret.Property == "" {
		if value, ok := b[ret.Variable]; ok {
			return value
		}
		return nil
	}
	nodeID, ok := b[ret.Variable]
	if !ok {
		return nil
	}
	node, exists := e.index.GetNode(nodeID)
	if !exists {
		return nil
	}
	if ret.Property != "" {
		return node[ret.Property]
	}
	return node
}

// projectGroupedAggregates emits one row per distinct tuple of non-aggregate,
// non-literal projections, in first-seen order. With no grouping keys the whole
// input is one group, so an empty input still yields a single row.
func (e *QueryExecutor) projectGroupedAggregates(bindings []map[string]string, returns []ProjectionItem, headers []string, with []ProjectionItem) ([]map[string]any, error) {
	keyIdx := groupingKeyIndexes(returns)
	if len(keyIdx) == 0 {
		return e.projectAggregates(bindings, returns, headers), nil
	}
	var order []string
	groups := make(map[string][]map[string]string)
	keyValues := make(map[string][]any)
	for _, b := range bindings {
		values := make([]any, len(keyIdx))
		for j, i := range keyIdx {
			val, err := e.resolveReturnValue(b, returns[i], with)
			if err != nil {
				return nil, err
			}
			values[j] = val
		}
		key := groupingKey(values)
		if _, seen := groups[key]; !seen {
			order = append(order, key)
			keyValues[key] = values
		}
		groups[key] = append(groups[key], b)
	}
	rows := make([]map[string]any, 0, len(order))
	for _, key := range order {
		row := e.aggregateRow(groups[key], returns, headers)
		for j, i := range keyIdx {
			row[headers[i]] = keyValues[key][j]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func groupingKeyIndexes(returns []ProjectionItem) []int {
	var keyIdx []int
	for i, ret := range returns {
		if ret.Aggregate == "" && !ret.IsLiteral {
			keyIdx = append(keyIdx, i)
		}
	}
	return keyIdx
}

// groupingKey encodes the dynamic type with each value so 1 and "1" form
// separate groups.
func groupingKey(values []any) string {
	var sb strings.Builder
	for _, v := range values {
		fmt.Fprintf(&sb, "%T\x00%v\x1f", v, v)
	}
	return sb.String()
}

func (e *QueryExecutor) projectAggregates(bindings []map[string]string, returns []ProjectionItem, headers []string) []map[string]any {
	return []map[string]any{e.aggregateRow(bindings, returns, headers)}
}

func (e *QueryExecutor) aggregateRow(bindings []map[string]string, returns []ProjectionItem, headers []string) map[string]any {
	row := make(map[string]any, len(returns))
	for i, ret := range returns {
		hdr := headers[i]
		switch ret.Aggregate {
		case "COUNT":
			if ret.Expression == "*" || ret.Property == "" {
				row[hdr] = len(bindings)
			} else {
				cnt := 0
				for _, b := range bindings {
					val := e.resolveProjectionValue(b, ret)
					if val != nil {
						cnt++
					}
				}
				row[hdr] = cnt
			}
		case "COLLECT":
			collected := make([]any, 0, len(bindings))
			for _, b := range bindings {
				val := e.resolveProjectionValue(b, ret)
				if val != nil {
					collected = append(collected, val)
				}
			}
			row[hdr] = collected
		case "MIN":
			row[hdr] = e.extremeValue(bindings, ret, -1)
		case "MAX":
			row[hdr] = e.extremeValue(bindings, ret, 1)
		case "SUM":
			sum, count := e.numericAggregateStats(bindings, ret)
			_ = count
			row[hdr] = sum
		case "AVG":
			sum, count := e.numericAggregateStats(bindings, ret)
			if count == 0 {
				row[hdr] = nil
			} else {
				row[hdr] = sum / float64(count)
			}
		default:
			row[hdr] = e.resolveDefaultAggregateValue(bindings, ret)
		}
	}
	return row
}

func (e *QueryExecutor) numericAggregateStats(bindings []map[string]string, ret ProjectionItem) (float64, int) {
	var sum float64
	var count int
	for _, b := range bindings {
		val := e.resolveProjectionValue(b, ret)
		if val == nil {
			continue
		}
		if num, ok := orderingNumber(val); ok {
			sum += num
			count++
		}
	}
	return sum, count
}

// extremeValue returns the smallest (sign -1) or largest (sign 1) non-null
// value under the ORDER BY total order, or nil when every value is null.
func (e *QueryExecutor) extremeValue(bindings []map[string]string, ret ProjectionItem, sign int) any {
	var best any
	for _, b := range bindings {
		val := e.resolveProjectionValue(b, ret)
		if val != nil && (best == nil || sortCompare(val, best)*sign > 0) {
			best = val
		}
	}
	return best
}

func (e *QueryExecutor) resolveDefaultAggregateValue(bindings []map[string]string, ret ProjectionItem) any {
	if ret.IsLiteral {
		return ret.Literal
	}
	if len(bindings) > 0 {
		return e.resolveProjectionValue(bindings[0], ret)
	}
	return nil
}

func deduplicateRows(rows []map[string]any, headers []string) []map[string]any {
	seen := make(map[string]bool)
	var unique []map[string]any

	for _, r := range rows {
		var keyBuilder strings.Builder
		for _, h := range headers {
			fmt.Fprintf(&keyBuilder, "%v::", r[h])
		}
		k := keyBuilder.String()
		if !seen[k] {
			seen[k] = true
			unique = append(unique, r)
		}
	}
	return unique
}

func (e *QueryExecutor) sortRows(rows []map[string]any, orderBy []OrderByItem, headers []string) {
	sort.SliceStable(rows, func(i, j int) bool {
		for _, ob := range orderBy {
			hdr := ob.Property
			// Match header alias or property
			valI := rows[i][hdr]
			valJ := rows[j][hdr]
			if valI == nil && valJ == nil {
				continue
			}
			if valI == nil {
				return ob.Direction == "ASC"
			}
			if valJ == nil {
				return ob.Direction != "ASC"
			}

			if order := sortCompare(valI, valJ); order != 0 {
				if ob.Direction == "DESC" {
					return order > 0
				}
				return order < 0
			}
		}
		return false
	})
}

// sortRank groups non-null values into ordered domains so mixed-type columns
// still sort under a total order.
func sortRank(v any) int {
	if _, ok := v.(bool); ok {
		return 0
	}
	if _, ok := orderingNumber(v); ok {
		return 1
	}
	if _, ok := orderingInstant(v); ok {
		return 2
	}
	if _, ok := v.(string); ok {
		return 3
	}
	return 4
}

// sortCompare orders non-null values by domain rank, then within the domain by
// the same rules as WHERE ordering comparisons, falling back to their text.
func sortCompare(a, b any) int {
	if rankA, rankB := sortRank(a), sortRank(b); rankA != rankB {
		return cmp.Compare(rankA, rankB)
	}
	if order, ok := orderValues(a, b); ok {
		return order
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}
