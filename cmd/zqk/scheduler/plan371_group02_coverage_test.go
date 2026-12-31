package scheduler

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executePlan371CmdWithContext(base context.Context, cmd *cobra.Command, args []string) (string, error) {
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	cmdCtx := pkgctx.WithCommandOutputWriter(base, &out)
	cmd.SetContext(cmdCtx)
	err := cmd.ExecuteContext(cmdCtx)
	return out.String(), err
}

func executePlan371Cmd(cmd *cobra.Command, args []string) (string, error) {
	return executePlan371CmdWithContext(pkgctx.NewSystemContext(), cmd, args)
}

func TestPlan371Group02_GetSchedulerJobKind(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	kind := getSchedulerJobKind()
	assert.NotEmpty(t, kind)
	assert.Equal(t, schedulerKindJob, getSchedulerJobKindWithLoader(nil))
	assert.Equal(t, schedulerKindJob, getSchedulerJobKindWithLoader(objects.NewSpecLoader(t.TempDir())))
}

func TestPlan371Group02_SkipWindowCmd_ValidationAndLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	cases := []struct {
		name    string
		args    []string
		wantErr string
		wantOut string
	}{
		{"missing duration", []string{"set", "--match-all"}, "set --for (duration) or --until (RFC3339)", ""},
		{"both for and until", []string{"set", "--for", "1h", "--until", time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "--match-all"}, "use either --for or --until, not both", ""},
		{"bad for", []string{"set", "--for", "not-a-dur", "--match-all"}, "parse --for duration", ""},
		{"bad until", []string{"set", "--until", "bad-ts", "--match-all"}, "parse --until as RFC3339", ""},
		{"past until", []string{"set", "--until", time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), "--match-all"}, "must end in the future", ""},
		{"no filters", []string{"set", "--for", "10m"}, "specify --match-all", ""},
		{"status empty", []string{"status"}, "", "no active skip_window"},
		{"set with for", []string{"set", "--for", "30m", "--match-all"}, "", "skip_window active until"},
		{"status active", []string{"status"}, "", "match_all: true"},
		{"set with until", []string{"set", "--until", time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "--job-type", "run_wrapper", "--trigger-type", "manual", "--title-contains", "demo"}, "", "skip_window active until"},
		{"clear", []string{"clear"}, "", "skip_window cleared"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executePlan371Cmd(NewSkipWindowCmd(), tc.args)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out, tc.wantOut)
		})
	}
}

func TestPlan371Group02_SkipWindowMissingProjectRoot(t *testing.T) {
	clearProjectRootAndChdirTemp(t)
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	cli.SetContext(cmd, cli.ContextForProjectRoot(""))

	_, err := resolveSchedulerSkipWindowDir(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")
}

func TestPlan371Group02_CEFDiamondConvergenceMeasure_FormatsAndPersistError(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	cli.RegisterStorageForProjectRoot(proj.Root, proj.FileStorage)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(proj.Root) })

	qDir := filepath.Join(proj.Root, "docs", "quality")
	require.NoError(t, fileutil.EnsureDir(qDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(qDir, "matrix_registry.yaml"), []byte("default: cef_diamond_scorecard\nmatrices:\n  cef_diamond_scorecard:\n    csv: docs/quality/CEF_DIAMOND_SCORECARD_MATRIX.csv\n    profile: docs/quality/cef_diamond_scorecard_matrix_profile.yaml\n    session_ref_column: cvs_id\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(qDir, "CEF_DIAMOND_SCORECARD_MATRIX.csv"), []byte("run_id,seat_role,agent_run_id,seat_agent_id,freeze_sha,assessed_at,RDB,MNT,TST,REL,OBS,RCV,SEC,ROB,envelope_min,package_complete,output_home,scorecard_path,cvs_id,bli_ref,notes\nENV,envelope,min,,sha1,2026-08-31,3,3,3,3,3,3,3,3,3,yes,,,CVS-P371-1,,\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(qDir, "cef_diamond_scorecard_matrix_profile.yaml"), []byte("schema_version: 1\nfieldnames: [run_id]\ncompletion:\n  gate_columns: [package_complete]\n  done_values: [yes, na]\n")))

	for _, format := range []string{schedulerFormatJSON, schedulerFormatYAML, schedulerFormatAgentPrompt, schedulerFormatTable} {
		t.Run(format, func(t *testing.T) {
			var out bytes.Buffer
			cmd := &cobra.Command{Use: "measure"}
			cmd.Flags().String("format", format, "")
			require.NoError(t, cmd.Flags().Set("format", format))
			cmdCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out)
			cmd.SetContext(cmdCtx)

			err := runCEFDiamondConvergenceMeasure(nil, cmd, proj.Root, "CVS-P371-1", false, "phase1", "v1", map[string]any{"k": "v"}, nil)
			require.NoError(t, err)
			assert.NotEmpty(t, out.String())
		})
	}

	_, err := persistCEFDiamondSession(nil, &cobra.Command{}, "CVS-P371-1", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty CEF object_update_body")
}

func clearServiceAuthEnv(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv("HOME", t.TempDir())
}

func newPlan371StartOutputCmd() (*cobra.Command, *bytes.Buffer) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "start"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out))
	return cmd, &out
}

func TestPlan371Group02_ServiceCmd_ControlAuthAndSubcommands(t *testing.T) {
	clearServiceAuthEnv(t)

	deniedCmd := &cobra.Command{Use: "install"}
	deniedCmd.SetContext(context.Background())
	require.Error(t, requireSchedulerServiceControl(deniedCmd))

	adminCmd := &cobra.Command{Use: "install"}
	sec := &pkgctx.SecurityContext{AccountID: "user-1", Roles: []string{"admin"}}
	adminCmd.SetContext(pkgctx.WithSecurityContext(context.Background(), sec))
	require.NoError(t, requireSchedulerServiceControl(adminCmd))

	t.Setenv(zqkenv.APIKey().Name(), pkgctx.SystemAccountID)
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr bool
		wantOut string
	}{
		{"list", []string{"list"}, false, "[]"},
		{"list orphans", []string{"list", "--orphans"}, false, "[]"},
		{"gc", []string{"gc"}, false, ""},
		{"rebind missing flags", []string{"rebind"}, true, ""},
		{"rebind unknown", []string{"rebind", "--root-id", "missing-id", "--new-path", t.TempDir()}, true, ""},
		{"status unknown", []string{"status", "--root", t.TempDir()}, true, ""},
		{"start unknown", []string{"start", "--root", t.TempDir()}, true, ""},
		{"stop unknown", []string{"stop", "--root", t.TempDir()}, true, ""},
		{"restart unknown", []string{"restart", "--root", t.TempDir()}, true, ""},
		{"uninstall unknown", []string{"uninstall", "--root", t.TempDir()}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executePlan371Cmd(NewServiceCmd(), tc.args)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tc.wantOut != "" {
				assert.Contains(t, out, tc.wantOut)
			}
		})
	}
}

func TestPlan371Group02_ServiceRootOrCwd(t *testing.T) {
	dir := t.TempDir()
	got := serviceRootOrCwd(dir)
	assert.True(t, filepath.IsAbs(got))
	assert.NotEmpty(t, serviceRootOrCwd(""))
}

func TestPlan371Group02_SchedulerStop_HelpersAndAlreadyStopped(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	force, wait, maxWait, err := parseStopSchedulerFlags(nil)
	require.NoError(t, err)
	assert.False(t, force)
	assert.False(t, wait)
	assert.Equal(t, schedulerpkg.StopSchedulerShutdownWait, maxWait)

	assert.Equal(t, schedulerControlTimeout, schedulerStopWallTimeout(false, false, time.Second))
	assert.Greater(t, schedulerStopWallTimeout(false, true, 30*time.Second), schedulerControlTimeout)

	stopHostServiceIfRegistered("")
	stopHostServiceIfRegistered(proj.Root)
	assert.Nil(t, getStorageProviderForCoordinator(""))
	if schedulerpkg.GetGlobalScheduler() == nil {
		assert.Equal(t, schedulerpkg.GetGlobalScheduler() != nil, stopInProcessScheduler(proj.Root, schedulerProfileSystem))
	}

	lockPath := singleton.LockFilePath(proj.Root, "scheduler")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	require.NoError(t, fileutil.WriteStandardFile(lockPath, []byte(`{"pid":999999,"project_root":"/some/other/project"}`)))

	var out bytes.Buffer
	cmd := &cobra.Command{Use: "stop"}
	cmd.Flags().Bool(schedulerFlagForce, false, "")
	cmd.Flags().Bool(schedulerFlagWait, false, "")
	cmd.Flags().Duration("max-wait", schedulerpkg.StopSchedulerShutdownWait, "")
	cmdCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out)
	cmd.SetContext(cmdCtx)

	cliCtx := cli.ContextForProjectAndProfile(proj.Root, schedulerProfileSystem)
	require.NoError(t, stopScheduler(cliCtx, cmd))
	assert.Contains(t, out.String(), "already stopped")
}

func TestPlan371Group02_SchedulerDaemon_StdioAndBackgroundErrors(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	require.NoError(t, fileutil.EnsureDir(filepath.Join(proj.Root, paths.ProjectDataDir)))
	execCmd := &exec.Cmd{}
	cleanup, err := configureSchedulerDaemonExec(execCmd, proj.Root, "test")
	require.NoError(t, err)
	require.NotNil(t, execCmd.Stdin)
	require.NotNil(t, execCmd.Stdout)
	require.NotNil(t, execCmd.Stderr)
	cleanup()

	badRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("blocker")))
	_, err = configureSchedulerDaemonExec(&exec.Cmd{}, badRoot, "bad")
	require.Error(t, err)

	require.NoError(t, rejectHostServiceOwnedBackgroundStart(proj.Root))

	cmd, out := newPlan371StartOutputCmd()
	reportBackgroundDaemonStartResult(cmd, proj.Root, "/nonexistent/zqk")
	assert.Contains(t, out.String(), "may have exited")

	noBrandRoot := t.TempDir()
	err = startSchedulerInBackground(cli.ContextForProjectRoot(noBrandRoot), cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "brand settings required")

	clearProjectRootAndChdirTemp(t)
	err = startSchedulerInBackground(cli.ContextForProjectRoot(filepath.Join(t.TempDir(), "missing")), cmd)
	require.Error(t, err)
}

func TestPlan371Group02_Submit_ParseAndExecutionLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
	cli.RegisterStorageForProjectRoot(proj.Root, proj.FileStorage)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(proj.Root) })

	assert.Nil(t, submitEnvFlagValues(nil))

	badCmd := NewSubmitCmd()
	badCmd.SetArgs([]string{"echo", "hi", "--env", "INVALID_ENV"})
	badCmd.SetContext(pkgctx.NewSystemContext())
	require.Error(t, badCmd.Execute())

	for _, args := range [][]string{
		{"echo", "one", "two", "three", "four", "--id", "SCH-P371-ONE", "--workdir", proj.Root, "--retry", "1", "--env", "FOO=bar"},
		{"echo", "again", "--id", "SCH-P371-ONE"},
		{"true", "--id", "SCH-P371-NOW", "--run-now"},
		{"echo", "reusable", "--id", "SCH-P371-REUSE", "--execution-mode", "reusable"},
	} {
		cmd := NewSubmitCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		cmdCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out)
		cmd.SetContext(cmdCtx)
		require.NoError(t, cmd.ExecuteContext(cmdCtx))
	}

	dupReusable := NewSubmitCmd()
	dupReusable.SetArgs([]string{"echo", "dup", "--id", "SCH-P371-REUSE"})
	dupReusable.SetContext(pkgctx.NewSystemContext())
	err := dupReusable.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
}

func TestPlan371Group02_SchedulerCore_ControlTimeoutAndConfigHelpers(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	assert.Equal(t, proj.Root, resolveSchedulerCLIProjectRoot(cli.ContextForProjectRoot(" "+proj.Root+" ")))
	assert.True(t, isSchedulerTestProcess())

	_, err := validateSchedulerProjectRootAndBrand(nil, "")
	require.Error(t, err)
	_, err = validateSchedulerProjectRootAndBrand(nil, t.TempDir())
	require.Error(t, err)
	prof, err := validateSchedulerProjectRootAndBrand(cli.ContextForProjectAndProfile("", "dev"), proj.Root)
	require.NoError(t, err)
	assert.Equal(t, "dev", prof)

	wantErr := errors.New("boom")
	require.ErrorIs(t, runSchedulerControlWithTimeout("test-op", func() error { return wantErr }), wantErr)

	gate := make(chan struct{})
	defer close(gate)
	err = runSchedulerControlWithTimeoutDur("timeout-op", 5*time.Millisecond, func() error {
		<-gate
		return nil
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")

	assert.Contains(t, buildConfigAtShutdownFields(t.TempDir()), "config_at_shutdown")
	assert.Nil(t, setupSchedulerInstanceContext(nil, proj.Root, "system", objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader()))
	clearCtx := setupSchedulerInstanceContext(proj.FileStorage, proj.Root, "system", objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader())
	require.NotNil(t, clearCtx)
	clearCtx()
}

func TestPlan371Group02_SchedulerCore_StartHelpersAndAutonomyMux(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	logger := logging.GetLoggerFromProfile(schedulerProfileSystem)

	cfg, err := loadAndValidateStartSchedulerConfig(proj.Root, schedulerProfileSystem, proj.FileStorage)
	require.NoError(t, err)
	require.True(t, cfg.Enabled)

	cfgDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir)
	require.NoError(t, fileutil.EnsureDir(cfgDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(cfgDir, paths.SchedulerConfigFile), []byte("enabled: false\njobs_paused: true\n")))
	_, err = loadAndValidateStartSchedulerConfig(proj.Root, schedulerProfileSystem, proj.FileStorage)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scheduler is disabled")

	require.NoError(t, verifyDaemonNotAlreadyRunning(cli.ContextForProjectRoot(proj.Root)))
	var coordBuf bytes.Buffer
	sched := configureSchedulerEngine(proj.Root, proj.FileStorage, &schedulerConfig{Enabled: true, JobsPaused: true}, &coordBuf)
	require.NotNil(t, sched)
	emitDaemonStartEvent(proj.Root, schedulerProfileSystem, proj.FileStorage, &schedulerConfig{Enabled: true, JobsPaused: true})

	recordExit, getSig, interruptCtx := prepareSchedulerSignalExitTracking(&cobra.Command{}, proj.Root)
	require.NotNil(t, interruptCtx)
	recordExit("test_reason", "")
	assert.Empty(t, getSig())

	mux := buildAutonomyInboxMux(t.TempDir(), proj.Root, schedulerProfileSystem)
	cors := buildAutonomyCorsHandler(mux)
	for _, tc := range []struct {
		method string
		path   string
		origin string
		want   int
	}{
		{http.MethodOptions, "/api/intent", "http://127.0.0.1:5173", http.StatusNoContent},
		{http.MethodGet, "/api/intent", "http://localhost:5173", http.StatusInternalServerError},
		{http.MethodPost, "/api/intent", "http://localhost:5173", http.StatusNotImplemented},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		cors.ServeHTTP(rec, req)
		assert.Equal(t, tc.want, rec.Code)
	}
	_ = logger
}

func TestPlan371Group02_ServiceCmd_DeniedAuthAllSubcommands(t *testing.T) {
	setupGroup02IsolatedProject(t)
	clearServiceAuthEnv(t)

	for _, sub := range []string{"install", "start", "stop", "restart", "uninstall", "gc", "rebind"} {
		t.Run(sub, func(t *testing.T) {
			_, err := executePlan371CmdWithContext(context.Background(), NewServiceCmd(), []string{sub})
			require.Error(t, err)
			assert.Contains(t, err.Error(), pkgctx.SystemAccountID)
		})
	}
}

func setupGroup02IsolatedProject(t *testing.T) testkit.IsolatedTempProject {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	return proj
}

func clearProjectRootAndChdirTemp(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Chdir(t.TempDir())
}

func assertStopSignalErrors(t *testing.T, root string) {
	t.Helper()
	status := &SchedulerStatus{ProjectRoot: root, ProcessID: 999999}
	for _, tc := range []struct {
		force bool
		wait  bool
	}{
		{true, false},
		{false, true},
		{false, false},
	} {
		_, err := dispatchExternalDaemonStopSignal(cli.ContextForProjectRoot(root), &cobra.Command{}, root, status, tc.force, tc.wait, 10*time.Millisecond)
		require.Error(t, err)
	}
}

func TestPlan371Group02_DaemonStopCore_ExtraPaths(t *testing.T) {
	_, _, _, err := parseStopSchedulerFlags(&cobra.Command{Use: "stop"})
	require.Error(t, err)

	proj := setupGroup02IsolatedProject(t)
	assertStopSignalErrors(t, proj.Root)

	require.NoError(t, schedulerpkg.WritePIDFile(proj.Root))
	t.Cleanup(func() { assert.NoError(t, schedulerpkg.RemovePIDFile(proj.Root)) })
	cmd, out := newPlan371StartOutputCmd()
	reportBackgroundDaemonStartResult(cmd, proj.Root, "/bin/zqk")
	assert.Contains(t, out.String(), "Scheduler started in background")

	startSchedulerHighVolumeCacheWarmup(context.Background(), "", schedulerProfileSystem, nil)
	for _, dur := range []string{"", "not-a-duration", "0s"} {
		t.Setenv(zqkenv.SchedulerMaxWallDuration().Name(), dur)
		startMaxWallDurationWatcher(context.Background(), func() {}, schedulerProfileSystem, nil)
	}

	clearProjectRootAndChdirTemp(t)
	for _, sub := range []string{"clear", "status"} {
		_, skipErr := executePlan371Cmd(NewSkipWindowCmd(), []string{sub})
		if skipErr != nil {
			t.Log(skipErr)
		}
	}
}
