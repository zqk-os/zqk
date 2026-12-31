package traversal

import (
	"fmt"
	"maps"
)

// validateWhereReferences rejects WHERE comparisons whose right-hand variable
// was never introduced by a MATCH or OPTIONAL MATCH pattern in the same query arm.
func validateWhereReferences(ast *QueryAST) error {
	if ast == nil || ast.Where == nil {
		return nil
	}
	bound := declaredPatternVariables(ast)
	return validateExprReferences(ast.Where, bound)
}

func declaredPatternVariables(ast *QueryAST) map[string]bool {
	bound := make(map[string]bool)
	patterns := make([]PathPattern, 0)
	patterns = append(patterns, ast.Patterns...)
	patterns = append(patterns, ast.OptionalPatterns...)
	for _, pattern := range patterns {
		for _, node := range pattern.Nodes {
			if node.Variable != "" {
				bound[node.Variable] = true
			}
		}
		for _, edge := range pattern.Edges {
			if edge.Variable != "" {
				bound[edge.Variable] = true
			}
		}
	}
	return bound
}

func validateExprReferences(expr Expr, bound map[string]bool) error {
	switch x := expr.(type) {
	case ComparisonExpr:
		if x.RightRef != nil && !bound[x.RightRef.Variable] {
			return fmt.Errorf("%s: variable %q on the right-hand side of WHERE was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, x.RightRef.Variable)
		}
		if x.Scalar != nil {
			return validateScalarArgReferences(x.Scalar.Arg, bound)
		}
	case BetweenExpr:
		if x.LowRef != nil && !bound[x.LowRef.Variable] {
			return fmt.Errorf("%s: variable %q on the right-hand side of WHERE was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, x.LowRef.Variable)
		}
		if x.HighRef != nil && !bound[x.HighRef.Variable] {
			return fmt.Errorf("%s: variable %q on the right-hand side of WHERE was never bound in MATCH",
				ErrCodeZPARQLUndefinedProjection, x.HighRef.Variable)
		}
		if x.Scalar != nil {
			return validateScalarArgReferences(x.Scalar.Arg, bound)
		}
	case *ListPredicateExpr:
		if x != nil {
			return validateListPredicateReferences(x, bound)
		}
	case ListPredicateExpr:
		return validateListPredicateReferences(&x, bound)
	case LogicalExpr:
		if err := validateExprReferences(x.Left, bound); err != nil {
			return err
		}
		return validateExprReferences(x.Right, bound)
	case NotExpr:
		return validateExprReferences(x.Inner, bound)
	}
	return nil
}

func validateScalarArgReferences(arg ScalarFuncArg, bound map[string]bool) error {
	if arg.Nested != nil {
		return validateScalarArgReferences(arg.Nested.Arg, bound)
	}
	if !arg.IsLiteral && arg.Variable != "" && !bound[arg.Variable] {
		return fmt.Errorf("%s: variable %q in WHERE was never bound in MATCH",
			ErrCodeZPARQLUndefinedProjection, arg.Variable)
	}
	return nil
}

func validateListPredicateReferences(lp *ListPredicateExpr, bound map[string]bool) error {
	if err := validateScalarArgReferences(lp.List, bound); err != nil {
		return err
	}
	innerBound := maps.Clone(bound)
	if innerBound == nil {
		innerBound = make(map[string]bool)
	}
	innerBound[lp.Variable] = true
	return validateExprReferences(lp.Where, innerBound)
}

// resolveRightHandReference returns the value named by a WHERE right-hand reference.
// A bare variable resolves to the identifier of the node bound to that variable.
// The boolean is false when the referenced variable has no binding in this row.
func (e *QueryExecutor) resolveRightHandReference(bindings map[string]string, ref PropertyRef) (any, bool) {
	nodeID, ok := bindings[ref.Variable]
	if !ok || nodeID == "" {
		return nil, false
	}
	if ref.Field == "" {
		return nodeID, true
	}
	node, ok := e.index.GetNode(nodeID)
	if !ok {
		return nil, false
	}
	return node[ref.Field], true
}
