package testkit_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errorConditionedSkipViolation struct {
	File   string
	Line   int
	Method string
}

func (v errorConditionedSkipViolation) String() string {
	return fmt.Sprintf("%s:%d: error-conditioned %s call", v.File, v.Line, v.Method)
}

func wave1ErrorSkipGuardTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	explicit := []string{
		filepath.Join("pkg", "objects", "lifecycle_loader_test.go"),
		filepath.Join("pkg", "operational", "congruence_test.go"),
		filepath.Join("pkg", "zqkcli", "help_output_format_test.go"),
		filepath.Join("pkg", "zqkcli", "graph_output_format_test.go"),
	}

	mutationGlob := filepath.Join(repoRoot, "pkg", "skills", "mutation", "*_test.go")
	mutationMatches, err := filepath.Glob(mutationGlob)
	require.NoError(t, err, "glob pkg/skills/mutation/*_test.go")
	require.NotEmpty(t, mutationMatches, "expected at least one test file under pkg/skills/mutation")
	sort.Strings(mutationMatches)

	targets := make([]string, 0, len(explicit)+len(mutationMatches))
	for _, rel := range explicit {
		full := filepath.Join(repoRoot, rel)
		require.True(t, fileutil.Exists(full), "Wave 1 target file must exist: %s", rel)
		targets = append(targets, rel)
	}
	for _, abs := range mutationMatches {
		rel, relErr := filepath.Rel(repoRoot, abs)
		require.NoError(t, relErr)
		targets = append(targets, rel)
	}
	return targets
}

func findErrorConditionedSkipsInSource(filename string, src []byte) ([]errorConditionedSkipViolation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	return findErrorConditionedSkipsInFile(fset, file, filename), nil
}

func findErrorConditionedSkipsInFile(fset *token.FileSet, file *ast.File, filename string) []errorConditionedSkipViolation {
	var violations []errorConditionedSkipViolation
	reported := make(map[token.Pos]bool)

	ast.Inspect(file, func(n ast.Node) bool {
		ifStmt, ok := n.(*ast.IfStmt)
		if !ok || !isErrorConditionExpr(ifStmt.Cond) {
			return true
		}
		collectSkipCalls(fset, ifStmt.Body, filename, reported, &violations)
		return true
	})

	return violations
}

func collectSkipCalls(
	fset *token.FileSet,
	root ast.Node,
	filename string,
	reported map[token.Pos]bool,
	violations *[]errorConditionedSkipViolation,
) {
	ast.Inspect(root, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		method, isSkip := skipCallMethod(call)
		if !isSkip || reported[call.Pos()] {
			return true
		}
		reported[call.Pos()] = true
		pos := fset.Position(call.Pos())
		*violations = append(*violations, errorConditionedSkipViolation{
			File:   filename,
			Line:   pos.Line,
			Method: method,
		})
		return true
	})
}

func skipCallMethod(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	switch sel.Sel.Name {
	case "Skip", "Skipf", "SkipNow":
		return sel.Sel.Name, true
	default:
		return "", false
	}
}

func isErrorConditionExpr(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return isErrorConditionExpr(e.X)
	case *ast.UnaryExpr:
		return isErrorConditionExpr(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.NEQ && (isNilIdent(e.X) || isNilIdent(e.Y)) {
			return true
		}
		if e.Op == token.LAND || e.Op == token.LOR {
			return isErrorConditionExpr(e.X) || isErrorConditionExpr(e.Y)
		}
		return false
	case *ast.CallExpr:
		return isErrorPredicateCall(e)
	default:
		return false
	}
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "nil"
}

func isErrorPredicateCall(call *ast.CallExpr) bool {
	callee := ""
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		callee = fn.Name
	case *ast.SelectorExpr:
		callee = fn.Sel.Name
	}
	switch callee {
	case "IsNotExist", "IsExist", "IsPermission", "IsTimeout", "Is", "As":
		for _, arg := range call.Args {
			if exprContainsErrorIdent(arg) {
				return true
			}
		}
	}
	return false
}

func exprContainsErrorIdent(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		lower := strings.ToLower(id.Name)
		if lower == "err" || strings.HasSuffix(lower, "err") || strings.HasPrefix(lower, "err") {
			found = true
			return false
		}
		return true
	})
	return found
}

// TestWave1ErrorConditionedSkipGuard enforces the F-TST-008 Wave 1 static floor:
// zero error-conditioned t.Skip/t.Skipf/t.SkipNow calls may exist across Wave 1 test files.
func TestWave1ErrorConditionedSkipGuard(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	require.True(t, fileutil.Exists(filepath.Join(repoRoot, "go.mod")), "expected go.mod at repo root %s", repoRoot)
	targets := wave1ErrorSkipGuardTargets(t, repoRoot)

	var allViolations []string
	for _, rel := range targets {
		abs := filepath.Join(repoRoot, rel)
		src, err := fileutil.ReadFile(abs)
		require.NoError(t, err, "read %s", rel)

		violations, err := findErrorConditionedSkipsInSource(rel, src)
		require.NoError(t, err, "scan %s", rel)

		for _, v := range violations {
			allViolations = append(allViolations, v.String())
		}
	}

	require.Empty(t, allViolations, "Wave 1 test files must contain zero error-conditioned skips:\n%s", strings.Join(allViolations, "\n"))
}

// TestWave1ErrorConditionedSkipGuard_RejectsErrorSkip verifies the negative adversarial boundary:
// synthetic Go test source introducing error-conditioned skips must be rejected while genuine
// capability and short-mode skips remain permitted.
func TestWave1ErrorConditionedSkipGuard_RejectsErrorSkip(t *testing.T) {
	t.Parallel()

	badSource := []byte(`package sample_test

import (
	"os"
	"testing"
)

func TestBadSkips(t *testing.T) {
	err := os.ErrNotExist
	if err != nil {
		t.Skipf("setup failed: %v", err)
	}
	if createErr := os.ErrPermission; createErr != nil {
		if len("x") > 0 {
			t.Skip("nested error skip")
		}
	}
	if os.IsNotExist(err) {
		t.Skip("missing fixture")
	}
}
`)

	violations, err := findErrorConditionedSkipsInSource("synthetic_bad_test.go", badSource)
	require.NoError(t, err)
	require.Len(t, violations, 3, "expected all 3 synthetic error-conditioned skips to be flagged: %v", violations)

	allowedSource := []byte(`package sample_test

import "testing"

func TestAllowedSkips(t *testing.T) {
	if testing.Short() {
		t.Skip("skip in short mode")
	}
	if !isGraphBackendAvailable() {
		t.Skip("optional graph backend disabled")
	}
	t.Skip("documented standalone skip")
}

func isGraphBackendAvailable() bool { return false }
`)

	allowedViolations, err := findErrorConditionedSkipsInSource("synthetic_allowed_test.go", allowedSource)
	require.NoError(t, err)
	require.Empty(t, allowedViolations, "legitimate capability and short-mode skips must not be flagged")
}
