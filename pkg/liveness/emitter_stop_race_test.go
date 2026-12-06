package liveness

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestPulseTicker_ConcurrentStopIdempotentAndDefaultCadence(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "nonexistent.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// cadenceMS <= 0 defaults to DefaultCadenceMS.
	pt := StartPulseTicker(ctx, sock, "holon-race", "running", 0)
	if pt.cadenceMS != DefaultCadenceMS {
		t.Fatalf("expected DefaultCadenceMS (%d), got %d", DefaultCadenceMS, pt.cadenceMS)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_pulse_ticker_stop", "concurrent Stop race check").StartSimple(func() {
			defer wg.Done()
			pt.Stop()
		})
	}
	wg.Wait()

	// Calling Stop() again after goroutines finish is a no-op.
	pt.Stop()
}
