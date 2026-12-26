package system

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// CheckCompletionSubscriber subscribes to system_check completion events
type CheckCompletionSubscriber struct {
	operationID string
	mu          sync.Mutex
	completed   bool
	result      error
	done        chan struct{}
}

// NewCheckCompletionSubscriber creates a new subscriber for a specific operation
func NewCheckCompletionSubscriber(operationID string) *CheckCompletionSubscriber {
	return &CheckCompletionSubscriber{
		operationID: operationID,
		done:        make(chan struct{}),
	}
}

// TerminalProgressSubscriber renders system_check progress and milestone events
// to the terminal (stderr) based on coordinator operational events. This keeps
// CLI UX responsive while staying inside the coordination framework.
type TerminalProgressSubscriber struct {
	operationID string
	cmd         *cobra.Command

	mu                sync.Mutex
	active            atomic.Bool
	lastPct           float64
	lastDiscoveryMsg  string
	lastDiscoveryTime time.Time
	hasShownStart     bool
}

// NewTerminalProgressSubscriber creates a new terminal progress subscriber.
func NewTerminalProgressSubscriber(operationID string, cmd *cobra.Command) *TerminalProgressSubscriber {
	sub := &TerminalProgressSubscriber{
		operationID: operationID,
		cmd:         cmd,
	}
	sub.active.Store(true)
	return sub
}

// ID returns the subscriber ID.
func (s *TerminalProgressSubscriber) ID() string {
	return fmt.Sprintf("terminal_progress_%s", s.operationID)
}

// HandleEvent processes progress-related operational events for the operation.
func (s *TerminalProgressSubscriber) HandleEvent(event *coordination.OperationalEvent) error {
	if event == nil || s.cmd == nil {
		return nil
	}

	// Only handle events for this operation and type.
	if event.OperationID != s.operationID || event.OperationType != eventTypeSystemCheck {
		return nil
	}

	switch event.Type {
	case "operation.progress", "operation.unknown", "operation.start":
		s.handleProgressEvent(event)
	case "operation.complete", "operation.error":
		// Mark inactive under mutex so we synchronize with any in-flight stderr writer.
		s.Stop()
	}

	return nil
}

func (s *TerminalProgressSubscriber) handleProgressEvent(event *coordination.OperationalEvent) {
	if !s.active.Load() {
		return
	}
	phase := objects.GetString(event.Metadata, objects.FieldKeyPhase)
	switch phase {
	case eventStatusStart:
		s.handleStartPhase()
	case "teardown", "finalizing", "shutdown":
		s.handleMessagePhase(event, "Finalizing caches and storage queues...")
	case targetKindCache:
		s.handleMessagePhase(event, "")
	case "discovery":
		s.handleDiscoveryPhase(event)
	case "aggregation", "post_validation":
		s.handleMessagePhase(event, "Aggregating validation layers and checking CAS membrane...")
	default:
		s.handleValidationProgressEvent(event)
	}
}

func (s *TerminalProgressSubscriber) withActiveLock(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active.Load() {
		return
	}
	fn()
}

func (s *TerminalProgressSubscriber) handleStartPhase() {
	s.withActiveLock(func() {
		if s.hasShownStart {
			return
		}
		s.hasShownStart = true
		fmt.Fprintf(s.cmd.ErrOrStderr(), "System check starting...\n")
	})
}

func (s *TerminalProgressSubscriber) handleMessagePhase(event *coordination.OperationalEvent, fallbackMsg string) {
	msg := objects.GetString(event.Metadata, "message")
	if msg == emptyValue {
		msg = fallbackMsg
	}
	if msg == emptyValue {
		return
	}
	s.withActiveLock(func() {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "%s\n", msg)
	})
}

func (s *TerminalProgressSubscriber) handleDiscoveryPhase(event *coordination.OperationalEvent) {
	filesFound, _ := event.Metadata["files_found"].(int)
	elapsed := ""
	if e, ok := event.Metadata["elapsed_seconds"].(float64); ok {
		elapsed = fmt.Sprintf("%.0fs", e)
	}

	s.withActiveLock(func() {
		// For discovery start (no files_found yet), show kind count
		if filesFound == 0 && event.Type == "operation.start" {
			kindsCount, _ := event.Metadata["kinds_count"].(int)
			msg := fmt.Sprintf("Starting discovery across %d kinds...", kindsCount)
			if targetKind := objects.GetString(event.Metadata, objects.FieldKeyTargetKind); targetKind != emptyValue {
				msg = fmt.Sprintf("Starting discovery for kind: %s...", targetKind)
			}
			fmt.Fprintf(s.cmd.ErrOrStderr(), "%s\n", msg)
			return
		}

		// Skip displaying progress if count is unknown (negative value) or neither elapsed nor files found.
		if filesFound < 0 || (elapsed == emptyValue && filesFound == 0) {
			return
		}

		kindStr := objects.GetString(event.Metadata, objects.FieldKeyKind)
		msg := formatDiscoveryProgressMessage(kindStr, filesFound, elapsed)

		// Only print if message changed or enough time has passed (avoid spam)
		shouldPrint := false
		if msg != s.lastDiscoveryMsg {
			shouldPrint = true
			s.lastDiscoveryMsg = msg
		} else if time.Since(s.lastDiscoveryTime) >= 1*time.Second {
			// Print heartbeat every 1 second even if count hasn't changed
			shouldPrint = true
		}

		if shouldPrint {
			s.lastDiscoveryTime = time.Now()
			fmt.Fprintf(s.cmd.ErrOrStderr(), "%s\n", msg)
		}
	})
}

func formatDiscoveryProgressMessage(kindStr string, filesFound int, elapsed string) string {
	prefix := "Discovering objects..."
	if kindStr != emptyValue {
		prefix = fmt.Sprintf("Discovering %s objects...", kindStr)
	}
	switch {
	case filesFound > 0:
		msg := fmt.Sprintf("%s %d found", prefix, filesFound)
		if elapsed != emptyValue {
			msg += fmt.Sprintf(" (%s)", elapsed)
		}
		return msg
	case elapsed != emptyValue:
		return fmt.Sprintf("%s (%s)", prefix, elapsed)
	default:
		return prefix
	}
}

func (s *TerminalProgressSubscriber) handleValidationProgressEvent(event *coordination.OperationalEvent) {
	progressAny := event.Metadata["progress"]
	totalAny := event.Metadata["total_tasks"]
	if totalAny == nil {
		totalAny = event.Metadata["total"]
	}

	progress, okP := progressAny.(int)
	total, okT := totalAny.(int)
	if !okP || !okT || total <= 0 {
		return
	}

	queueSize, _ := event.Metadata["queue_size"].(int)
	pct := calculateProgressPercent(progress, total)

	s.withActiveLock(func() {
		// Avoid spamming if percentage hasn't moved much.
		if pct-s.lastPct < 1.0 && pct < 100.0 {
			return
		}
		s.lastPct = pct

		// Render a simple progress line to stderr.
		fmt.Fprintf(s.cmd.ErrOrStderr(), "System check progress: %.1f%% (%d/%d, queue: %d)\n", pct, progress, total, queueSize)
	})
}

// Stop marks the subscriber inactive and waits for any in-flight stderr write to finish.
func (s *TerminalProgressSubscriber) Stop() {
	s.mu.Lock()
	s.active.Store(false)
	s.mu.Unlock()
}

// EventTypes returns the event types we're interested in.
func (s *TerminalProgressSubscriber) EventTypes() []string {
	return []string{"operation.start", "operation.progress", "operation.complete", "operation.error", "operation.unknown"}
}

// IsActive returns whether the subscriber is still active.
func (s *TerminalProgressSubscriber) IsActive() bool {
	return s.active.Load()
}

// ID returns the subscriber ID
func (s *CheckCompletionSubscriber) ID() string {
	return fmt.Sprintf("check_follower_%s", s.operationID)
}

// HandleEvent processes completion events for the operation
func (s *CheckCompletionSubscriber) HandleEvent(event *coordination.OperationalEvent) error {
	// Guard against nil event
	if event == nil {
		return nil
	}

	// Only process events for our operation ID and operation type
	if event.OperationID != s.operationID || event.OperationType != eventTypeSystemCheck {
		return nil
	}

	// Process completion or error events
	if event.Type == "operation.complete" || event.Type == "operation.error" {
		s.mu.Lock()
		if !s.completed {
			s.completed = true
			if event.Type == "operation.error" && event.Error != emptyValue {
				s.result = errfmt.Errorf("check failed: %s", event.Error)
			}
			// Safe to close - we check completed flag and hold lock
			// Use recover to prevent panic if channel already closed (defensive)
			func() {
				defer func() {
					if r := recover(); r != nil {
						// Channel already closed - ignore (race condition handled)
						if recoveredErr, ok := r.(error); ok {
							logging.LogSwallowedError(recoveredErr)
						}
					}
				}()
				close(s.done)
			}()
		}
		s.mu.Unlock()
	}

	return nil
}

// EventTypes returns the event types we're interested in
func (s *CheckCompletionSubscriber) EventTypes() []string {
	return []string{"operation.complete", "operation.error"}
}

// IsActive returns whether the subscriber is still active
func (s *CheckCompletionSubscriber) IsActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.completed
}

// Wait waits for the operation to complete with a timeout
func (s *CheckCompletionSubscriber) Wait(timeout time.Duration) error {
	waitTimer := time.NewTimer(timeout)
	defer waitTimer.Stop()
	select {
	case <-s.done:
		s.mu.Lock()
		result := s.result
		s.mu.Unlock()
		return result
	case <-waitTimer.C:
		return errfmt.Errorf("timeout waiting for check completion after %v", timeout)
	}
}

// syncStderrWriter serializes concurrent writes to a Cobra command's stderr
// writer across TerminalProgressSubscriber, OutputWriter, and background check
// goroutines. It intentionally does not implement io.Closer so process stderr
// is never closed.
type syncStderrWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncStderrWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// runCheckAsyncWithFollow runs check in background and follows/wait for completion
func runCheckAsyncWithFollow(cmd *cobra.Command, args []string, timeout time.Duration) error {
	cli.TouchMeaningfulActivity() // idle watchdog: check follow started (avoids cancel during storage/coordinator setup when parent is not zqk)
	prepareFollowStderr(cmd)

	setup, err := prepareAsyncCheckCoordination(cmd, resolveSystemCliContextWithFallback)
	if err != nil {
		return err
	}
	defer setup.cleanup()

	operationID := setup.operationID
	projectRoot := setup.projectRoot
	storageProvider := setup.storageProvider
	profile := setup.profile
	ctx := setup.cliCtx

	// Subscribe to coordinator events BEFORE starting background work to avoid missing early events
	coordinator := coordination.GetCoordinator()
	var progressSubscriber *TerminalProgressSubscriber
	if coordinator != nil {
		completionSubscriber := NewCheckCompletionSubscriber(operationID)
		completionID := coordinator.Subscribe(completionSubscriber)
		defer coordinator.Unsubscribe(completionID)

		progressSubscriber = NewTerminalProgressSubscriber(operationID, cmd)
		progressSubscriber.hasShownStart = true
		progressSubscriberID := coordinator.Subscribe(progressSubscriber)
		defer func() {
			progressSubscriber.Stop()
			coordinator.Unsubscribe(progressSubscriberID)
		}()
	}

	// Emit start event immediately (after subscription so subscriber can catch it)
	if projectRoot != emptyValue && storageProvider != nil {
		opCallback := coordination.NewCoordinatorOperationCallback(
			pkgctx.NewSystemContext(),
			projectRoot,
			storageProvider,
			eventTypeSystemCheck,
			profile,
		)
		opCallback.OnStart(operationID, map[string]any{
			"operation_type":      eventTypeSystemCheck,
			"mode":                "async_follow",
			objects.FieldKeyPhase: eventStatusStart, // So TerminalProgressSubscriber shows "System check starting..."
		})
	}

	runCtx, stopSignal := signal.NotifyContext(getCommandSystemContext(cmd), os.Interrupt)
	defer stopSignal()

	cli.TouchMeaningfulActivity() // idle watchdog: about to start check goroutine (after storage/coordinator setup)
	checkDone := startBackgroundSystemCheck(runCtx, cmd, ctx, args, operationID, projectRoot, storageProvider, profile)

	return waitForFollowCheckCompletion(cmd, args, timeout, runCtx, checkDone, progressSubscriber)
}

func prepareFollowStderr(cmd *cobra.Command) {
	if cmd == nil {
		return
	}
	if origErr := cmd.ErrOrStderr(); origErr != nil {
		if _, ok := origErr.(*syncStderrWriter); !ok {
			cmd.SetErr(&syncStderrWriter{w: origErr})
		}
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "System check starting...\n")
}

func startBackgroundSystemCheck(
	runCtx context.Context,
	cmd *cobra.Command,
	ctx *cli.Context,
	args []string,
	operationID, projectRoot string,
	storageProvider storage.ObjectStorageProvider,
	profile string,
) <-chan error {
	var checkErr error
	checkDone := make(chan error, 1)
	// Do NOT use goroutine budget for this goroutine: if budget is exhausted, StartWithContext
	// would return without starting it and checkDone would never be sent, causing a permanent hang.
	followerBuilder := goroutinelabels.NewGoroutine("system_check_background", fmt.Sprintf("running system check %s in background", operationID))
	followerBuilder.StartWithContext(runCtx, func(bgCtx context.Context) error {
		// Single exit path: defer sends to checkDone so panic or normal return both signal completion.
		defer func() { checkDone <- checkErr }()
		defer func() {
			if r := recover(); r != nil {
				checkErr = errfmt.Errorf("panic in system check: %v", r)
			}
		}()

		started := time.Now()
		checkErr = runCheckAsyncWithContextAndOperationID(cmd, ctx, args, operationID, runCtx)
		emitSystemCheckOperationResult(projectRoot, storageProvider, operationID, profile, checkErr, time.Since(started))

		return checkErr
	})
	return checkDone
}

func waitForFollowCheckCompletion(
	cmd *cobra.Command,
	args []string,
	timeout time.Duration,
	runCtx context.Context,
	checkDone <-chan error,
	progressSubscriber *TerminalProgressSubscriber,
) error {
	execTimer := time.NewTimer(timeout)
	defer execTimer.Stop()
	select {
	case err := <-checkDone:
		if progressSubscriber != nil {
			progressSubscriber.Stop()
		}
		if err != nil {
			return FormatCheckExecutionError(cmd, args, err)
		}
		if cmd != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), "System check complete.")
		}
		return nil
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return FormatCheckTimeoutError(cmd, args, timeout)
		}
		return runCtx.Err() // e.g. context.Canceled when user pressed Ctrl+C
	case <-execTimer.C:
		return FormatCheckTimeoutError(cmd, args, timeout)
	}
}
