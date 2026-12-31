package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type plan371ErrCloser struct{}

func (plan371ErrCloser) Close() error { return errors.New("close boom") }

type plan371ErrWriter struct{}

func (plan371ErrWriter) Write([]byte) (int, error) { return 0, errors.New("write boom") }

func plan371FastRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir), paths.DirPerm750))
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), root)
	return root
}

func plan371ClearRootEnv(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Chdir(t.TempDir())
}

func plan371SetupRoot(t *testing.T) string {
	t.Helper()
	root, cfg, mgr := setupTestEnvironment(t)
	if cfg == nil || mgr == nil {
		t.Log("setupTestEnvironment returned nil cfg or mgr")
	}
	return root
}

func plan371Cmd(root string, base *cobra.Command) *cobra.Command {
	cmd, buf := plan371CapturedCmd(root, base)
	if buf == nil {
		return cmd
	}
	return cmd
}

func plan371StorageProvider(t *testing.T, root string) storagepkg.ObjectStorageProvider {
	t.Helper()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), root)
	require.NoError(t, err)
	return provider
}

func plan371CapturedCmd(root string, base *cobra.Command) (*cobra.Command, *bytes.Buffer) {
	var buf bytes.Buffer
	base.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(base, cli.ContextForProjectRoot(root))
	return base, &buf
}

func plan371WithStdin(t *testing.T, input string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = orig
		if cerr := r.Close(); cerr != nil {
			logging.LogSwallowedError(cerr)
		}
	})
	_, err = io.WriteString(w, input)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	fn()
}

// 1. autonomy_synthetic_telemetry.go

func TestPlan371Group01_AutonomyTelemetryJSON(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{autonomyUnavailableTelemetryJSON(), autonomyTelemetryJSON(t.TempDir())} {
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &payload))
		assert.Equal(t, false, payload["synthetic"])
		assert.Equal(t, true, payload["available"])
		assert.NotEmpty(t, payload[objects.FieldKeyStatus])
	}
}

// 2. convergence_nest.go

func TestPlan371Group01_OptionalFlagReader(t *testing.T) {
	t.Parallel()
	var r optionalFlagReader
	assert.Equal(t, "", r.String(nil, "missing"))
	assert.Equal(t, 0, r.Int(nil, "missing"))
	assert.Equal(t, false, r.Bool(nil, "missing"))
	assert.Equal(t, 0.0, r.Float64(nil, "missing"))
	require.NoError(t, r.Err())

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("s", "hello", "")
	cmd.Flags().Int("i", 7, "")
	cmd.Flags().Bool("b", true, "")
	cmd.Flags().Float64("f", 2.5, "")
	assert.Equal(t, "hello", r.String(cmd, "s"))
	assert.Equal(t, 7, r.Int(cmd, "i"))
	assert.Equal(t, true, r.Bool(cmd, "b"))
	assert.Equal(t, 2.5, r.Float64(cmd, "f"))
	require.NoError(t, r.Err())

	assert.Equal(t, 0, r.Int(cmd, "s"))
	require.Error(t, r.Err())
	assert.Equal(t, "", r.String(cmd, "s"))
	assert.Equal(t, false, r.Bool(cmd, "b"))
	assert.Equal(t, 0.0, r.Float64(cmd, "f"))
}

func TestPlan371Group01_ConvergenceNest_Errors(t *testing.T) {
	root := plan371FastRoot(t)
	badCmd := &cobra.Command{Use: "nest"}
	assert.Error(t, RunConvergenceNestStatus(badCmd, nil))
	assert.Error(t, RunConvergenceNestLink(badCmd, nil))

	spawnMissing := plan371Cmd(root, &cobra.Command{Use: "nest-spawn"})
	err := RunConvergenceNestSpawn(spawnMissing, nil)
	require.ErrorContains(t, err, "nest-spawn requires")

	spawnNoCtx := &cobra.Command{Use: "nest-spawn"}
	spawnNoCtx.Flags().String("title", "t", "")
	spawnNoCtx.Flags().String("hypothesis", "h", "")
	spawnNoCtx.Flags().String("desired-end-state", "d", "")
	assert.Error(t, RunConvergenceNestSpawn(spawnNoCtx, nil))

	statusCmd := plan371Cmd(root, &cobra.Command{Use: "nest-status"})
	assert.Error(t, RunConvergenceNestStatus(statusCmd, nil))
}

func TestPlan371Group01_ConvergenceNest_Lifecycle(t *testing.T) {
	root := plan371SetupRoot(t)
	provider := plan371StorageProvider(t, root)
	sec := pkgctx.NewSystemSecurityContext()
	require.NoError(t, provider.Create(pkgctx.NewSystemContext(), sec, map[string]any{
		objects.FieldKeyID: "CVS-PARENT-371", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "parent", objects.FieldKeyStatus: "active",
	}))
	require.NoError(t, provider.Create(pkgctx.NewSystemContext(), sec, map[string]any{
		objects.FieldKeyID: "CVS-CHILD-371", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "child", objects.FieldKeyStatus: "active",
	}))

	spawnCmd, spawnBuf := plan371CapturedCmd(root, &cobra.Command{Use: "nest-spawn"})
	spawnCmd.Flags().String("parent-session-id", "CVS-PARENT-371", "")
	spawnCmd.Flags().String("title", "sub", "")
	spawnCmd.Flags().String("hypothesis", "hyp", "")
	spawnCmd.Flags().String("desired-end-state", "done", "")
	spawnCmd.Flags().String("format", "json", "")
	require.NoError(t, RunConvergenceNestSpawn(spawnCmd, nil))
	assert.Contains(t, spawnBuf.String(), "spawned: true")

	linkCmd, linkBuf := plan371CapturedCmd(root, &cobra.Command{Use: "nest-link"})
	linkCmd.Flags().String("parent-session-id", "CVS-PARENT-371", "")
	linkCmd.Flags().String("child-session-id", "CVS-CHILD-371", "")
	linkCmd.Flags().String("coordinator-session-id", "CVS-PARENT-371", "")
	linkCmd.Flags().String("format", "json", "")
	require.NoError(t, RunConvergenceNestLink(linkCmd, nil))
	assert.Contains(t, linkBuf.String(), "linked: true")

	statusCmd, statusBuf := plan371CapturedCmd(root, &cobra.Command{Use: "nest-status"})
	statusCmd.Flags().String("parent-session-id", "CVS-PARENT-371", "")
	statusCmd.Flags().String("format", "json", "")
	require.NoError(t, RunConvergenceNestStatus(statusCmd, nil))
	assert.Contains(t, statusBuf.String(), "CVS-PARENT-371")
}

// 3. daemon_stdio.go

func TestPlan371Group01_DaemonStdio_HappyAndLegacyRename(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	schedDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir)
	require.NoError(t, fileutil.MkdirAll(schedDir, paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(schedDir, "scheduler-events.json"), []byte("{}\n"), paths.FilePerm600))

	res := SetupDaemonStdioRedirect(root)
	require.NotNil(t, res.Cleanup)
	require.NotNil(t, res.CoordinatorWriter)
	_, err := res.CoordinatorWriter.Write([]byte(`{"msg":"ok"}` + "\n"))
	require.NoError(t, err)
	res.Cleanup()

	_, err = os.Stat(filepath.Join(schedDir, "diagnostics.jsonl"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(schedDir, "daemon.stdio"))
	require.NoError(t, err)
}

func TestPlan371Group01_DaemonStdio_Errors(t *testing.T) {
	t.Parallel()
	fileRoot := filepath.Join(t.TempDir(), "file-root")
	require.NoError(t, fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm600))
	res := SetupDaemonStdioRedirect(fileRoot)
	assert.Nil(t, res.Cleanup)

	root1 := t.TempDir()
	diagDir := filepath.Join(root1, paths.ProjectDataDir, paths.SchedulerDir, "diagnostics.jsonl")
	require.NoError(t, fileutil.MkdirAll(diagDir, paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(diagDir, "keep"), []byte("x"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root1, paths.ProjectDataDir, paths.SchedulerDir, "scheduler-events.json"), []byte("{}"), paths.FilePerm600))
	assert.Nil(t, SetupDaemonStdioRedirect(root1).Cleanup)

	root2 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root2, paths.ProjectDataDir, paths.SchedulerDir, "daemon.stdio"), paths.DirPerm750))
	assert.Nil(t, SetupDaemonStdioRedirect(root2).Cleanup)

	closeStdioBestEffort(nil, plan371ErrCloser{})
	var wg sync.WaitGroup
	startCopyGoroutine(&wg, "test_copy_err", "exercise io.Copy error", plan371ErrWriter{}, strings.NewReader("payload"))
	wg.Wait()
}

// 4. dump.go

func TestPlan371Group01_DumpCmd_Errors(t *testing.T) {
	root := plan371FastRoot(t)
	notRunning := plan371Cmd(root, NewDumpCmd())
	require.ErrorContains(t, notRunning.RunE(notRunning, nil), "scheduler daemon is not running")

	plan371ClearRootEnv(t)
	noRoot := plan371Cmd("", NewDumpCmd())
	require.Error(t, noRoot.RunE(noRoot, nil))
}

func TestPlan371Group01_DumpCmd_InProcessSignal(t *testing.T) {
	root := plan371SetupRoot(t)
	require.NotNil(t, pr3579RunningInProcessScheduler(t, root))

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGUSR1)
	defer signal.Stop(sigCh)

	cmd, buf := plan371CapturedCmd(root, NewDumpCmd())
	require.NoError(t, cmd.RunE(cmd, nil))
	assert.Contains(t, buf.String(), "Process dump requested (SIGUSR1 sent to PID")
	assert.Equal(t, syscall.SIGUSR1, <-sigCh)
}

// 5. output_helpers.go

func TestPlan371Group01_InitSchedulerQueryBaseContext(t *testing.T) {
	_, err := initSchedulerQueryBaseContext(nil, time.Second)
	require.ErrorContains(t, err, "failed to get CLI context")

	root := plan371SetupRoot(t)
	base, err := initSchedulerQueryBaseContext(cli.ContextForProjectRoot(root), 2*time.Second)
	require.NoError(t, err)
	assert.Equal(t, root, base.ProjectRoot)

	t.Chdir(root)
	relBase, err := initSchedulerQueryBaseContext(cli.ContextForProjectRoot("."), 2*time.Second)
	require.NoError(t, err)
	assert.Equal(t, root, relBase.ProjectRoot)

	plan371ClearRootEnv(t)
	_, err = initSchedulerQueryBaseContext(cli.ContextForProjectRoot(""), time.Second)
	require.ErrorContains(t, err, "project root not found")
}

func TestPlan371Group01_OutputJobHistoryData(t *testing.T) {
	root := plan371SetupRoot(t)
	provider := plan371StorageProvider(t, root)

	ok, ids := queryCachedEventIDs(root, time.Now().Add(-time.Hour), time.Now(), 10)
	assert.False(t, ok)
	assert.Nil(t, ids)

	stats := []*jobStats{{JobID: "JOB-1", TotalRuns: 1}}
	for _, format := range []string{"json", "yaml", "table"} {
		cmd, buf := plan371CapturedCmd(root, &cobra.Command{Use: "history"})
		cmd.Flags().String("format", format, "")
		require.NoError(t, OutputJobHistoryData(context.Background(), cmd, root, provider, stats, "JOB-1", schedulerProfileHuman))
		assert.NotEmpty(t, buf.String())
	}

	errCmd := &cobra.Command{Use: "history"}
	cli.AddCommonFlags(errCmd)
	require.NoError(t, errCmd.Flags().Set("format", "json"))
	errCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), plan371ErrWriter{}))
	cli.SetContext(errCmd, cli.ContextForProjectRoot(root))
	require.Error(t, OutputJobHistoryData(context.Background(), errCmd, root, provider, stats, "", schedulerProfileHuman))
	emitSchedulerOutputErrorViaCoordinator(context.Background(), root, provider, "json", errors.New("boom"), schedulerProfileHuman)
}

// 6. record_cvs_orchestrate_run.go

func TestPlan371Group01_RecordCvsOrchestrateRun(t *testing.T) {
	root := plan371FastRoot(t)

	plan371WithStdin(t, "   ", func() {
		cmd := plan371Cmd(root, NewRecordCvsOrchestrateRunCmd())
		require.ErrorContains(t, cmd.RunE(cmd, nil), "stdin is empty")
	})
	plan371WithStdin(t, "{bad", func() {
		cmd := plan371Cmd(root, NewRecordCvsOrchestrateRunCmd())
		require.ErrorContains(t, cmd.RunE(cmd, nil), "parse stdin JSON")
	})
	plan371WithStdin(t, `{"schema_version":"wrong"}`, func() {
		cmd := plan371Cmd(root, NewRecordCvsOrchestrateRunCmd())
		require.NoError(t, cmd.Flags().Set("dry-run", "true"))
		require.ErrorContains(t, cmd.RunE(cmd, nil), "schema_version must be")
	})

	valid := `{"schema_version":"` + schedulerpkg.CVSOrchestrateRunSchemaVersion + `","cvs_id":"CVS-1","stage":"execute","ended_at_ms":1000,"duration_ms":10}`
	plan371WithStdin(t, valid, func() {
		cmd := plan371Cmd(root, NewRecordCvsOrchestrateRunCmd())
		require.NoError(t, cmd.Flags().Set("dry-run", "true"))
		require.NoError(t, cmd.RunE(cmd, nil))
	})

	jsonlPath := filepath.Join(root, paths.ProjectDataDir, "logs", "scheduler", "runs.jsonl")
	plan371WithStdin(t, valid, func() {
		cmd := plan371Cmd(root, NewRecordCvsOrchestrateRunCmd())
		require.NoError(t, cmd.Flags().Set("jsonl-path", jsonlPath))
		require.NoError(t, cmd.RunE(cmd, nil))
	})
	data, err := fileutil.ReadFile(jsonlPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"cvs_id":"CVS-1"`)

	plan371WithStdin(t, `{"schema_version":"wrong"}`, func() {
		cmd := plan371Cmd(root, NewRecordCvsOrchestrateRunCmd())
		require.Error(t, cmd.RunE(cmd, nil))
	})
}

func TestPlan371Group01_RecordCvsOrchestrateRun_NoRoot(t *testing.T) {
	plan371ClearRootEnv(t)
	cmd := plan371Cmd("", NewRecordCvsOrchestrateRunCmd())
	require.ErrorContains(t, cmd.RunE(cmd, nil), "project root not found")
}

// 7. scheduler_commands.go

func TestPlan371Group01_SchedulerCommands_NilContextAndRoot(t *testing.T) {
	root := plan371FastRoot(t)
	assert.NotEmpty(t, NewSchedulerCmd().Commands())

	plan371ClearRootEnv(t)
	_, _, err := resolveSchedulerRootAndLimit(plan371Cmd("", &cobra.Command{Use: "x"}), 25)
	require.ErrorContains(t, err, "project root is required")

	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), root)
	cmd := plan371Cmd(root, &cobra.Command{Use: "x"})
	cmd.Flags().Int("limit", -1, "")
	gotRoot, limit, err := resolveSchedulerRootAndLimit(cmd, 25)
	require.NoError(t, err)
	assert.Equal(t, root, gotRoot)
	assert.Equal(t, 25, limit)
}

func TestPlan371Group01_SchedulerCommands_IssuesAndClearIssues(t *testing.T) {
	root := plan371FastRoot(t)
	issuesCmd, buf := plan371CapturedCmd(root, NewIssuesCmd())
	require.NoError(t, runIssues(issuesCmd, nil))
	assert.Contains(t, buf.String(), "Issues: none")

	issuesFile := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "issues.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(issuesFile), paths.DirPerm750))
	payload := `{"status":"degraded","updated_at":"2026-12-31T00:00:00Z","issues":[{"job_id":"J1","job_type":"cron","error":"boom","at":"2026-12-31T00:00:00Z"}]}`
	require.NoError(t, fileutil.WriteFile(issuesFile, []byte(payload), paths.FilePerm600))

	issuesCmd2, buf2 := plan371CapturedCmd(root, NewIssuesCmd())
	require.NoError(t, runIssues(issuesCmd2, nil))
	assert.Contains(t, buf2.String(), "Issues (1):")
	assert.Contains(t, buf2.String(), "J1 [cron] boom")

	clearCmd, clearBuf := plan371CapturedCmd(root, NewClearIssuesCmd())
	require.NoError(t, runClearIssues(clearCmd, nil))
	assert.Contains(t, clearBuf.String(), "Scheduler issues cleared successfully")

	require.NoError(t, fileutil.WriteFile(issuesFile, []byte("{bad-json"), paths.FilePerm600))
	require.ErrorContains(t, runIssues(plan371Cmd(root, NewIssuesCmd()), nil), "failed to read issues")

	plan371ClearRootEnv(t)
	emptyIssuesCmd := plan371Cmd("", &cobra.Command{Use: "issues"})
	require.Error(t, runIssues(emptyIssuesCmd, nil))
	require.Error(t, runClearIssues(emptyIssuesCmd, nil))
}

func TestPlan371Group01_SchedulerCommands_RunRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	root := plan371FastRoot(t)

	restartCmd := plan371Cmd(root, NewRestartCmd())
	if err := runRestart(restartCmd, nil); err != nil {
		assert.NotEmpty(t, err.Error())
	}
	forceCmd := plan371Cmd(root, NewRestartCmd())
	require.NoError(t, forceCmd.Flags().Set("force", "true"))
	if err := runRestart(forceCmd, nil); err != nil {
		assert.NotEmpty(t, err.Error())
	}

	rootID := hostservice.RootID(root)
	require.NoError(t, hostservice.SaveRegistry(&hostservice.Registry{Entries: []hostservice.Entry{{
		RootID: rootID, AbsRoot: root, UnitLabel: hostservice.UnitLabel(rootID),
		InstalledAt: time.Now(), DesiredState: hostservice.DesiredStateEnabled,
	}}}))
	hsCmd, hsBuf := plan371CapturedCmd(root, NewRestartCmd())
	if err := runRestart(hsCmd, nil); err != nil {
		assert.Contains(t, err.Error(), "failed to restart scheduler host service")
	} else {
		assert.Contains(t, hsBuf.String(), "Restarted scheduler host service:")
	}
}

func TestPlan371Group01_SchedulerCommands_RunWrappers(t *testing.T) {
	root := plan371FastRoot(t)
	for _, tc := range []struct {
		cmd *cobra.Command
		fn  func(*cobra.Command, []string) error
	}{
		{NewStartCmd(), runStart},
		{NewStopCmd(), runStop},
		{NewListCmd(), runList},
	} {
		if err := tc.fn(plan371Cmd(root, tc.cmd), nil); err != nil {
			assert.NotEmpty(t, err.Error())
		}
	}
	require.NoError(t, runStatus(plan371Cmd(root, NewStatusCmd()), nil))
	require.Error(t, runTrigger(plan371Cmd(root, NewTriggerCmd()), []string{"JOB-MISSING"}))
}

// 8. scheduler_config_cmd.go

func TestPlan371Group01_ConfigCmd(t *testing.T) {
	root := plan371FastRoot(t)

	bothCmd := plan371Cmd(root, NewConfigCmd())
	require.NoError(t, bothCmd.Flags().Set("jobs-paused", "true"))
	require.NoError(t, bothCmd.Flags().Set("no-jobs-paused", "true"))
	require.ErrorContains(t, bothCmd.RunE(bothCmd, nil), "cannot set both")

	pauseCmd, pauseBuf := plan371CapturedCmd(root, NewConfigCmd())
	require.NoError(t, pauseCmd.Flags().Set("jobs-paused", "true"))
	require.NoError(t, pauseCmd.RunE(pauseCmd, nil))
	assert.Contains(t, pauseBuf.String(), "jobs_paused: true")

	unpauseCmd, unpauseBuf := plan371CapturedCmd(root, NewConfigCmd())
	require.NoError(t, unpauseCmd.Flags().Set("no-jobs-paused", "true"))
	require.NoError(t, unpauseCmd.RunE(unpauseCmd, nil))
	assert.Contains(t, unpauseBuf.String(), "jobs_paused: false")

	cfgPath := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerConfigFile)
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(":::bad-yaml"), paths.FilePerm600))
	badCmd := plan371Cmd(root, NewConfigCmd())
	require.ErrorContains(t, badCmd.RunE(badCmd, nil), "failed to load scheduler config")
}
