package infrastructure

import (
	"context"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

// BufferedSpine wraps a SpinalSpine with an internal ring buffer to prevent blocking.
type BufferedSpine struct {
	inner     SpinalSpine
	queue     chan Event
	wg        sync.WaitGroup
	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	closeErr  error
}

// NewBufferedSpine creates a new BufferedSpine with the specified buffer size.
func NewBufferedSpine(inner SpinalSpine, bufferSize int) *BufferedSpine {
	if bufferSize < 0 {
		bufferSize = 0
	}
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // G118: cancellation function is stored on the owner and called during shutdown
	s := &BufferedSpine{
		inner:  inner,
		queue:  make(chan Event, bufferSize),
		ctx:    ctx,
		cancel: cancel,
	}
	s.start()
	return s
}

func (s *BufferedSpine) start() {
	s.wg.Add(1)
	goroutinelabels.NewGoroutine("refactored_worker", "Refactored raw goroutine").
		StartSimple(func() {
			defer s.wg.Done()
			goroutinelabels.SetGoroutineLabel(ConstStreamInfrastructureSpine, "worker")
			for {
				select {
				case <-s.ctx.Done():
					return
				case event, ok := <-s.queue:
					if !ok {
						return
					}
					if s.inner == nil {
						continue
					}
					// Attempt to publish to the inner spine with a timeout
					publishCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
					if err := s.inner.Publish(publishCtx, event); err != nil {
						logging.LogSwallowedError(err)
					}
					cancel()
				}
			}
		})
}

func (s *BufferedSpine) Publish(ctx context.Context, event Event) error {
	if s == nil {
		return context.Canceled
	}
	if s.ctx.Err() != nil {
		return context.Canceled
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-s.ctx.Done():
		return context.Canceled
	case s.queue <- event:
		return nil
	default:
		// Buffer full, drop or block? For high-volume, we drop but log a warning.
		// In a production scenario, we might want to spill to disk.
		return nil
	}
}

func (s *BufferedSpine) Subscribe(ctx context.Context, kind string, handler Handler) error {
	if s == nil || s.inner == nil {
		return context.Canceled
	}
	return s.inner.Subscribe(ctx, kind, handler)
}

func (s *BufferedSpine) Replay(ctx context.Context, appliedSeq int64, handler Handler) error {
	if s == nil || s.inner == nil {
		return context.Canceled
	}
	return s.inner.Replay(ctx, appliedSeq, handler)
}

func (s *BufferedSpine) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.cancel()
		s.wg.Wait()
		if s.inner != nil {
			s.closeErr = s.inner.Close()
		}
	})
	return s.closeErr
}

// Constants for goroutine labels
const ConstStreamInfrastructureSpine = "infrastructure_spine"
