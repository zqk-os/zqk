package security

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSandbox_ValidatePath_RejectsNonExistentUnderEscapingSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	escapeLink := filepath.Join(root, "escape")
	if err := fileutil.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	sb := NewSandbox(root)
	for _, candidate := range []string{
		filepath.Join(root, "escape", "newfile.txt"),
		filepath.Join(root, "escape", "sub", "deep.txt"),
	} {
		if got, err := sb.ValidatePath(candidate); err == nil {
			t.Fatalf("expected Sandbox.ValidatePath(%q) to deny non-existent child under escaping symlink, got %q", candidate, got)
		}
	}
}

func TestSandbox_ValidatePath_RejectsDanglingSymlinkEscapingRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	dangling := filepath.Join(root, "dangling")
	if err := fileutil.Symlink(filepath.Join(outside, "future.txt"), dangling); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	sb := NewSandbox(root)
	if got, err := sb.ValidatePath(dangling); err == nil {
		t.Fatalf("expected Sandbox.ValidatePath to deny dangling symlink escaping root, got %q", got)
	}
	if got, err := sb.ValidatePath(filepath.Join(dangling, "child.txt")); err == nil {
		t.Fatalf("expected Sandbox.ValidatePath to deny child under dangling escaping symlink, got %q", got)
	}
}

func TestSandbox_ValidatePath_AllowsNonExistentUnderInternalSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	sub := filepath.Join(root, "real_sub")
	if err := fileutil.MkdirAll(sub, paths.FilePerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	link := filepath.Join(root, "link_sub")
	if err := fileutil.Symlink(sub, link); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	sb := NewSandbox(root)
	target := filepath.Join(link, "newfile.txt")
	if got, err := sb.ValidatePath(target); err != nil {
		t.Fatalf("expected internal symlink dir to allow non-existent child, got err: %v", err)
	} else if got != target {
		t.Fatalf("got %q, want %q", got, target)
	}
}
