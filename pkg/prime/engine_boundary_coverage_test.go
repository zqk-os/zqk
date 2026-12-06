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

func TestPrime_ContextCancelledAndOptionsOverrides(t *testing.T) {
	t.Parallel()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	eng := NewEngine(t.TempDir())
	if _, err := eng.Prime(canceledCtx, PrimeOptions{}); err == nil {
		t.Fatal("expected error for canceled context")
	}

	// Empty project root guard when Engine constructed with empty root directly.
	emptyEng := &Engine{}
	if _, err := emptyEng.Prime(context.Background(), PrimeOptions{}); err == nil {
		t.Fatal("expected error for empty project root")
	}

	// Override ProjectRoot and MaxDuration via PrimeOptions, include unparseable .go file
	// and non-newline-terminated text file.
	overrideRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(overrideRoot, "broken.go"), []byte("package broken\nfunc (\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write broken.go: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(overrideRoot, "notes.txt"), []byte("single line without newline"), paths.FilePerm644); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	res, err := eng.Prime(context.Background(), PrimeOptions{
		ProjectRoot: overrideRoot,
		MaxDuration: 30 * time.Second,
		Verify:      false,
	})
	if err != nil {
		t.Fatalf("expected Prime with override root to succeed, got %v", err)
	}
	if res == nil || res.FilesScanned < 2 {
		t.Fatalf("expected at least 2 indexed files, got %+v", res)
	}
}

func TestPrime_DirectoryCreationErrorsAndFakeGitRepo(t *testing.T) {
	t.Parallel()

	// 1. Fake .git directory causes runGitStatus to fail when Verify=true.
	fakeGitRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(fakeGitRoot, ".git"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir fake .git: %v", err)
	}
	if _, err := NewEngine(fakeGitRoot).Prime(context.Background(), PrimeOptions{Verify: true}); err == nil {
		t.Fatal("expected error when .git is corrupt and Verify=true")
	}

	// 2. Blocking .zqk/cache with a regular file fails cacheDir MkdirAll.
	cacheBlockRoot := t.TempDir()
	zqkDir := filepath.Join(cacheBlockRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, paths.CacheDir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write cache blocker: %v", err)
	}
	if _, err := NewEngine(cacheBlockRoot).Prime(context.Background(), PrimeOptions{}); err == nil {
		t.Fatal("expected error when cacheDir is blocked by a file")
	}

	// 3. Blocking .zqk/lock with a regular file fails lockDir MkdirAll.
	lockBlockRoot := t.TempDir()
	zqkDirLock := filepath.Join(lockBlockRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDirLock, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDirLock, LockDir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write lock blocker: %v", err)
	}
	if _, err := NewEngine(lockBlockRoot).Prime(context.Background(), PrimeOptions{}); err == nil {
		t.Fatal("expected error when lockDir is blocked by a file")
	}

	// 4. Blocking .zqk/state with a regular file fails stateDir MkdirAll.
	stateBlockRoot := t.TempDir()
	zqkDirState := filepath.Join(stateBlockRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDirState, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDirState, paths.StateDir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write state blocker: %v", err)
	}
	if _, err := NewEngine(stateBlockRoot).Prime(context.Background(), PrimeOptions{}); err == nil {
		t.Fatal("expected error when stateDir is blocked by a file")
	}
}

func TestExtractReceiverName_EdgeCases(t *testing.T) {
	t.Parallel()

	if got := extractReceiverName(nil); got != "" {
		t.Fatalf("expected empty for nil receiver, got %q", got)
	}
	if got := extractReceiverName(&ast.FieldList{}); got != "" {
		t.Fatalf("expected empty for empty FieldList, got %q", got)
	}
	// Non-ident receiver (e.g. generic IndexExpr) returns empty string cleanly.
	idxRecv := &ast.FieldList{
		List: []*ast.Field{
			{Type: &ast.IndexExpr{X: ast.NewIdent("Box"), Index: ast.NewIdent("T")}},
		},
	}
	if got := extractReceiverName(idxRecv); got != "" {
		t.Fatalf("expected empty for IndexExpr receiver, got %q", got)
	}
}
