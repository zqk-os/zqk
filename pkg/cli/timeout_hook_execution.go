package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// isAggressiveRetentionTolerance returns true when the command is retention-tolerance with
// --batch-size >= 5000 and --max-batches >= 20 (one-off aggressive cleanup).
func isAggressiveRetentionTolerance(normalizedCmd string, args []string) bool {
	if !matchesCommandPrefix(normalizedCmd, "system retention-tolerance") &&
		!matchesCommandPrefix(normalizedCmd, "retention-tolerance") {
		return false
	}
	var batchSize, maxBatches int
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "--batch-size":
			if n, err := strconv.Atoi(args[i+1]); err == nil {
				batchSize = n
			}
		case "--max-batches":
			if n, err := strconv.Atoi(args[i+1]); err == nil {
				maxBatches = n
			}
		}
	}
	return batchSize >= 5000 && maxBatches >= 20
}

// WrapCommand wraps a command execution with timeout and metrics tracking.
// The runner receives the execution context (with timeout when applicable) so that blocking
// operations (e.g. list/count semaphore) can be cancelled when the timeout fires.
func (h *TimeoutHook) WrapCommand(ctx context.Context, command string, args []string, fn func(execCtx context.Context) error) error {
	return h.WrapCommandWithContext(ctx, command, args, nil, fn)
}

const timeoutFlagPrefix = "--timeout="

// parseTimeoutValue parses a --timeout flag value as either a Go duration (e.g. "150s", "3m", "0")
// or non-negative integer seconds (e.g. "180").
func parseTimeoutValue(raw string) (time.Duration, bool) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return 0, false
	}
	if val == "0" {
		return 0, true
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil && secs >= 0 {
		if secs > math.MaxInt64/int64(time.Second) {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if parsed, err := time.ParseDuration(val); err == nil && parsed >= 0 {
		return parsed, true
	}
	return 0, false
}

// parseTimeoutFlag extracts timeout value from command context and args
func (h *TimeoutHook) parseTimeoutFlag(cmdCtx *CommandContext, args []string) (timeout time.Duration, explicitlySet bool) {
	timeout, explicitlySet, fromEnv := h.parseTimeoutFlagWithSource(cmdCtx, args)
	if fromEnv {
		return timeout, explicitlySet
	}
	return timeout, explicitlySet
}

// parseTimeoutFlagWithSource extracts timeout value from command context, args, or env,
// returning whether the value originated from ZQK_PRECOMMIT_TIMEOUT.
func (h *TimeoutHook) parseTimeoutFlagWithSource(cmdCtx *CommandContext, args []string) (timeout time.Duration, explicitlySet bool, fromEnv bool) {
	// Check cmdCtx.Flags first (highest priority)
	if cmdCtx != nil && cmdCtx.Flags != nil {
		if timeoutVal, ok := cmdCtx.Flags["timeout"]; ok {
			explicitlySet = true
			switch v := timeoutVal.(type) {
			case time.Duration:
				timeout = v
			case string:
				if parsed, ok := parseTimeoutValue(v); ok {
					timeout = parsed
				}
			}
		}
	}

	// Also check args directly for --timeout / --timeout=<val> flag (fallback if not in cmdCtx)
	if timeout == 0 {
		for i, arg := range args {
			if arg == "--timeout" && i+1 < len(args) {
				explicitlySet = true
				if parsed, ok := parseTimeoutValue(args[i+1]); ok {
					timeout = parsed
					break
				}
			} else if strings.HasPrefix(arg, timeoutFlagPrefix) {
				explicitlySet = true
				if parsed, ok := parseTimeoutValue(strings.TrimPrefix(arg, timeoutFlagPrefix)); ok {
					timeout = parsed
					break
				}
			}
		}
	}

	// Check if explicitly set (even if value is 0)
	if !explicitlySet {
		if cmdCtx != nil && cmdCtx.Flags != nil {
			if _, exists := cmdCtx.Flags["timeout"]; exists {
				explicitlySet = true
			}
		}
		if !explicitlySet {
			for i, arg := range args {
				if (arg == "--timeout" && i+1 < len(args)) || strings.HasPrefix(arg, timeoutFlagPrefix) {
					explicitlySet = true
					break
				}
			}
		}
	}

	// Check if ZQK_PRECOMMIT_TIMEOUT environment variable is set
	if timeout == 0 && !explicitlySet {
		if precommitTimeout, ok := zqkenv.ParsePrecommitTimeout(); ok {
			timeout = precommitTimeout
			explicitlySet = true
			fromEnv = true
		}
	}

	return timeout, explicitlySet, fromEnv
}

func (h *TimeoutHook) isEnabled() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.enabled
}

func (h *TimeoutHook) logDebug(msg string, fields ...logging.Field) {
	if h != nil && h.logger != nil {
		h.logger.LogDebug(msg, fields...)
	}
}

func (h *TimeoutHook) logWarning(msg string, fields ...logging.Field) {
	if h != nil && h.logger != nil {
		h.logger.LogWarning(msg, fields...)
	}
}

// applyUserTimeoutOverride applies user-specified timeout override if provided.
func (h *TimeoutHook) applyUserTimeoutOverride(timeout time.Duration, userTimeout time.Duration, timeoutExplicitlySet bool, normalizedCmd string) time.Duration {
	res := timeoutResolution{duration: timeout, source: timeoutSourceFallbackDefault}
	return h.applyUserTimeoutOverrideWithResolution(res, userTimeout, timeoutExplicitlySet, false, normalizedCmd).duration
}

// applyUserTimeoutOverrideWithResolution applies user-specified timeout override and preserves source attribution.
func (h *TimeoutHook) applyUserTimeoutOverrideWithResolution(base timeoutResolution, userTimeout time.Duration, timeoutExplicitlySet bool, fromEnv bool, normalizedCmd string) timeoutResolution {
	if !timeoutExplicitlySet {
		return base
	}

	src := timeoutSourceExplicitFlag
	if fromEnv {
		src = timeoutSourceExplicitEnv
	}

	if userTimeout > 0 {
		// CRITICAL: For system check with --auto-fix, enforce minimum 2-minute timeout
		// Metrics show 100% error rate for --auto-fix with short timeouts (30s, 60s)
		// Auto-fix operations require time to apply fixes, so short timeouts always fail
		if matchesCommandPrefix(normalizedCmd, "system check") && hasCommandFlag(normalizedCmd, "--auto-fix") {
			minAutoFixTimeout := 2 * time.Minute
			if userTimeout < minAutoFixTimeout {
				h.logDebug("User timeout too short for --auto-fix, enforcing minimum",
					logging.String("command", normalizedCmd),
					logging.String("user_timeout", userTimeout.String()),
					logging.String("enforced_timeout", minAutoFixTimeout.String()))
				return timeoutResolution{
					duration: minAutoFixTimeout,
					source:   timeoutSourceExplicitAutoFixMinimum,
					detail:   fmt.Sprintf("raised from %v", userTimeout),
				}
			}
		}
		h.logDebug("Using user-specified timeout",
			logging.String("command", normalizedCmd),
			logging.String("timeout", userTimeout.String()))
		return timeoutResolution{
			duration: userTimeout,
			source:   src,
		}
	}

	// User explicitly set timeout to 0 (disable timeout)
	h.logDebug("Timeout disabled by user (--timeout 0)",
		logging.String("command", normalizedCmd))
	return timeoutResolution{
		duration: 0,
		source:   src,
		detail:   "disabled (0)",
	}
}

// mcpLongLivedCommands are MCP commands that must outlive the child timeout: ensure/supervise
// start them with a non-zqk parent (python), which otherwise hits the 2m childMaxTimeout and kills
// the TCP listener (~"transport closed"). Same lifecycle as mcp serve → idle_timeout in
// .zqk/mcp/config.yaml.
var mcpLongLivedCommands = []string{
	"mcp serve",
	"mcp daemon",
	"mcp proxy",
	"mcp supervise",   // supervise --loop must not die under childMaxTimeout when spawned detached
	"mcp ide-adapter", // Cursor/IDE stdio bridge; parent is the IDE, not zqk
	"mcp cursor-adapter",
}

// otherDaemonCommands are the non-MCP commands that run until stopped.
var otherDaemonCommands = []string{
	"daemon run",
	"scheduler start",
	"kernel steward daemon",
	"ambient daemon",
	"agent seat-worker",
	"system truth-sentinel",
	zqkenv.PrivilegedWriterDaemonCommandFragment(),
	"feed watch",        // long-lived MCP subscriber; auto-timeout must not kill the seat watcher
	"agent feed watch",  // declared alias of `feed watch` (cmd/zqk/agent/agent.go)
	"feed serve",        // long-lived HTTP feed API server; runs indefinitely unless --timeout > 0
	"agent feed serve",  // declared alias of `feed serve` (cmd/zqk/agent/agent.go)
	"agent orchestrate", // multi-task priority plan orchestrator; runs until plan completes
	"state stream",      // long-lived telemetry stream; runs until user interrupts (Ctrl+C)
	"ui",                // interactive full-screen terminal mission control
}

// globalValueFlags lists leading root flags whose value may appear as the next separate token.
var globalValueFlags = map[string]struct{}{
	"--context":            {},
	"--format":             {},
	"-f":                   {},
	"--timeout":            {},
	"--profile":            {},
	"--project":            {},
	"--project-root":       {},
	"--test-id":            {},
	"--cpuprofile":         {},
	"--cpu-profile":        {},
	"--goroutine-profile":  {},
	"--goroutines-profile": {},
}

// isExecutablePrefixToken reports whether tok looks like the CLI binary name or path rather than
// a subcommand token, so bare normalized commands like "grep ui" never strip "grep".
func isExecutablePrefixToken(tok string) bool {
	if tok == "" {
		return false
	}
	if strings.ContainsAny(tok, `/\`) {
		return true
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(tok), ".exe"))
	if base == "zqk" || strings.HasPrefix(base, "zqk-") || base == "zcom" || base == "bin" {
		return true
	}
	cliName := strings.ToLower(strings.TrimSuffix(paths.CLIName(), ".exe"))
	return cliName != "" && (base == cliName || strings.HasPrefix(base, cliName+"-"))
}

// commandPathTokens returns normalizedCmd tokens starting at the command path after stripping an
// optional executable prefix and any leading global flags (including separate flag values).
func commandPathTokens(normalizedCmd string) []string {
	tokens := strings.Fields(normalizedCmd)
	if len(tokens) == 0 {
		return nil
	}
	start := 0
	if isExecutablePrefixToken(tokens[0]) {
		start = 1
	}
	for i := start; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--" {
			return nil
		}
		if strings.HasPrefix(tok, "-") {
			if !strings.Contains(tok, "=") {
				if _, takesValue := globalValueFlags[tok]; takesValue && i+1 < len(tokens) && !strings.HasPrefix(tokens[i+1], "-") {
					i++
				}
			}
			continue
		}
		return tokens[i:]
	}
	return nil
}

// matchesCommandPrefix reports whether normalizedCmd starts with fragment on exact command-path
// token boundaries (after stripping an optional executable prefix and leading global flags).
func matchesCommandPrefix(normalizedCmd, fragment string) bool {
	fragTokens := strings.Fields(fragment)
	if len(fragTokens) == 0 {
		return false
	}
	cmdTokens := commandPathTokens(normalizedCmd)
	if len(cmdTokens) < len(fragTokens) {
		return false
	}
	for i, ft := range fragTokens {
		if cmdTokens[i] != ft {
			return false
		}
	}
	return true
}

// hasCommandFlag reports whether flag appears as an exact token before any "--" separator.
func hasCommandFlag(normalizedCmd, flag string) bool {
	for _, tok := range strings.Fields(normalizedCmd) {
		if tok == "--" {
			break
		}
		if tok == flag {
			return true
		}
	}
	return false
}

// isMCPLongLivedCommand reports whether the command is an MCP process that must not be killed by
// the child timeout.
func isMCPLongLivedCommand(normalizedCmd string) bool {
	return containsAnyCommand(normalizedCmd, mcpLongLivedCommands)
}

// isDaemonCommand reports whether the command runs until stopped rather than to completion.
func isDaemonCommand(normalizedCmd string) bool {
	return isMCPLongLivedCommand(normalizedCmd) || containsAnyCommand(normalizedCmd, otherDaemonCommands)
}

var longRunningServerExtraCommands = []string{
	"broker serve",
	"system ambient-daemon",
	"system semantic-bridge-daemon",
	"system fs-watcher-daemon",
}

// isLongRunningServerCommand reports whether the command is a long-running server/daemon
// whose wall-clock lifetime must not distort command duration metrics (#3824).
func isLongRunningServerCommand(normalizedCmd string) bool {
	return isDaemonCommand(normalizedCmd) || containsAnyCommand(normalizedCmd, longRunningServerExtraCommands)
}

// containsAnyCommand reports whether normalizedCmd matches any of the given command fragments on
// command-prefix token boundaries.
func containsAnyCommand(normalizedCmd string, fragments []string) bool {
	for _, fragment := range fragments {
		if matchesCommandPrefix(normalizedCmd, fragment) {
			return true
		}
	}
	return false
}

// handleDaemonCommandTimeout handles timeout logic for daemon/server commands
func (h *TimeoutHook) handleDaemonCommandTimeout(ctx context.Context, command, normalizedCmd string, args []string, cmdCtx *CommandContext, fn func(execCtx context.Context) error, startTime time.Time, timeout time.Duration, timeoutExplicitlySet bool) (bool, error) {
	isMCPLongLived := isMCPLongLivedCommand(normalizedCmd)

	if !isDaemonCommand(normalizedCmd) {
		return false, nil
	}

	if isMCPLongLived {
		if cfgErr := h.ValidateMCPCommandConfig(normalizedCmd); cfgErr != nil {
			return true, cfgErr
		}
		err := h.wrapCommandWithResettableTimeout(ctx, command, normalizedCmd, args, cmdCtx, func() error { return fn(ctx) }, startTime, timeout)
		return true, err
	}

	// For scheduler start and other daemon commands, disable timeout if:
	// 1. User explicitly set timeout to 0, OR
	// 2. Timeout wasn't explicitly set (use baseline timeout, but scheduler start should run indefinitely)
	if timeout == 0 || !timeoutExplicitlySet {
		// No timeout - command runs indefinitely
		return true, fn(ctx)
	}

	return false, nil
}

// setupInterruptSignal creates a channel for SIGINT and returns a cleanup function.
func setupInterruptSignal() (<-chan os.Signal, func()) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt)
	return sigChan, func() { signal.Stop(sigChan) }
}

// executeCommandWithTimeout executes a command with timeout and signal handling.
func (h *TimeoutHook) executeCommandWithTimeout(timeoutCtx context.Context, timeout time.Duration, normalizedCmd, command string, fn func() error) (timedOut bool, exitCode int, execErr error) {
	return h.executeCommandWithTimeoutResolution(timeoutCtx, timeoutResolution{
		duration: timeout,
		source:   timeoutSourceFallbackDefault,
	}, normalizedCmd, command, fn)
}

// executeCommandWithTimeoutResolution executes a command with timeout, signal handling, and source-aware diagnostics.
func (h *TimeoutHook) executeCommandWithTimeoutResolution(timeoutCtx context.Context, res timeoutResolution, normalizedCmd, command string, fn func() error) (timedOut bool, exitCode int, execErr error) {
	timeout := res.duration
	// Reset per-command committed marker so prior invocations in the same process
	// (e.g. unit tests) never bleed into this command's timeout handling.
	process.ResetCommandCommitted()

	sigChan, stopSig := setupInterruptSignal()
	defer stopSig()

	errChan := make(chan error, 1)
	h.logDebug("Starting command executor goroutine",
		logging.String("command", normalizedCmd),
		logging.String("timeout", timeout.String()),
		logging.Bool("timeout_ctx_done", timeoutCtx.Err() != nil))

	if timeoutCtx.Err() != nil {
		if timeoutCtx.Err() == context.Canceled {
			return false, 1, errfmt.Errorf("command context cancelled before execution: %s", timeoutCtx.Err())
		}
		return false, 124, errfmt.Errorf("command context cancelled before execution: %s", timeoutCtx.Err())
	}

	h.startCommandExecutorGoroutine(normalizedCmd, fn, errChan)

	select {
	case execErr = <-errChan:
		h.logDebug("Command execution completed",
			logging.String("command", normalizedCmd),
			logging.Bool("has_error", execErr != nil))
		exitCode = extractExitCode(execErr)
	case <-timeoutCtx.Done():
		return h.handleTimeoutContextDone(timeoutCtx, res, normalizedCmd, command, errChan, sigChan)
	case <-sigChan:
		execErr = errfmt.Errorf("command interrupted")
		exitCode = 130
		h.logDebug("Command interrupted",
			logging.String("command", normalizedCmd))
	}

	return timedOut, exitCode, execErr
}

func extractExitCode(execErr error) int {
	if execErr == nil {
		return 0
	}
	var exitCoder interface{ ExitCode() int }
	if errors.As(execErr, &exitCoder) {
		return exitCoder.ExitCode()
	}
	return 1
}

// IsAdvisoryExit reports whether a command outcome is a non-blocking advisory warning
// exit (e.g. exit code 3 or an AdvisoryExitError) rather than a command failure.
func IsAdvisoryExit(execErr error, exitCode int, timedOut bool) bool {
	if timedOut {
		return false
	}
	if execErr != nil {
		var adv AdvisoryExitError
		if errors.As(execErr, &adv) && adv.IsAdvisoryExit() {
			return true
		}
	}
	return exitCode == AdvisoryWarningExitCode
}

// ClassifyCommandError returns a stable error_class label for non-zero command exits.
// Returns "" for clean exit 0 runs.
func ClassifyCommandError(execErr error, exitCode int, timedOut bool) string {
	if execErr == nil && exitCode == 0 && !timedOut {
		return ""
	}
	if timedOut || exitCode == 124 {
		return ErrorClassTimeout
	}
	if exitCode == 130 {
		return ErrorClassInterrupted
	}
	if IsAdvisoryExit(execErr, exitCode, timedOut) {
		return ErrorClassAdvisoryWarning
	}
	if exitCode == 2 {
		return ErrorClassIntegrityError
	}
	if exitCode == 4 {
		return ErrorClassRunError
	}
	if execErr != nil && strings.Contains(strings.ToLower(execErr.Error()), "not found") {
		return ErrorClassNotFound
	}
	return ErrorClassCommandError
}

func (h *TimeoutHook) startCommandExecutorGoroutine(normalizedCmd string, fn func() error, errChan chan<- error) {
	// NOTE: We don't pass WithContext here because we want the goroutine to run even if timeoutCtx
	// is cancelled (the select will handle timeout). Passing WithContext would cause the goroutine
	// to exit early without sending to errChan, causing a hang.
	goroutinelabels.NewGoroutine("command_executor", fmt.Sprintf("executing command: %s", normalizedCmd)).
		StartSimple(func() {
			h.logDebug("Command executor goroutine started",
				logging.String("command", normalizedCmd))
			defer func() {
				if r := recover(); r != nil {
					buf := make([]byte, 4096)
					n := runtime.Stack(buf, false)
					stackTrace := string(buf[:n])
					h.logWarning("Panic in command executor",
						logging.String("command", normalizedCmd),
						logging.String("panic", fmt.Sprintf("%v", r)),
						logging.String("stack_trace", stackTrace))
					select {
					case errChan <- errfmt.Errorf("panic in command executor: %v\n\nStack trace:\n%s", r, stackTrace):
					default:
					}
				}
			}()
			result := fn()
			h.logDebug("Command executor completed",
				logging.String("command", normalizedCmd),
				logging.Bool("has_error", result != nil))
			select {
			case errChan <- result:
			default:
			}
		})
}

func (h *TimeoutHook) handleTimeoutContextDone(timeoutCtx context.Context, res timeoutResolution, normalizedCmd, command string, errChan <-chan error, sigChan <-chan os.Signal) (bool, int, error) {
	if process.IsTimeoutMonitorDisconnected() {
		if h.onDisconnectedTimeoutWait != nil {
			h.onDisconnectedTimeoutWait()
		}
		select {
		case execErr := <-errChan:
			return false, extractExitCode(execErr), execErr
		case <-sigChan:
			return false, 130, errfmt.Errorf("command interrupted")
		}
	}
	if process.HasActiveAtomicCommit() || process.IsCommandCommitted() {
		if h.onCommitGraceWait != nil {
			h.onCommitGraceWait()
		}
		// Wait up to a bounded grace window for durable commit cleanup to finish cleanly (GH-1370).
		const commitFinishGrace = 30 * time.Second
		graceTimer := time.NewTimer(commitFinishGrace)
		defer graceTimer.Stop()
		select {
		case execErr := <-errChan:
			return false, extractExitCode(execErr), execErr
		case <-sigChan:
			return false, 130, errfmt.Errorf("command interrupted")
		case <-graceTimer.C:
		}
	}
	if timeoutCtx.Err() == context.Canceled {
		h.logDebug("Command context cancelled",
			logging.String("command", normalizedCmd),
			logging.String("full_command", command))
		return false, 1, errfmt.Errorf("command context cancelled: %s", normalizedCmd)
	}
	return h.handleTimeoutDeadline(res, normalizedCmd, command, errChan)
}

func (h *TimeoutHook) handleTimeoutDeadline(res timeoutResolution, normalizedCmd, command string, errChan <-chan error) (bool, int, error) {
	// Give cooperative commands (e.g. batch promote) a brief window to flush durability
	// and return any partial-state summary before exiting.
	var partialState string
	const partialTimeoutDrainGrace = 75 * time.Millisecond
	drainTimer := time.NewTimer(partialTimeoutDrainGrace)
	defer drainTimer.Stop()
	select {
	case partialErr := <-errChan:
		if partialErr != nil && strings.Contains(partialErr.Error(), "final object states:") {
			partialState = partialErr.Error()
		}
	case <-drainTimer.C:
	}

	timeout := res.duration
	timeoutErr := formatTimeoutError(timeout, res, normalizedCmd)
	if cte, ok := timeoutErr.(*CommandTimeoutError); ok && partialState != "" {
		cte.PartialState = partialState
	}
	baseline := h.getBaselineDuration(normalizedCmd)
	h.logWarning("Command timed out",
		logging.String("command", normalizedCmd),
		logging.String("full_command", command),
		logging.String("timeout", timeout.String()),
		logging.String("timeout_source", res.sourceDescription()),
		logging.String("timeout_rule_pattern", res.rulePattern),
		logging.String("baseline_duration", baseline.String()))
	return true, 124, timeoutErr
}

func (h *TimeoutHook) buildCommandMetric(command, normalizedCmd string, args []string, cmdCtx *CommandContext, startTime, endTime time.Time, execErr error, timedOut bool, exitCode int) *CommandMetric {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	advisory := IsAdvisoryExit(execErr, exitCode, timedOut)
	errorClass := ClassifyCommandError(execErr, exitCode, timedOut)

	metric := &CommandMetric{
		Command:        command,
		NormalizedCmd:  normalizedCmd,
		Duration:       time.Since(startTime),
		StartTime:      startTime,
		EndTime:        endTime,
		Success:        execErr == nil && !timedOut,
		Advisory:       advisory,
		ExitCode:       exitCode,
		ErrorClass:     errorClass,
		Error:          h.sanitizeError(execErr),
		TimedOut:       timedOut,
		Timestamp:      startTime,
		Args:           h.sanitizeArgs(args),
		Flags:          make(map[string]any),
		ObjectsCreated: []string{},
		ObjectsUpdated: []string{},
		ObjectsDeleted: []string{},
		MaxMemoryBytes: m.Sys,
	}

	// Add context information if provided
	if cmdCtx != nil {
		metric.PriorityPlan = cmdCtx.PriorityPlan
		metric.Workstream = cmdCtx.Workstream
		metric.Milestone = cmdCtx.Milestone
		metric.ActorID = cmdCtx.ActorID
		if len(cmdCtx.ActorRoles) > 0 {
			metric.ActorRoles = append([]string(nil), cmdCtx.ActorRoles...)
		}
		if cmdCtx.Flags != nil {
			metric.Flags = sanitizeFlagMap(cmdCtx.Flags)
		}
	}

	return metric
}

// recordMetricsAsync records command metrics asynchronously (non-blocking)
func (h *TimeoutHook) recordMetricsAsync(metric *CommandMetric, normalizedCmd string) {
	store := h.getMetricsStore()
	if store == nil {
		return
	}

	h.wg.Add(1)
	// Record metrics asynchronously (fire-and-forget) to prevent blocking command completion
	goroutinelabels.NewGoroutine("command_metrics_recorder", fmt.Sprintf("recording metrics for command: %s", normalizedCmd)).
		StartSimple(func() {
			defer h.wg.Done()
			// Use a separate timeout context for metrics recording
			config := h.getTimeoutConfig()
			metricsCtx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), config.MetricsRecordingTimeout)
			defer cancel()

			done := make(chan error, 1)
			goroutinelabels.NewGoroutine("metrics_store_writer", fmt.Sprintf("writing metrics for: %s", normalizedCmd)).
				StartSimple(func() {
					done <- store.RecordCommandExecution(metric)
				})

			select {
			case err := <-done:
				if err != nil {
					h.logWarning("Failed to record command metrics",
						logging.Error(err),
						logging.String("command", normalizedCmd))
				}
			case <-metricsCtx.Done():
				// Metrics recording timed out - log but don't block
				h.logWarning("Metrics recording timed out (non-blocking)",
					logging.String("command", normalizedCmd),
					logging.String("timeout", config.MetricsRecordingTimeout.String()))
			}
		})
}

// WrapCommandWithContext wraps a command execution with timeout, metrics tracking, and context.
// The runner fn receives the execution context (execCtx). When a timeout is active, execCtx
// is cancelled when the timeout fires so that blocking operations (e.g. storage list/count
// semaphore) can exit instead of blocking until process exit.
func (h *TimeoutHook) WrapCommandWithContext(ctx context.Context, command string, args []string, cmdCtx *CommandContext, fn func(execCtx context.Context) error) error {
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !h.isEnabled() {
		return fn(ctx)
	}

	startTime := time.Now()
	normalizedCmd := h.normalizeCommand(command, args)
	res, timeoutExplicitlySet := h.resolveWrapCommandTimeout(normalizedCmd, args, cmdCtx)

	if handled, err := h.handleDaemonCommandTimeout(ctx, command, normalizedCmd, args, cmdCtx, fn, startTime, res.duration, timeoutExplicitlySet); handled {
		return err
	}

	res = h.applyChildMaxTimeoutCap(normalizedCmd, args, res, timeoutExplicitlySet)
	timeout := res.duration

	execCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	runCtx, stopIdle := h.startChildIdleWatchdog(execCtx, normalizedCmd, res, timeoutExplicitlySet)
	if stopIdle != nil {
		defer stopIdle(nil)
	}

	runWithExecCtx := func() error { return fn(runCtx) }
	timedOut, exitCode, execErr := h.executeCommandWithTimeoutResolution(execCtx, res, normalizedCmd, command, runWithExecCtx)

	h.recordExecutionMetric(command, normalizedCmd, args, cmdCtx, startTime, execErr, timedOut, exitCode)
	return execErr
}

func (h *TimeoutHook) resolveWrapCommandTimeout(normalizedCmd string, args []string, cmdCtx *CommandContext) (timeoutResolution, bool) {
	userTimeout, timeoutExplicitlySet, fromEnv := h.parseTimeoutFlagWithSource(cmdCtx, args)
	res := h.resolveTimeoutForCommand(normalizedCmd, args)
	// For `eval harness`, --timeout bounds each arm individually (per-arm timeout), not the whole pass.
	if matchesCommandPrefix(normalizedCmd, evalHarnessCommandFragment) && !fromEnv {
		timeoutExplicitlySet = false
	} else {
		res = h.applyUserTimeoutOverrideWithResolution(res, userTimeout, timeoutExplicitlySet, fromEnv, normalizedCmd)
	}

	if isAggressiveRetentionTolerance(normalizedCmd, args) && (res.duration <= 0 || res.duration < 2*time.Hour) {
		res = timeoutResolution{
			duration: 2 * time.Hour,
			source:   timeoutSourceAggressiveRetention,
		}
	}
	if adjusted := adjustOuterTimeoutForSchedulerStopWait(normalizedCmd, args, res.duration); adjusted != res.duration {
		res = timeoutResolution{
			duration: adjusted,
			source:   timeoutSourceSchedulerStopWait,
		}
	}
	if adjusted := adjustOuterTimeoutForFeedWatch(normalizedCmd, res.duration, timeoutExplicitlySet); adjusted != res.duration {
		res.duration = adjusted
	}
	return res, timeoutExplicitlySet
}

// adjustOuterTimeoutForFeedWatch adds a small tail slack to the outer hook timeout when
// `feed watch` runs with an explicit --timeout > 0 so the inner watch deadline expires cleanly
// with its distinct exit code instead of racing with the outer hook's exit 124 (#3808).
func adjustOuterTimeoutForFeedWatch(normalizedCmd string, timeout time.Duration, timeoutExplicitlySet bool) time.Duration {
	if !timeoutExplicitlySet || timeout <= 0 {
		return timeout
	}
	if !matchesCommandPrefix(normalizedCmd, feedWatchCommandFragment) &&
		!matchesCommandPrefix(normalizedCmd, agentFeedWatchCommandFragment) {
		return timeout
	}
	if timeout > time.Duration(math.MaxInt64)-feedWatchOuterTailSlack {
		return time.Duration(math.MaxInt64)
	}
	return timeout + feedWatchOuterTailSlack
}

func (h *TimeoutHook) applyChildMaxTimeoutCap(normalizedCmd string, args []string, res timeoutResolution, timeoutExplicitlySet bool) timeoutResolution {
	const childMaxTimeout = 2 * time.Minute
	if process.IsParentZqk() || res.duration <= 0 || res.duration <= childMaxTimeout {
		return res
	}
	exempt := h.isChildMaxTimeoutExempt(normalizedCmd, timeoutExplicitlySet) ||
		schedulerStopWaitExemptFromChildCap(normalizedCmd, args) ||
		isAutoFixCommand(normalizedCmd, args)
	if exempt {
		return res
	}
	return timeoutResolution{
		duration:    childMaxTimeout,
		source:      timeoutSourceChildMaxCap,
		rulePattern: res.rulePattern,
		configFile:  res.configFile,
		detail:      fmt.Sprintf("capped from %v via %s", res.duration, res.sourceDescription()),
	}
}

func (h *TimeoutHook) startChildIdleWatchdog(execCtx context.Context, normalizedCmd string, res timeoutResolution, timeoutExplicitlySet bool) (context.Context, context.CancelCauseFunc) {
	const defaultIdleShutdownDuration = 10 * time.Second
	idleRes := h.resolveIdleShutdownDuration(normalizedCmd, defaultIdleShutdownDuration)
	runIdleWatchdog := !process.IsParentZqk()
	if timeoutExplicitlySet {
		if res.duration == 0 {
			runIdleWatchdog = false
		} else if res.duration > idleRes.duration {
			idleRes = res
		}
	}
	if !runIdleWatchdog {
		return execCtx, nil
	}

	idleShutdownDuration := idleRes.duration
	process.TouchMeaningfulActivity()
	idleCtx, idleCancel := context.WithCancelCause(execCtx)
	idleSource := idleRes.sourceDescription()
	suggestedPat := idleRes.rulePattern
	if suggestedPat == "" {
		suggestedPat = suggestTimeoutRulePattern(normalizedCmd)
	}
	goroutinelabels.NewGoroutine("cli_child_idle_watchdog", "cancel command when idle and parent is not zqk").
		StartWithContext(execCtx, func(ctx context.Context) error {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
					if process.IsTimeoutMonitorDisconnected() || process.HasActiveAtomicCommit() || process.IsCommandCommitted() {
						process.TouchMeaningfulActivity()
						continue
					}
					if time.Since(process.GetLastMeaningfulActivity()) > idleShutdownDuration {
						idleCancel(errfmt.Errorf("idle watchdog deadline %s exceeded for %s (source: %s; fix: raise --timeout %s or set idle_shutdown_duration on pattern %q in command_timeouts.yaml)",
							idleShutdownDuration, normalizedCmd, idleSource, suggestedRaiseDuration(idleShutdownDuration), suggestedPat))
						return nil
					}
				}
			}
		})
	return idleCtx, idleCancel
}

func (h *TimeoutHook) recordExecutionMetric(command, normalizedCmd string, args []string, cmdCtx *CommandContext, startTime time.Time, execErr error, timedOut bool, exitCode int) {
	if isLongRunningServerCommand(normalizedCmd) {
		return
	}
	endTime := time.Now()
	metric := h.buildCommandMetric(command, normalizedCmd, args, cmdCtx, startTime, endTime, execErr, timedOut, exitCode)
	h.recordMetricsAsync(metric, normalizedCmd)
}
