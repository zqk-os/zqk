package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/diagnostics"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

// ProgressHeartbeatInterval is the maximum time the user can go without a progress message.
// See docs/architecture/CLI_ASYNC_AND_PROGRESS.md.
const ProgressHeartbeatInterval = 5 * time.Second

const (
	statusStarted              = "started"
	statusInProgress           = "in_progress"
	emptyProgressValue         = ""
	messageOpPrefix            = "Operation in progress: %s"
	messageOpStage             = "Operation in progress: %s — %s: %s"
	messageOpDetail            = "Operation in progress: %s — %s"
	completeMessage            = "Complete"
	errorMessage               = "Operation failed"
	goroutineProgressHeartbeat = "dispatch_progress_heartbeat"
	goroutineHeartbeatFmt      = "heartbeat for %s"
)

// progressState holds the latest stage/message for heartbeat emission. Safe for concurrent use.
type progressState struct {
	mu      sync.Mutex
	stage   string
	message string
}

func (p *progressState) set(stage, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stage = stage
	p.message = message
}

func (p *progressState) get() (stage, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stage, p.message
}

func runProgressHeartbeat(
	ctx context.Context,
	helper *coordination.ProgressHelper,
	operationType string,
	state *progressState,
	interval time.Duration,
) {
	if interval <= 0 {
		interval = ProgressHeartbeatInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	runProgressHeartbeatWithTicks(ctx, helper, operationType, state, ticker.C, nil)
}

func formatHeartbeatMessage(operationType, stage, message string) string {
	switch {
	case stage != emptyProgressValue && message != emptyProgressValue:
		return fmt.Sprintf(messageOpStage, operationType, stage, message)
	case message != emptyProgressValue:
		return fmt.Sprintf(messageOpDetail, operationType, message)
	case stage != emptyProgressValue:
		return fmt.Sprintf(messageOpDetail, operationType, stage)
	default:
		return fmt.Sprintf(messageOpPrefix, operationType)
	}
}

func logProgressEmitError(phase string, err error) {
	if err == nil {
		return
	}
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Debug(fmt.Sprintf("dispatch progress %s emit failed: %v", phase, err)).Log()
}

func runProgressHeartbeatWithTicks(
	ctx context.Context,
	helper *coordination.ProgressHelper,
	operationType string,
	state *progressState,
	ticks <-chan time.Time,
	onTick func(),
) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			stage, message := state.get()
			msg := formatHeartbeatMessage(operationType, stage, message)
			logProgressEmitError("heartbeat", helper.EmitStatusChange(ctx, statusStarted, statusInProgress, msg, nil))
			if onTick != nil {
				onTick()
			}
		}
	}
}

// runWithProgress runs runner with progress callback on context and heartbeat to the Coordinator.
// Kept in pkg/dispatch to avoid import cycle (pkg/cli -> coordination -> storage -> pkg/cli).
func runWithProgress(
	ctx context.Context,
	item *WorkItem,
	runner func(ctx context.Context) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if item.Profile == emptyProgressValue {
		item.Profile = string(pkgctx.ProfileHuman)
	}
	helper := coordination.NewCoordinatorProgressHelper(
		item.ProjectRoot, item.OperationID, item.OperationType, item.Profile,
	)

	var state progressState
	progressFn := func(stage, message string) {
		state.set(stage, message)
		logProgressEmitError("status_change", helper.EmitStatusChange(ctx, statusStarted, stage, message, nil))
	}
	ctxWithProgress := pkgctx.WithValidationProgress(ctx, progressFn)

	heartbeatCtx, heartbeatCancel := context.WithCancel(ctx)
	defer heartbeatCancel()
	goroutinelabels.NewGoroutine(goroutineProgressHeartbeat, fmt.Sprintf(goroutineHeartbeatFmt, item.OperationType)).
		StartSimple(func() {
			runProgressHeartbeat(heartbeatCtx, helper, item.OperationType, &state, ProgressHeartbeatInterval)
		})

	diagnostics.SetupSignalHandler(ctxWithProgress, item.ProjectRoot, item.OperationType)

	start := time.Now()
	err := runner(ctxWithProgress)
	duration := time.Since(start)

	heartbeatCancel()

	if err != nil {
		var exitCoder interface{ ExitCode() int }
		if errors.As(err, &exitCoder) && exitCoder.ExitCode() == 3 {
			logProgressEmitError("completion_with_warnings", helper.EmitCompletion(ctxWithProgress, duration, "Complete with warnings", nil))
			return err
		}
		logProgressEmitError("error", helper.EmitError(ctxWithProgress, err, errorMessage, nil))
		return err
	}
	logProgressEmitError("completion", helper.EmitCompletion(ctxWithProgress, duration, completeMessage, nil))
	return nil
}
