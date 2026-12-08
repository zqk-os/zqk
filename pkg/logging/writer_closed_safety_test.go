package logging

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

type failingFlushCloseWriter struct {
	writeErr error
	closed   bool
}

func (f *failingFlushCloseWriter) Write(_ []byte) (int, error) {
	return 0, f.writeErr
}

func (f *failingFlushCloseWriter) Close() error {
	f.closed = true
	return nil
}

func TestRollingAndSimpleWriters_WriteAfterCloseReturnsErrorNotPanic(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	factory := NewRollingWriterFactory()

	simpleW, err := factory.CreateWriter(filepath.Join(dir, "simple.log"), RollingPolicy{Strategy: "none"})
	if err != nil {
		t.Fatalf("CreateWriter(none): %v", err)
	}
	if err := simpleW.Close(); err != nil {
		t.Fatalf("simpleW.Close: %v", err)
	}
	if _, err := simpleW.Write([]byte("after close\n")); err == nil {
		t.Fatal("expected error writing to closed simpleFileWriter, got nil")
	}

	rollingW, err := factory.CreateWriter(filepath.Join(dir, "rolling.log"), RollingPolicy{
		Strategy: "size",
		MaxSize:  1024,
		MaxFiles: 2,
	})
	if err != nil {
		t.Fatalf("CreateWriter(size): %v", err)
	}
	if err := rollingW.Close(); err != nil {
		t.Fatalf("rollingW.Close: %v", err)
	}
	if _, err := rollingW.Write([]byte("after close\n")); err == nil {
		t.Fatal("expected error writing to closed SizeBasedRollingWriter, got nil")
	}
}

func TestBufferedWriter_CloseStillClosesUnderlyingWriterOnFlushError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("disk full")
	w := &failingFlushCloseWriter{writeErr: wantErr}
	bw := NewBufferedWriter(w, BufferedWriterConfig{
		BufferSize:    1024,
		FlushInterval: 0,
	})
	if _, err := bw.Write([]byte("buffered payload")); err != nil {
		t.Fatalf("buffered Write: %v", err)
	}
	err := bw.Close()
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected flush error %v, got %v", wantErr, err)
	}
	if !w.closed {
		t.Fatal("expected underlying io.Closer to be closed even when Flush fails")
	}
}

func TestLogRouter_RemoveDestinationUnregistersBufferedFlusher(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	router := NewLogRouter()
	logPath := filepath.Join(dir, "removed.log")
	if err := router.AddFileDestination("ephemeral", logPath, InfoLevel, NewTextFormatter(context.Background())); err != nil {
		t.Fatalf("AddFileDestination: %v", err)
	}

	router.mu.RLock()
	dest := router.destinations["ephemeral"]
	router.mu.RUnlock()
	if dest == nil || dest.buffered == nil {
		t.Fatal("expected buffered file destination")
	}
	bw := dest.buffered

	router.RemoveDestination("ephemeral")

	// Verify bw was unregistered from processBufferedFlusher so it cannot leak.
	for _, registered := range processBufferedFlusher.snapshot() {
		if registered == bw {
			t.Fatal("expected RemoveDestination to unregister BufferedWriter from processBufferedFlusher")
		}
	}
}
