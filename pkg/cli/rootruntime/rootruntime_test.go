package rootruntime

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubExitCodeErr struct {
	code int
	msg  string
}

func (e stubExitCodeErr) Error() string { return e.msg }
func (e stubExitCodeErr) ExitCode() int { return e.code }

type stubMetricsSetter struct {
	store clitool.MetricsStore
}

func (s *stubMetricsSetter) SetMetricsStore(store clitool.MetricsStore) {
	s.store = store
}

func TestErrorClassifiersAndReporting(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, ExitCodeFromError(nil))
	assert.Equal(t, 1, ExitCodeFromError(errors.New("boom")))
	assert.Equal(t, 3, ExitCodeFromError(stubExitCodeErr{code: 3, msg: "warn"}))

	assert.False(t, IsTimeoutHookSyntheticError(nil))
	assert.True(t, IsTimeoutHookSyntheticError(errors.New("command timed out after 2s")))
	assert.True(t, IsTimeoutHookSyntheticError(errors.New("command context cancelled")))
	assert.True(t, IsTimeoutHookSyntheticError(errors.New("command interrupted")))
	assert.False(t, IsTimeoutHookSyntheticError(errors.New("regular error")))

	assert.False(t, IsNonBlockingWarningError(nil))
	assert.True(t, IsNonBlockingWarningError(stubExitCodeErr{code: 3, msg: "advisory"}))
	assert.False(t, IsNonBlockingWarningError(stubExitCodeErr{code: 2, msg: "bad"}))

	assert.False(t, IsExpectedObjectNotFound(nil))
	assert.True(t, IsExpectedObjectNotFound(storage.ErrObjectNotFound))
	assert.True(t, IsExpectedObjectNotFound(errors.New("account ACC-system not found")))
	assert.True(t, IsExpectedObjectNotFound(errors.New("missing token in header")))
	assert.False(t, IsExpectedObjectNotFound(errors.New("disk I/O failure")))

	assert.False(t, IsInformationalCommandError(nil))
	assert.True(t, IsInformationalCommandError(errors.New("semantic routing failed")))
	assert.True(t, IsInformationalCommandError(errors.New("could not semantically resolve foo")))
	assert.True(t, IsInformationalCommandError(errors.New("unknown command bar")))
	assert.True(t, IsInformationalCommandError(errors.New("unknown flag: --baz")))
	assert.True(t, IsInformationalCommandError(errors.New("flag provided but not defined: -x")))
	assert.False(t, IsInformationalCommandError(errors.New("fatal crash")))

	assert.Equal(t, ProfileHuman, ResolveErrorLoggingProfile("", "", ""))
	assert.Equal(t, ProfileAIAgent, ResolveErrorLoggingProfile(ProfileAIAgent, "", ProfileHuman))
	assert.Equal(t, ProfileMCP, ResolveErrorLoggingProfile(ProfileHuman, "acc-mcp", ProfileHuman))

	var buf bytes.Buffer
	ReportExecutionError(nil, ProfileHuman, &buf)
	assert.Empty(t, buf.String())

	ReportExecutionError(errors.New("command timed out after 1s"), ProfileHuman, &buf)
	assert.Contains(t, buf.String(), "Error: command timed out")

	buf.Reset()
	assert.NotPanics(t, func() {
		ReportExecutionError(storage.ErrObjectNotFound, ProfileHuman, &buf)
	})

	buf.Reset()
	ReportExecutionError(errors.New("unknown command nope"), ProfileHuman, &buf)
	assert.NotEmpty(t, buf.String())

	buf.Reset()
	ReportExecutionError(stubExitCodeErr{code: 3, msg: "advisory warn"}, ProfileHuman, &buf)
	buf.Reset()
	ReportExecutionError(errors.New("fatal mcp error"), ProfileMCP, &buf)
	assert.Contains(t, buf.String(), "ZQK_EXECUTION_ERR")
}

func TestWatchdogsAndParentDeathWatcher(t *testing.T) {
	t.Parallel()

	// Invalid inputs produce no-op stop functions without spawning or panicking.
	for _, envPID := range []string{"", "0", "-5", "abc"} {
		stop := StartParentDeathWatcher(envPID, func() int { return 1 }, func(int) { t.Error("unexpected exit") }, time.Millisecond)
		stop()
	}
	StartParentDeathWatcher("100", nil, func(int) {}, time.Millisecond)()
	StartParentDeathWatcher("100", func() int { return 100 }, nil, time.Millisecond)()

	// Parent PID change triggers exit callback exactly once.
	var ppid atomic.Int32
	ppid.Store(4242)
	exited := make(chan int, 1)
	stopWatcher := StartParentDeathWatcher("4242", func() int { return int(ppid.Load()) }, func(code int) {
		exited <- code
	}, 2*time.Millisecond)
	defer stopWatcher()
	ppid.Store(1)
	select {
	case code := <-exited:
		assert.Equal(t, 0, code)
	case <-time.After(time.Second):
		t.Fatal("parent death watcher did not trigger exit callback")
	}

	// Exit watchdog fires with configured code and supports cancellation.
	wdExit := make(chan int, 1)
	stopWD := StartExitWatchdog(7, 5*time.Millisecond, func(code int) {
		wdExit <- code
	})
	defer stopWD()
	select {
	case code := <-wdExit:
		assert.Equal(t, 7, code)
	case <-time.After(time.Second):
		t.Fatal("exit watchdog did not fire")
	}
	cancelWD := StartExitWatchdog(9, 200*time.Millisecond, func(int) {
		t.Error("cancelled exit watchdog must not fire")
	})
	cancelWD()
	StartExitWatchdog(1, 0, nil)()
}

func TestArgAndProfileHelpers(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"zgrep", "grep", "needle"}, NormalizeZgrepArgs([]string{"zgrep", "needle"}))
	assert.Equal(t, []string{"zqk", "status"}, NormalizeZgrepArgs([]string{"zqk", "status"}))
	assert.Nil(t, NormalizeZgrepArgs(nil))

	assert.True(t, IsHelpOrVersionArgs([]string{"--help"}))
	assert.True(t, IsHelpOrVersionArgs([]string{"version"}))
	assert.True(t, IsHelpOrVersionArgs([]string{"completion"}))
	assert.False(t, IsHelpOrVersionArgs([]string{"system", "doctor"}))

	assert.True(t, IsInitCommandArgs([]string{"zqk", "init"}))
	assert.True(t, IsInitCommandArgs([]string{"zqk", "system", "init"}))
	assert.False(t, IsInitCommandArgs([]string{"zqk", "system", "doctor"}))

	compParent := &cobra.Command{Use: "completion"}
	compChild := &cobra.Command{Use: "zsh"}
	compParent.AddCommand(compChild)
	assert.True(t, IsCompletionCommand(compChild))
	assert.False(t, IsCompletionCommand(&cobra.Command{Use: "status"}))
	assert.False(t, IsCompletionCommand(nil))

	// Goroutine profile empty/valid/unwritable.
	require.NoError(t, WriteGoroutineProfile(""))
	profPath := filepath.Join(t.TempDir(), "goroutine.pprof")
	require.NoError(t, WriteGoroutineProfile(profPath))
	assert.FileExists(t, profPath)
	require.Error(t, WriteGoroutineProfile(filepath.Join(t.TempDir(), "missing", "sub", "g.pprof")))

	require.NoError(t, StopAndCloseCPUProfile(nil))
	cpuFile, cpuErr := CaptureCPUProfileFromFlags(nil)
	require.NoError(t, cpuErr)
	assert.Nil(t, cpuFile)
	assert.Empty(t, ResolveGoroutineProfileFromFlags(nil))

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("goroutine-profile", profPath, "")
	assert.Equal(t, profPath, ResolveGoroutineProfileFromFlags(cmd))
	cmd.Flags().String("cpuprofile", filepath.Join(t.TempDir(), "missing", "sub", "cpu.prof"), "")
	_, cpuErr = CaptureCPUProfileFromFlags(cmd)
	require.Error(t, cpuErr)
}

func TestLoggingBootstrapAndNegativeBoundaries(t *testing.T) {
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "")

	// Empty project root or init command disables file logging.
	_, _, shouldInit := ResolveFileLoggingConfig(nil, "", []string{"zqk", "status"})
	assert.False(t, shouldInit)
	_, _, shouldInit = ResolveFileLoggingConfig(nil, t.TempDir(), []string{"zqk", "init"})
	assert.False(t, shouldInit)

	root := t.TempDir()
	cfgPath := filepath.Join(root, "config", paths.ZqkConfigFileName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte("profile: ai-agent\nlogging:\n  profile: system\n  level: warn\n")))

	profile, level, shouldInit := ResolveFileLoggingConfig(&cobra.Command{Use: "status"}, root, []string{"zqk", "status"})
	assert.True(t, shouldInit)
	assert.Equal(t, ProfileSystem, profile)
	assert.Equal(t, logging.WarnLevel, level)

	// Unwritable log path does not panic.
	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteStandardFile(fileAsDir, []byte("blocker")))
	require.NotPanics(t, func() {
		InitFileLogging(&cobra.Command{Use: "status"}, fileAsDir, false, []string{"zqk", "status"})
	})

	// Formatter selection.
	assert.NotNil(t, NewFormatterForProfile(context.Background(), ProfileMCP))
	assert.NotNil(t, NewFormatterForProfile(context.Background(), ProfileDebug))
	assert.NotNil(t, NewFormatterForProfile(context.Background(), ProfileHuman))

	// Fallback format/profile handles nil safely and preserves explicit flags.
	ApplyFallbackFormatAndProfile(nil, nil)
	cmd := &cobra.Command{Use: "status"}
	cmd.Flags().String("context", ProfileMCP, "")
	require.NoError(t, cmd.Flags().Set("context", ProfileMCP))
	inner := cli.ContextForProjectRoot(root)
	ApplyFallbackFormatAndProfile(cmd, inner)
	assert.Equal(t, ProfileMCP, inner.Profile)
	assert.Equal(t, cli.FormatJSON, inner.Format)

	// Metrics store setup handles empty root/nil hook and sets store when valid.
	require.NoError(t, SetupMetricsStore("", nil))
	setter := &stubMetricsSetter{}
	require.NoError(t, SetupMetricsStore(root, setter))
	assert.NotNil(t, setter.store)

	// Dispatch runner fails closed on nil rootCmd.
	runner := BuildDispatchRunner(nil, []string{"status"})
	require.Error(t, runner(context.Background()))

	// Background storage warmup fails closed on empty root.
	res := <-StartBackgroundStorageWarmup("")
	require.Error(t, res.Err)

	// Session establishment fails closed on nil cmd or missing callbacks.
	require.Error(t, EstablishOrReuseSession(nil, root, nil, SessionOps{}))
	require.Error(t, EstablishOrReuseSession(&cobra.Command{Use: "status"}, root, nil, SessionOps{}))

	// Shockwaves, brand, tracker, drain, and prewarm helpers handle nil/empty inputs cleanly.
	require.NotPanics(t, func() {
		EmitReferenceShockwaves("", objects.KindBacklogItem, "BLI-1", map[string]any{})
		EmitReferenceShockwaves(root, objects.KindBacklogItem, "BLI-1", nil)
		ApplyBrandFromContext(nil, nil)
		AttachMinimalFallbackContext(nil, nil, true)
		var drainBuf bytes.Buffer
		DrainBeforeExit(100*time.Millisecond, func() {}, &drainBuf)
	})
	assert.Nil(t, InitCommandTracker(nil, nil, nil, nil))
	assert.Equal(t, "", ResolveProjectRootForInit(true, func(string) string { return "/x" })("."))
	assert.Equal(t, "", ResolveProjectRootForInit(false, nil)("."))
	assert.False(t, ShouldPrewarmStorage(false, false, false, cli.CommandRequirements{RequiresStorage: true}))
	assert.True(t, ShouldPrewarmStorage(true, false, false, cli.CommandRequirements{RequiresStorage: true}))
}
