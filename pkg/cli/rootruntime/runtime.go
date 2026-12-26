package rootruntime

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// DefaultExitWatchdogDelay caps how long shutdown drains may run before forcing process exit.
	DefaultExitWatchdogDelay = 8 * time.Second
	// DefaultShutdownDrainTimeout caps graceful storage and sync queue draining before exit.
	DefaultShutdownDrainTimeout = 5 * time.Second
	defaultParentWatchInterval  = time.Second
)

// WriteGoroutineProfile writes a goroutine pprof snapshot to filename.
// An empty filename is a no-op.
func WriteGoroutineProfile(filename string) error {
	if filename == "" {
		return nil
	}
	f, err := fileutil.Create(filename)
	if err != nil {
		return err
	}
	profile := pprof.Lookup("goroutine")
	if profile == nil {
		if cerr := f.Close(); cerr != nil {
			logging.LogSwallowedError(cerr)
		}
		return fmt.Errorf("goroutine profile not available")
	}
	writeErr := profile.WriteTo(f, 0)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// StopAndCloseCPUProfile stops active CPU profiling and closes f safely.
func StopAndCloseCPUProfile(f *fileutil.File) error {
	if f == nil {
		return nil
	}
	pprof.StopCPUProfile()
	return f.Close()
}

// CaptureCPUProfileFromFlags starts CPU profiling when --cpuprofile or --cpu-profile is set on cmd.
func CaptureCPUProfileFromFlags(cmd *cobra.Command) (*fileutil.File, error) {
	if cmd == nil {
		return nil, nil
	}
	profName := firstNonEmptyFlagValue(cmd, "cpuprofile", "cpu-profile")
	if profName == "" {
		return nil, nil
	}
	f, err := fileutil.Create(profName)
	if err != nil {
		return nil, err
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		if cerr := f.Close(); cerr != nil {
			logging.LogSwallowedError(cerr)
		}
		return nil, err
	}
	return f, nil
}

// ResolveGoroutineProfileFromFlags returns the requested goroutine profile output path, if any.
func ResolveGoroutineProfileFromFlags(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	return firstNonEmptyFlagValue(cmd, "goroutine-profile", "goroutines-profile")
}

func firstNonEmptyFlagValue(cmd *cobra.Command, names ...string) string {
	for _, name := range names {
		if f := cli.GetFlagFromChain(cmd, name); f != nil {
			if val := f.Value.String(); val != "" {
				return val
			}
		}
	}
	return ""
}

// StartParentDeathWatcherIfSet polls os.Getppid() when ZQK_PARENT_PID is set to a positive integer
// and exits this process once the parent dies so MCP tool subprocesses are not orphaned.
func StartParentDeathWatcherIfSet() {
	StartParentDeathWatcher(zqkenv.ParentPID().Get(), os.Getppid, os.Exit, defaultParentWatchInterval)
}

// StartParentDeathWatcher starts a cancellable parent-death polling goroutine using injected hooks.
// Returns a stop function; returns a no-op function when envPID is empty/invalid or hooks are nil.
func StartParentDeathWatcher(envPID string, getppid func() int, exit func(int), interval time.Duration) func() {
	noop := func() {}
	if strings.TrimSpace(envPID) == "" || getppid == nil || exit == nil {
		return noop
	}
	parentPID, err := strconv.Atoi(strings.TrimSpace(envPID))
	if err != nil || parentPID <= 0 {
		return noop
	}
	if interval <= 0 {
		interval = defaultParentWatchInterval
	}
	stopCh := make(chan struct{})
	goroutinelabels.NewGoroutine("app", "parent death watcher").StartSimple(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if getppid() != parentPID {
					exit(0)
					return
				}
			}
		}
	})
	return func() {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
}

// StartExitWatchdog forces process exit with exitCode after delay so shutdown drains cannot
// hang indefinitely. Returns a stop function so callers and tests can cancel the timer cleanly.
func StartExitWatchdog(exitCode int, delay time.Duration, exit func(int)) func() {
	if exit == nil {
		return func() {}
	}
	if delay <= 0 {
		delay = DefaultExitWatchdogDelay
	}
	cancelCh := make(chan struct{})
	goroutinelabels.NewGoroutine("app", "exit watchdog").StartSimple(func() {
		exitTimer := time.NewTimer(delay)
		defer exitTimer.Stop()
		select {
		case <-cancelCh:
			return
		case <-exitTimer.C:
			exit(exitCode)
		}
	})
	return func() {
		select {
		case <-cancelCh:
		default:
			close(cancelCh)
		}
	}
}

// MCPInitTrace logs elapsed init duration when running as an MCP tool subprocess.
func MCPInitTrace(start time.Time, label string) {
	if zqkenv.MCPAccountID().Get() == "" {
		return
	}
	elapsed := time.Since(start).Seconds()
	logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Debug(fmt.Sprintf("[MCP_INIT_TRACE] %.2fs %s", elapsed, label)).
		Log()
}

// NormalizeZgrepArgs prepends "grep" when the binary was invoked via a zgrep symlink.
func NormalizeZgrepArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	if filepath.Base(args[0]) == "zgrep" {
		out := []string{args[0], "grep"}
		return append(out, args[1:]...)
	}
	return args
}

// IsHelpOrVersionArgs reports whether args requests help, version, or shell completion.
func IsHelpOrVersionArgs(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-h", "--help", "help", "version", "--version", "-v", "completion":
			return true
		}
	}
	return false
}

// IsInitCommandArgs reports whether argv targets `system init` or `init`.
func IsInitCommandArgs(args []string) bool {
	if len(args) >= 3 && args[1] == "system" && args[2] == "init" {
		return true
	}
	return len(args) >= 2 && args[1] == "init"
}

// IsCompletionCommand reports whether cmd or any ancestor is the completion command.
func IsCompletionCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "completion" {
			return true
		}
	}
	return false
}

// DrainBeforeExit flushes pending reverse-reference index writes, drains the global shutdown
// coordinator and darwin CAS sync queue, and waits for async metrics recording.
func DrainBeforeExit(timeout time.Duration, hookWait func(), stderr io.Writer) {
	if timeout <= 0 {
		timeout = DefaultShutdownDrainTimeout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	storage.FlushPendingReverseReferenceIndexPersist()
	drainCtx, drainCancel := context.WithTimeout(context.Background(), timeout) // Background: shutdown drain
	defer drainCancel()

	if drainErr := storage.GetGlobalShutdownCoordinator().DrainAll(drainCtx); drainErr != nil {
		logging.Fluent(logging.NewLogger(stderr, logging.WarnLevel, logging.NewTextFormatter(drainCtx))).
			Warn("storage shutdown drain completed with warnings").
			WithError(drainErr).
			Log()
	}
	// DrainAll can apply write-behind updates that re-arm the debounced reverse-reference
	// persist timer; flush any newly dirtied snapshot before exit (no-op when clean).
	storage.FlushPendingReverseReferenceIndexPersist()
	if darwinErr := filecas.DrainDarwinSyncQueueContext(drainCtx); darwinErr != nil {
		logging.Fluent(logging.NewLogger(stderr, logging.WarnLevel, logging.NewTextFormatter(drainCtx))).
			Warn("darwin CAS sync queue drain completed with warnings").
			WithError(darwinErr).
			Log()
	}
	if hookWait != nil {
		hookWait()
	}
}

// EmitReferenceShockwaves emits reference-linked shockwaves for test_case, criteria, and backlog_item mutations.
func EmitReferenceShockwaves(projectRoot, kind, id string, objectData map[string]any) {
	if strings.TrimSpace(projectRoot) == "" || objectData == nil {
		return
	}
	switch kind {
	case objects.KindTestCase:
		emitRefField(projectRoot, objects.KindTestCase, id, objects.KindCriteria, objects.FieldKeyCriteriaRefs, objectData)
		emitRefField(projectRoot, objects.KindTestCase, id, objects.KindRequirement, objects.FieldKeyRequirementRefs, objectData)
		emitRefField(projectRoot, objects.KindTestCase, id, objects.KindBacklogItem, objects.FieldKeyBacklogItemRefs, objectData)
	case objects.KindCriteria:
		emitRefField(projectRoot, objects.KindCriteria, id, objects.KindTestCase, objects.FieldKeyTestCaseRefs, objectData)
	case objects.KindBacklogItem:
		emitRefField(projectRoot, objects.KindBacklogItem, id, objects.KindCriteria, objects.FieldKeyCriteriaRefs, objectData)
		emitRefField(projectRoot, objects.KindBacklogItem, id, objects.KindTestCase, objects.FieldKeyTestCaseRefs, objectData)
	}
}

func emitRefField(projectRoot, srcKind, srcID, dstKind, fieldKey string, objectData map[string]any) {
	for _, refID := range lifecycle.StringRefsFromAny(objectData[fieldKey]) {
		lifecycle.AppendReferenceLinked(projectRoot, srcKind, srcID, dstKind, refID, fieldKey)
	}
}
