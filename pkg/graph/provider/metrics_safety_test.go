package provider

import (
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestDefaultMetricsCollector_ConcurrentStopRestartAndConfigRace(t *testing.T) {
	// Nil receiver and nil config guards
	var nilCollector *DefaultMetricsCollector
	nilCollector.Stop()
	defCfg := DefaultMetricsConfig()
	nilCollector.UpdateConfig(&defCfg)

	// Nil config constructor guard
	nilCfgMC := NewMetricsCollectorWithConfig(nil)
	if nilCfgMC == nil {
		t.Fatal("expected non-nil collector for nil config")
	}
	nilCfgMC.Stop()

	cfg := DefaultMetricsConfig()
	cfg.Enabled = true
	cfg.AsyncRecording = true
	cfg.BufferSize = 16
	mc := NewMetricsCollectorWithConfig(&cfg)
	mc.UpdateConfig(nil) // must not panic

	// Concurrent Stop() calls must never panic with close of closed channel.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("pkg/graph/provider", "concurrent_stop_test").StartSimple(func() {
			defer wg.Done()
			mc.Stop()
		})
	}
	wg.Wait()

	// Restarting async recording after Stop() must allocate a fresh stopChan and allow a clean second Stop().
	restartCfg := DefaultMetricsConfig()
	restartCfg.Enabled = true
	restartCfg.AsyncRecording = true
	restartCfg.BufferSize = 16
	mc.UpdateConfig(&restartCfg)

	// Concurrent RecordOperation and UpdateConfig must be race-free.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("pkg/graph/provider", "concurrent_record_test").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				mc.RecordOperation("query", time.Millisecond, nil)
			}
		})
	}
	wg.Add(1)
	goroutinelabels.NewGoroutine("pkg/graph/provider", "concurrent_update_config_test").StartSimple(func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			c := DefaultMetricsConfig()
			c.Enabled = true
			c.AsyncRecording = true
			c.SampleRate = 1.0
			mc.UpdateConfig(&c)
		}
	})
	wg.Wait()
	mc.Stop()
}
