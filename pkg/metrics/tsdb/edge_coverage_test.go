package tsdb

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileTSDBEdgePathsAndClose(t *testing.T) {
	ctx := context.Background()

	// Create a regular file to provoke EnsureDir / OpenFileTSDB / Open failure.
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := OpenFileTSDB(blockerFile); err == nil {
		t.Fatalf("expected OpenFileTSDB to fail when root is a regular file")
	}
	if _, err := Open(blockerFile); err == nil {
		t.Fatalf("expected Open to fail when root is a regular file")
	}

	// Open a valid FileTSDB, write points without reading so active writers stay open, then Close.
	dir := filepath.Join(t.TempDir(), "tsdb-root")
	db, err := OpenFileTSDB(dir)
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := db.Write(ctx, "cpu.load", DataPoint{Timestamp: now, Value: 1.25}); err != nil {
		t.Fatalf("Write 1: %v", err)
	}
	// Second write exercises cached writerFor branch.
	if err := db.Write(ctx, "cpu.load", DataPoint{Timestamp: now.Add(time.Second), Value: 2.5}); err != nil {
		t.Fatalf("Write 2: %v", err)
	}
	// Close flushes and clears active writers.
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify data persisted after Close.
	pts, err := db.Read(ctx, "cpu.load", now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		t.Fatalf("Read after Close: %v", err)
	}
	if len(pts) != 2 {
		t.Fatalf("expected 2 points, got %d", len(pts))
	}

	// Write when root is a file exercises writerFor error propagation.
	badDB := &FileTSDB{
		root: blockerFile,
		state: &fileTSDBRootState{
			writers: make(map[string]*metrics.TimeSeriesWriter),
		},
	}
	if err := badDB.Write(ctx, "cpu.load", DataPoint{Timestamp: now, Value: 1.0}); err == nil {
		t.Fatalf("expected Write to fail when root is a regular file")
	}
}
