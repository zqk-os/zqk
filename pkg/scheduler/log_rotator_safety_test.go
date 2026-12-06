package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLogRotatorSafetyGuards(t *testing.T) {
	var nilRotator *LogRotator
	if err := nilRotator.Rotate(context.Background(), time.Hour); err == nil {
		t.Fatalf("expected error on nil LogRotator.Rotate")
	}

	if err := (&LogRotator{logDir: "   "}).Rotate(context.Background(), time.Hour); err == nil {
		t.Fatalf("expected error on blank logDir")
	}

	dir := t.TempDir()
	freshLog := filepath.Join(dir, "fresh.log")
	if err := fileutil.WriteFile(freshLog, []byte("keep\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write freshLog: %v", err)
	}

	r := NewLogRotator(dir, nil)
	if err := r.Rotate(context.Background(), 0); err == nil {
		t.Fatalf("expected error on zero retention")
	}
	if err := r.Rotate(context.Background(), -time.Minute); err == nil {
		t.Fatalf("expected error on negative retention")
	}
	if _, err := fileutil.Stat(freshLog); err != nil {
		t.Fatalf("fresh log must not be deleted on invalid retention: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Rotate(canceledCtx, time.Hour); err == nil {
		t.Fatalf("expected error on canceled context")
	}

	// Symlink and AppleDouble sidecar must be skipped even when older than retention.
	outside := filepath.Join(t.TempDir(), "outside.log")
	if err := fileutil.WriteFile(outside, []byte("outside\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	linkPath := filepath.Join(dir, "link.log")
	if err := fileutil.Symlink(outside, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	sidecar := filepath.Join(dir, "._old.log")
	if err := fileutil.WriteFile(sidecar, []byte("appledouble"), paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	_ = fileutil.Chtimes(sidecar, oldTime, oldTime)

	if err := r.Rotate(context.Background(), time.Hour); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if _, err := fileutil.Lstat(linkPath); err != nil {
		t.Fatalf("symlink should not be removed: %v", err)
	}
	if _, err := fileutil.Stat(sidecar); err != nil {
		t.Fatalf("AppleDouble sidecar should be skipped: %v", err)
	}
}
