package traversal

import (
	"slices"
	"strings"
)

// ExtractEqualityPushdown collects seed-variable equality predicates suitable for
// KindScan/IndexSeek Filters. Non-equality, malformed, or off-seed predicates are
// ignored (fail closed) so residual WHERE evaluation remains the sole enforcement path.
func ExtractEqualityPushdown(where Expr, seedVar string) map[string]any {
	if where == nil || seedVar == "" {
		return nil
	}
	out := make(map[string]any)
	collectEqualityPushdown(where, seedVar, out)
	if len(out) == 0 {
		return nil
	}
	return out
}

func collectEqualityPushdown(expr Expr, seedVar string, out map[string]any) {
	switch x := expr.(type) {
	case ComparisonExpr:
		if x.Op != OpEq || x.RightRef != nil {
			return
		}
		if x.Property.Variable != seedVar || x.Property.Field == "" {
			return
		}
		if _, exists := out[x.Property.Field]; !exists {
			out[x.Property.Field] = x.Value
		}
	case LogicalExpr:
		if !strings.EqualFold(x.Op, "AND") {
			// OR / unknown logical ops are not safely pushable as conjunctive seed filters.
			return
		}
		collectEqualityPushdown(x.Left, seedVar, out)
		collectEqualityPushdown(x.Right, seedVar, out)
	case NotExpr, ExistsExpr:
		// Negation and EXISTS are never pushed into scan/seek seeds.
		return
	default:
		return
	}
}

// NodeMatchesPushdownFilters reports whether node fields satisfy equality Filters.
func NodeMatchesPushdownFilters(node map[string]any, filters map[string]any) bool {
	if len(filters) == 0 {
		return true
	}
	if node == nil {
		return false
	}
	for k, expected := range filters {
		if k == "" {
			return false
		}
		actual, ok := node[k]
		if !ok || actual == nil || expected == nil || !valuesEqual(actual, expected) {
			return false
		}
	}
	return true
}

// PushdownPredicate represents an indexable non-equality seed-variable predicate
// pushed into KindScan or IndexSeek (ENDS WITH, IS NULL, BETWEEN).
type PushdownPredicate struct {
	Field string       `json:"field" yaml:"field"`
	Op    ComparisonOp `json:"op" yaml:"op"`
	Value any          `json:"value,omitempty" yaml:"value,omitempty"`
	Low   any          `json:"low,omitempty" yaml:"low,omitempty"`
	High  any          `json:"high,omitempty" yaml:"high,omitempty"`
}

// ExtractPredicatePushdown collects conjunctive indexable predicates
// (ENDS WITH, IS NULL, BETWEEN) on seedVar for KindScan/IndexSeek pushdown.
// Disjunctions, negations, scalar-wrapped LHS, and unbound right-hand refs
// fail closed so residual WHERE remains the enforcement path.
func ExtractPredicatePushdown(where Expr, seedVar string) []PushdownPredicate {
	if where == nil || seedVar == "" {
		return nil
	}
	var out []PushdownPredicate
	if !collectPredicatePushdown(where, seedVar, &out) {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collectPredicatePushdown(expr Expr, seedVar string, out *[]PushdownPredicate) bool {
	switch x := expr.(type) {
	case ComparisonExpr:
		if p, ok := pushdownFromComparison(x, seedVar); ok {
			*out = append(*out, p)
		}
		return true
	case BetweenExpr:
		if p, ok := pushdownFromBetween(x, seedVar); ok {
			*out = append(*out, p)
		}
		return true
	case LogicalExpr:
		if strings.EqualFold(x.Op, "AND") {
			return collectPredicatePushdown(x.Left, seedVar, out) &&
				collectPredicatePushdown(x.Right, seedVar, out)
		}
		return !logicalExprTouchesSeed(x, seedVar)
	case NotExpr:
		return !exprTouchesSeed(x.Inner, seedVar)
	default:
		return true
	}
}

func pushdownFromComparison(x ComparisonExpr, seedVar string) (PushdownPredicate, bool) {
	if x.Scalar != nil || x.RightRef != nil || x.Property.Variable != seedVar || x.Property.Field == "" {
		return PushdownPredicate{}, false
	}
	switch x.Op {
	case OpEndsWith:
		if _, ok := x.Value.(string); !ok {
			return PushdownPredicate{}, false
		}
		return PushdownPredicate{Field: x.Property.Field, Op: OpEndsWith, Value: x.Value}, true
	case OpIsNull:
		return PushdownPredicate{Field: x.Property.Field, Op: OpIsNull}, true
	default:
		return PushdownPredicate{}, false
	}
}

func pushdownFromBetween(x BetweenExpr, seedVar string) (PushdownPredicate, bool) {
	if x.Negated || x.Scalar != nil || x.LowRef != nil || x.HighRef != nil {
		return PushdownPredicate{}, false
	}
	if x.Property.Variable != seedVar || x.Property.Field == "" || x.Low == nil || x.High == nil {
		return PushdownPredicate{}, false
	}
	return PushdownPredicate{
		Field: x.Property.Field,
		Op:    OpBetween,
		Low:   x.Low,
		High:  x.High,
	}, true
}

// NodeMatchesPushdownPredicates reports whether node fields satisfy pushed
// non-equality predicates.
func NodeMatchesPushdownPredicates(node map[string]any, preds []PushdownPredicate) bool {
	if len(preds) == 0 {
		return true
	}
	if node == nil {
		return false
	}
	for _, p := range preds {
		if !nodeMatchesSinglePushdownPredicate(node, p) {
			return false
		}
	}
	return true
}

func nodeMatchesSinglePushdownPredicate(node map[string]any, p PushdownPredicate) bool {
	if p.Field == "" {
		return false
	}
	actual := node[p.Field]
	switch p.Op {
	case OpEndsWith:
		expected, ok := p.Value.(string)
		if !ok || actual == nil {
			return false
		}
		s, isStr := actual.(string)
		if !isStr {
			// Defer non-string type error to residual WHERE evaluation.
			return true
		}
		return strings.HasSuffix(s, expected)
	case OpIsNull:
		return actual == nil
	case OpBetween:
		if actual == nil {
			return false
		}
		return orderingTruth(actual, OpGte, p.Low) == truthTrue &&
			orderingTruth(actual, OpLte, p.High) == truthTrue
	default:
		return false
	}
}

// ApplyPushdownPredicates retains candidate IDs whose indexed nodes satisfy preds.
func ApplyPushdownPredicates(idx *GraphIndex, candidateIDs []string, preds []PushdownPredicate) []string {
	if len(candidateIDs) == 0 {
		return nil
	}
	if len(preds) == 0 {
		return slices.Clone(candidateIDs)
	}
	if idx == nil {
		return nil
	}
	var matched []string
	for _, id := range candidateIDs {
		node, ok := idx.GetNode(id)
		if !ok {
			continue
		}
		if NodeMatchesPushdownPredicates(node, preds) {
			matched = append(matched, id)
		}
	}
	return matched
}

// ApplyPushdownFilters retains candidate IDs whose indexed nodes satisfy Filters.
// Used by KindScan/IndexSeek seed materialization so rejected nodes never advance.
func ApplyPushdownFilters(idx *GraphIndex, candidateIDs []string, filters map[string]any) []string {
	if len(candidateIDs) == 0 {
		return nil
	}
	if len(filters) == 0 {
		return slices.Clone(candidateIDs)
	}
	if idx == nil {
		return nil
	}
	var matched []string
	for _, id := range candidateIDs {
		node, ok := idx.GetNode(id)
		if !ok {
			continue
		}
		if NodeMatchesPushdownFilters(node, filters) {
			matched = append(matched, id)
		}
	}
	return matched
}
