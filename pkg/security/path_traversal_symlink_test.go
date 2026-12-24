package security

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupEscapingSymlinkTest(t *testing.T, linkName, outsideSubpath string) (*Sandbox, string) {
	t.Helper()
	root := t.TempDir()
	outside := t.TempDir()
	target := outside
	if outsideSubpath != "" {
		target = filepath.Join(outside, outsideSubpath)
	}
	linkPath := filepath.Join(root, linkName)
	if err := fileutil.Symlink(target, linkPath); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}
	return NewSandbox(root), linkPath
}

func TestSandbox_ValidatePath_RejectsNonExistentUnderEscapingSymlink(t *testing.T) {
	t.Parallel()

	sb, escapeLink := setupEscapingSymlinkTest(t, "escape", "")
	for _, candidate := range []string{
		filepath.Join(escapeLink, "newfile.txt"),
		filepath.Join(escapeLink, "sub", "deep.txt"),
	} {
		if got, err := sb.ValidatePath(candidate); err == nil {
			t.Fatalf("expected Sandbox.ValidatePath(%q) to deny non-existent child under escaping symlink, got %q", candidate, got)
		}
	}
}

func TestSandbox_ValidatePath_RejectsDanglingSymlinkEscapingRoot(t *testing.T) {
	t.Parallel()

	sb, dangling := setupEscapingSymlinkTest(t, "dangling", "future.txt")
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
