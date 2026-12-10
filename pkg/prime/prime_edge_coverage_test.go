package prime

import (
	"context"
	"go/ast"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrimeEdgeCoverage_ErrorsAndASTSymbols(t *testing.T) {
	t.Parallel()

	// extractReceiverName edge cases: nil, empty, and non-ident (generic IndexExpr).
	if got := extractReceiverName(nil); got != "" {
		t.Fatalf("expected empty receiver for nil, got %q", got)
	}
	if got := extractReceiverName(&ast.FieldList{}); got != "" {
		t.Fatalf("expected empty receiver for empty FieldList, got %q", got)
	}

	// runGitStatus on a non-git temp dir returns error.
	if _, err := runGitStatus(t.TempDir()); err == nil {
		t.Fatalf("expected runGitStatus error outside git repo")
	}

	// Cancelled context returns immediately.
	eng := NewEngine(t.TempDir())
	eng.SetMaxDuration(0)
	eng.SetMaxDuration(5 * time.Second)
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.Prime(cancelCtx, PrimeOptions{}); err == nil {
		t.Fatalf("expected error on cancelled context")
	}

	// Blocked .zqk/cache, .zqk/lock, and .zqk/state directories return errors.
	for _, sub := range []string{paths.CacheDir, LockDir, paths.StateDir} {
		dir := t.TempDir()
		zqkDir := filepath.Join(dir, paths.ProjectDataDir)
		if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir .zqk: %v", err)
		}
		if err := fileutil.WriteStandardFile(filepath.Join(zqkDir, sub), []byte("blocker")); err != nil {
			t.Fatalf("write blocker %s: %v", sub, err)
		}
		e := NewEngine(dir)
		if _, err := e.Prime(context.Background(), PrimeOptions{ProjectRoot: dir, MaxDuration: time.Second}); err == nil {
			t.Fatalf("expected Prime error when .zqk/%s is a regular file", sub)
		}
	}

	// Prime on a repo with struct, interface, type alias, const, var, pointer/generic methods,
	// unparseable .go file, and non-Go file without trailing newline.
	repo := t.TempDir()
	goSrc := `package sample

type MyStruct struct{ X int }
type MyIface interface{ Do() }
type MyAlias int
const MyConst = 42
var MyVar = "ok"
func TopFunc() {}
func (m *MyStruct) PtrMethod() {}
type Box[T any] struct{ V T }
func (b *Box[T]) GenericMethod() {}
`
	if err := fileutil.WriteStandardFile(filepath.Join(repo, "sample.go"), []byte(goSrc)); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(repo, "broken.go"), []byte("package broken\nfunc (")); err != nil {
		t.Fatalf("write broken.go: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(repo, "notes.txt"), []byte("no-trailing-newline")); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	res, err := NewEngine(repo).Prime(context.Background(), PrimeOptions{
		ProjectRoot: repo,
		MaxDuration: 10 * time.Second,
		Verify:      false,
	})
	if err != nil {
		t.Fatalf("Prime failed: %v", err)
	}
	if !res.Success || res.SymbolStats.Structs < 2 || res.SymbolStats.Interfaces < 1 || res.SymbolStats.Types < 1 || res.SymbolStats.Constants < 1 || res.SymbolStats.Variables < 1 || res.SymbolStats.Functions < 1 || res.SymbolStats.Methods < 2 {
		t.Fatalf("unexpected symbol stats: %+v", res.SymbolStats)
	}

	// Orphaned .zqk-prime.lock outside .zqk/ fails verification.
	orphanDir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(orphanDir, PrimeLockFile), []byte("orphan")); err != nil {
		t.Fatalf("write orphan lock: %v", err)
	}
	if _, err := NewEngine(orphanDir).Prime(context.Background(), PrimeOptions{}); err == nil {
		t.Fatalf("expected Prime error for orphaned lock outside .zqk/")
	}
}
