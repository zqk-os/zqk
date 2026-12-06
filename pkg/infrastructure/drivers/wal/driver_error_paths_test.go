package wal

import (
	"bufio"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	return 0, errors.New("simulated write failure")
}

func TestWALSpine_ErrorPaths(t *testing.T) {
	ctx := context.Background()

	t.Run("EnsureDir fails when parent path is a regular file", func(t *testing.T) {
		tmp := t.TempDir()
		blocker := filepath.Join(tmp, "not-a-dir")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		_, err := NewWALSpine(ctx, filepath.Join(blocker, "spine.log"), "")
		if err == nil {
			t.Fatal("expected error when parent path is a file")
		}
	})

	t.Run("OpenFile fails when endpoint is a directory", func(t *testing.T) {
		dir := t.TempDir()
		_, err := NewWALSpine(ctx, dir, "")
		if err == nil {
			t.Fatal("expected error when WAL endpoint is a directory")
		}
	})

	t.Run("Publish returns error when writer flush fails", func(t *testing.T) {
		s := &WALSpine{
			bw: bufio.NewWriterSize(failingWriter{}, 64),
		}
		err := s.Publish(ctx, infrastructure.Event{ObjectID: "OBJ-ERR", Kind: "goal", Op: "create"})
		if err == nil {
			t.Fatal("expected flush error on failing writer")
		}
	})

	t.Run("Replay short-circuits remaining lines after handler error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "wal", "multi.log")
		spine, err := NewWALSpine(ctx, path, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = spine.Close() })

		for _, id := range []string{"OBJ-1", "OBJ-2", "OBJ-3"} {
			if err := spine.Publish(ctx, infrastructure.Event{ObjectID: id, Kind: "goal", Op: "create"}); err != nil {
				t.Fatal(err)
			}
		}

		calls := 0
		wantErr := errors.New("stop at first")
		err = spine.Replay(ctx, 0, func(_ context.Context, _ infrastructure.Event) error {
			calls++
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected %v, got %v", wantErr, err)
		}
		if calls != 1 {
			t.Fatalf("expected handler called once before short-circuit, got %d", calls)
		}
	})
}
