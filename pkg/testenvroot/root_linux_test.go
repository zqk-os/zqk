//go:build linux

package testenvroot

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Linux getcwd reports ENOENT once the working directory is unlinked, so a relative
// root cannot be made absolute. Not parallel: t.Chdir changes the process working directory.
func TestSetup_RelativeRootFailsWhenWorkingDirIsGone(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if err := fileutil.MkdirAll(gone, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := fileutil.Remove(gone); err != nil {
		t.Fatal(err)
	}
	root, err := Setup("relative-root")
	if err == nil || !strings.Contains(err.Error(), "failed to resolve test root path") {
		t.Fatalf("Setup with an unresolvable relative root = (%q, %v), want resolve error", root, err)
	}
	if root != "" {
		t.Fatalf("failed Setup must not return a root, got %q", root)
	}
}
