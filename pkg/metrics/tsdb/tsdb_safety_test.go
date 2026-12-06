package tsdb

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestFileTSDB_ConcurrentWriteReadCloseRaceSafety(t *testing.T) {
	db, err := OpenFileTSDB(t.TempDir())
	if err != nil {
		t.Fatalf("OpenFileTSDB failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	now := time.Now().UTC()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		workerID := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("tsdb", "concurrent-write-test").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				_ = db.Write(ctx, "cpu_usage", DataPoint{
					Timestamp: now.Add(time.Duration(workerID*100+j) * time.Millisecond),
					Value:     float64(j),
				})
			}
		})
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("tsdb", "concurrent-read-test").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_, _ = db.Read(ctx, "cpu_usage", now.Add(-time.Minute), now.Add(time.Minute))
			}
		})
	}
	wg.Wait()
}

func TestTSDB_NilAndNonFiniteGuards(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	var nilFile *FileTSDB
	if err := nilFile.Write(ctx, "m", DataPoint{Timestamp: now, Value: 1}); err == nil {
		t.Fatal("expected error for nil FileTSDB.Write")
	}
	if _, err := nilFile.Read(ctx, "m", now, now); err == nil {
		t.Fatal("expected error for nil FileTSDB.Read")
	}
	if err := nilFile.Close(); err != nil {
		t.Fatalf("expected nil error for nil FileTSDB.Close, got %v", err)
	}

	var nilMem *MemoryTSDB
	if err := nilMem.Write(ctx, "m", DataPoint{Timestamp: now, Value: 1}); err == nil {
		t.Fatal("expected error for nil MemoryTSDB.Write")
	}
	if _, err := nilMem.Read(ctx, "m", now, now); err == nil {
		t.Fatal("expected error for nil MemoryTSDB.Read")
	}

	fdb, err := OpenFileTSDB(t.TempDir())
	if err != nil {
		t.Fatalf("OpenFileTSDB failed: %v", err)
	}
	defer func() { _ = fdb.Close() }()
	mdb := NewMemoryTSDB()

	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := fdb.Write(ctx, "m", DataPoint{Timestamp: now, Value: bad}); err == nil {
			t.Fatalf("expected FileTSDB.Write to reject %v", bad)
		}
		if err := mdb.Write(ctx, "m", DataPoint{Timestamp: now, Value: bad}); err == nil {
			t.Fatalf("expected MemoryTSDB.Write to reject %v", bad)
		}
	}

	// Zero-value MemoryTSDB must not panic on Write
	var zeroMem MemoryTSDB
	if err := zeroMem.Write(ctx, "m", DataPoint{Timestamp: now, Value: 42}); err != nil {
		t.Fatalf("expected zero-value MemoryTSDB.Write to succeed, got %v", err)
	}
}
