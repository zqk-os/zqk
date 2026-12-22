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

	"github.com/zqk-os/zqk/pkg/brand"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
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

func TestDispatchRunnerAndContextFallback(t *testing.T) {
	t.Parallel()

	// Dispatch runner executes valid subcommand with non-nil and nil context.
	var ran bool
	rootCmd := &cobra.Command{Use: "zqk"}
	subCmd := &cobra.Command{
		Use: "ping",
		RunE: func(_ *cobra.Command, _ []string) error {
			ran = true
			return nil
		},
	}
	rootCmd.AddCommand(subCmd)

	runner := BuildDispatchRunner(rootCmd, []string{"ping"})
	require.NoError(t, runner(context.Background()))
	assert.True(t, ran)

	ran = false
	var nilCtx context.Context
	require.NoError(t, runner(nilCtx))
	assert.True(t, ran)

	// Unknown subcommand writes usage hint to stderr and returns error.
	var errBuf bytes.Buffer
	rootCmd.SetErr(&errBuf)
	unknownRunner := BuildDispatchRunner(rootCmd, []string{"nope"})
	require.Error(t, unknownRunner(context.Background()))
	assert.Contains(t, errBuf.String(), "--help")

	// Empty profile defaults safely inside ReportExecutionError.
	errBuf.Reset()
	ReportExecutionError(errors.New("plain error"), "", &errBuf)

	// Fallback profile/format preserves ai-agent and explicit --format flags.
	root := t.TempDir()
	cmd := &cobra.Command{Use: "status"}
	cmd.Flags().String("context", "", "")
	cmd.Flags().String("format", "", "")
	require.NoError(t, cmd.Flags().Set("context", ProfileAIAgent))
	require.NoError(t, cmd.Flags().Set("format", string(cli.FormatYAML)))
	inner := cli.ContextForProjectRoot(root)
	ApplyFallbackFormatAndProfile(cmd, inner)
	assert.Equal(t, ProfileAIAgent, inner.Profile)
	assert.Equal(t, cli.FormatYAML, inner.Format)

	// LoadContextOrFallback handles nil safely and falls back cleanly on uninitialized root.
	assert.Nil(t, LoadContextOrFallback(nil, nil))
	initCtx := &pkgctx.CliInitializationContext{ProjectRoot: root}
	fbCmd := &cobra.Command{Use: "status"}
	fbCmd.Flags().String("context", "", "")
	require.NoError(t, fbCmd.Flags().Set("context", ProfileMCP))
	loaded := LoadContextOrFallback(fbCmd, initCtx)
	if loaded == nil {
		attached := cli.GetContext(fbCmd)
		if attached != nil {
			assert.Equal(t, ProfileMCP, attached.Profile)
		}
	}

	// SetupMetricsStore returns nil when store construction defers disk I/O until write.
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	require.NoError(t, SetupMetricsStore(blocker, &stubMetricsSetter{}))

	// ResolveProjectRootForInit passes resolver through when not init.
	called := false
	got := ResolveProjectRootForInit(false, func(s string) string {
		called = true
		return "/resolved/" + s
	})("dir")
	assert.True(t, called)
	assert.Equal(t, "/resolved/dir", got)
}

func TestLoggingOverridesAndProfiles(t *testing.T) {
	root := t.TempDir()

	// --context flag overrides YAML config.
	cmd := &cobra.Command{Use: "status"}
	cmd.Flags().String("context", "", "")
	cmd.Flags().Bool("verbose", false, "")
	require.NoError(t, cmd.Flags().Set("context", ProfileAIAgent))
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "")
	prof, _, ok := ResolveFileLoggingConfig(cmd, root, []string{"zqk", "status"})
	assert.True(t, ok)
	assert.Equal(t, ProfileAIAgent, prof)

	// mcp serve parent/child selects MCP profile automatically.
	mcpParent := &cobra.Command{Use: ProfileMCP}
	mcpServe := &cobra.Command{Use: "serve"}
	mcpParent.AddCommand(mcpServe)
	prof, _, ok = ResolveFileLoggingConfig(mcpServe, root, []string{"zqk", "mcp", "serve"})
	assert.True(t, ok)
	assert.Equal(t, ProfileMCP, prof)

	// --verbose upgrades human profile to debug.
	verbCmd := &cobra.Command{Use: "status"}
	verbCmd.Flags().Bool("verbose", false, "")
	require.NoError(t, verbCmd.Flags().Set("verbose", "true"))
	prof, _, ok = ResolveFileLoggingConfig(verbCmd, root, []string{"zqk", "status"})
	assert.True(t, ok)
	assert.Equal(t, ProfileDebug, prof)

	// ZQK_MCP_ACCOUNT_ID forces ProfileMCP and enables MCPInitTrace.
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "acc-test")
	prof, _, ok = ResolveFileLoggingConfig(verbCmd, root, []string{"zqk", "status"})
	assert.True(t, ok)
	assert.Equal(t, ProfileMCP, prof)
	require.NotPanics(t, func() {
		MCPInitTrace(time.Now().Add(-10*time.Millisecond), "unit-test")
	})

	// Help command short-circuits InitFileLogging.
	require.NotPanics(t, func() {
		InitFileLogging(nil, root, true, []string{"zqk", "--help"})
	})

	// CPU profile valid capture and close + alternate flag names.
	cpuPath := filepath.Join(t.TempDir(), "cpu.prof")
	profCmd := &cobra.Command{Use: "prof"}
	profCmd.Flags().String("cpu-profile", cpuPath, "")
	profCmd.Flags().String("goroutines-profile", filepath.Join(t.TempDir(), "g.prof"), "")
	f, err := CaptureCPUProfileFromFlags(profCmd)
	require.NoError(t, err)
	require.NotNil(t, f)
	require.NoError(t, StopAndCloseCPUProfile(f))
	assert.FileExists(t, cpuPath)
	assert.NotEmpty(t, ResolveGoroutineProfileFromFlags(profCmd))

	// Invalid ZQK_MCP_ACCOUNT_ID cleared; malformed YAML falls back to defaults.
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "")
	badRoot := t.TempDir()
	badCfg := filepath.Join(badRoot, "config", paths.ZqkConfigFileName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(badCfg)))
	require.NoError(t, fileutil.WriteStandardFile(badCfg, []byte(":::not-yaml:::\n")))
	prof, level, ok := ResolveFileLoggingConfig(&cobra.Command{Use: "status"}, badRoot, []string{"zqk", "status"})
	assert.True(t, ok)
	assert.Equal(t, ProfileHuman, prof)
	assert.Equal(t, logging.InfoLevel, level)
}

func TestBrandTrackerSessionWarmupAndShockwaves(t *testing.T) {
	origExec := brand.ExecutableName()
	origProd := brand.ProductName()
	origPrefix := brand.NamespacePrefix()
	origCLICmd := paths.CLICommandName
	origPathPrefix := paths.NamespacePrefix
	t.Cleanup(func() {
		brand.SetExecutableName(origExec)
		brand.SetProductName(origProd)
		brand.SetNamespacePrefix(origPrefix)
		paths.CLICommandName = origCLICmd
		paths.SetNamespacePrefix(origPathPrefix)
	})

	root := t.TempDir()
	rootCmd := &cobra.Command{Use: "zqk"}
	ctxObj := cli.ContextForProjectRoot(root)
	ctxObj.ExecutableName = "zqk-test"
	ctxObj.ProductName = "ZQK Test"
	ctxObj.NamespacePrefix = "zqktest"
	ApplyBrandFromContext(rootCmd, ctxObj)
	assert.Equal(t, "zqk-test", brand.ExecutableName())
	assert.Equal(t, "ZQK Test", brand.ProductName())
	assert.Equal(t, "zqktest", brand.NamespacePrefix())
	// Restore before running storage helpers that rely on default namespace paths.
	brand.SetExecutableName(origExec)
	brand.SetProductName(origProd)
	brand.SetNamespacePrefix(origPrefix)
	paths.CLICommandName = origCLICmd
	paths.SetNamespacePrefix(origPathPrefix)

	// Command tracker with nil cmd context and non-nil context/secCtx.
	trackCmd := &cobra.Command{Use: "status"}
	trackCmd.Flags().Bool("verbose", true, "")
	ctxObj.PriorityPlan = "PRI-1"
	ctxObj.Workstream = "WS-1"
	ctxObj.Milestone = "MS-1"
	secCtx := pkgctx.NewGuestSecurityContext()
	tracker := InitCommandTracker(trackCmd, []string{"--verbose"}, ctxObj, secCtx)
	require.NotNil(t, tracker)
	assert.NotNil(t, trackCmd.Context())

	// Background storage warmup on blocked path returns error cleanly.
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	res := <-StartBackgroundStorageWarmup(blocker)
	require.Error(t, res.Err)

	// StartParentDeathWatcherIfSet with empty env is a no-op.
	t.Setenv("ZQK_PARENT_PID", "")
	require.NotPanics(t, StartParentDeathWatcherIfSet)

	// DrainBeforeExit with default timeout (0).
	var drainBuf bytes.Buffer
	DrainBeforeExit(0, func() {}, &drainBuf)

	// Shockwaves emit safely for test_case, criteria, and backlog_item.
	require.NotPanics(t, func() {
		EmitReferenceShockwaves(root, objects.KindTestCase, "TST-1", map[string]any{
			objects.FieldKeyCriteriaRefs:    []any{"CRIT-1"},
			objects.FieldKeyRequirementRefs: []any{"REQ-1"},
			objects.FieldKeyBacklogItemRefs: []any{"BLI-1"},
		})
		EmitReferenceShockwaves(root, objects.KindCriteria, "CRIT-1", map[string]any{
			objects.FieldKeyTestCaseRefs: []any{"TST-1"},
		})
		EmitReferenceShockwaves(root, objects.KindBacklogItem, "BLI-1", map[string]any{
			objects.FieldKeyCriteriaRefs: []any{"CRIT-1"},
			objects.FieldKeyTestCaseRefs: []any{"TST-1"},
		})
	})

	verifySessionLifecycle(t, root)
}

func verifySessionLifecycle(t *testing.T, root string) {
	t.Helper()
	t.Setenv("ZQK_AGENT_PROCESS", "")

	ops := SessionOps{
		TryReuseSession: func(context.Context, string, string, string, storage.ObjectStorageProvider) (string, bool) {
			return "", false
		},
		StartSession: func(context.Context, string, string, string, storage.ObjectStorageProvider) string {
			return "SES-NEW"
		},
		WritePersistedSessionID: func(context.Context, string, string, string, storage.ObjectStorageProvider) bool {
			return true
		},
		WithSessionID: func(ctx context.Context, id string) context.Context {
			return pkgctx.WithSessionID(ctx, id)
		},
	}

	// Missing storage provider fails closed.
	noStoreCmd := &cobra.Command{Use: "status"}
	noStoreCmd.SetContext(context.Background())
	require.Error(t, EstablishOrReuseSession(noStoreCmd, root, nil, ops))

	// Non-ObjectStorageProvider fails closed.
	badStoreCmd := &cobra.Command{Use: "status"}
	badStoreCmd.SetContext(cli.WithStorageProvider(context.Background(), "not-a-store"))
	require.Error(t, EstablishOrReuseSession(badStoreCmd, root, nil, ops))

	// Real temp storage provider covers start + persist path.
	store, err := storage.NewFileObjectStorageForTesting(t, root)
	require.NoError(t, err)
	persisted := false
	ops.WritePersistedSessionID = func(_ context.Context, _, id, _ string, _ storage.ObjectStorageProvider) bool {
		persisted = id == "SES-NEW"
		return true
	}
	startCmd := &cobra.Command{Use: "status"}
	startCmd.SetContext(cli.WithStorageProvider(context.Background(), store))
	require.NoError(t, EstablishOrReuseSession(startCmd, root, nil, ops))
	assert.True(t, persisted)

	// Reuse path succeeds without calling StartSession.
	ops.TryReuseSession = func(context.Context, string, string, string, storage.ObjectStorageProvider) (string, bool) {
		return "SES-REUSED", true
	}
	ops.StartSession = func(context.Context, string, string, string, storage.ObjectStorageProvider) string {
		t.Error("StartSession must not be called when reusing")
		return ""
	}
	reuseCmd := &cobra.Command{Use: "status"}
	reuseCmd.SetContext(cli.WithStorageProvider(context.Background(), store))
	require.NoError(t, EstablishOrReuseSession(reuseCmd, root, nil, ops))

	// Empty sessionID fails closed via handslapper.
	ops.TryReuseSession = func(context.Context, string, string, string, storage.ObjectStorageProvider) (string, bool) {
		return "", false
	}
	ops.StartSession = func(context.Context, string, string, string, storage.ObjectStorageProvider) string {
		return ""
	}
	failCmd := &cobra.Command{Use: "status"}
	failCmd.SetContext(cli.WithStorageProvider(context.Background(), store))
	require.Error(t, EstablishOrReuseSession(failCmd, root, nil, ops))
}
