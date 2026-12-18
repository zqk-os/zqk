package traversal

import (
	"maps"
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
		if x.Op != OpEq {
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

// cloneFilters returns a shallow copy of equality filter maps for physical ops.
func cloneFilters(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := maps.Clone(in)
	delete(out, "")
	if len(out) == 0 {
		return nil
	}
	return out
}

// SeedOperator returns the IndexSeek/KindScan leaf that carries pushed Filters.
func SeedOperator(plan *PhysicalPlan) *PhysicalOperator {
	if plan == nil || plan.Root == nil {
		return nil
	}
	op := plan.Root
	for op != nil {
		switch op.Type {
		case OpIndexSeek, OpKindScan:
			return op
		}
		if len(op.Children) == 0 {
			return nil
		}
		op = op.Children[0]
	}
	return nil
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
		if !ok || !valuesEqual(actual, expected) {
			return false
		}
	}
	return true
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

func mergeFilters(base, extra map[string]any) map[string]any {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := maps.Clone(base)
	if out == nil {
		out = make(map[string]any)
	}
	delete(out, "")
	for k, v := range extra {
		if k == "" {
			continue
		}
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
