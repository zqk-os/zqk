package tsdb

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestFileTSDB_ConcurrentWriteReadNaNTraversalAndClosedGuards(t *testing.T) {
	if _, err := OpenFileTSDB("   "); err == nil {
		t.Fatal("expected error for blank root")
	}

	db, err := OpenFileTSDB(t.TempDir())
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}

	// Non-finite values must be rejected.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := db.Write(context.Background(), "cpu", DataPoint{Value: bad}); err == nil {
			t.Fatalf("expected error for non-finite value %v", bad)
		}
	}

	// Path traversal and blank metric names must be rejected.
	for _, badName := range []string{"", "   ", ".", "..", "../escape", `a\..\b`} {
		if err := db.Write(context.Background(), badName, DataPoint{Value: 1.0}); err == nil {
			t.Fatalf("expected Write(%q) to fail closed", badName)
		}
		if _, err := db.Read(context.Background(), badName, time.Now().Add(-time.Hour), time.Now()); err == nil {
			t.Fatalf("expected Read(%q) to fail closed", badName)
		}
	}

	// Concurrent Write + Read on the same metric must be race-free.
	now := time.Now().UTC()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		v := float64(i)
		goroutinelabels.NewGoroutine("test", "concurrent filetsdb write/read").StartSimple(func() {
			defer wg.Done()
			_ = db.Write(nil, "latency", DataPoint{Timestamp: now.Add(time.Duration(v) * time.Millisecond), Value: v}) //nolint:staticcheck // intentional nil-context safety test
			_, _ = db.Read(nil, "latency", now.Add(-time.Minute), now.Add(time.Minute))                                //nolint:staticcheck // intentional nil-context safety test
		})
	}
	wg.Wait()

	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Post-close Write must fail closed.
	if err := db.Write(context.Background(), "latency", DataPoint{Value: 42}); err == nil {
		t.Fatal("expected error writing to closed FileTSDB")
	}

	// Nil receiver guards must not panic.
	var nilDB *FileTSDB
	if err := nilDB.Write(context.Background(), "m", DataPoint{Value: 1}); err == nil {
		t.Fatal("expected error from nilDB.Write")
	}
	if _, err := nilDB.Read(context.Background(), "m", now, now); err == nil {
		t.Fatal("expected error from nilDB.Read")
	}
	if err := nilDB.Close(); err != nil {
		t.Fatalf("expected nil from nilDB.Close, got %v", err)
	}
}
