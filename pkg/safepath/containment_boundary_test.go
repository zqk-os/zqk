package safepath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestJoinUnderRoot_SymlinkAndRelativeContainmentBoundaries(t *testing.T) {
	// Relative root resolves via filepath.Abs and stays contained.
	got, err := JoinUnderRoot(".", "join.go")
	if err != nil {
		t.Fatalf("JoinUnderRoot relative root failed: %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("expected absolute path from relative root, got %q", got)
	}

	// Non-existent root exercises EvalSymlinks error observation without failing lexical check.
	nonExistentRoot := filepath.Join(t.TempDir(), "does-not-exist-yet")
	gotMissing, err := JoinUnderRoot(nonExistentRoot, "sub", "file.yaml")
	if err != nil {
		t.Fatalf("expected lexical join under non-existent root to succeed, got %v", err)
	}
	if !isContainedUnder(nonExistentRoot, gotMissing) {
		t.Fatalf("expected %q contained under %q", gotMissing, nonExistentRoot)
	}

	// Symlink containment boundaries inside an existing temp root.
	root := t.TempDir()
	outside := t.TempDir()
	subDir := filepath.Join(root, "sub")
	if err := fileutil.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	// 1. Dangling relative symlink escaping root must fail closed.
	danglingRelEscape := filepath.Join(subDir, "escape-rel")
	if err := os.Symlink(filepath.Join("..", "..", "escaped-target.txt"), danglingRelEscape); err != nil {
		t.Fatalf("symlink danglingRelEscape: %v", err)
	}
	if _, err := JoinUnderRoot(root, "sub", "escape-rel"); err == nil {
		t.Fatal("expected dangling relative symlink escape to be rejected")
	}

	// 2. Dangling absolute symlink escaping root must fail closed.
	danglingAbsEscape := filepath.Join(subDir, "escape-abs")
	if err := os.Symlink(filepath.Join(outside, "nonexistent.txt"), danglingAbsEscape); err != nil {
		t.Fatalf("symlink danglingAbsEscape: %v", err)
	}
	if _, err := JoinUnderRoot(root, "sub", "escape-abs"); err == nil {
		t.Fatal("expected dangling absolute symlink escape to be rejected")
	}

	// 3. Dangling relative symlink remaining inside root is permitted.
	danglingInternal := filepath.Join(subDir, "internal-link")
	if err := os.Symlink(filepath.Join("..", "inside-future.txt"), danglingInternal); err != nil {
		t.Fatalf("symlink danglingInternal: %v", err)
	}
	if _, err := JoinUnderRoot(root, "sub", "internal-link"); err != nil {
		t.Fatalf("expected internal dangling symlink to be allowed, got %v", err)
	}

	// 4. Existing symlink pointing outside root must fail closed.
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := fileutil.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outsideFile: %v", err)
	}
	liveEscape := filepath.Join(subDir, "live-escape")
	if err := os.Symlink(outsideFile, liveEscape); err != nil {
		t.Fatalf("symlink liveEscape: %v", err)
	}
	if _, err := JoinUnderRoot(root, "sub", "live-escape"); err == nil {
		t.Fatal("expected existing symlink pointing outside root to be rejected")
	}

	// 5. isContainedUnder edge cases: incompatible relative/absolute pair, exact match, sibling prefix trap.
	if isContainedUnder(root, "relative/path") {
		t.Fatal("expected isContainedUnder(abs, rel) to return false")
	}
	if !isContainedUnder(root, root) {
		t.Fatal("expected root to be contained under itself")
	}
	if isContainedUnder(root, root+"-sibling") {
		t.Fatal("expected sibling prefix directory not to be treated as contained under root")
	}
}

func TestJoinUnderRoot_OSErrorHookBoundaries(t *testing.T) {
	origAbs, origRel, origReadlink := absFn, relFn, readlinkFn
	t.Cleanup(func() {
		absFn, relFn, readlinkFn = origAbs, origRel, origReadlink
	})

	sentinel := errors.New("injected os path error")

	absFn = func(string) (string, error) { return "", sentinel }
	if _, err := JoinUnderRoot("relative-root", "child"); !errors.Is(err, sentinel) {
		t.Fatalf("expected wrapped abs error, got %v", err)
	}
	absFn = origAbs

	relFn = func(string, string) (string, error) { return "", sentinel }
	if _, err := JoinUnderRoot(t.TempDir(), "child"); !errors.Is(err, sentinel) {
		t.Fatalf("expected wrapped rel error, got %v", err)
	}
	relFn = origRel

	root := t.TempDir()
	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(root, "does-not-exist"), dangling); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	readlinkFn = func(string) (string, error) { return "", sentinel }
	if _, err := JoinUnderRoot(root, "dangling"); err == nil {
		t.Fatal("expected readlink failure on dangling symlink to fail closed")
	}
}
