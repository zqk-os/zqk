package traversal

import "fmt"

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
