package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	pkgcli "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/ux"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/diagnostics"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

const emptyValue = ""

// progressHeartbeatInterval is the maximum time the user can go without a progress message.
// Ensures we never leave the user wondering; matches pattern-cli and system check (5–7s).
const progressHeartbeatInterval = 5 * time.Second

// progressHeartbeatMaxDuration caps how long the heartbeat runs. Long-running commands (e.g. daemon
// "scheduler start" in foreground) would otherwise emit every 5s forever and flood diagnostics.jsonl.
const progressHeartbeatMaxDuration = 2 * time.Minute

const (
	progressStatusStarted    = "started"
	progressStatusInProgress = "in_progress"
)

// OperationTypeFromCommand returns a stable operation type string from cmd's full path,
// e.g. "zqk spec list" → "spec_list", "zqk object delete" → "object_delete".
// Use for coordinator events and metrics. Safe to call from RunE (cmd is in the tree).
func OperationTypeFromCommand(cmd *cobra.Command) string {
	path := cmd.CommandPath()
	parts := strings.Fields(path)
	if len(parts) < 2 {
		return "cli"
	}
	return strings.Join(parts[1:], "_")
}

// ClearSpinner stops the active terminal spinner immediately and clears the line.
func ClearSpinner() {
	ux.ClearSpinner()
}

// ClearLineIfInteractive writes a terminal line-clear escape only when w is an interactive TTY.
func ClearLineIfInteractive(w io.Writer) {
	ux.ClearLineIfInteractive(w)
}

// BindAsyncProgress sets cmd.RunE to run runE wrapped with RunWithAsyncProgress.
// Operation type is derived at runtime from cmd.CommandPath() so it stays correct
// for subcommands (e.g. "zqk spec list" → "spec_list"). Use for consistent async retrofit.
func BindAsyncProgress(cmd *cobra.Command, runE func(*cobra.Command, []string) error) {
	cmd.RunE = func(c *cobra.Command, args []string) error {
		return RunWithAsyncProgress(c, args, OperationTypeFromCommand(c), runE)
	}
}

// NewAsyncCommand creates a cobra.Command with Use, Short, Long, RunE wrapped with
// BindAsyncProgress, and common flags. Use for hand-built commands that follow the
// async pattern and need no custom flags or help builder.
func NewAsyncCommand(use, short, long string, runE func(*cobra.Command, []string) error) *cobra.Command {
	b := pkgcli.NewCommandBuilder(use).
		WithShort(short).
		WithLong(long).
		WithRunE(func(c *cobra.Command, args []string) error {
			return RunWithAsyncProgress(c, args, OperationTypeFromCommand(c), runE)
		})

	// Add common flags (assuming cli.AddCommonFlags is available in the package)
	b.WithCommonFlagsDefault(AddCommonFlags)

	return b.Build()
}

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

// progressHeartbeatLabel returns a user-facing label for heartbeat messages so daemon/long-running
// commands don't imply "still starting" (e.g. "Scheduler daemon running" not "Operation in progress: scheduler_start").
func progressHeartbeatLabel(operationType string) string {
	switch operationType {
	case "scheduler_start":
		return "Scheduler daemon running"
	case "mcp_serve":
		return "MCP server running"
	default:
		return fmt.Sprintf("Operation in progress: %s", operationType)
	}
}

// steadyStateHeartbeatInterval is the minimum cadence for emitting identical steady-state
// no-op heartbeats (old_status == new_status) when stage and message have not changed.
const steadyStateHeartbeatInterval = 5 * time.Minute

func formatProgressHeartbeatMsg(baseLabel, stage, message string) string {
	switch {
	case stage != emptyValue && message != emptyValue:
		return fmt.Sprintf("%s — %s: %s", baseLabel, stage, message)
	case message != emptyValue:
		return fmt.Sprintf("%s — %s", baseLabel, message)
	case stage != emptyValue:
		return fmt.Sprintf("%s — %s", baseLabel, stage)
	default:
		return baseLabel
	}
}

func drainProgressHelper(helper *coordination.ProgressHelper) {
	if err := helper.Drain(5 * time.Second); err != nil {
		logging.LogSwallowedError(err)
	}
}

func finishProgressCompletion(ctx context.Context, helper *coordination.ProgressHelper, duration time.Duration, msg string) {
	if err := helper.EmitCompletion(ctx, duration, msg, nil); err != nil {
		logging.LogSwallowedError(err)
	}
	drainProgressHelper(helper)
}

// runProgressHeartbeat emits a status message when stage/message changes or at a bounded steady-state cadence.
// Stops when ctx is cancelled (e.g. when runE returns) or after progressHeartbeatMaxDuration so daemon
// processes (e.g. scheduler start --foreground) do not flood the event log indefinitely.
func runProgressHeartbeat(
	ctx context.Context,
	helper *coordination.ProgressHelper,
	operationType string,
	state *progressState,
	interval time.Duration,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	deadline := time.Now().Add(progressHeartbeatMaxDuration)
	baseLabel := progressHeartbeatLabel(operationType)
	var lastMsg string
	var lastEmit time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Now().After(deadline) {
				return
			}
			stage, message := state.get()
			msg := formatProgressHeartbeatMsg(baseLabel, stage, message)
			now := time.Now()
			if msg == lastMsg && !lastEmit.IsZero() && now.Sub(lastEmit) < steadyStateHeartbeatInterval {
				continue
			}
			lastMsg = msg
			lastEmit = now
			// No-op liveness heartbeat: emit at debug level so human info logs stay signal-rich.
			if err := helper.EmitStatusChange(ctx, progressStatusInProgress, progressStatusInProgress, msg, map[string]any{"level": "debug"}); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	}
}

// RunWithAsyncProgress wraps a RunE with the async CLI pattern: ack (started) → run → complete or error.
// It attaches a validation progress callback to cmd.Context() so storage/validator can emit
// stage progress (e.g. "spec", "lifecycle"). A heartbeat goroutine emits status on a regular interval
// so the user is never left without feedback (no silent hangs).
func RunWithAsyncProgress(
	cmd *cobra.Command,
	args []string,
	operationType string,
	runE func(cmd *cobra.Command, args []string) error,
) error {
	ctx := concurrency.ContextOrBackground(cmd.Context())
	projectRoot := ResolveProjectRoot(".")
	profile := GetProfile(cmd)
	if profile == emptyValue {
		profile = string(pkgctx.ProfileHuman)
	}
	operationID := fmt.Sprintf("%s_%d", operationType, time.Now().UnixNano())
	helper := coordination.NewCoordinatorProgressHelper(projectRoot, operationID, operationType, profile)

	isConsoleInteractive := ux.IsInteractive() && profile == string(pkgctx.ProfileHuman)
	effectiveFormat := GetFormat(cmd)
	if effectiveFormat != emptyValue && effectiveFormat != FormatTable && effectiveFormat != "text" {
		isConsoleInteractive = false
	}
	if quietVal, err := cmd.Flags().GetBool("quiet"); err == nil && quietVal {
		isConsoleInteractive = false
	}

	var tracker *ux.StepTracker
	if isConsoleInteractive {
		tracker = ux.NewStepTracker(fmt.Sprintf("Running %s", operationType))
	}

	// Shared state so heartbeat can report latest stage/message
	var state progressState
	progressFn := func(stage, message string) {
		state.set(stage, message)
		if tracker != nil {
			if message != "" {
				tracker.Update(fmt.Sprintf("%s: %s", stage, message))
			} else {
				tracker.Update(stage)
			}
		}
		if err := helper.EmitStatusChange(ctx, progressStatusStarted, stage, message, nil); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	cmd.SetContext(pkgctx.WithValidationProgress(ctx, progressFn))

	// Heartbeat: emit status every N seconds so user never wonders what's going on
	heartbeatCtx, heartbeatCancel := context.WithCancel(ctx)
	defer heartbeatCancel()
	goroutinelabels.NewGoroutine("ProgressHeartbeat", "emit status every N seconds").StartSimple(func() { runProgressHeartbeat(heartbeatCtx, helper, operationType, &state, progressHeartbeatInterval) })

	// Setup SIGUSR1 handler for diagnostics capture (useful for long-running commands)
	// Diagnostics are written to .zqk/diagnostics/<operation_type>/
	diagnostics.SetupSignalHandler(ctx, projectRoot, operationType)

	start := time.Now()
	err := runE(cmd, args)
	duration := time.Since(start)

	heartbeatCancel() // stop heartbeat as soon as runE returns

	if err != nil {
		if tracker != nil {
			tracker.Fail(fmt.Sprintf("%s failed", operationType), err)
		}
		var exitCoder interface{ ExitCode() int }
		if errors.As(err, &exitCoder) && exitCoder.ExitCode() == 3 {
			finishProgressCompletion(ctx, helper, duration, "Complete with warnings")
			return err
		}
		if emitErr := helper.EmitError(ctx, err, "Operation failed", nil); emitErr != nil {
			logging.LogSwallowedError(emitErr)
		}
		drainProgressHelper(helper)
		return err
	}
	if tracker != nil {
		tracker.Complete(fmt.Sprintf("%s completed", operationType))
	}
	finishProgressCompletion(ctx, helper, duration, "Complete")
	return nil
}
