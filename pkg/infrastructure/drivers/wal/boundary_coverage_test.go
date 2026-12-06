package wal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failWriter struct {
	err error
}

func (f *failWriter) Write(_ []byte) (int, error) {
	return 0, f.err
}

func TestNewWALSpine_ErrorBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("parent_path_is_regular_file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		_, err := NewWALSpine(ctx, filepath.Join(blocker, "spine.log"), "")
		if err == nil || !strings.Contains(err.Error(), "create WAL directory") {
			t.Fatalf("expected create WAL directory error, got %v", err)
		}
	})

	t.Run("endpoint_is_directory", func(t *testing.T) {
		dir := t.TempDir()
		_, err := NewWALSpine(ctx, dir, "")
		if err == nil || !strings.Contains(err.Error(), "open WAL file") {
			t.Fatalf("expected open WAL file error, got %v", err)
		}
	})
}

func TestWALSpinePublish_ErrorBoundaries(t *testing.T) {
	ctx := context.Background()
	writeErr := errors.New("disk full")

	t.Run("marshal_error_unserializable_payload", func(t *testing.T) {
		s := &WALSpine{
			bw:      bufio.NewWriter(&failWriter{err: writeErr}),
			nextSeq: 1,
		}
		err := s.Publish(ctx, infrastructure.Event{
			ObjectID: "OBJ-BAD",
			Kind:     "goal",
			Op:       "create",
			Payload:  map[string]any{"fn": func() {}},
		})
		if err == nil || !strings.Contains(err.Error(), "marshal WAL record") {
			t.Fatalf("expected marshal WAL record error, got %v", err)
		}
	})

	t.Run("write_line_error", func(t *testing.T) {
		// Buffer smaller than marshaled record forces bw.Write(line) to flush to failWriter.
		s := &WALSpine{
			bw:      bufio.NewWriterSize(&failWriter{err: writeErr}, 16),
			nextSeq: 1,
		}
		err := s.Publish(ctx, infrastructure.Event{
			ObjectID: "OBJ-WRITE-ERR",
			Kind:     "goal",
			Op:       "create",
		})
		if err == nil || !strings.Contains(err.Error(), "write to WAL") {
			t.Fatalf("expected write to WAL error, got %v", err)
		}
	})

	t.Run("write_newline_error", func(t *testing.T) {
		ev := infrastructure.Event{
			ObjectID: "OBJ-NL-ERR",
			Kind:     "goal",
			Op:       "create",
		}
		line, err := json.Marshal(walRecord{Seq: 1, Event: ev})
		if err != nil {
			t.Fatalf("marshal reference record: %v", err)
		}
		// Buffer size exact match for line means Write(line) fills the buffer without flushing,
		// then WriteByte('\n') flushes and triggers failWriter.
		s := &WALSpine{
			bw:      bufio.NewWriterSize(&failWriter{err: writeErr}, len(line)),
			nextSeq: 1,
		}
		err = s.Publish(ctx, ev)
		if err == nil || !strings.Contains(err.Error(), "write newline to WAL") {
			t.Fatalf("expected write newline to WAL error, got %v", err)
		}
	})

	t.Run("flush_error", func(t *testing.T) {
		// Buffer comfortably larger than line + '\n' means only bw.Flush() hits failWriter.
		s := &WALSpine{
			bw:      bufio.NewWriterSize(&failWriter{err: writeErr}, 4096),
			nextSeq: 1,
		}
		err := s.Publish(ctx, infrastructure.Event{
			ObjectID: "OBJ-FLUSH-ERR",
			Kind:     "goal",
			Op:       "create",
		})
		if err == nil || !strings.Contains(err.Error(), "flush WAL") {
			t.Fatalf("expected flush WAL error, got %v", err)
		}
	})
}
