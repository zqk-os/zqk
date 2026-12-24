package policy

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGitInDir(t, repo, "init")
	runGitInDir(t, repo, "config", "user.email", "test@zqk.dev")
	runGitInDir(t, repo, "config", "user.name", "ZQK Test")
	return repo
}

func runGitInDir(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
}

func writeTestGoFile(t *testing.T, repo, relPath, content string) string {
	t.Helper()
	fullPath := filepath.Join(repo, filepath.FromSlash(relPath))
	if err := fileutil.MkdirAll(filepath.Dir(fullPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(fullPath), err)
	}
	if err := fileutil.WriteFile(fullPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", fullPath, err)
	}
	return fullPath
}

func bareGoroutineSample(pkgName, funcName string) string {
	return "package " + pkgName + "\n\nfunc " + funcName + "() {\n\t" + "go" + " func() {\n\t\t_ = 1\n\t}()\n}\n"
}

func TestStagedScopeGuard_StaticFloorInvariant(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve current test file path")
	}
	goroutinesPath := filepath.Join(filepath.Dir(thisFile), "goroutines.go")

	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, goroutinesPath, nil, 0)
	if err != nil {
		t.Fatalf("parse goroutines.go: %v", err)
	}

	var foundFunc, callsNewFacade, callsDiff bool
	for _, decl := range node.Decls {
		fn, isFunc := decl.(*ast.FuncDecl)
		if !isFunc || fn.Name.Name != "getStagedGoFiles" {
			continue
		}
		foundFunc = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sel, isSel := n.(*ast.SelectorExpr)
			if !isSel {
				return true
			}
			if sel.Sel.Name == "NewFacade" {
				callsNewFacade = true
			}
			if sel.Sel.Name == "Diff" {
				callsDiff = true
			}
			return true
		})
	}

	if !foundFunc {
		t.Fatal("getStagedGoFiles declaration not found in goroutines.go")
	}
	if !callsNewFacade || !callsDiff {
		t.Fatalf("getStagedGoFiles must query git.NewFacade(...).Diff(...); got callsNewFacade=%v callsDiff=%v", callsNewFacade, callsDiff)
	}
}

func TestStagedScopeGuard_OperationalDynamicProof(t *testing.T) {
	ctx := context.Background()
	gate := &GoroutinesGate{}

	t.Run("staged clean go file passes", func(t *testing.T) {
		repo := initTestGitRepo(t)
		cleanCode := "package worker\n\nfunc Safe() {}\n"
		writeTestGoFile(t, repo, "pkg/worker/safe.go", cleanCode)
		runGitInDir(t, repo, "add", "pkg/worker/safe.go")

		staged := getStagedGoFiles(repo)
		if len(staged) != 1 || filepath.Base(staged[0]) != "safe.go" {
			t.Fatalf("expected 1 staged Go file (safe.go), got %v", staged)
		}

		res, err := gate.Run(ctx, RunOptions{ProjectRoot: repo, Scope: "staged"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Passed {
			t.Fatalf("expected staged clean Go file to pass, got violations: %v", res.Violations)
		}
	})

	t.Run("staged bare goroutine fails with violation", func(t *testing.T) {
		repo := initTestGitRepo(t)
		writeTestGoFile(t, repo, "pkg/worker/bad.go", bareGoroutineSample("worker", "SpawnBare"))
		runGitInDir(t, repo, "add", "pkg/worker/bad.go")

		res, err := gate.Run(ctx, RunOptions{ProjectRoot: repo, Scope: "staged"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Passed {
			t.Fatal("expected GoroutinesGate staged scope to fail on staged bare goroutine, but passed")
		}
		if len(res.Violations) == 0 {
			t.Fatal("expected at least one violation for staged bare goroutine")
		}
		if !strings.Contains(res.Violations[0], "bad.go") {
			t.Errorf("expected violation to reference bad.go, got %q", res.Violations[0])
		}
	})
}

func TestStagedScopeGuard_NegativeAdversarialBoundary(t *testing.T) {
	ctx := context.Background()
	gate := &GoroutinesGate{}

	t.Run("non-git tempdir returns nil cleanly", func(t *testing.T) {
		nonGitDir := t.TempDir()
		writeTestGoFile(t, nonGitDir, "pkg/worker/bad.go", bareGoroutineSample("worker", "SpawnBare"))

		staged := getStagedGoFiles(nonGitDir)
		if staged != nil {
			t.Fatalf("expected nil from getStagedGoFiles on non-git tempdir, got %v", staged)
		}

		res, err := gate.Run(ctx, RunOptions{ProjectRoot: nonGitDir, Scope: "staged"})
		if err != nil {
			t.Fatalf("unexpected error on non-git tempdir: %v", err)
		}
		if !res.Passed {
			t.Fatalf("expected non-git tempdir staged check to pass cleanly, got %v", res.Violations)
		}
	})

	t.Run("unstaged bare goroutine is not flagged under staged scope", func(t *testing.T) {
		repo := initTestGitRepo(t)
		writeTestGoFile(t, repo, "pkg/worker/clean.go", "package worker\n\nfunc Clean() {}\n")
		runGitInDir(t, repo, "add", "pkg/worker/clean.go")
		writeTestGoFile(t, repo, "pkg/worker/unstaged_bad.go", bareGoroutineSample("worker", "UnstagedBare"))

		res, err := gate.Run(ctx, RunOptions{ProjectRoot: repo, Scope: "staged"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Passed {
			t.Fatalf("unstaged file should not trigger staged-scope violation, got: %v", res.Violations)
		}
	})

	t.Run("staged file with nolint goroutine passes", func(t *testing.T) {
		repo := initTestGitRepo(t)
		allowed := "package worker\n\nfunc Allowed() {\n\t" + "go" + " func() { // nolint:goroutine\n\t\t_ = 1\n\t}()\n}\n"
		writeTestGoFile(t, repo, "pkg/worker/allowed.go", allowed)
		runGitInDir(t, repo, "add", "pkg/worker/allowed.go")

		res, err := gate.Run(ctx, RunOptions{ProjectRoot: repo, Scope: "staged"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Passed {
			t.Fatalf("expected nolint:goroutine staged file to pass, got violations: %v", res.Violations)
		}
	})

	t.Run("staged non-go files are ignored", func(t *testing.T) {
		repo := initTestGitRepo(t)
		writeTestGoFile(t, repo, "README.md", "# docs\n")
		runGitInDir(t, repo, "add", "README.md")

		staged := getStagedGoFiles(repo)
		if len(staged) != 0 {
			t.Fatalf("expected 0 staged Go files when only README.md is staged, got %v", staged)
		}
	})
}
