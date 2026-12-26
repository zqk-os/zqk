package ambience

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

const defaultAggregatorWindow = 100 * time.Millisecond

// SignalAggregator implements AnticipatoryEngine but aggregates multiple events
// over a time window to produce a higher confidence intent.
type SignalAggregator struct {
	mesh       EventMesh
	mu         sync.Mutex
	events     []AmbientEvent
	window     time.Duration
	flushCount int
	cancel     context.CancelFunc
	running    bool
	flushCh    chan []AmbientEvent
	wg         sync.WaitGroup
	emptyTicks atomic.Int32
}

func NewSignalAggregator(mesh EventMesh, window time.Duration, flushCount int) *SignalAggregator {
	if window <= 0 {
		window = defaultAggregatorWindow
	}
	if flushCount <= 0 {
		flushCount = 1
	}
	return &SignalAggregator{
		mesh:       mesh,
		window:     window,
		flushCount: flushCount,
		flushCh:    make(chan []AmbientEvent, 10),
	}
}

func (s *SignalAggregator) Start(ctx context.Context) error {
	if s == nil || s.mesh == nil {
		return fmt.Errorf("ambience: signal aggregator mesh is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = true
	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.mu.Unlock()

	ch, err := s.mesh.Subscribe(ctx, []EventType{EventFileModified, EventFocusChanged, EventTestFailed})
	if err != nil {
		cancel()
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.mu.Unlock()
		return err
	}

	s.wg.Add(1)
	goroutinelabels.NewGoroutine("ambience.aggregator_loop", "aggregating ambient signals").StartSimple(func() {
		defer s.wg.Done()
		s.loop(ctx, ch)
	})
	return nil
}

func (s *SignalAggregator) loop(ctx context.Context, ch <-chan AmbientEvent) {
	window := s.window
	if window <= 0 {
		window = defaultAggregatorWindow
	}
	ticker := time.NewTicker(window)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			s.mu.Lock()
			s.events = append(s.events, ev)
			if len(s.events) >= s.flushCount {
				eventsToFlush := s.events
				s.events = nil
				s.mu.Unlock()
				s.flush(eventsToFlush)
			} else {
				s.mu.Unlock()
			}
		case <-ticker.C:
			s.mu.Lock()
			if len(s.events) > 0 {
				eventsToFlush := s.events
				s.events = nil
				s.mu.Unlock()
				s.flush(eventsToFlush)
			} else {
				s.mu.Unlock()
				s.emptyTicks.Add(1)
			}
		}
	}
}

func (s *SignalAggregator) flush(events []AmbientEvent) {
	select {
	case s.flushCh <- events:
	default:
	}
}

func (s *SignalAggregator) Stop() error {
	s.mu.Lock()
	if s.running && s.cancel != nil {
		s.cancel()
		s.running = false
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

func (s *SignalAggregator) PredictIntent(event AmbientEvent) (Intent, error) {
	// Dummy implementation for AnticipatoryEngine
	return Intent{}, nil
}

// Aggregated returns a channel that receives aggregated slices of events.
func (s *SignalAggregator) Aggregated() <-chan []AmbientEvent {
	return s.flushCh
}
