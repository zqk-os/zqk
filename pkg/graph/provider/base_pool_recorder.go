package provider

import (
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/observability"
)

// getPoolMetricsRecorder gets a metrics recorder for pool operations.
// It avoids unsynchronized lazy mutation of p.recorder so concurrent
// GetConnection/ReturnConnection callers remain race-free under -race,
// resolving the process-wide bounded default recorder dynamically when nil.
func (p *BasePool) getPoolMetricsRecorder() observability.Recorder {
	p.mu.RLock()
	rec := p.recorder
	p.mu.RUnlock()
	if recorder, ok := rec.(observability.Recorder); ok && recorder != nil {
		return recorder
	}
	return observability.GetDefaultRecorder("graph_pool")
}

func (p *BasePool) recordPoolMetric(name string, builder observability.Builder) {
	recorder := p.getPoolMetricsRecorder()
	if recorder == nil || !recorder.IsEnabled() {
		return
	}
	if err := recorder.Record(name, builder); err != nil {
		logging.LogSwallowedError(err)
	}
}

// buildPoolWaitMetric builds a metric for pool wait operations
func buildPoolWaitMetric(duration time.Duration) observability.Builder {
	return observability.NewBuilder("pool_wait").
		WithDuration(duration).
		WithTags("graph", "provider", "pool", "wait")
}

// buildConnectionAcquiredMetric builds a metric for connection acquisition
func buildConnectionAcquiredMetric(duration time.Duration) observability.Builder {
	return observability.NewBuilder("connection_acquired").
		WithDuration(duration).
		WithTags("graph", "provider", "pool", "connection", "acquired")
}

// buildConnectionReleasedMetric builds a metric for connection release
func buildConnectionReleasedMetric() observability.Builder {
	return observability.NewBuilder("connection_released").
		WithTags("graph", "provider", "pool", "connection", "released")
}

// buildPoolSizeChangeMetric builds a metric for pool size changes
func buildPoolSizeChangeMetric(active, idle, maxSize int) observability.Builder {
	return observability.NewBuilder("pool_size_change").
		WithField("active", active).
		WithField("idle", idle).
		WithField("max_size", maxSize).
		WithTags("graph", "provider", "pool", "size_change")
}
