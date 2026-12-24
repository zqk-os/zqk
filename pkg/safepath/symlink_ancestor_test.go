package safepath_test

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func assertEscapingSymlinkRejected(t *testing.T, linkName, outsideChild string, elemCases [][]string) {
	t.Helper()

	root := t.TempDir()
	outside := t.TempDir()
	target := outside
	if outsideChild != "" {
		target = filepath.Join(outside, outsideChild)
	}

	linkPath := filepath.Join(root, linkName)
	if err := fileutil.Symlink(target, linkPath); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	for _, elems := range elemCases {
		if got, err := safepath.JoinUnderRoot(root, elems...); err == nil {
			t.Fatalf("expected JoinUnderRoot(%q, %v) to reject escaping symlink path, got %q", root, elems, got)
		}
	}
}

func TestJoinUnderRoot_RejectsNonExistentTargetUnderEscapingSymlinkDir(t *testing.T) {
	t.Parallel()
	assertEscapingSymlinkRejected(t, "escape_dir", "", [][]string{
		{"escape_dir", "newfile.txt"},
		{"escape_dir", "nested", "deeper", "pwned.yaml"},
	})
}

func TestJoinUnderRoot_RejectsDanglingSymlinkEscapingRoot(t *testing.T) {
	t.Parallel()
	assertEscapingSymlinkRejected(t, "dangling_escape", "does_not_exist.txt", [][]string{
		{"dangling_escape"},
		{"dangling_escape", "sub.txt"},
	})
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
