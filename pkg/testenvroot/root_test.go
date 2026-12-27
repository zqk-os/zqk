package testenvroot

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Not parallel: t.Chdir changes the process working directory.
func TestSetup_RelativeRootFailsWhenWorkingDirIsGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows refuses to remove the current working directory")
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := fileutil.MkdirAll(gone, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := fileutil.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, absErr := filepath.Abs("relative-root"); absErr == nil {
		t.Skip("this platform still resolves a removed working directory (darwin getwd)")
	}
	root, err := Setup("relative-root")
	if err == nil || !strings.Contains(err.Error(), "failed to resolve test root path") {
		t.Fatalf("Setup with an unresolvable relative root = (%q, %v), want resolve error", root, err)
	}
	if root != "" {
		t.Fatalf("failed Setup must not return a root, got %q", root)
	}
}

func TestSetup(t *testing.T) {
	tmp := t.TempDir()
	root, err := Setup(tmp)
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	if root != tmp {
		t.Fatalf("expected root %q, got %q", tmp, root)
	}

	// Verify test settings file created
	settingsFile := filepath.Join(tmp, paths.ConfigDir, paths.ZqkTestConfigFileName)
	if _, err := os.Stat(settingsFile); err != nil {
		t.Fatalf("test settings file was not created: %v", err)
	}

	// Verify process dirs created
	processDir := filepath.Join(tmp, paths.ProcessDir)
	if _, err := os.Stat(processDir); err != nil {
		t.Fatalf("process dir was not created: %v", err)
	}
}
