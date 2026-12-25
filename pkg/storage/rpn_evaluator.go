package storage

import (
	"fmt"
	"strconv"
	"strings"
)

// RPNEvaluator evaluates Reverse Polish Notation expressions against a set of fields/tags.
type RPNEvaluator struct {
	expr string
}

// NewRPNEvaluator creates a new RPN evaluator.
func NewRPNEvaluator(expr string) *RPNEvaluator {
	return &RPNEvaluator{expr: expr}
}

// Evaluate evaluates the RPN expression against the given point.
func (e *RPNEvaluator) Evaluate(pt TSDBPoint) (bool, error) {
	if e.expr == "" {
		return true, nil // Empty expression matches everything
	}

	tokens := strings.Fields(e.expr)
	var stack []float64

	for _, token := range tokens {
		if isRPNOperator(token) {
			if len(stack) < 2 {
				return false, fmt.Errorf("invalid expression: not enough operands for %s", token)
			}
			b := stack[len(stack)-1]
			a := stack[len(stack)-2]
			stack = stack[:len(stack)-2]
			res, err := evalRPNOperator(token, a, b)
			if err != nil {
				return false, err
			}
			stack = append(stack, res)
			continue
		}

		if val, err := strconv.ParseFloat(token, 64); err == nil {
			stack = append(stack, val)
			continue
		}
		val, err := resolveRPNVar(pt, token)
		if err != nil {
			return false, err
		}
		stack = append(stack, val)
	}

	if len(stack) != 1 {
		return false, fmt.Errorf("invalid expression: stack has %d items left", len(stack))
	}
	return stack[0] != 0, nil
}

func resolveRPNVar(pt TSDBPoint, name string) (float64, error) {
	if val, ok := pt.Fields[name]; ok {
		switch v := val.(type) {
		case float64:
			return v, nil
		case int:
			return float64(v), nil
		case string:
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return f, nil
			}
			return 0, fmt.Errorf("field %s is a string but not numeric", name)
		}
	}
	if val, ok := pt.Tags[name]; ok {
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			return f, nil
		}
		return 0, fmt.Errorf("tag %s is a string but not numeric", name)
	}
	return 0, fmt.Errorf("variable %s not found", name)
}

func isRPNOperator(token string) bool {
	switch token {
	case "+", "-", "*", "/", ">", "<", "==", ">=", "<=":
		return true
	default:
		return false
	}
}

func evalRPNOperator(token string, a, b float64) (float64, error) {
	switch token {
	case "+":
		return a + b, nil
	case "-":
		return a - b, nil
	case "*":
		return a * b, nil
	case "/":
		if b == 0 {
			return 0, fmt.Errorf("division by zero")
		}
		return a / b, nil
	case ">":
		return boolToRPNFloat(a > b), nil
	case "<":
		return boolToRPNFloat(a < b), nil
	case "==":
		return boolToRPNFloat(a == b), nil
	case ">=":
		return boolToRPNFloat(a >= b), nil
	case "<=":
		return boolToRPNFloat(a <= b), nil
	default:
		return 0, fmt.Errorf("unknown operator %s", token)
	}
}

func boolToRPNFloat(v bool) float64 {
	if v {
		return 1
	}
	return 0
}
