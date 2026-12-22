package qa

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

// Violation represents a specific non-compliant code pattern.
type Violation struct {
	Pos      token.Position
	Type     string
	Message  string
	Severity string
}

// ASTAuditor performs structural analysis of Go code.
type ASTAuditor struct {
	fset *token.FileSet
}

func NewASTAuditor() *ASTAuditor {
	return &ASTAuditor{
		fset: token.NewFileSet(),
	}
}

// AuditFile scans a single file for non-compliant patterns.
func (a *ASTAuditor) AuditFile(path string) ([]Violation, error) {
	return a.AuditSource(path, nil)
}

// AuditSource scans Go source for non-compliant patterns. When src is nil the
// file at path is read; otherwise src ([]byte or string) is parsed and path is
// used only for position reporting.
func (a *ASTAuditor) AuditSource(path string, src any) ([]Violation, error) {
	node, err := parser.ParseFile(a.fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	violations, callables := a.collectNodeViolations(node)

	// Rule: Structural statement-sequence and function-body duplication checking across functions and closures.
	violations = append(violations, a.auditStructuralDuplication(callables)...)

	// Rule: Duplication and drift risk from repeated individual checks against package-level map keys.
	violations = append(violations, a.auditMapKeyReferenceDrift(node)...)

	return violations, nil
}

func (a *ASTAuditor) collectNodeViolations(node *ast.File) ([]Violation, []CallableBlock) {
	var violations []Violation
	var callables []CallableBlock
	var currentFunc string
	nonErrorFuncs := collectNonErrorFuncs(node)

	ast.Inspect(node, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GenDecl:
			vs, descend := a.auditGenDecl(x)
			violations = append(violations, vs...)
			return descend
		case *ast.Ident:
			if strings.HasPrefix(x.Name, "ConstMagic") {
				violations = append(violations, Violation{
					Pos:      a.fset.Position(x.Pos()),
					Type:     "code_quality_debt",
					Message:  fmt.Sprintf("Reference to synthetic pseudo-constant %q violates readability governance (TDE-F-CQ-002)", x.Name),
					Severity: "error",
				})
			}
		case *ast.GoStmt:
			violations = append(violations, a.auditGoroutine(x)...)
		case *ast.CallExpr:
			violations = append(violations, a.auditServiceInstantiation(x)...)
			violations = append(violations, a.auditFmtPrintAntiPattern(x)...)
			violations = append(violations, a.auditNewObjectInLoopAntiPattern(x)...)
		case *ast.AssignStmt:
			violations = append(violations, a.auditSwallowedErrors(x, nonErrorFuncs)...)
		case *ast.BasicLit:
			violations = append(violations, a.auditHardcodedValues(x)...)
		case *ast.FuncDecl:
			currentFunc = x.Name.Name
			if x.Body != nil {
				callables = append(callables, CallableBlock{
					Name: x.Name.Name,
					Pos:  a.fset.Position(x.Pos()),
					Body: x.Body,
				})
			}
			violations = append(violations, a.auditInterfaceUsage(x)...)
			violations = append(violations, a.auditFunctionComplexity(x)...)
		case *ast.FuncLit:
			if x.Body != nil {
				closureName := fmt.Sprintf("closure at L%d", a.fset.Position(x.Pos()).Line)
				if currentFunc != "" {
					closureName = fmt.Sprintf("closure in %s at L%d", currentFunc, a.fset.Position(x.Pos()).Line)
				}
				callables = append(callables, CallableBlock{
					Name: closureName,
					Pos:  a.fset.Position(x.Pos()),
					Body: x.Body,
				})
			}
		case *ast.IfStmt:
			violations = append(violations, a.auditMapExtractionAntiPattern(x)...)
			violations = append(violations, a.auditConditionalChain(x)...)
		}
		return true
	})

	return violations, callables
}

func (a *ASTAuditor) auditGenDecl(x *ast.GenDecl) ([]Violation, bool) {
	if x.Tok == token.CONST {
		var out []Violation
		for _, spec := range x.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, name := range vs.Names {
				if strings.HasPrefix(name.Name, "ConstMagic") {
					out = append(out, Violation{
						Pos:      a.fset.Position(name.Pos()),
						Type:     "code_quality_debt",
						Message:  fmt.Sprintf("Synthetic pseudo-constant %q violates readability governance (TDE-F-CQ-002)", name.Name),
						Severity: "error",
					})
				}
			}
		}
		return out, false
	}
	// Rule: Ignore declarations (var, type, import). We only audit usage in functions.
	if x.Tok == token.VAR || x.Tok == token.TYPE || x.Tok == token.IMPORT {
		return nil, false
	}
	return nil, true
}

// auditNewObjectInLoopAntiPattern flags repeated instantiation of heavy objects (like generators).
func (a *ASTAuditor) auditNewObjectInLoopAntiPattern(call *ast.CallExpr) []Violation {
	if fun, ok := call.Fun.(*ast.SelectorExpr); ok {
		name := fun.Sel.Name
		if strings.HasPrefix(name, "Get") && strings.HasSuffix(name, "Generator") {
			return []Violation{{
				Pos:      a.fset.Position(call.Pos()),
				Type:     "performance_anti_pattern",
				Message:  fmt.Sprintf("Anti-pattern detected: Instantiating heavy object '%s' on every call. Use a shared instance, cache, or singleton to prevent memory churn and DDOS conditions (e.g. CAS file lock collisions).", name),
				Severity: "high",
			}}
		}
	}
	return nil
}

func (a *ASTAuditor) auditConditionalChain(stmt *ast.IfStmt) []Violation {
	chainLen := 1
	curr := stmt
	for curr.Else != nil {
		if next, ok := curr.Else.(*ast.IfStmt); ok {
			chainLen++
			curr = next
		} else {
			// Final 'else' block
			chainLen++
			break
		}
	}

	if chainLen > 2 {
		return []Violation{{
			Pos:      a.fset.Position(stmt.Pos()),
			Type:     "abstraction_violation",
			Message:  fmt.Sprintf("Long conditional chain detected (%d branches). Abstract into a fluent, declarative utility like 'pkg/when.When' or 'pkg/when.Result[T]()'.", chainLen),
			Severity: "medium",
		}}
	}
	return nil
}

func (a *ASTAuditor) auditInterfaceUsage(fn *ast.FuncDecl) []Violation {
	var violations []Violation
	if fn.Type.Params == nil {
		return nil
	}

	for _, field := range fn.Type.Params.List {
		// Check for pointer to a struct from another package (e.g. *storage.FileObjectStorage)
		// This is a sign of high coupling.
		if star, ok := field.Type.(*ast.StarExpr); ok {
			if sel, ok := star.X.(*ast.SelectorExpr); ok {
				name := sel.Sel.Name
				if strings.Contains(name, "Storage") || strings.Contains(name, "Manager") || strings.Contains(name, "Provider") {
					paramName := "_"
					if len(field.Names) > 0 && field.Names[0] != nil {
						paramName = field.Names[0].Name
					}
					violations = append(violations, Violation{
						Pos:      a.fset.Position(field.Pos()),
						Type:     "abstraction_violation",
						Message:  fmt.Sprintf("Parameter '%s' uses concrete type '*%s.%s'. Prefer interface types for better decoupling and testability.", paramName, sel.X, name),
						Severity: "medium",
					})
				}
			}
		}
	}
	return violations
}

func (a *ASTAuditor) auditHardcodedValues(lit *ast.BasicLit) []Violation {
	// Only check strings for now (magic strings are the primary offender)
	if lit.Kind == token.STRING && len(lit.Value) > 15 {
		// Heuristic: Ignore imports.
		// In a real auditor, we would check the parent node type.
		// For this implementation, we'll check if it looks like a path or a common non-magic string.
		val := strings.Trim(lit.Value, "\"")
		if strings.Contains(val, "/") || strings.HasPrefix(val, "github.com") || strings.HasPrefix(lit.Value, "`") {
			return nil
		}

		return []Violation{{
			Pos:      a.fset.Position(lit.Pos()),
			Type:     "dry_violation",
			Message:  fmt.Sprintf("Potential magic string '%s'. Extract to a named constant if used more than once.", val),
			Severity: "low",
		}}
	}
	return nil
}

func (a *ASTAuditor) auditFunctionComplexity(fn *ast.FuncDecl) []Violation {
	// Simple metric: Line count as a proxy for complexity.
	start := a.fset.Position(fn.Pos()).Line
	end := a.fset.Position(fn.End()).Line
	lineCount := end - start

	if lineCount > 100 {
		return []Violation{{
			Pos:      a.fset.Position(fn.Pos()),
			Type:     "abstraction_violation",
			Message:  fmt.Sprintf("Function '%s' is too long (%d lines). Break down into smaller, well-abstracted components.", fn.Name.Name, lineCount),
			Severity: "medium",
		}}
	}
	return nil
}

func (a *ASTAuditor) auditGoroutine(stmt *ast.GoStmt) []Violation {
	// Simple check: does the function call have a context.Context argument?
	// This is a heuristic; more advanced analysis would trace the func signature.
	hasCtx := false
	for _, arg := range stmt.Call.Args {
		if ident, ok := arg.(*ast.Ident); ok {
			if strings.Contains(strings.ToLower(ident.Name), "ctx") {
				hasCtx = true
				break
			}
		}
	}

	if !hasCtx {
		return []Violation{{
			Pos:      a.fset.Position(stmt.Pos()),
			Type:     "concurrency_violation",
			Message:  "Unmanaged goroutine detected: background tasks must propagate context.Context.",
			Severity: "high",
		}}
	}
	return nil
}

func (a *ASTAuditor) auditServiceInstantiation(call *ast.CallExpr) []Violation {
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		// Example: orchestration.NewManager(...) or storage.NewFileObjectStorage(...)
		// Flag if called outside of bootstrap/test packages.
		name := sel.Sel.Name
		if strings.HasPrefix(name, "New") && (strings.Contains(name, "Manager") || strings.Contains(name, "Storage")) {
			return []Violation{{
				Pos:      a.fset.Position(call.Pos()),
				Type:     "di_violation",
				Message:  fmt.Sprintf("Direct instantiation of %s detected. Use OrchestratorRegistry or specialized DI providers.", name),
				Severity: "medium",
			}}
		}
	}
	return nil
}

var provablyNonErrorBuiltins = map[string]struct{}{
	"bool":       {},
	"string":     {},
	"int":        {},
	"int8":       {},
	"int16":      {},
	"int32":      {},
	"int64":      {},
	"uint":       {},
	"uint8":      {},
	"uint16":     {},
	"uint32":     {},
	"uint64":     {},
	"uintptr":    {},
	"byte":       {},
	"rune":       {},
	"float32":    {},
	"float64":    {},
	"complex64":  {},
	"complex128": {},
}

func collectNonErrorFuncs(node *ast.File) map[string]bool {
	nonErrorFuncs := make(map[string]bool)
	if node == nil {
		return nonErrorFuncs
	}
	for _, decl := range node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name == nil || fn.Type == nil || fn.Type.Results == nil {
			continue
		}
		results := fn.Type.Results.List
		if len(results) == 0 {
			continue
		}
		lastResult := results[len(results)-1]
		if isProvablyNonErrorType(lastResult.Type) {
			nonErrorFuncs[fn.Name.Name] = true
		}
	}
	return nonErrorFuncs
}

func isProvablyNonErrorType(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.Ident:
		_, ok := provablyNonErrorBuiltins[t.Name]
		return ok
	case *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.StructType:
		return true
	default:
		return false
	}
}

func (a *ASTAuditor) auditSwallowedErrors(stmt *ast.AssignStmt, nonErrorFuncs map[string]bool) []Violation {
	if len(stmt.Lhs) == 0 || len(stmt.Rhs) == 0 {
		return nil
	}

	// Check if the LAST identifier in the assignment is '_'
	// In Go, the error is typically the last return value.
	lastLhs := stmt.Lhs[len(stmt.Lhs)-1]
	ident, ok := lastLhs.(*ast.Ident)
	if !ok || ident.Name != "_" {
		return nil
	}

	// Verify the RHS corresponding to the blank LHS is a function call.
	call, ok := stmt.Rhs[len(stmt.Rhs)-1].(*ast.CallExpr)
	if !ok {
		return nil
	}
	if fnIdent, ok := call.Fun.(*ast.Ident); ok && nonErrorFuncs[fnIdent.Name] {
		return nil
	}

	return []Violation{{
		Pos:      a.fset.Position(stmt.Pos()),
		Type:     "error_handling_debt",
		Message:  "Potential swallowed error: the last return value is assigned to the blank identifier.",
		Severity: "medium",
	}}
}
