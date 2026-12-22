package storage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
)

func TestAuditMetricsCollector_ConcurrentEventEmitterAndRecording(t *testing.T) {
	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()

	collector := NewAuditMetricsCollector(nil)
	require.NotNil(t, collector)

	ctx := context.Background()
	var emitted atomic.Int64

	emitterA := func(event map[string]any) error {
		emitted.Add(1)
		return nil
	}
	emitterB := func(event map[string]any) error {
		emitted.Add(1)
		return errors.New("simulated emitter failure")
	}

	const (
		workers    = 8
		iterations = 50
	)

	var wg sync.WaitGroup
	start := make(chan struct{})

	// Writers concurrently mutating eventEmitter and emitEvents.
	for i := 0; i < workers; i++ {
		id := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_audit_metrics_writer", "Concurrently update audit metrics event emitter").
			StartSimple(func() {
				defer wg.Done()
				<-start
				for j := 0; j < iterations; j++ {
					switch (id + j) % 4 {
					case 0:
						collector.SetEventEmitter(emitterA, true)
					case 1:
						collector.SetEventEmitter(emitterB, true)
					case 2:
						collector.SetEventEmitter(nil, true)
					default:
						collector.SetEventEmitter(emitterA, false)
					}
					collector.SetEmitEvents(j%2 == 0)
				}
			})
	}

	// Readers/emitters concurrently checking ShouldEmitEvents, emitting, and recording metrics.
	for i := 0; i < workers; i++ {
		id := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_audit_metrics_reader", "Concurrently read and record audit metrics").
			StartSimple(func() {
				defer wg.Done()
				<-start
				for j := 0; j < iterations; j++ {
					_ = collector.ShouldEmitEvents()
					collector.emitEvent(map[string]any{
						"worker": id,
						"iter":   j,
					})
					collector.RecordAuditEventCreation(ctx, "create_event", j%2 == 0, time.Microsecond, j%3 != 0)
					collector.RecordAuditEventValidation(j%2 == 0)
					collector.RecordAuditEventDuplicate()
					collector.RecordAuditEventMerged()
					_ = collector.GetSnapshot()
				}
			})
	}

	close(start)
	wg.Wait()

	snap := collector.GetSnapshot()
	expectedRecords := int64(workers * iterations)
	assert.Equal(t, expectedRecords, snap.EventsCreated)
	assert.Equal(t, expectedRecords, snap.EventsValidated)
	assert.Equal(t, expectedRecords, snap.EventsDuplicated)
	assert.Equal(t, expectedRecords, snap.EventsMerged)
}

func TestAuditMetricsCollector_EventEmitterBoundaries(t *testing.T) {
	collector := NewAuditMetricsCollector(nil)
	require.NotNil(t, collector)

	// Default state: disabled and nil emitter.
	assert.False(t, collector.ShouldEmitEvents())

	// Enabling with nil emitter must still report false and not panic on emitEvent.
	collector.SetEventEmitter(nil, true)
	assert.False(t, collector.ShouldEmitEvents())
	collector.emitEvent(map[string]any{"kind": "boundary_nil"})

	// Non-nil emitter with enabled=false must report false and not emit.
	var called atomic.Int32
	collector.SetEventEmitter(func(event map[string]any) error {
		called.Add(1)
		return nil
	}, false)
	assert.False(t, collector.ShouldEmitEvents())
	collector.emitEvent(map[string]any{"kind": "boundary_disabled"})

	// Enable via SetEmitEvents and verify emission occurs.
	emittedCh := make(chan struct{}, 1)
	collector.SetEventEmitter(func(event map[string]any) error {
		called.Add(1)
		select {
		case emittedCh <- struct{}{}:
		default:
		}
		return nil
	}, false)
	collector.SetEmitEvents(true)
	assert.True(t, collector.ShouldEmitEvents())
	collector.emitEvent(map[string]any{"kind": "boundary_enabled"})

	select {
	case <-emittedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for audit metric event emission")
	}
	assert.Equal(t, int32(1), called.Load())
}
