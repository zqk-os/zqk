package traversal

import "strings"

// IDLookup describes a query whose only node is constrained to one object ID
// and that does not follow relationships or inspect other nodes.
type IDLookup struct {
	ID   string
	Kind string
}

// SingleIDLookup reports whether ast is a lookup of one object by ID. Queries
// that traverse edges, match additional patterns, combine alternatives with
// UNION, or use OR, NOT, or EXISTS need other objects and are not single-ID
// lookups.
func SingleIDLookup(ast *QueryAST) (IDLookup, bool) {
	if ast == nil || len(ast.Union) > 0 || len(ast.OptionalPatterns) > 0 || ast.Unwind != nil {
		return IDLookup{}, false
	}
	if len(ast.Patterns) != 1 {
		return IDLookup{}, false
	}
	pattern := ast.Patterns[0]
	if len(pattern.Edges) > 0 || len(pattern.Nodes) != 1 {
		return IDLookup{}, false
	}
	node := pattern.Nodes[0]
	if exprNeedsOtherNodes(ast.Where) {
		return IDLookup{}, false
	}

	id := ""
	if raw, ok := node.Filters[idFieldName]; ok {
		value, ok := raw.(string)
		if !ok || value == "" {
			return IDLookup{}, false
		}
		id = value
	}
	if whereID, found, ok := conjunctiveID(ast.Where, node.Variable); !ok {
		return IDLookup{}, false
	} else if found {
		if id != "" && id != whereID {
			return IDLookup{}, false
		}
		id = whereID
	}
	if id == "" {
		return IDLookup{}, false
	}
	return IDLookup{ID: id, Kind: node.Kind}, true
}

const idFieldName = "id"

func exprNeedsOtherNodes(expr Expr) bool {
	switch e := expr.(type) {
	case nil:
		return false
	case ExistsExpr:
		return true
	case *ExistsExpr:
		return e != nil
	case LogicalExpr:
		return exprNeedsOtherNodes(e.Left) || exprNeedsOtherNodes(e.Right)
	case *LogicalExpr:
		return e != nil && exprNeedsOtherNodes(*e)
	case NotExpr:
		return exprNeedsOtherNodes(e.Inner)
	case *NotExpr:
		return e != nil && exprNeedsOtherNodes(*e)
	case ComparisonExpr:
		return e.RightRef != nil
	case *ComparisonExpr:
		return e != nil && e.RightRef != nil
	case BetweenExpr:
		return e.LowRef != nil || e.HighRef != nil
	case *BetweenExpr:
		return e != nil && (e.LowRef != nil || e.HighRef != nil)
	case ListPredicateExpr:
		return true
	case *ListPredicateExpr:
		return e != nil
	}
	return false
}

// conjunctiveID finds an equality on the node's id that every matching row
// must satisfy. ok is false when an id predicate appears under OR or NOT,
// because rows with other IDs can then match.
func conjunctiveID(expr Expr, variable string) (id string, found bool, ok bool) {
	switch e := expr.(type) {
	case nil:
		return "", false, true
	case ComparisonExpr:
		return comparisonID(e, variable)
	case *ComparisonExpr:
		if e == nil {
			return "", false, true
		}
		return comparisonID(*e, variable)
	case LogicalExpr:
		if strings.EqualFold(e.Op, "AND") {
			leftID, leftFound, leftOK := conjunctiveID(e.Left, variable)
			rightID, rightFound, rightOK := conjunctiveID(e.Right, variable)
			if !leftOK || !rightOK {
				return "", false, false
			}
			if leftFound && rightFound && leftID != rightID {
				return leftID, true, true
			}
			if leftFound {
				return leftID, true, true
			}
			return rightID, rightFound, true
		}
		if containsIDPredicate(e.Left, variable) || containsIDPredicate(e.Right, variable) {
			return "", false, false
		}
		return "", false, true
	case *LogicalExpr:
		if e == nil {
			return "", false, true
		}
		return conjunctiveID(*e, variable)
	case NotExpr:
		if containsIDPredicate(e.Inner, variable) {
			return "", false, false
		}
		return "", false, true
	case *NotExpr:
		if e == nil {
			return "", false, true
		}
		return conjunctiveID(*e, variable)
	}
	return "", false, true
}

func comparisonID(e ComparisonExpr, variable string) (string, bool, bool) {
	if !strings.EqualFold(e.Property.Field, idFieldName) {
		return "", false, true
	}
	if e.Property.Variable != variable || e.RightRef != nil {
		return "", false, false
	}
	if e.Op != OpEq {
		if e.Op == OpIn {
			return "", false, false
		}
		return "", false, true
	}
	value, ok := e.Value.(string)
	if !ok || value == "" {
		return "", false, false
	}
	return value, true, true
}

func containsIDPredicate(expr Expr, variable string) bool {
	switch e := expr.(type) {
	case ComparisonExpr:
		return strings.EqualFold(e.Property.Field, idFieldName) && e.Property.Variable == variable
	case *ComparisonExpr:
		return e != nil && containsIDPredicate(*e, variable)
	case BetweenExpr:
		return strings.EqualFold(e.Property.Field, idFieldName) && e.Property.Variable == variable
	case *BetweenExpr:
		return e != nil && containsIDPredicate(*e, variable)
	case LogicalExpr:
		return containsIDPredicate(e.Left, variable) || containsIDPredicate(e.Right, variable)
	case *LogicalExpr:
		return e != nil && containsIDPredicate(*e, variable)
	case NotExpr:
		return containsIDPredicate(e.Inner, variable)
	case *NotExpr:
		return e != nil && containsIDPredicate(*e, variable)
	}
	return false
}
