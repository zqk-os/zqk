package cli

import (
	"io"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

// GetTimeoutHook returns the global timeout hook instance
func GetTimeoutHook() *TimeoutHook {
	hookOnce.Do(func() {
		globalTimeoutHook = NewTimeoutHook()
	})
	return globalTimeoutHook
}

// NewTimeoutHook creates a new timeout hook
func NewTimeoutHook() *TimeoutHook {
	return &TimeoutHook{
		enabled:         true,
		maxTimeout:      24 * time.Hour, // Default max timeout (permits long-running swarm / daemon commands)
		commandTimeouts: make(map[string]time.Duration),
		logger:          logging.NewEventLogger(pkgctx.NewSystemContext()),
		timeoutConfig:   nil, // Use global config by default
	}
}

// SetEnabled enables or disables the timeout hook
func (h *TimeoutHook) SetEnabled(enabled bool) {
	if h == nil {
		return
	}
	_ = concurrency.RunInLockWithLogger(
		&h.mu, LockNameTimeoutHookSetEnabled, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			h.enabled = enabled
			return nil
		},
	)
}

// SetMaxTimeout sets the maximum timeout for commands
func (h *TimeoutHook) SetMaxTimeout(timeout time.Duration) {
	if h == nil || timeout < 0 {
		return
	}
	_ = concurrency.RunInLockWithLogger(
		&h.mu, LockNameTimeoutHookSetMaxTimeout, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			h.maxTimeout = timeout
			return nil
		},
	)
}

// SetCommandTimeout sets a specific timeout for a command (e.g., "mcp serve" -> 5m)
// This overrides the default timeout calculation for that specific command
func (h *TimeoutHook) SetCommandTimeout(command string, timeout time.Duration) {
	if h == nil || timeout < 0 {
		return
	}
	_ = concurrency.RunInLockWithLogger(
		&h.mu, LockNameTimeoutHookSetCommandTimeout, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if h.commandTimeouts == nil {
				h.commandTimeouts = make(map[string]time.Duration)
			}
			h.commandTimeouts[command] = timeout
			return nil
		},
	)
}

// SetMetricsStore sets the metrics store
func (h *TimeoutHook) SetMetricsStore(store MetricsStore) {
	if h == nil {
		return
	}
	_ = concurrency.RunInLockWithLogger(
		&h.mu, LockNameTimeoutHookSetMetricsStore, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			h.metricsStore = store
			return nil
		},
	)
}

// getMetricsStore returns the configured metrics store safely under read lock.
func (h *TimeoutHook) getMetricsStore() MetricsStore {
	if h == nil {
		return nil
	}
	return concurrency.WithRLocked(&h.mu, func() MetricsStore {
		return h.metricsStore
	})
}

// getTimeoutConfig returns the timeout configuration (uses global config if hook config is nil)
func (h *TimeoutHook) getTimeoutConfig() *CommandTimeoutConfig {
	if h == nil {
		return globalTimeoutConfig
	}
	h.mu.RLock()
	cfg := h.timeoutConfig
	h.mu.RUnlock()
	if cfg != nil {
		return cfg
	}
	return globalTimeoutConfig
}

// SetIdleShutdownWriter sets an optional diagnostic writer for idle-timeout shutdown lines.
// Passing nil restores the default os.Stderr destination.
func (h *TimeoutHook) SetIdleShutdownWriter(w io.Writer) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.idleShutdownWriter = w
	h.mu.Unlock()
}

func (h *TimeoutHook) getIdleShutdownWriter() io.Writer {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	w := h.idleShutdownWriter
	h.mu.RUnlock()
	return w
}

// Wait blocks until all asynchronous metrics recordings and any underlying store flushes have completed.
func (h *TimeoutHook) Wait() {
	if h == nil {
		return
	}
	h.wg.Wait()
	if store := h.getMetricsStore(); store != nil {
		if flusher, ok := store.(interface{ WaitForFlushes() }); ok {
			flusher.WaitForFlushes()
		}
	}
}
