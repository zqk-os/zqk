package quality

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var wave2SkipGuardPackages = []string{
	"pkg/agentrules",
	"pkg/quality",
	"cmd/zqk/scheduler",
	"pkg/git",
	"pkg/bootstrap",
	"pkg/zqkdev",
}

type errorConditionedSkipViolation struct {
	File string
	Line int
	Call string
}

func (v errorConditionedSkipViolation) String() string {
	return fmt.Sprintf("%s:%d: error-conditioned %s call", v.File, v.Line, v.Call)
}

func exprMentionsError(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.Ident:
			lower := strings.ToLower(x.Name)
			if lower == "err" || strings.HasSuffix(lower, "err") || strings.HasPrefix(lower, "err") {
				found = true
				return false
			}
		case *ast.SelectorExpr:
			switch x.Sel.Name {
			case "IsNotExist", "IsExist", "IsPermission", "IsTimeout", "LookPath":
				found = true
				return false
			}
			if pkgIdent, ok := x.X.(*ast.Ident); ok && pkgIdent.Name == "errors" && (x.Sel.Name == "Is" || x.Sel.Name == "As") {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func stmtAssignsError(stmt ast.Stmt) bool {
	assign, ok := stmt.(*ast.AssignStmt)
	if !ok {
		return false
	}
	for _, lhs := range assign.Lhs {
		if exprMentionsError(lhs) {
			return true
		}
	}
	for _, rhs := range assign.Rhs {
		if exprMentionsError(rhs) {
			return true
		}
	}
	return false
}

func isErrorConditionedIf(ifStmt *ast.IfStmt) bool {
	if ifStmt == nil {
		return false
	}
	return stmtAssignsError(ifStmt.Init) || exprMentionsError(ifStmt.Cond)
}

func extractSkipCallName(call *ast.CallExpr) (string, bool) {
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

func scanErrorConditionedSkipsInFile(path string) ([]errorConditionedSkipViolation, error) {
	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	seenLines := make(map[int]bool)
	var violations []errorConditionedSkipViolation

	ast.Inspect(fileAST, func(n ast.Node) bool {
		ifStmt, ok := n.(*ast.IfStmt)
		if !ok || !isErrorConditionedIf(ifStmt) {
			return true
		}
		ast.Inspect(ifStmt.Body, func(inner ast.Node) bool {
			call, ok := inner.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, isSkip := extractSkipCallName(call)
			if !isSkip {
				return true
			}
			pos := fset.Position(call.Pos())
			if !seenLines[pos.Line] {
				seenLines[pos.Line] = true
				violations = append(violations, errorConditionedSkipViolation{
					File: path,
					Line: pos.Line,
					Call: name,
				})
			}
			return true
		})
		return true
	})
	return violations, nil
}

func scanErrorConditionedSkipsInDir(dir string) ([]errorConditionedSkipViolation, error) {
	var all []errorConditionedSkipViolation
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		v, err := scanErrorConditionedSkipsInFile(path)
		if err != nil {
			return err
		}
		all = append(all, v...)
		return nil
	})
	return all, err
}

// TestWave2ErrorConditionedSkipGuard enforces the static floor across all 6 Wave 2 packages:
// zero error-conditioned t.Skip/t.Skipf/t.SkipNow calls are allowed.
func TestWave2ErrorConditionedSkipGuard(t *testing.T) {
	t.Parallel()
	root := qualityRepoRoot(t)
	if _, err := fileutil.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root missing go.mod at %s: %v", root, err)
	}

	var violations []errorConditionedSkipViolation
	for _, pkgRel := range wave2SkipGuardPackages {
		pkgDir := filepath.Join(root, pkgRel)
		if _, err := fileutil.Stat(pkgDir); err != nil {
			t.Fatalf("Wave 2 package dir missing at %s: %v", pkgDir, err)
		}
		pkgViolations, err := scanErrorConditionedSkipsInDir(pkgDir)
		if err != nil {
			t.Fatalf("scan %s: %v", pkgRel, err)
		}
		for _, v := range pkgViolations {
			rel, relErr := filepath.Rel(root, v.File)
			if relErr == nil {
				v.File = rel
			}
			violations = append(violations, v)
		}
	}

	if len(violations) > 0 {
		var b strings.Builder
		b.WriteString("error-conditioned t.Skip calls detected in Wave 2 packages (0 allowed):\n")
		for _, v := range violations {
			b.WriteString("  - ")
			b.WriteString(v.String())
			b.WriteByte('\n')
		}
		t.Fatal(b.String())
	}
}

// TestWave2ErrorConditionedSkipGuard_RejectsErrorSkip proves the AST guard rejects
// error-conditioned skips while permitting legitimate capability/mode gates.
func TestWave2ErrorConditionedSkipGuard_RejectsErrorSkip(t *testing.T) {
	t.Parallel()

	t.Run("rejects_error_conditioned_skips", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		badSrc := `package synthetic

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBadSkips(t *testing.T) {
	if _, err := os.Stat("missing"); err != nil {
		t.Skip("masked stat error")
	}
	if _, err := os.Stat("missing"); os.IsNotExist(err) {
		t.Skipf("masked not-exist: %v", err)
	}
	var triggerErr error
	if triggerErr != nil {
		if strings.Contains(triggerErr.Error(), "not found") {
			t.Skipf("masked nested error: %v", triggerErr)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("masked lookpath error")
	}
}
`
		badPath := filepath.Join(dir, "bad_skip_test.go")
		if err := fileutil.WriteSecureFile(badPath, []byte(badSrc)); err != nil {
			t.Fatalf("write bad fixture: %v", err)
		}
		violations, err := scanErrorConditionedSkipsInDir(dir)
		if err != nil {
			t.Fatalf("scan bad fixture: %v", err)
		}
		if len(violations) != 4 {
			t.Fatalf("expected 4 error-conditioned skip violations, got %d: %v", len(violations), violations)
		}
	})

	t.Run("allows_legitimate_short_and_os_gates", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		goodSrc := `package synthetic

import (
	"runtime"
	"testing"
)

func TestGoodCapabilityGates(t *testing.T) {
	if testing.Short() {
		t.Skip("skip slow test in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("SIGUSR1 not supported on Windows")
	}
}
`
		goodPath := filepath.Join(dir, "good_gate_test.go")
		if err := fileutil.WriteSecureFile(goodPath, []byte(goodSrc)); err != nil {
			t.Fatalf("write good fixture: %v", err)
		}
		violations, err := scanErrorConditionedSkipsInDir(dir)
		if err != nil {
			t.Fatalf("scan good fixture: %v", err)
		}
		if len(violations) != 0 {
			t.Fatalf("expected 0 violations for legitimate capability gates, got %d: %v", len(violations), violations)
		}
	})
}
