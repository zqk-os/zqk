package tsdb

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// Acceptance evidence for BLI-1797584612150166000-18208ad6: F-OBS-010 cumulative
// delta fidelity when multiple FileTSDB instances share one root (process-wide
// series serialization so interleaved varint frames cannot corrupt prevValue).
func TestFileTSDB_MultiInstanceConcurrentWritesPreserveAllPoints(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "shared-tsdb-root")

	db1, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB db1: %v", err)
	}
	t.Cleanup(func() { _ = db1.Close() })

	db2, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB db2: %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	const (
		metric      = "shared_cumulative"
		perWriter   = 40
		writerCount = 2
	)
	base := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, writerCount)

	for id := 0; id < writerCount; id++ {
		db := db1
		if id == 1 {
			db = db2
		}
		writerID := id
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_file_tsdb_multi", "concurrent FileTSDB write").StartSimple(func() {
			defer wg.Done()
			<-start
			for n := 0; n < perWriter; n++ {
				pt := DataPoint{
					Timestamp: base.Add(time.Duration(writerID*perWriter+n) * time.Second),
					Value:     float64(writerID*1000 + n),
				}
				if werr := db.Write(context.Background(), metric, pt); werr != nil {
					errCh <- werr
					return
				}
			}
		})
	}

	close(start)
	wg.Wait()
	close(errCh)
	for werr := range errCh {
		t.Fatalf("Write: %v", werr)
	}

	pts, err := db1.Read(context.Background(), metric, base.Add(-time.Minute), base.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := perWriter * writerCount
	if len(pts) != want {
		t.Fatalf("Read got %d points, want %d (lost or truncated under multi-instance write)", len(pts), want)
	}

	seen := make(map[int64]float64, len(pts))
	for _, p := range pts {
		seen[p.Timestamp.Unix()] = p.Value
	}
	for id := 0; id < writerCount; id++ {
		for n := 0; n < perWriter; n++ {
			ts := base.Add(time.Duration(id*perWriter+n) * time.Second).Unix()
			wantVal := float64(id*1000 + n)
			got, ok := seen[ts]
			if !ok {
				t.Fatalf("missing point ts=%d writer=%d n=%d", ts, id, n)
			}
			if got != wantVal {
				t.Fatalf("point ts=%d: got %v want %v (delta baseline corruption)", ts, got, wantVal)
			}
		}
	}
}
