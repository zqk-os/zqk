package pipeline

import (
	"context"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

// IdleDetector defines an interface for detecting if an agent process is idle.
type IdleDetector interface {
	IsIdle(ctx context.Context, agentID string) (bool, error)
	MarkActive(ctx context.Context, agentID string) error
}

// ChatResponder defines an interface for engaging an idle agent.
type ChatResponder interface {
	Engage(ctx context.Context, agentID string, message string) error
}

// IdlePreventionOptions configures the IdlePrevention mechanism.
type IdlePreventionOptions struct {
	Detector      IdleDetector
	Responder     ChatResponder
	IdleThreshold time.Duration
	WakeupMessage string
}

// IdlePreventionMiddleware wraps a StageFunc (like AgentStage) to monitor and prevent agent idle stalling.
// It checks periodically if the agent is idle and engages it using the ChatResponder.
func IdlePreventionMiddleware(agentID string, opts IdlePreventionOptions, next StageFunc) StageFunc {
	return func(pctx *Context, payload any) (any, error) {
		if next == nil {
			return nil, fmt.Errorf("IdlePreventionMiddleware requires non-nil next stage")
		}
		baseCtx := context.Background()
		if pctx != nil && pctx.Ctx != nil {
			baseCtx = pctx.Ctx
		}
		ctx, cancel := context.WithCancel(baseCtx)
		defer cancel()

		localOpts := opts
		if localOpts.Detector == nil || localOpts.Responder == nil {
			return nil, fmt.Errorf("IdlePreventionMiddleware requires valid Detector and Responder")
		}

		if localOpts.IdleThreshold <= 0 {
			localOpts.IdleThreshold = 5 * time.Minute
		}
		if localOpts.WakeupMessage == "" {
			localOpts.WakeupMessage = "Agent is idle. Please provide a status update or continue execution."
		}
		tickInterval := localOpts.IdleThreshold / 2
		if tickInterval <= 0 {
			tickInterval = time.Millisecond
		}

		// Run idle monitor in background
		goroutinelabels.StartNamedGoroutine("idle-prevention", "prevent idle timeout", func() {
			func(ctx context.Context) {
				ticker := time.NewTicker(tickInterval)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						idle, err := localOpts.Detector.IsIdle(ctx, agentID)
						if err == nil && idle {
							// Attempt to wake up the agent
							if engageErr := localOpts.Responder.Engage(ctx, agentID, localOpts.WakeupMessage); engageErr != nil {
								logging.LogSwallowedError(engageErr)
							}
							// Optimistically mark as active to prevent spam
							if markErr := localOpts.Detector.MarkActive(ctx, agentID); markErr != nil {
								logging.LogSwallowedError(markErr)
							}
						}
					}
				}
			}(ctx)
		})

		// Execute the wrapped stage
		return next(pctx, payload)
	}
}
