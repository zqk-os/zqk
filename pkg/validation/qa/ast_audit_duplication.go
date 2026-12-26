package qa

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	minStatementsForFullBodyDuplication = 3
	minStatementsForSequenceDuplication = 4
	ViolationTypeDuplication            = "duplication_anti_pattern"
)

// CallableBlock represents a function declaration or function literal closure with its AST body.
type CallableBlock struct {
	Name string
	Pos  token.Position
	Body *ast.BlockStmt
}

var commentRegex = regexp.MustCompile(`//.*$|/\*[\s\S]*?\*/`)

func cleanStatementString(s string) string {
	s = commentRegex.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	var cleaned []string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, " ")
}

type statementInfo struct {
	raw   string
	lines int
}

// auditStructuralDuplication inspects functions and closures in a file for identical bodies
// or duplicated statement sequences across callable blocks.
func (a *ASTAuditor) auditStructuralDuplication(callables []CallableBlock) []Violation {
	var violations []Violation
	if len(callables) < 2 {
		return nil
	}

	type funcSig struct {
		name       string
		pos        token.Position
		statements []statementInfo
		fullBody   string
	}

	signatures := make([]funcSig, 0, len(callables))
	for _, c := range callables {
		if c.Body == nil || len(c.Body.List) == 0 {
			continue
		}

		stmts := make([]statementInfo, 0, len(c.Body.List))
		rawStmts := make([]string, 0, len(c.Body.List))
		for _, stmt := range c.Body.List {
			var buf bytes.Buffer
			// Format using a fresh FileSet to eliminate local position bias
			if err := format.Node(&buf, token.NewFileSet(), stmt); err == nil {
				formatted := cleanStatementString(buf.String())
				if formatted != "" {
					startPos := a.fset.Position(stmt.Pos())
					endPos := a.fset.Position(stmt.End())
					lines := endPos.Line - startPos.Line + 1
					if lines < 1 {
						lines = 1
					}
					stmts = append(stmts, statementInfo{
						raw:   formatted,
						lines: lines,
					})
					rawStmts = append(rawStmts, formatted)
				}
			}
		}

		if len(stmts) > 0 {
			signatures = append(signatures, funcSig{
				name:       c.Name,
				pos:        c.Pos,
				statements: stmts,
				fullBody:   strings.Join(rawStmts, "\n"),
			})
		}
	}

	reportedPairs := make(map[string]bool)

	// 1. Check for identical function / closure bodies
	for i := 0; i < len(signatures); i++ {
		for j := i + 1; j < len(signatures); j++ {
			f1 := signatures[i]
			f2 := signatures[j]

			if len(f1.statements) >= minStatementsForFullBodyDuplication &&
				f1.fullBody == f2.fullBody {
				pairKey := f1.name + "::" + f2.name
				if !reportedPairs[pairKey] {
					reportedPairs[pairKey] = true
					violations = append(violations, Violation{
						Pos:      f2.pos,
						Type:     ViolationTypeDuplication,
						Message:  fmt.Sprintf("Structural duplication detected: '%s' has an identical body (%d statements) to '%s'. Extract common logic into a shared helper.", f2.name, len(f2.statements), f1.name),
						Severity: "medium",
					})
				}
				continue
			}

			// 2. Check for identical statement sequences (min 3 statements OR min 2 statements spanning >= 5 lines)
			seqStmts, seqLines := findCommonSubsequence(f1.statements, f2.statements)
			if (seqStmts >= 3) || (seqStmts >= 2 && seqLines >= 5) {
				pairKey := f1.name + "::" + f2.name
				if !reportedPairs[pairKey] {
					reportedPairs[pairKey] = true
					violations = append(violations, Violation{
						Pos:      f2.pos,
						Type:     ViolationTypeDuplication,
						Message:  fmt.Sprintf("Structural duplication detected: '%s' shares a %d-statement sequence (%d lines) with '%s'. Extract duplicated sequence into a shared helper.", f2.name, seqStmts, seqLines, f1.name),
						Severity: "medium",
					})
				}
			}
		}
	}

	return violations
}

// findCommonSubsequence returns the maximum length of contiguous matching statements between s1 and s2 and the total line count.
func findCommonSubsequence(s1, s2 []statementInfo) (maxStmts int, maxLines int) {
	for i := 0; i < len(s1); i++ {
		for j := 0; j < len(s2); j++ {
			k := 0
			lines := 0
			for i+k < len(s1) && j+k < len(s2) && s1[i+k].raw == s2[j+k].raw {
				lines += s1[i+k].lines
				k++
			}
			if k > maxStmts || (k == maxStmts && lines > maxLines) {
				maxStmts = k
				maxLines = lines
			}
		}
	}
	return maxStmts, maxLines
}

type declaredStringMap struct {
	name string
	keys map[string]bool
}

// auditMapKeyReferenceDrift flags functions that test individual keys of a package-level map
// via sequential comparisons rather than looking them up directly in the map.
func (a *ASTAuditor) auditMapKeyReferenceDrift(file *ast.File) []Violation {
	if file == nil {
		return nil
	}

	constStrings := collectFileConstStrings(file)
	declaredMaps := collectDeclaredStringMaps(file, constStrings)
	if len(declaredMaps) == 0 {
		return nil
	}

	var violations []Violation
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		for _, m := range declaredMaps {
			if v := a.auditFuncMapKeyDrift(fn, m, constStrings); v != nil {
				violations = append(violations, *v)
			}
		}
	}

	return violations
}

func collectFileConstStrings(file *ast.File) map[string]string {
	constStrings := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for j, name := range valSpec.Names {
				if j >= len(valSpec.Values) {
					continue
				}
				if lit, ok := valSpec.Values[j].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if val, err := strconv.Unquote(lit.Value); err == nil {
						constStrings[name.Name] = val
					}
				}
			}
		}
	}
	return constStrings
}

func isStringKeyMapType(expr ast.Expr) bool {
	mapType, ok := expr.(*ast.MapType)
	if !ok {
		return false
	}
	ident, ok := mapType.Key.(*ast.Ident)
	return ok && ident.Name == "string"
}

func resolveConstStringExpr(expr ast.Expr, constStrings map[string]string) (string, bool) {
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind == token.STRING {
			if val, err := strconv.Unquote(node.Value); err == nil {
				return val, true
			}
		}
	case *ast.Ident:
		if val, ok := constStrings[node.Name]; ok {
			return val, true
		}
	}
	return "", false
}

func collectDeclaredStringMaps(file *ast.File, constStrings map[string]string) []declaredStringMap {
	var declaredMaps []declaredStringMap
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			valSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, val := range valSpec.Values {
				comp, ok := val.(*ast.CompositeLit)
				if !ok || (!isStringKeyMapType(comp.Type) && !isStringKeyMapType(valSpec.Type)) {
					continue
				}
				if i >= len(valSpec.Names) || valSpec.Names[i].Name == "" {
					continue
				}
				keys := extractCompositeMapStringKeys(comp, constStrings)
				if len(keys) >= 3 {
					declaredMaps = append(declaredMaps, declaredStringMap{
						name: valSpec.Names[i].Name,
						keys: keys,
					})
				}
			}
		}
	}
	return declaredMaps
}

func extractCompositeMapStringKeys(comp *ast.CompositeLit, constStrings map[string]string) map[string]bool {
	keys := make(map[string]bool)
	for _, elt := range comp.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := resolveConstStringExpr(kv.Key, constStrings); ok && k != "" {
			keys[k] = true
		}
	}
	return keys
}

func (a *ASTAuditor) auditFuncMapKeyDrift(fn *ast.FuncDecl, m declaredStringMap, constStrings map[string]string) *Violation {
	indexesMap := false
	matchedEqKeys := make(map[string]bool)
	matchedReturnKeys := make(map[string]bool)

	recordMatch := func(expr ast.Expr, target map[string]bool) {
		if s, ok := resolveConstStringExpr(expr, constStrings); ok && m.keys[s] {
			target[s] = true
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Ident:
			if node.Name == m.name {
				indexesMap = true
			}
		case *ast.BinaryExpr:
			if node.Op == token.EQL || node.Op == token.NEQ {
				recordMatch(node.X, matchedEqKeys)
				recordMatch(node.Y, matchedEqKeys)
			}
		case *ast.ReturnStmt:
			for _, res := range node.Results {
				recordMatch(res, matchedReturnKeys)
			}
		}
		return true
	})

	if indexesMap || (len(matchedEqKeys) < 2 && len(matchedReturnKeys) < 3) {
		return nil
	}

	matched := mergeSortedKeySets(matchedEqKeys, matchedReturnKeys)
	return &Violation{
		Pos:      a.fset.Position(fn.Pos()),
		Type:     ViolationTypeDuplication,
		Message:  fmt.Sprintf("Duplication/drift risk: function '%s' duplicates references to keys of map '%s' (%s). Use map lookup or canonical table.", fn.Name.Name, m.name, strings.Join(matched, ", ")),
		Severity: "medium",
	}
}

func mergeSortedKeySets(primary, secondary map[string]bool) []string {
	matched := make([]string, 0, len(primary))
	for k := range primary {
		matched = append(matched, k)
	}
	for k := range secondary {
		if !primary[k] {
			matched = append(matched, k)
		}
	}
	sort.Strings(matched)
	return matched
}
