package wal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWALSpineEdgePaths(t *testing.T) {
	ctx := context.Background()

	// 1. Default empty endpoint uses .zqk/wal/spine.log under cwd.
	t.Chdir(t.TempDir())
	defaultSpine, err := NewWALSpine(ctx, "", "")
	if err != nil {
		t.Fatalf("NewWALSpine default endpoint: %v", err)
	}
	if err := defaultSpine.Close(); err != nil {
		t.Fatalf("Close default spine: %v", err)
	}

	// 2. EnsureDir failure when parent path is a regular file.
	blockerFile := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := NewWALSpine(ctx, filepath.Join(blockerFile, "spine.log"), ""); err == nil {
		t.Fatalf("expected EnsureDir error when parent is a regular file")
	}

	// 3. OpenFile failure when endpoint is an existing directory.
	dirEndpoint := t.TempDir()
	if _, err := NewWALSpine(ctx, dirEndpoint, ""); err == nil {
		t.Fatalf("expected OpenFile error when endpoint is a directory")
	}

	// 4. Replay skips malformed JSON lines, skips seq <= appliedSeq, and stops on handler error.
	logPath := filepath.Join(t.TempDir(), "replay.log")
	spine, err := NewWALSpine(ctx, logPath, "")
	if err != nil {
		t.Fatalf("NewWALSpine: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := spine.Publish(ctx, infrastructure.Event{ObjectID: "GOAL-1"}); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}
	// Append a malformed line directly to the WAL.
	raw, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	raw = append(raw, []byte("{corrupt-json\n")...)
	if err := fileutil.WriteFile(logPath, raw, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}

	seen := 0
	boom := errors.New("stop replay")
	err = spine.Replay(ctx, 1, func(ctx context.Context, ev infrastructure.Event) error {
		seen++
		return boom
	})
	if !errors.Is(err, boom) || seen != 1 {
		t.Fatalf("Replay error/seen = (%v, %d), want (%v, 1)", err, seen, boom)
	}

	// 5. Publish fails after Close (bw.Flush error on closed file).
	if err := spine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := spine.Publish(ctx, infrastructure.Event{ObjectID: "GOAL-2"}); err == nil {
		t.Fatalf("expected Publish error after Close")
	}

	// 6. Close with nil file returns nil.
	if err := (&WALSpine{}).Close(); err != nil {
		t.Fatalf("Close on zero WALSpine: %v", err)
	}
}
