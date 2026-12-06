package provider

import (
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestBasePoolGetRecorderNoDataRaceAndCollectorConcurrentStop(t *testing.T) {
	// Verify concurrent getPoolMetricsRecorder calls on a pool with nil recorder do not race.
	pool := &BasePool{}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_pool_recorder_race", "verify concurrent getPoolMetricsRecorder").StartSimple(func() {
			defer wg.Done()
			if rec := pool.getPoolMetricsRecorder(); rec == nil {
				t.Errorf("expected non-nil no-op recorder")
			}
		})
	}
	wg.Wait()

	// Verify nil receiver guard.
	var nilPool *BasePool
	if rec := nilPool.getPoolMetricsRecorder(); rec == nil {
		t.Fatalf("expected non-nil no-op recorder for nil pool")
	}

	// Verify concurrent Stop() calls on an async DefaultMetricsCollector never double-close panic.
	cfg := DefaultMetricsConfig()
	cfg.AsyncRecording = true
	collector := NewMetricsCollectorWithConfig(&cfg)
	var stopWG sync.WaitGroup
	for i := 0; i < 16; i++ {
		stopWG.Add(1)
		goroutinelabels.NewGoroutine("test_collector_stop_race", "verify concurrent collector Stop").StartSimple(func() {
			defer stopWG.Done()
			collector.Stop()
		})
	}
	stopWG.Wait()
}
