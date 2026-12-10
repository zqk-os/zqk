package telemetry

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCompactOldSegmentsSafetyGuards(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "fresh.jsonl")
	if err := fileutil.WriteFile(fresh, []byte("{}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write fresh: %v", err)
	}

	if _, err := CompactOldSegments([]string{dir}, 0); err == nil {
		t.Fatalf("expected error for zero maxAge")
	}
	if _, err := CompactOldSegments([]string{dir}, -time.Second); err == nil {
		t.Fatalf("expected error for negative maxAge")
	}
	if _, err := fileutil.Stat(fresh); err != nil {
		t.Fatalf("fresh segment must not be deleted on invalid maxAge: %v", err)
	}

	// Blank root is skipped; old regular file is compacted; symlink & AppleDouble sidecar are skipped.
	oldSeg := filepath.Join(dir, "old.jsonl")
	if err := fileutil.WriteFile(oldSeg, []byte("{}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write oldSeg: %v", err)
	}
	sidecar := filepath.Join(dir, "._old.jsonl")
	if err := fileutil.WriteFile(sidecar, []byte("sidecar"), paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	_ = fileutil.Chtimes(oldSeg, oldTime, oldTime)
	_ = fileutil.Chtimes(sidecar, oldTime, oldTime)

	removed, err := CompactOldSegments([]string{"   ", dir}, time.Hour)
	if err != nil {
		t.Fatalf("CompactOldSegments: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 removed segment, got %d", removed)
	}
	if _, err := fileutil.Stat(oldSeg); !fileutil.IsNotExist(err) {
		t.Fatalf("expected oldSeg to be removed, err=%v", err)
	}
	if _, err := fileutil.Stat(sidecar); err != nil {
		t.Fatalf("expected sidecar to be skipped, err=%v", err)
	}
}
