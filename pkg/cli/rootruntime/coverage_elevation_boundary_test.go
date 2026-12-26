package rootruntime

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingErrWriter struct {
	err error
}

func (w failingErrWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type stubHydrationStorage struct {
	storage.ObjectStorageProvider
	records map[string]map[string]any
}

func (s *stubHydrationStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	rec, ok := s.records[id]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return rec, nil
}

func TestReportExecutionError_NilStderrAndWriteFailureBoundary(t *testing.T) {
	t.Parallel()

	// Nil stderr falls back to os.Stderr; advisory warning exits without writing noise to stderr.
	require.NotPanics(t, func() {
		ReportExecutionError(stubExitCodeErr{code: nonBlockingWarningExitCode, msg: "advisory nil stderr"}, ProfileHuman, nil)
	})

	// Failing stderr writer on synthetic timeout error hits swallowed write-error path safely.
	require.NotPanics(t, func() {
		ReportExecutionError(
			errors.New("command timed out after 5s"),
			ProfileHuman,
			failingErrWriter{err: errors.New("broken pipe")},
		)
	})
}

func TestLoggingBootstrap_MetricsErrorDispatchNestedAndMalformedYAML(t *testing.T) {
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "")

	// SetupMetricsStore returns an error when the metrics file path is blocked by a directory.
	blockedRoot := t.TempDir()
	metricsDirAsFile := filepath.Join(blockedRoot, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	require.NoError(t, fileutil.MkdirAll(metricsDirAsFile, paths.DirPerm750))
	setter := &stubMetricsSetter{}
	require.Error(t, SetupMetricsStore(blockedRoot, setter))
	assert.Nil(t, setter.store)

	// BuildDispatchRunner surfaces UnknownSubcommandError target path from nested command group.
	rootCmd := &cobra.Command{Use: "zqk"}
	groupCmd := &cobra.Command{Use: "system"}
	leafCmd := &cobra.Command{
		Use: "doctor",
		RunE: func(_ *cobra.Command, _ []string) error {
			return nil
		},
	}
	groupCmd.AddCommand(leafCmd)
	rootCmd.AddCommand(groupCmd)

	var errBuf bytes.Buffer
	rootCmd.SetErr(&errBuf)
	nestedRunner := BuildDispatchRunner(rootCmd, []string{"system", "nonexistent"})
	nestedErr := nestedRunner(context.Background())
	require.Error(t, nestedErr)
	var unknownSubErr *cli.UnknownSubcommandError
	require.ErrorAs(t, nestedErr, &unknownSubErr)
	require.NotNil(t, unknownSubErr.Command)
	assert.Contains(t, errBuf.String(), "Run 'zqk system --help' for usage.")

	// Malformed YAML with invalid syntax triggers unmarshal error continue branch and defaults cleanly.
	malformedRoot := t.TempDir()
	badCfgPath := filepath.Join(malformedRoot, "config", paths.ZqkConfigFileName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(badCfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(badCfgPath, []byte("logging: [unclosed\n")))

	profile, level, shouldInit := ResolveFileLoggingConfig(&cobra.Command{Use: "status"}, malformedRoot, []string{"zqk", "status"})
	assert.True(t, shouldInit)
	assert.Equal(t, ProfileHuman, profile)
	assert.Equal(t, logging.InfoLevel, level)

	// InitFileLogging short-circuits when shouldInit is false (empty root or init command).
	require.NotPanics(t, func() {
		InitFileLogging(&cobra.Command{Use: "status"}, "", false, []string{"zqk", "status"})
		InitFileLogging(&cobra.Command{Use: "init"}, malformedRoot, false, []string{"zqk", "init"})
	})
}

func TestLoadContextOrFallback_AndAttachMinimalFallbackContext(t *testing.T) {
	// AttachMinimalFallbackContext succeeds on a valid root and honors applyFallback=true/false.
	cleanRoot := t.TempDir()
	cleanInit := &pkgctx.CliInitializationContext{ProjectRoot: cleanRoot}

	cmdWithFallback := &cobra.Command{Use: "status"}
	cmdWithFallback.Flags().String("context", "", "")
	cmdWithFallback.Flags().String("format", "", "")
	require.NoError(t, cmdWithFallback.Flags().Set("context", ProfileAIAgent))
	require.NoError(t, cmdWithFallback.Flags().Set("format", string(cli.FormatJSON)))

	AttachMinimalFallbackContext(cmdWithFallback, cleanInit, true)
	attached := cli.GetContext(cmdWithFallback)
	require.NotNil(t, attached)
	assert.Equal(t, ProfileAIAgent, attached.Profile)
	assert.Equal(t, cli.FormatJSON, attached.Format)

	cmdNoFallback := &cobra.Command{Use: "status"}
	AttachMinimalFallbackContext(cmdNoFallback, cleanInit, false)
	attachedNoFallback := cli.GetContext(cmdNoFallback)
	require.NotNil(t, attachedNoFallback)

	// Unknown --context profile causes GetContextFromCommand to fail and triggers LoadContextOrFallback
	// error path, which attaches a minimal fallback context preserving the requested profile flag.
	failCmd := &cobra.Command{Use: "status"}
	failCmd.Flags().String("context", "", "")
	require.NoError(t, failCmd.Flags().Set("context", "nonexistent-invalid-profile"))
	loaded := LoadContextOrFallback(failCmd, cleanInit)
	assert.Nil(t, loaded)
	fallbackAttached := cli.GetContext(failCmd)
	require.NotNil(t, fallbackAttached)
	assert.Equal(t, "nonexistent-invalid-profile", fallbackAttached.Profile)
}

func TestInitCommandTracker_NilSecCtxAndSessionHydration(t *testing.T) {
	t.Setenv("ZQK_AGENT_PROCESS", "")

	// InitCommandTracker falls back to guest security context when secCtx is nil.
	trackCmd := &cobra.Command{Use: "status"}
	trackCmd.SetContext(context.Background())
	tracker := InitCommandTracker(trackCmd, []string{"status"}, nil, nil)
	require.NotNil(t, tracker)
	assert.Same(t, tracker, clitool.GetTrackerFromContext(trackCmd.Context()))

	// EstablishOrReuseSession hydrates HostSessionID, ParentSessionID, and PersonaID from stored session.
	store := &stubHydrationStorage{
		records: map[string]map[string]any{
			"SES-HYDRATE-001": {
				objects.FieldKeyAccountID:        "ACC-TEST-HYDRATE",
				objects.FieldKeyHostSessionID:    "host-session-42",
				objects.FieldKeyParentSessionRef: "SES-PARENT-001",
				objects.FieldKeyPersonaRef:       "PER-DEFAULT-OPERATOR",
			},
		},
	}

	secCtx := pkgctx.NewSecurityContext("ACC-TEST-HYDRATE", []string{"operator"}, nil)
	require.Empty(t, secCtx.PersonaID)

	sessCmd := &cobra.Command{Use: "status"}
	sessCmd.SetContext(cli.WithStorageProvider(context.Background(), store))
	ops := SessionOps{
		TryReuseSession: func(context.Context, string, string, string, storage.ObjectStorageProvider) (string, bool) {
			return "SES-HYDRATE-001", true
		},
		StartSession: func(context.Context, string, string, string, storage.ObjectStorageProvider) string {
			t.Error("StartSession should not run when reusing session")
			return ""
		},
		WithSessionID: func(ctx context.Context, sessionID string) context.Context {
			return pkgctx.WithSessionID(ctx, sessionID)
		},
	}

	require.NoError(t, EstablishOrReuseSession(sessCmd, t.TempDir(), secCtx, ops))
	assert.Equal(t, "PER-DEFAULT-OPERATOR", secCtx.PersonaID)
	assert.Equal(t, "host-session-42", pkgctx.GetHostSessionID(sessCmd.Context()))
	assert.Equal(t, "SES-PARENT-001", pkgctx.GetParentSessionID(sessCmd.Context()))
}

func TestRuntimeProfilingWatchdogsTraceAndDrainBoundaries(t *testing.T) {
	// CaptureCPUProfileFromFlags with no profile flags returns (nil, nil) and exercises empty flag loop.
	noFlagCmd := &cobra.Command{Use: "noop"}
	f, err := CaptureCPUProfileFromFlags(noFlagCmd)
	require.NoError(t, err)
	assert.Nil(t, f)

	// Starting a second CPU profile while one is already active returns an error and closes the second file.
	tmpDir := t.TempDir()
	firstPath := filepath.Join(tmpDir, "first.cpu.prof")
	secondPath := filepath.Join(tmpDir, "second.cpu.prof")

	firstCmd := &cobra.Command{Use: "prof1"}
	firstCmd.Flags().String("cpuprofile", firstPath, "")
	firstFile, firstErr := CaptureCPUProfileFromFlags(firstCmd)
	require.NoError(t, firstErr)
	require.NotNil(t, firstFile)
	t.Cleanup(func() {
		if closeErr := StopAndCloseCPUProfile(firstFile); closeErr != nil {
			t.Errorf("StopAndCloseCPUProfile cleanup failed: %v", closeErr)
		}
	})

	secondCmd := &cobra.Command{Use: "prof2"}
	secondCmd.Flags().String("cpuprofile", secondPath, "")
	secondFile, secondErr := CaptureCPUProfileFromFlags(secondCmd)
	require.Error(t, secondErr)
	assert.Nil(t, secondFile)

	// StartParentDeathWatcher with interval <= 0 uses default interval; calling stop twice exercises both stopCh paths.
	stopParent := StartParentDeathWatcher("999999", func() int { return 999999 }, func(int) {
		t.Error("parent death watcher should not exit when stopped cleanly")
	}, 0)
	stopParent()
	stopParent()

	// StartExitWatchdog with delay <= 0 uses default delay; calling stop twice exercises idempotent cancel.
	stopWatchdog := StartExitWatchdog(2, 0, func(int) {
		t.Error("exit watchdog should not fire after cancellation")
	})
	stopWatchdog()
	stopWatchdog()

	// MCPInitTrace is a no-op when ZQK_MCP_ACCOUNT_ID is unset.
	t.Setenv("ZQK_MCP_ACCOUNT_ID", "")
	require.NotPanics(t, func() {
		MCPInitTrace(time.Now().Add(-5*time.Millisecond), "unset-env")
	})

	// DrainBeforeExit handles nil stderr and nil hookWait cleanly.
	require.NotPanics(t, func() {
		DrainBeforeExit(100*time.Millisecond, nil, nil)
	})
}
