package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
)

// Global variable to store timeout reset function and context (for server commands)
var (
	timeoutResetFuncMu sync.Mutex
	timeoutResetFunc   func()
	serverContext      context.Context // Context for server commands (cancelled on timeout)
)

// setTimeoutResetFunc sets the timeout reset function (thread-safe)
func setTimeoutResetFunc(fn func()) {
	_ = concurrency.RunInLockWithLogger(
		&timeoutResetFuncMu, LockNameTimeoutHookSetResetFunc, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			timeoutResetFunc = fn
			return nil
		},
	)
}

// ResetTimeout resets the timeout for the current server command (if any)
// This should be called whenever the server receives client activity
func ResetTimeout() {
	var resetFunc func()
	_ = concurrency.RunInLockWithLogger(
		&timeoutResetFuncMu, LockNameTimeoutHookGetResetFunc, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			resetFunc = timeoutResetFunc
			return nil
		},
	)
	if resetFunc != nil {
		resetFunc()
	}
}

// setServerContext stores the server context (for graceful shutdown on timeout)
func setServerContext(ctx context.Context) {
	_ = concurrency.RunInLockWithLogger(
		&timeoutResetFuncMu, LockNameTimeoutHookSetServerContext, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			serverContext = ctx
			return nil
		},
	)
}

// GetServerContext returns the current server context (for checking cancellation)
func GetServerContext() context.Context {
	var ctx context.Context
	_ = concurrency.RunInLockWithLogger(
		&timeoutResetFuncMu, LockNameTimeoutHookGetServerContext, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			ctx = serverContext
			return nil
		},
	)
	return ctx
}

func createResettableTimeoutContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 || timeout > 1000*time.Hour {
		// Effectively infinite timeout - use system context without inheriting any parent deadline.
		return context.WithCancel(pkgctx.NewSystemContext()) //nolint:gosec // G118: caller owns and invokes cancel
	}
	return context.WithTimeout(parent, timeout) //nolint:gosec // G118: caller owns and invokes cancel
}

func (h *TimeoutHook) emitIdleShutdownDiagnostic(normalizedCmd string, timeout time.Duration, reason string) {
	w := h.getIdleShutdownWriter()
	if w == nil {
		w = os.Stderr
	}
	mcpConfigDisplay := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile))
	msg := fmt.Sprintf("[MCP_WARN] %s shutting down due to idle_timeout=%s (reason=%s; set mcp_server.idle_timeout: \"0\" in %s to disable)\n",
		normalizedCmd, timeout.String(), reason, mcpConfigDisplay)
	if _, err := io.WriteString(w, msg); err != nil && h.logger != nil {
		h.logger.LogWarning("Failed to write idle shutdown diagnostic", logging.Error(err))
	}
}

func (h *TimeoutHook) handleResettableIdleTimeout(timeoutCtx context.Context, cancel context.CancelFunc, errChan <-chan error, command, normalizedCmd string, initialTimeout time.Duration) {
	baseline := h.getBaselineDuration(normalizedCmd)
	timeoutErrStr := ""
	if timeoutErr := timeoutCtx.Err(); timeoutErr != nil {
		timeoutErrStr = timeoutErr.Error()
	}
	if h.logger != nil {
		h.logger.LogWarning("Server shutting down due to idle_timeout (no client activity)",
			logging.String("command", normalizedCmd),
			logging.String("full_command", command),
			logging.String("idle_timeout", initialTimeout.String()),
			logging.String("timeout", initialTimeout.String()),
			logging.String("baseline_duration", baseline.String()),
			logging.String("reason", "idle_timeout"),
			logging.String("timeout_error", timeoutErrStr),
			logging.String("trace", "timeout_expired_in_timeout_hook"))
	}
	h.emitIdleShutdownDiagnostic(normalizedCmd, initialTimeout, "idle_timeout")

	// Signal the server to shutdown gracefully by cancelling the context.
	cancel()
	// Wait briefly for the command to finish before exiting cleanly.
	waitTimer := time.NewTimer(100 * time.Millisecond)
	select {
	case <-errChan:
		if !waitTimer.Stop() {
			select {
			case <-waitTimer.C:
			default:
			}
		}
	case <-waitTimer.C:
	}
}

// wrapCommandWithResettableTimeout wraps a command execution with a resettable timeout.
// This is used for server commands where the timeout should reset on client activity.
func (h *TimeoutHook) wrapCommandWithResettableTimeout(ctx context.Context, command, normalizedCmd string, args []string, cmdCtx *CommandContext, fn func() error, startTime time.Time, initialTimeout time.Duration) error {
	if h == nil {
		return errfmt.Errorf("timeout hook is nil")
	}
	if fn == nil {
		return errfmt.Errorf("command function is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	resetChan := make(chan struct{}, 1)
	timeoutCtx, cancel := createResettableTimeoutContext(ctx, initialTimeout)
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()

	setTimeoutResetFunc(func() {
		select {
		case resetChan <- struct{}{}:
		default:
		}
	})
	setServerContext(timeoutCtx)
	defer func() {
		setTimeoutResetFunc(nil)
		setServerContext(context.Background())
	}()

	errChan := make(chan error, 1)
	sigChan, stopSig := setupInterruptSignal()
	defer stopSig()

	var (
		timedOut bool
		exitCode int
		execErr  error
	)

	goroutinelabels.NewGoroutine("command_executor", fmt.Sprintf("executing command: %s", normalizedCmd)).
		StartSimple(func() {
			errChan <- fn()
		})

	for {
		select {
		case execErr = <-errChan:
			if timedOut {
				execErr = nil
				exitCode = 0
			} else if execErr != nil {
				exitCode = 1
			}
			goto done
		case <-timeoutCtx.Done():
			timedOut = true
			execErr = nil
			exitCode = 0
			h.handleResettableIdleTimeout(timeoutCtx, cancel, errChan, command, normalizedCmd, initialTimeout)
			goto done
		case <-resetChan:
			if h.logger != nil {
				h.logger.LogDebug("Resetting server timeout due to client activity",
					logging.String("command", normalizedCmd),
					logging.String("timeout", initialTimeout.String()))
			}
			oldCancel := cancel
			timeoutCtx, cancel = createResettableTimeoutContext(ctx, initialTimeout)
			setServerContext(timeoutCtx)
			if oldCancel != nil {
				oldCancel()
			}
		case <-sigChan:
			cancel()
			execErr = errfmt.Errorf("command interrupted")
			exitCode = 130
			goto done
		}
	}

done:
	if cancel != nil {
		cancel()
	}
	h.recordExecutionMetric(command, normalizedCmd, args, cmdCtx, startTime, execErr, timedOut, exitCode)
	return execErr
}
