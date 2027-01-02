package traversal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

var (
	ErrCyclicRecursionExceeded = errors.New("ERR_ZPARQL_CYCLIC_RECURSION_LIMIT: traversal exceeded maximum recursion depth limit")
	ErrNodeNotFound            = errors.New("node not found in graph index")
)

// Depth bounds for SPEC-ZPARQL-INDEXED-QUERY-PLANNER §4.2.
const (
	DefaultTraversalMaxDepth  = 16
	AbsoluteTraversalMaxDepth = 64
)

// GraphIndex maintains in-memory directed adjacency and kind indexes for O(1)/O(K) lookups.
type GraphIndex struct {
	mu            sync.RWMutex
	nodes         map[string]map[string]any
	kindIndex     map[string][]string
	forwardEdges  map[string]map[string][]string // sourceID -> relation -> []targetID
	backwardEdges map[string]map[string][]string // targetID -> relation -> []sourceID
}

// NewGraphIndex constructs a thread-safe graph index.
func NewGraphIndex() *GraphIndex {
	return &GraphIndex{
		nodes:         make(map[string]map[string]any),
		kindIndex:     make(map[string][]string),
		forwardEdges:  make(map[string]map[string][]string),
		backwardEdges: make(map[string]map[string][]string),
	}
}

// AddNode registers a node and updates the kind index.
func (g *GraphIndex) AddNode(id, kind string, fields map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()

	data := make(map[string]any, len(fields))
	for k, v := range fields {
		data[k] = v
	}
	data["id"] = id
	data["kind"] = kind
	g.nodes[id] = data

	g.kindIndex[kind] = append(g.kindIndex[kind], id)
}

// AddEdge registers a directed relationship between two nodes.
func (g *GraphIndex) AddEdge(sourceID, relation, targetID string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// Forward
	if _, ok := g.forwardEdges[sourceID]; !ok {
		g.forwardEdges[sourceID] = make(map[string][]string)
	}
	g.forwardEdges[sourceID][relation] = append(g.forwardEdges[sourceID][relation], targetID)

	// Backward
	if _, ok := g.backwardEdges[targetID]; !ok {
		g.backwardEdges[targetID] = make(map[string][]string)
	}
	g.backwardEdges[targetID][relation] = append(g.backwardEdges[targetID][relation], sourceID)
}

// GetNode retrieves a node by ID in O(1) time.
func (g *GraphIndex) GetNode(id string) (map[string]any, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	n, ok := g.nodes[id]
	return n, ok
}

// GetNodesByKind returns node IDs for a kind using the kind index in O(1) time.
func (g *GraphIndex) GetNodesByKind(kind string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	ids := g.kindIndex[kind]
	res := make([]string, len(ids))
	copy(res, ids)
	return res
}

// GetOutEdges returns target node IDs for source and relation in O(1) time.
// WildcardRelation unions every outgoing label.
func (g *GraphIndex) GetOutEdges(sourceID, relation string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return lookupIndexedRelation(g.forwardEdges[sourceID], relation)
}

// GetInEdges returns source node IDs for target and relation in O(1) time.
// WildcardRelation unions every incoming label.
func (g *GraphIndex) GetInEdges(targetID, relation string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return lookupIndexedRelation(g.backwardEdges[targetID], relation)
}

func lookupIndexedRelation(rels map[string][]string, relation string) []string {
	if rels == nil {
		return nil
	}
	if relation == WildcardRelation {
		return unionRelationTargets(rels)
	}
	targets, ok := rels[relation]
	if !ok {
		return nil
	}
	copied := make([]string, len(targets))
	copy(copied, targets)
	return copied
}

func unionRelationTargets(rels map[string][]string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, targets := range rels {
		for _, id := range targets {
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

func hopRelation(edgeType string) string {
	if edgeType == "" {
		return WildcardRelation
	}
	return edgeType
}

// GetAllNodeIDs returns all node IDs in the index.
func (g *GraphIndex) GetAllNodeIDs() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	res := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		res = append(res, id)
	}
	return res
}

// TotalNodes returns total node count N.
func (g *GraphIndex) TotalNodes() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.nodes)
}

// OperatorType identifies physical execution plan operator types.
type OperatorType string

const (
	OpIndexSeek  OperatorType = "IndexSeek"
	OpKindScan   OperatorType = "KindScan"
	OpEdgeExpand OperatorType = "EdgeExpand"
	OpFilter     OperatorType = "Filter"
	OpProject    OperatorType = "Project"
	OpSort       OperatorType = "Sort"
	OpLimit      OperatorType = "Limit"
	OpDistinct   OperatorType = "Distinct"
)

// WildcardRelation matches every adjacency label for untyped or star path hops.
const WildcardRelation = "*"

// PhysicalOperator represents an individual executable step in a query plan.
type PhysicalOperator struct {
	Type               OperatorType        `json:"type" yaml:"type"`
	TargetKind         string              `json:"target_kind,omitempty" yaml:"target_kind,omitempty"`
	Predicate          string              `json:"predicate,omitempty" yaml:"predicate,omitempty"`
	Filters            map[string]any      `json:"filters,omitempty" yaml:"filters,omitempty"`
	PushdownPredicates []PushdownPredicate `json:"pushdown_predicates,omitempty" yaml:"pushdown_predicates,omitempty"`
	CostEstimate       int                 `json:"cost_estimate" yaml:"cost_estimate"`
	Children           []*PhysicalOperator `json:"children,omitempty" yaml:"children,omitempty"`
}

// PhysicalPlan represents an optimized execution plan.
type PhysicalPlan struct {
	Root          *PhysicalOperator `json:"root" yaml:"root"`
	TotalCost     int               `json:"total_cost" yaml:"total_cost"`
	IndexSeekUsed bool              `json:"index_seek_used" yaml:"index_seek_used"`
	PushdownDone  bool              `json:"pushdown_done" yaml:"pushdown_done"`
	// Runtime seed metrics recorded by QueryExecutor (not serialized).
	SeedInspections int     `json:"-" yaml:"-"`
	SeedCandidates  int     `json:"-" yaml:"-"`
	SeedElapsedMs   float64 `json:"-" yaml:"-"`
	SeedMetricsSet  bool    `json:"-" yaml:"-"`
	SeedElapsedSet  bool    `json:"-" yaml:"-"`
	// Runtime WHERE filter binding counts recorded by QueryExecutor (not serialized).
	FilterInput      int     `json:"-" yaml:"-"`
	FilterOutput     int     `json:"-" yaml:"-"`
	FilterElapsedMs  float64 `json:"-" yaml:"-"`
	FilterMetricsSet bool    `json:"-" yaml:"-"`
	// Runtime RETURN projection output counts recorded by QueryExecutor (not serialized).
	ProjectOutput     int     `json:"-" yaml:"-"`
	ProjectElapsedMs  float64 `json:"-" yaml:"-"`
	ProjectMetricsSet bool    `json:"-" yaml:"-"`
	// Runtime EdgeExpand relationship-walk counts recorded by QueryExecutor (not serialized).
	ExpandInput      int     `json:"-" yaml:"-"`
	ExpandOutput     int     `json:"-" yaml:"-"`
	ExpandElapsedMs  float64 `json:"-" yaml:"-"`
	ExpandMetricsSet bool    `json:"-" yaml:"-"`
	// Runtime ORDER BY sort counts recorded by QueryExecutor (not serialized).
	SortOutput     int     `json:"-" yaml:"-"`
	SortElapsedMs  float64 `json:"-" yaml:"-"`
	SortMetricsSet bool    `json:"-" yaml:"-"`
	// Runtime LIMIT/OFFSET slice counts recorded by QueryExecutor (not serialized).
	LimitOutput     int     `json:"-" yaml:"-"`
	LimitElapsedMs  float64 `json:"-" yaml:"-"`
	LimitMetricsSet bool    `json:"-" yaml:"-"`
	// Runtime RETURN DISTINCT counts recorded by QueryExecutor (not serialized).
	DistinctOutput     int     `json:"-" yaml:"-"`
	DistinctElapsedMs  float64 `json:"-" yaml:"-"`
	DistinctMetricsSet bool    `json:"-" yaml:"-"`
}

// QuerySpec specifies graph query parameters for planning.
type QuerySpec struct {
	StartID            string
	TargetKind         string
	Relation           string
	MaxDepth           int
	FieldFilters       map[string]any
	PushdownPredicates []PushdownPredicate
}

// QueryPlanner constructs optimized physical execution plans from query specs.
type QueryPlanner struct {
	index *GraphIndex
}

// NewQueryPlanner creates a new query planner over a graph index.
func NewQueryPlanner(idx *GraphIndex) *QueryPlanner {
	return &QueryPlanner{index: idx}
}

// Plan generates a physical execution plan applying index seek and predicate pushdown.
func (p *QueryPlanner) Plan(query QuerySpec) (*PhysicalPlan, error) {
	pushedFilters := copyFilters(query.FieldFilters)
	pushedPreds := slices.Clone(query.PushdownPredicates)
	plan := &PhysicalPlan{
		TotalCost:    1,
		PushdownDone: len(pushedFilters) > 0 || len(pushedPreds) > 0,
	}

	switch {
	case query.StartID != "":
		p.planIndexSeek(plan, query, pushedFilters, pushedPreds)
	case query.TargetKind != "":
		p.planKindScan(plan, query, pushedFilters, pushedPreds)
	default:
		return nil, errors.New("query spec must specify StartID or TargetKind")
	}

	return plan, nil
}

func (p *QueryPlanner) planIndexSeek(plan *PhysicalPlan, query QuerySpec, pushedFilters map[string]any, pushedPreds []PushdownPredicate) {
	plan.IndexSeekUsed = true
	seekOp := &PhysicalOperator{
		Type:               OpIndexSeek,
		Predicate:          fmt.Sprintf("id == %q", query.StartID),
		Filters:            pushedFilters,
		PushdownPredicates: pushedPreds,
		CostEstimate:       1,
	}
	if propPred := formatPushdownPredicate(pushedFilters, pushedPreds); propPred != "" {
		seekOp.Predicate = seekOp.Predicate + " AND " + propPred
	}
	attachRelationExpand(plan, seekOp, query.Relation, 1)
}

func (p *QueryPlanner) planKindScan(plan *PhysicalPlan, query QuerySpec, pushedFilters map[string]any, pushedPreds []PushdownPredicate) {
	scanOp := &PhysicalOperator{
		Type:               OpKindScan,
		TargetKind:         query.TargetKind,
		Filters:            pushedFilters,
		PushdownPredicates: pushedPreds,
		Predicate:          formatPushdownPredicate(pushedFilters, pushedPreds),
		CostEstimate:       5,
	}
	attachRelationExpand(plan, scanOp, query.Relation, 5)
}

func attachRelationExpand(plan *PhysicalPlan, child *PhysicalOperator, relation string, baseCost int) {
	if relation == "" {
		plan.Root = child
		plan.TotalCost = baseCost
		return
	}
	plan.Root = &PhysicalOperator{
		Type:         OpEdgeExpand,
		Predicate:    fmt.Sprintf("rel == %q", relation),
		CostEstimate: 2,
		Children:     []*PhysicalOperator{child},
	}
	plan.TotalCost = baseCost + 2
}

// PlanAST compiles a ZPARQL QueryAST into an indexed physical plan.
// Id-bound seed patterns select IndexSeek; kind patterns select KindScan.
// Inline seed property filters and conjunctive WHERE equalities on the seed
// variable are pushed into the KindScan/IndexSeek Filters field.
func (p *QueryPlanner) PlanAST(ast *QueryAST) (*PhysicalPlan, error) {
	if ast == nil {
		return nil, errors.New("query AST must contain at least one path pattern")
	}
	if ast.Unwind != nil && len(ast.Patterns) == 0 {
		return wrapLimit(wrapSort(wrapDistinct(wrapProjection(&PhysicalPlan{
			TotalCost: 1,
			Root: &PhysicalOperator{
				Type:         OpKindScan,
				CostEstimate: 1,
			},
		}, ast.Returns), ast.Returns), ast.OrderBy), ast.Limit, ast.Offset), nil
	}
	if len(ast.Patterns) == 0 {
		return nil, errors.New("query AST must contain at least one path pattern")
	}
	pattern := withPushedSeedFilters(ast.Patterns[0], ast.Where)
	spec, ok := querySpecFromPathPattern(pattern)
	if ok && len(pattern.Nodes) > 0 {
		spec.PushdownPredicates = ExtractPredicatePushdown(ast.Where, pattern.Nodes[0].Variable)
	}
	if !ok {
		// Wildcard / unbound seed: KindScan without kind pushdown (full index walk).
		return wrapLimit(wrapSort(wrapDistinct(wrapProjection(wrapResidualFilter(&PhysicalPlan{
			Root: &PhysicalOperator{
				Type:         OpKindScan,
				CostEstimate: 100,
			},
			TotalCost:    100,
			PushdownDone: false,
		}, ast.Where), ast.Returns), ast.Returns), ast.OrderBy), ast.Limit, ast.Offset), nil
	}
	plan, err := p.Plan(spec)
	if err != nil {
		return nil, err
	}
	return wrapLimit(wrapSort(wrapDistinct(wrapProjection(wrapResidualFilter(plan, ast.Where), ast.Returns), ast.Returns), ast.OrderBy), ast.Limit, ast.Offset), nil
}

const (
	wrapCostEstimate     = 1
	predicateOrderBy     = "ORDER BY"
	predicateReturn      = "RETURN"
	predicateWhereResid  = "WHERE residual"
	predicateLimitOffset = "LIMIT/OFFSET"
	predicateDistinct    = "DISTINCT"
)

func returnsDistinct(returns []ProjectionItem) bool {
	return len(returns) > 0 && returns[0].Distinct
}

// wrapDistinct places a Distinct above Project when RETURN DISTINCT is present.
func wrapDistinct(plan *PhysicalPlan, returns []ProjectionItem) *PhysicalPlan {
	if plan == nil || plan.Root == nil || !returnsDistinct(returns) {
		return plan
	}
	return wrapUnary(plan, OpDistinct, predicateDistinct)
}

// wrapUnary places op above the current plan root and adds wrapCostEstimate.
func wrapUnary(plan *PhysicalPlan, op OperatorType, predicate string) *PhysicalPlan {
	plan.Root = &PhysicalOperator{
		Type:         op,
		Predicate:    predicate,
		CostEstimate: wrapCostEstimate,
		Children:     []*PhysicalOperator{plan.Root},
	}
	plan.TotalCost += wrapCostEstimate
	return plan
}

// wrapLimit places a Limit above Sort/Project/Filter/scan when LIMIT or OFFSET is present.
func wrapLimit(plan *PhysicalPlan, limit, offset int) *PhysicalPlan {
	if plan == nil || plan.Root == nil || (limit <= 0 && offset <= 0) {
		return plan
	}
	return wrapUnary(plan, OpLimit, predicateLimitOffset)
}

// wrapSort places a Sort above Project/Filter/scan when ORDER BY is present.
func wrapSort(plan *PhysicalPlan, orderBy []OrderByItem) *PhysicalPlan {
	if plan == nil || plan.Root == nil || len(orderBy) == 0 {
		return plan
	}
	return wrapUnary(plan, OpSort, predicateOrderBy)
}

// wrapProjection places a Project above residual Filter/scan when RETURN is present.
func wrapProjection(plan *PhysicalPlan, returns []ProjectionItem) *PhysicalPlan {
	if plan == nil || plan.Root == nil || len(returns) == 0 {
		return plan
	}
	return wrapUnary(plan, OpProject, predicateReturn)
}

// wrapResidualFilter places a Filter above the scan/expand tree when residual
// WHERE evaluation still runs after predicate pushdown.
func wrapResidualFilter(plan *PhysicalPlan, where Expr) *PhysicalPlan {
	if plan == nil || plan.Root == nil || where == nil {
		return plan
	}
	return wrapUnary(plan, OpFilter, predicateWhereResid)
}

// PlanScanRoot returns the physical operator under Limit/Sort/Distinct/Project/Filter wrappers.
func PlanScanRoot(plan *PhysicalPlan) *PhysicalOperator {
	if plan == nil || plan.Root == nil {
		return nil
	}
	op := plan.Root
	for op != nil && (op.Type == OpLimit || op.Type == OpSort || op.Type == OpDistinct || op.Type == OpProject || op.Type == OpFilter) && len(op.Children) > 0 && op.Children[0] != nil {
		op = op.Children[0]
	}
	return op
}

func withPushedSeedFilters(pattern PathPattern, where Expr) PathPattern {
	if len(pattern.Nodes) == 0 {
		return pattern
	}
	seed := pattern.Nodes[0]
	pushed := extractPushableEqualities(where, seed.Variable)
	if len(pushed) == 0 && len(seed.Filters) == 0 {
		return pattern
	}
	merged := copyFilters(seed.Filters)
	if merged == nil {
		merged = make(map[string]any, len(pushed))
	}
	for k, v := range pushed {
		if _, exists := merged[k]; !exists {
			merged[k] = v
		}
	}
	out := pattern
	out.Nodes = append([]NodePattern(nil), pattern.Nodes...)
	out.Nodes[0].Filters = merged
	return out
}

func querySpecFromPathPattern(pattern PathPattern) (QuerySpec, bool) {
	if len(pattern.Nodes) == 0 {
		return QuerySpec{}, false
	}
	seed := pattern.Nodes[0]
	filters := copyFilters(seed.Filters)

	var startID string
	if idVal, ok := filters["id"]; ok {
		if s, ok := idVal.(string); ok && s != "" {
			startID = s
			delete(filters, "id")
		}
	}

	var relation string
	var maxDepth int
	if len(pattern.Edges) > 0 {
		relation = hopRelation(pattern.Edges[0].EdgeType)
		maxDepth = pattern.Edges[0].MaxDepth
	}

	if startID != "" {
		return QuerySpec{
			StartID:      startID,
			Relation:     relation,
			MaxDepth:     maxDepth,
			FieldFilters: filters,
		}, true
	}
	if seed.Kind != "" {
		return QuerySpec{
			TargetKind:   seed.Kind,
			Relation:     relation,
			MaxDepth:     maxDepth,
			FieldFilters: filters,
		}, true
	}
	return QuerySpec{}, false
}

func copyFilters(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func formatPushdownPredicate(filters map[string]any, preds []PushdownPredicate) string {
	base := formatFiltersPredicate(filters)
	if len(preds) == 0 {
		return base
	}
	var parts []string
	if base != "" {
		parts = append(parts, base)
	}
	for _, pred := range preds {
		if formatted := formatSinglePushdownPredicate(pred); formatted != "" {
			parts = append(parts, formatted)
		}
	}
	return strings.Join(parts, " AND ")
}

func formatSinglePushdownPredicate(pred PushdownPredicate) string {
	switch pred.Op {
	case OpEndsWith:
		return fmt.Sprintf("%s ENDS WITH %s", pred.Field, formatPredicateValue(pred.Value))
	case OpIsNull:
		return fmt.Sprintf("%s IS NULL", pred.Field)
	case OpBetween:
		return fmt.Sprintf("%s BETWEEN %s AND %s", pred.Field, formatPredicateValue(pred.Low), formatPredicateValue(pred.High))
	default:
		return ""
	}
}

func formatFiltersPredicate(filters map[string]any) string {
	if len(filters) == 0 {
		return ""
	}
	keys := make([]string, 0, len(filters))
	for k := range filters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s == %s", k, formatPredicateValue(filters[k])))
	}
	return strings.Join(parts, " AND ")
}

func formatPredicateValue(v any) string {
	switch t := v.(type) {
	case string:
		return fmt.Sprintf("%q", t)
	case bool:
		return fmt.Sprintf("%t", t)
	case int, int32, int64, float32, float64:
		return fmt.Sprintf("%v", t)
	default:
		return fmt.Sprintf("%q", fmt.Sprint(t))
	}
}

// extractPushableEqualities collects conjunctive equality predicates on seedVar.
// OR / NOT branches are not pushable as KindScan equality Filters.
func extractPushableEqualities(expr Expr, seedVar string) map[string]any {
	if expr == nil || seedVar == "" {
		return nil
	}
	out := make(map[string]any)
	if !collectPushableEqualities(expr, seedVar, out) {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collectPushableEqualities(expr Expr, seedVar string, out map[string]any) bool {
	switch e := expr.(type) {
	case ComparisonExpr:
		if e.Op != OpEq || e.RightRef != nil || e.Property.Variable != seedVar || e.Property.Field == "" {
			return true
		}
		out[e.Property.Field] = e.Value
		return true
	case LogicalExpr:
		op := strings.ToUpper(e.Op)
		if op == "AND" {
			return collectPushableEqualities(e.Left, seedVar, out) &&
				collectPushableEqualities(e.Right, seedVar, out)
		}
		// Disjunctions / XOR over seed equalities are not collapsed into a single filter map.
		if logicalExprTouchesSeed(e, seedVar) {
			return false
		}
		return true
	case NotExpr:
		if exprTouchesSeed(e.Inner, seedVar) {
			return false
		}
		return true
	default:
		return true
	}
}

func logicalExprTouchesSeed(expr LogicalExpr, seedVar string) bool {
	return exprTouchesSeed(expr.Left, seedVar) || exprTouchesSeed(expr.Right, seedVar)
}

func exprTouchesSeed(expr Expr, seedVar string) bool {
	switch e := expr.(type) {
	case ComparisonExpr:
		return e.Property.Variable == seedVar
	case BetweenExpr:
		return e.Property.Variable == seedVar
	case *ListPredicateExpr:
		return e != nil && e.List.Variable == seedVar
	case ListPredicateExpr:
		return e.List.Variable == seedVar
	case LogicalExpr:
		return exprTouchesSeed(e.Left, seedVar) || exprTouchesSeed(e.Right, seedVar)
	case NotExpr:
		return exprTouchesSeed(e.Inner, seedVar)
	default:
		return false
	}
}

// SeedOperator returns the IndexSeek/KindScan leaf that seeds a physical plan.
func SeedOperator(plan *PhysicalPlan) *PhysicalOperator {
	if plan == nil || plan.Root == nil {
		return nil
	}
	op := PlanScanRoot(plan)
	if op == nil {
		return nil
	}
	if op.Type == OpEdgeExpand && len(op.Children) > 0 {
		op = op.Children[0]
	}
	if op.Type == OpIndexSeek || op.Type == OpKindScan {
		return op
	}
	return nil
}

// TraversalResult contains matched nodes and telemetry evidence.
type TraversalResult struct {
	VisitedNodes    []string         `json:"visited_nodes"`
	MatchedEntities []map[string]any `json:"matched_entities"`
	OperationsCount int              `json:"operations_count"`
	MaxDepthReached int              `json:"max_depth_reached"`
	CycleDetected   bool             `json:"cycle_detected"`
}

// TraversalEngine executes cycle-safe graph traversals with bounded complexity.
type TraversalEngine struct {
	index *GraphIndex
}

// NewTraversalEngine creates a traversal engine.
func NewTraversalEngine(idx *GraphIndex) *TraversalEngine {
	return &TraversalEngine{index: idx}
}

// Traverse performs a depth-bounded, cycle-safe graph traversal starting at startNodeID.
func (e *TraversalEngine) Traverse(ctx context.Context, startNodeID, relation string, maxDepth int) (*TraversalResult, error) {
	if maxDepth <= 0 {
		maxDepth = DefaultTraversalMaxDepth
	}
	if maxDepth > AbsoluteTraversalMaxDepth {
		return nil, fmt.Errorf("%w: requested depth %d exceeds absolute maximum %d",
			ErrCyclicRecursionExceeded, maxDepth, AbsoluteTraversalMaxDepth)
	}

	startNode, exists := e.index.GetNode(startNodeID)
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrNodeNotFound, startNodeID)
	}

	res := &TraversalResult{
		VisitedNodes:    make([]string, 0),
		MatchedEntities: make([]map[string]any, 0),
		OperationsCount: 1, // Start node lookup
	}

	res.VisitedNodes = append(res.VisitedNodes, startNodeID)
	res.MatchedEntities = append(res.MatchedEntities, startNode)

	visitedGlobal := make(map[string]bool)
	visitedGlobal[startNodeID] = true

	// Path set for cycle detection along current branch
	currentPath := make(map[string]bool)
	currentPath[startNodeID] = true

	err := e.dfs(ctx, startNodeID, relation, 1, maxDepth, currentPath, visitedGlobal, res)
	if err != nil {
		return nil, err
	}

	return res, nil
}

func (e *TraversalEngine) dfs(
	ctx context.Context,
	currID string,
	relation string,
	currentDepth int,
	maxDepth int,
	currentPath map[string]bool,
	visitedGlobal map[string]bool,
	res *TraversalResult,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if currentDepth > res.MaxDepthReached {
		res.MaxDepthReached = currentDepth
	}

	// Fail-closed depth bound check
	if currentDepth > maxDepth {
		return fmt.Errorf("%w: exceeded depth %d at node %s", ErrCyclicRecursionExceeded, maxDepth, currID)
	}

	// Out edges lookup via index is O(1)
	outIDs := e.index.GetOutEdges(currID, relation)
	res.OperationsCount++ // Edge expand operation

	for _, nextID := range outIDs {
		res.OperationsCount++ // Node lookup operation

		// Cycle detection along current traversal branch
		if currentPath[nextID] {
			res.CycleDetected = true
			// Cycle safely recognized; skip re-traversing into cycle
			continue
		}

		// Avoid duplicate processing if already visited globally in DAG
		if visitedGlobal[nextID] {
			continue
		}

		visitedGlobal[nextID] = true
		currentPath[nextID] = true
		res.VisitedNodes = append(res.VisitedNodes, nextID)

		if nextNode, ok := e.index.GetNode(nextID); ok {
			res.MatchedEntities = append(res.MatchedEntities, nextNode)
		}

		err := e.dfs(ctx, nextID, relation, currentDepth+1, maxDepth, currentPath, visitedGlobal, res)
		delete(currentPath, nextID) // backtrack branch

		if err != nil {
			return err
		}
	}

	return nil
}
