package safepath

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const testDirPerm = 0o755

func TestJoinUnderRoot_BlocksNonExistentLeafUnderEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	escapeLink := filepath.Join(root, "escape")
	if err := fileutil.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, err := JoinUnderRoot(root, "escape", "newfile.txt"); err == nil {
		t.Fatalf("expected error for non-existent file under escaping symlink directory")
	}
	if _, err := JoinUnderRoot(root, "escape", "nested", "deep", "payload.yaml"); err == nil {
		t.Fatalf("expected error for deeply nested non-existent file under escaping symlink directory")
	}
}

func TestJoinUnderRoot_AllowsNonExistentLeafUnderContainedSymlink(t *testing.T) {
	root := t.TempDir()
	realSub := filepath.Join(root, "real_sub")
	if err := fileutil.MkdirAll(realSub, testDirPerm); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	safeLink := filepath.Join(root, "link_sub")
	if err := fileutil.Symlink(realSub, safeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	got, err := JoinUnderRoot(root, "link_sub", "future", "file.txt")
	if err != nil {
		t.Fatalf("expected non-existent leaf under contained symlink to succeed, got %v", err)
	}
	want := filepath.Join(root, "link_sub", "future", "file.txt")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestJoinUnderRoot_RejectsNullBytes(t *testing.T) {
	root := t.TempDir()
	if _, err := JoinUnderRoot(root+"\x00evil", "a.txt"); err == nil {
		t.Fatalf("expected error for NUL byte in root")
	}
	if _, err := JoinUnderRoot(root, "dir", "bad\x00name.txt"); err == nil {
		t.Fatalf("expected error for NUL byte in path element")
	}
}

func TestJoinUnderRoot_NonExistentRootStillEnforcesLexicalContainment(t *testing.T) {
	nonExistentRoot := filepath.Join(t.TempDir(), "does-not-exist-yet")
	got, err := JoinUnderRoot(nonExistentRoot, "sub", "file.txt")
	if err != nil {
		t.Fatalf("expected valid path under non-existent root, got %v", err)
	}
	want := filepath.Join(nonExistentRoot, "sub", "file.txt")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := JoinUnderRoot(nonExistentRoot, "..", "escape.txt"); err == nil {
		t.Fatalf("expected error for traversal under non-existent root")
	}
}
