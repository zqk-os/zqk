package service

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/orchestration/ticker"
	"github.com/zqk-os/zqk/pkg/walutil"
)

// SynthesisService listens for intent events and triggers orchestration.
type SynthesisService struct {
	wal      *lifecycle.LifecycleEventWAL
	manager  orchestration.OrchestrationManager
	ticker   *ticker.ActivityTicker
	intentCh chan orchestration.RawIntent
}

// synthesisIntentWorkers caps concurrent ProcessIntent goroutines.
// previously one goroutine per WAL intent.
func synthesisIntentWorkers() int {
	return clampSynthesisIntentWorkers(runtime.GOMAXPROCS(0))
}

func clampSynthesisIntentWorkers(n int) int {
	if n < 1 {
		return 1
	}
	if n > 8 {
		return 8
	}
	return n
}

func normalizeRunContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func stopAndDrainTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func NewSynthesisService(wal *lifecycle.LifecycleEventWAL, manager orchestration.OrchestrationManager, t *ticker.ActivityTicker) *SynthesisService {
	return &SynthesisService{
		wal:     wal,
		manager: manager,
		ticker:  t,
	}
}

// Run monitors the WAL and processes intents.
func (s *SynthesisService) Run(ctx context.Context) error {
	if s == nil {
		return fmt.Errorf("synthesis service is nil")
	}
	if s.wal == nil {
		return fmt.Errorf("synthesis service WAL is nil")
	}
	if s.manager == nil {
		return fmt.Errorf("synthesis service manager is nil")
	}
	ctx = normalizeRunContext(ctx)
	logger := logging.NewEventLogger(ctx)

	if s.ticker != nil {
		goroutinelabels.NewGoroutine(orchestration.OpNameCapabilitySynthesis, "heartbeat").StartWithContext(ctx, func(gCtx context.Context) error {
			s.ticker.RunHeartbeat(gCtx, 30*time.Second)
			return nil
		})
	}

	workers := synthesisIntentWorkers()
	intentCh := make(chan orchestration.RawIntent, workers*2)
	s.intentCh = intentCh
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine(orchestration.OpNameCapabilitySynthesis, "process-intent-worker").
			StartWithContext(ctx, func(gCtx context.Context) error {
				for {
					select {
					case <-gCtx.Done():
						return gCtx.Err()
					case intent := <-intentCh:
						if _, err := s.manager.ProcessIntent(gCtx, intent); err != nil {
							logging.GetLoggerFromContext(gCtx).LogError(orchestration.ErrMsgSynthesisError, err)
						}
					}
				}
			})
	}

	cursor := walutil.ReplayCursor{}
	poll := lifecycle.WALIdlePollMin

	for {
		var delivered int
		next, err := s.wal.ReplayFromCursor(cursor, func(ev *lifecycle.LifecycleEvent) error {
			return s.handleReplayEvent(ctx, intentCh, ev, &delivered)
		})
		if err != nil {
			logging.FluentEvent(logger).Error(orchestration.ErrMsgSynthesisReplayFailed, err).Log()
		} else {
			cursor = next
		}

		if delivered > 0 {
			poll = lifecycle.WALIdlePollMin
		} else {
			poll = lifecycle.NextWALIdlePoll(poll)
		}

		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			stopAndDrainTimer(timer)
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *SynthesisService) handleReplayEvent(ctx context.Context, intentCh chan<- orchestration.RawIntent, ev *lifecycle.LifecycleEvent, delivered *int) error {
	if ev == nil {
		return nil
	}
	*delivered++
	if ev.EventType != orchestration.LogKeyIntentSubmission {
		return nil
	}

	if s.ticker != nil {
		s.ticker.Tick(orchestration.LogKeySynthesisAgent, orchestration.LogFmtOrchestratingIntent+ev.ID)
	}

	intent := orchestration.RawIntent{
		Signature: ev.ID,
		Payload:   map[string]any{objects.FieldKeyScope: ev.Scope},
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case intentCh <- intent:
	}
	return nil
}
