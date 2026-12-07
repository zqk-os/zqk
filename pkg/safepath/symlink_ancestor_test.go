package safepath_test

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestJoinUnderRoot_RejectsNonExistentTargetUnderEscapingSymlinkDir(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	// Create symlink inside root pointing to outside directory
	linkDir := filepath.Join(root, "escape_dir")
	if err := fileutil.Symlink(outside, linkDir); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	// Non-existent direct child and nested child under symlinked dir must be rejected
	for _, elems := range [][]string{
		{"escape_dir", "newfile.txt"},
		{"escape_dir", "nested", "deeper", "pwned.yaml"},
	} {
		if got, err := safepath.JoinUnderRoot(root, elems...); err == nil {
			t.Fatalf("expected JoinUnderRoot(%q, %v) to reject non-existent path under escaping symlink, got %q", root, elems, got)
		}
	}
}

func TestJoinUnderRoot_RejectsDanglingSymlinkEscapingRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	// Dangling symlink pointing to non-existent file outside root
	dangling := filepath.Join(root, "dangling_escape")
	if err := fileutil.Symlink(filepath.Join(outside, "does_not_exist.txt"), dangling); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	if got, err := safepath.JoinUnderRoot(root, "dangling_escape"); err == nil {
		t.Fatalf("expected JoinUnderRoot to reject dangling symlink escaping root, got %q", got)
	}
	if got, err := safepath.JoinUnderRoot(root, "dangling_escape", "sub.txt"); err == nil {
		t.Fatalf("expected JoinUnderRoot to reject path under dangling symlink escaping root, got %q", got)
	}
}

func TestJoinUnderRoot_AllowsNonExistentTargetUnderInternalSymlinkDir(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	realSub := filepath.Join(root, "real_sub")
	if err := fileutil.MkdirAll(realSub, paths.FilePerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	linkSub := filepath.Join(root, "link_sub")
	if err := fileutil.Symlink(realSub, linkSub); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	got, err := safepath.JoinUnderRoot(root, "link_sub", "future.txt")
	if err != nil {
		t.Fatalf("expected internal symlink dir to allow non-existent child, got err: %v", err)
	}
	want := filepath.Join(root, "link_sub", "future.txt")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
