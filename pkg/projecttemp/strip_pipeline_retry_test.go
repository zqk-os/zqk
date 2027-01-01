package projecttemp

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRemoveAllWithRetry_RetriesTransientENOTEMPTY(t *testing.T) {
	attempts := 0
	err := removeAllWithRetryFn("/tmp/fake-zqk", 5, time.Millisecond, func(target string) error {
		attempts++
		if attempts == 1 {
			return &os.PathError{Op: "unlinkat", Path: target, Err: syscall.ENOTEMPTY}
		}
		if attempts == 2 {
			return &os.PathError{Op: "unlinkat", Path: target, Err: syscall.EBUSY}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected retry to succeed, got err=%v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts)
	}
}

func TestRemoveAllWithRetry_StopsOnNonRetryableError(t *testing.T) {
	attempts := 0
	err := removeAllWithRetryFn("/tmp/fake-zqk", 5, time.Millisecond, func(target string) error {
		attempts++
		return &os.PathError{Op: "unlinkat", Path: target, Err: syscall.EACCES}
	})
	if !errors.Is(err, syscall.EACCES) {
		t.Fatalf("expected EACCES, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("expected non-retryable error to stop after 1 attempt, got %d", attempts)
	}
}

func TestRunIsolatedRootStrip_RemovesZQKDir(t *testing.T) {
	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	procDir := filepath.Join(zqkDir, "process")
	if err := fileutil.MkdirAll(procDir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(procDir, "seed.yaml"), []byte("seed: true\n"), 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	if err := RunIsolatedRootStrip(root); err != nil {
		t.Fatalf("RunIsolatedRootStrip: %v", err)
	}
	if _, err := os.Stat(zqkDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, got err=%v", zqkDir, err)
	}
}
