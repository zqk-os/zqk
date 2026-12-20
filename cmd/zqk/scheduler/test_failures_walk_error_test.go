package scheduler

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWalkLogFileLines_MissingDirectoryIsOptional(t *testing.T) {
	err := walkLogFileLines(filepath.Join(t.TempDir(), "missing"), time.Time{}, []string{".log"}, func(string) {})
	if err != nil {
		t.Fatalf("missing log directory error = %v, want nil", err)
	}
}

func TestWalkLogFileLines_ReturnsUnreadableFileError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read files without read permission")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "failures.log")
	if err := fileutil.WriteFile(path, []byte("failure\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	err := walkLogFileLines(dir, time.Time{}, []string{".log"}, func(string) {})
	if err == nil {
		t.Fatal("walkLogFileLines returned nil for an unreadable log file")
	}
}
