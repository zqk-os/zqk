package storage

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const wave2TotalSleepBudget = 20

var wave2PerPackageSleepBudget = map[string]int{
	"pkg/storage":       13,
	"pkg/graph":         0,
	"pkg/runtime":       0,
	"pkg/orchestration": 0,
	"pkg/liveness":      0,
}

type wave2SleepCall struct {
	File string
	Line int
	Expr string
}

func countTimeSleepsInTestFile(path string) ([]wave2SleepCall, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	timeAliases := make(map[string]bool)
	dotImportedTime := false
	for _, imp := range file.Imports {
		importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
		if unquoteErr != nil || importPath != "time" {
			continue
		}
		if imp.Name == nil {
			timeAliases["time"] = true
		} else if imp.Name.Name == "." {
			dotImportedTime = true
		} else if imp.Name.Name != "_" {
			timeAliases[imp.Name.Name] = true
		}
	}
	if len(timeAliases) == 0 && !dotImportedTime {
		return nil, nil
	}

	var hits []wave2SleepCall
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			if fn.Sel == nil || fn.Sel.Name != "Sleep" {
				return true
			}
			ident, isIdent := fn.X.(*ast.Ident)
			if isIdent && timeAliases[ident.Name] {
				pos := fset.Position(call.Pos())
				hits = append(hits, wave2SleepCall{
					File: path,
					Line: pos.Line,
					Expr: ident.Name + ".Sleep",
				})
			}
		case *ast.Ident:
			if dotImportedTime && fn.Name == "Sleep" {
				pos := fset.Position(call.Pos())
				hits = append(hits, wave2SleepCall{
					File: path,
					Line: pos.Line,
					Expr: "Sleep",
				})
			}
		}
		return true
	})
	return hits, nil
}

func scanPackageTreeTestSleeps(rootDir string) ([]wave2SleepCall, error) {
	var all []wave2SleepCall
	walkErr := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		hits, parseErr := countTimeSleepsInTestFile(path)
		if parseErr != nil {
			return parseErr
		}
		all = append(all, hits...)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return all, nil
}

func evaluateWave2SleepBudget(repoRoot string, perPkgBudget map[string]int, totalBudget int) (map[string][]wave2SleepCall, error) {
	results := make(map[string][]wave2SleepCall, len(perPkgBudget))
	pkgs := make([]string, 0, len(perPkgBudget))
	for pkg := range perPkgBudget {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)

	totalCount := 0
	var violations []string
	for _, pkg := range pkgs {
		pkgDir := filepath.Join(repoRoot, filepath.FromSlash(pkg))
		hits, err := scanPackageTreeTestSleeps(pkgDir)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", pkg, err)
		}
		results[pkg] = hits
		totalCount += len(hits)
		capVal := perPkgBudget[pkg]
		if len(hits) > capVal {
			violations = append(violations, fmt.Sprintf("%s has %d time.Sleep call(s), exceeding cap %d", pkg, len(hits), capVal))
		}
	}
	if totalCount > totalBudget {
		violations = append(violations, fmt.Sprintf("total Wave 2 time.Sleep calls=%d exceeds budget %d", totalCount, totalBudget))
	}
	if len(violations) > 0 {
		return results, fmt.Errorf("Wave 2 sleep budget exceeded: %s", strings.Join(violations, "; "))
	}
	return results, nil
}

func TestWave2DeterministicSyncSleepBudget(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	results, evalErr := evaluateWave2SleepBudget(repoRoot, wave2PerPackageSleepBudget, wave2TotalSleepBudget)
	if evalErr != nil {
		for pkg, hits := range results {
			for _, h := range hits {
				rel, relErr := filepath.Rel(repoRoot, h.File)
				if relErr != nil {
					rel = h.File
				}
				t.Logf("[%s] %s:%d (%s)", pkg, rel, h.Line, h.Expr)
			}
		}
		t.Fatalf("AST sleep budget check failed: %v", evalErr)
	}

	total := 0
	for pkg, hits := range results {
		total += len(hits)
		t.Logf("Wave 2 sleep budget OK: %s = %d (cap %d)", pkg, len(hits), wave2PerPackageSleepBudget[pkg])
	}
	if total > wave2TotalSleepBudget {
		t.Fatalf("total Wave 2 sleep calls=%d exceeds budget %d", total, wave2TotalSleepBudget)
	}
}

func TestWave2DeterministicSyncSleepBudget_RejectsUnbudgetedSleep(t *testing.T) {
	t.Run("rejects_direct_time_sleep", func(t *testing.T) {
		root := t.TempDir()
		pkgDir := filepath.Join(root, "pkg", "sample")
		if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		src := "package sample\nimport (\n\t\"testing\"\n\t\"time\"\n)\nfunc TestDirect(t *testing.T) { time.Sleep(time.Millisecond) }\n"
		if err := fileutil.WriteFile(filepath.Join(pkgDir, "direct_test.go"), []byte(src), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		hits, err := evaluateWave2SleepBudget(root, map[string]int{"pkg/sample": 0}, 0)
		if err == nil {
			t.Fatalf("expected direct time.Sleep to fail closed, got nil (hits=%v)", hits)
		}
		if len(hits["pkg/sample"]) != 1 {
			t.Fatalf("expected 1 hit for direct time.Sleep, got %d", len(hits["pkg/sample"]))
		}
	})

	t.Run("rejects_aliased_time_sleep", func(t *testing.T) {
		root := t.TempDir()
		pkgDir := filepath.Join(root, "pkg", "sample")
		if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		src := "package sample\nimport (\n\t\"testing\"\n\tclk \"time\"\n)\nfunc TestAliased(t *testing.T) { clk.Sleep(clk.Millisecond) }\n"
		if err := fileutil.WriteFile(filepath.Join(pkgDir, "aliased_test.go"), []byte(src), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		hits, err := evaluateWave2SleepBudget(root, map[string]int{"pkg/sample": 0}, 0)
		if err == nil {
			t.Fatalf("expected aliased clk.Sleep to fail closed, got nil (hits=%v)", hits)
		}
		if len(hits["pkg/sample"]) != 1 || hits["pkg/sample"][0].Expr != "clk.Sleep" {
			t.Fatalf("expected 1 clk.Sleep hit, got %+v", hits["pkg/sample"])
		}
	})

	t.Run("rejects_dot_imported_sleep", func(t *testing.T) {
		root := t.TempDir()
		pkgDir := filepath.Join(root, "pkg", "sample")
		if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		src := "package sample\nimport (\n\t\"testing\"\n\t. \"time\"\n)\nfunc TestDot(t *testing.T) { Sleep(Millisecond) }\n"
		if err := fileutil.WriteFile(filepath.Join(pkgDir, "dot_test.go"), []byte(src), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		hits, err := evaluateWave2SleepBudget(root, map[string]int{"pkg/sample": 0}, 0)
		if err == nil {
			t.Fatalf("expected dot-imported Sleep to fail closed, got nil (hits=%v)", hits)
		}
		if len(hits["pkg/sample"]) != 1 {
			t.Fatalf("expected 1 hit for dot-imported Sleep, got %d", len(hits["pkg/sample"]))
		}
	})

	t.Run("ignores_non_time_sleep_method", func(t *testing.T) {
		root := t.TempDir()
		pkgDir := filepath.Join(root, "pkg", "sample")
		if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		src := "package sample\nimport \"testing\"\ntype fakeSleeper struct{}\nfunc (fakeSleeper) Sleep(int) {}\nfunc TestFake(t *testing.T) { var s fakeSleeper; s.Sleep(1) }\n"
		if err := fileutil.WriteFile(filepath.Join(pkgDir, "fake_test.go"), []byte(src), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		hits, err := evaluateWave2SleepBudget(root, map[string]int{"pkg/sample": 0}, 0)
		if err != nil {
			t.Fatalf("expected non-time Sleep method to pass, got error: %v", err)
		}
		if len(hits["pkg/sample"]) != 0 {
			t.Fatalf("expected 0 hits, got %d", len(hits["pkg/sample"]))
		}
	})
}
