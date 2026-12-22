package scheduler

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWalkLogFileLines_MissingDirectoryIsOptional(t *testing.T) {
	err := walkLogFileLines(filepath.Join(t.TempDir(), "missing"), time.Time{}, []string{".log"}, func(string) {})
	if err != nil {
		t.Fatalf("missing log directory error = %v, want nil", err)
	}
}

func TestWalkLogFileLines_ReturnsUnreadableFileError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "failures.log")
	if os.Geteuid() == 0 {
		// Root bypasses 0000 read permissions, so place a directory at the .log path to force EISDIR on ReadFile.
		if err := fileutil.MkdirAll(path, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := fileutil.WriteFile(path, []byte("failure\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	}

	err := walkLogFileLines(dir, time.Time{}, []string{".log"}, func(string) {})
	if err == nil {
		t.Fatal("walkLogFileLines returned nil for an unreadable log file")
	}
}
