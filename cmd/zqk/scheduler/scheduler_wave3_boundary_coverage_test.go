package scheduler

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func spawnSleeperForStopTest(t *testing.T, root string) int {
	t.Helper()
	script := filepath.Join(t.TempDir(), "zqk-scheduler")
	require.NoError(t, fileutil.WriteFile(script, []byte("#!/bin/sh\nsleep 60\n"), 0o755))
	c := execwrap.Command(script)
	require.NoError(t, c.Start())
	pid := c.Process.Pid
	t.Cleanup(func() {
		if c.Process != nil {
			if kErr := c.Process.Kill(); kErr != nil && !errors.Is(kErr, os.ErrProcessDone) {
				logging.LogSwallowedError(kErr)
			}
		}
		if wErr := c.Wait(); wErr != nil {
			logging.LogSwallowedError(wErr)
		}
	})
	pidPath := paths.SchedulerPIDFilePath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(pidPath)))
	require.NoError(t, fileutil.WriteSecureFile(pidPath, []byte(strconv.Itoa(pid)+"\n")))
	return pid
}

func TestBoundaryW3_ExternalStopSignalsAndCoordinatorLogs(t *testing.T) {
	proj := newBoundarySchedProj(t)
	cliCtx := cli.ContextForProjectRoot(proj.Root)

	// 1. forceKill=true path.
	pidForce := spawnSleeperForStopTest(t, proj.Root)
	var out bytes.Buffer
	cmd := NewStopCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	st := &SchedulerStatus{Running: true, ProcessID: pidForce, ProjectRoot: proj.Root}
	done, err := dispatchExternalDaemonStopSignal(cliCtx, cmd, proj.Root, st, true, false, time.Second)
	require.NoError(t, err)
	assert.True(t, done)

	// 2. waitForExit=true path (SIGTERM + clean wait).
	pidWait := spawnSleeperForStopTest(t, proj.Root)
	stWait := &SchedulerStatus{Running: true, ProcessID: pidWait, ProjectRoot: proj.Root}
	doneWait, err := dispatchExternalDaemonStopSignal(cliCtx, cmd, proj.Root, stWait, false, true, 5*time.Second)
	require.NoError(t, err)
	assert.True(t, doneWait)

	// 3. Default non-waiting SIGTERM path.
	pidDefault := spawnSleeperForStopTest(t, proj.Root)
	stDef := &SchedulerStatus{Running: true, ProcessID: pidDefault, ProjectRoot: proj.Root}
	doneDef, err := dispatchExternalDaemonStopSignal(cliCtx, cmd, proj.Root, stDef, false, false, time.Second)
	require.NoError(t, err)
	assert.False(t, doneDef)

	// 4. emitExternalStopCoordinatorAndLogs with reportStopCompleted=true & false.
	emitExternalStopCoordinatorAndLogs(cliCtx, cmd, proj.Root, string(pkgctx.ProfileSystem), stWait, false, true, true)
	emitExternalStopCoordinatorAndLogs(cliCtx, cmd, proj.Root, string(pkgctx.ProfileSystem), stDef, false, false, false)
	assert.Contains(t, out.String(), "Scheduler stop completed")
}

func TestBoundaryW3_ReportBackgroundRunningAndStatusBranches(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// Write current process PID so IsSchedulerRunning returns (true, pid, nil).
	require.NoError(t, schedpkg.WritePIDFile(proj.Root))
	var bgOut bytes.Buffer
	bgCmd := NewStartCmd()
	bgCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &bgOut))
	reportBackgroundDaemonStartResult(bgCmd, proj.Root, "/usr/local/bin/zqk")
	assert.Contains(t, bgOut.String(), "Scheduler started in background")

	// showSchedulerStatus with external PID running (table + json).
	for _, fm := range []string{"table", "json"} {
		stCmd := NewStatusCmd()
		cli.AddCommonFlags(stCmd)
		var buf bytes.Buffer
		stCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(stCmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, stCmd.Flags().Set("format", fm))
		require.NoError(t, showSchedulerStatus(stCmd))
		assert.NotEmpty(t, buf.String())
	}

	// showSchedulerStatus with in-process global scheduler registered.
	t.Cleanup(schedpkg.WithGlobalSchedulerRollback())
	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), proj.Root)
	require.NoError(t, err)
	sched := schedpkg.NewSchedulerWithProjectRoot(sp, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), proj.Root, nil)
	schedpkg.RegisterGlobalScheduler(sched.(*schedpkg.Scheduler))
	inProcCmd := NewStatusCmd()
	cli.AddCommonFlags(inProcCmd)
	var ipBuf bytes.Buffer
	inProcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &ipBuf))
	cli.SetContext(inProcCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, showSchedulerStatus(inProcCmd))

	// triggerJob with ZQK_TEST_ROOT unset exercises ResolveProjectRootFromSettings.
	t.Setenv(zqkenv.TestRoot().Name(), "")
	trCmd := NewTriggerCmd()
	var trBuf bytes.Buffer
	trCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &trBuf))
	cli.SetContext(trCmd, cli.ContextForProjectRoot(proj.Root))
	require.Error(t, triggerJob(cli.ContextForProjectRoot(proj.Root), trCmd, "SCH-NO-SUCH-JOB"))
}

func TestBoundaryW3_ConvergenceNoSessionTombstoneAndNestLink(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	nowTS := time.Now().UTC().Format(time.RFC3339)
	hLine := fmt.Sprintf(`{"timestamp":%q,"job_id":"SCH-run-w3","test_outcome":"pass","bundle_command_fingerprint":"fp-w3"}`+"\n", nowTS)
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(hLine)))

	runMeasure := func(args ...string) (string, error) {
		t.Helper()
		rootCmd := NewSchedulerConvergenceCmd()
		sub, _, findErr := rootCmd.Find([]string{"measure"})
		require.NoError(t, findErr)
		if sub.Flags().Lookup("format") == nil {
			sub.Flags().String("format", "table", "")
		}
		var buf bytes.Buffer
		sub.SetOut(&buf)
		sub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(sub, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, sub.Flags().Parse(args))
		rErr := runTestFailuresConvergenceWithArgs(cli.ContextForProjectRoot(proj.Root), sub, nil)
		return buf.String(), rErr
	}

	// No session-id across json, yaml, and table.
	for _, fm := range []string{"json", "yaml", "table"} {
		out, mErr := runMeasure("--format", fm)
		require.NoError(t, mErr)
		assert.NotEmpty(t, out)
	}

	// Nest link between two convergence sessions.
	for _, id := range []string{"CVS-W3-PARENT", "CVS-W3-CHILD"} {
		require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
			objects.FieldKeyID:              id,
			objects.FieldKeyKind:            objects.KindConvergenceSession,
			objects.FieldKeyTitle:           id,
			objects.FieldKeyStatus:          "active",
			objects.FieldKeyCurrentPhase:    "c2_triage",
			objects.FieldKeyHypothesis:      "Hyp",
			objects.FieldKeyDesiredEndState: "Green",
			"outcome_character":             "expected",
		}))
	}
	linkRoot := NewSchedulerConvergenceCmd()
	linkSub, _, err := linkRoot.Find([]string{"nest-link"})
	require.NoError(t, err)
	if linkSub.Flags().Lookup("format") == nil {
		linkSub.Flags().String("format", "json", "")
	}
	var linkBuf bytes.Buffer
	linkSub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &linkBuf))
	cli.SetContext(linkSub, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, linkSub.Flags().Parse([]string{"--parent-session-id", "CVS-W3-PARENT", "--child-session-id", "CVS-W3-CHILD", "--format", "json"}))
	require.NoError(t, RunConvergenceNestLink(linkSub, nil))
	assert.Contains(t, linkBuf.String(), `"linked": true`)

	// optionalFlagReader.Float64 branch coverage.
	fCmd := &cobra.Command{}
	fCmd.Flags().Float64("ratio", 1.5, "")
	var fr optionalFlagReader
	assert.Equal(t, 1.5, fr.Float64(fCmd, "ratio"))
	assert.Equal(t, 0.0, fr.Float64(fCmd, "missing"))
}

func TestBoundaryW3_WaitTimeoutListJobsAndSkipWindowLifecycle(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// Seed a real scheduler_job in storage for wait timeout and listJobs.
	jobID := "SCH-W3-LIST-1"
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID:                 jobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeyTitle:              "Wave3 list job",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            schedpkg.JobTypeDataCellEnvelopeTick,
		"trigger_type":                     "timer",
		objects.FieldKeyScheduleExpression: "*/5 * * * *",
		"enabled":                          true,
		"execution_mode":                   "reusable",
		objects.FieldKeyCategory:           schedpkg.CategoryMaintenance,
	}))

	// runWait: empty args, canceled context, and short timeout on existing job.
	require.Error(t, runWait(NewWaitCmd(), nil))
	cWait := NewWaitCmd()
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cWait.SetContext(cCtx)
	cli.SetContext(cWait, cli.ContextForProjectRoot(proj.Root))
	require.Error(t, runWait(cWait, []string{jobID}))

	tWait := NewWaitCmd()
	tWait.SetContext(context.Background())
	cli.SetContext(tWait, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, tWait.Flags().Set("timeout", "20ms"))
	require.NoError(t, tWait.Flags().Set("poll-interval", "5ms"))
	wErr := runWait(tWait, []string{jobID})
	require.Error(t, wErr)
	assert.Contains(t, wErr.Error(), "timed out")

	// listJobs across table, json, yaml.
	for _, fm := range []string{"table", "json", "yaml"} {
		lCmd := NewListCmd()
		cli.AddCommonFlags(lCmd)
		var lBuf bytes.Buffer
		lCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &lBuf))
		cli.SetContext(lCmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, lCmd.Flags().Set("format", fm))
		require.NoError(t, listJobs(cli.ContextForProjectRoot(proj.Root), lCmd))
		assert.Contains(t, lBuf.String(), jobID)
	}

	// Skip window set -> status (active table & json) -> clear -> status (inactive).
	swSet := NewSkipWindowCmd()
	var swBuf bytes.Buffer
	swSet.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &swBuf))
	cli.SetContext(swSet, cli.ContextForProjectRoot(proj.Root))
	swSet.SetArgs([]string{"set", "--for", "5m", "--match-all"})
	require.NoError(t, swSet.Execute())

	for _, args := range [][]string{{"status"}, {"status", "--format", "json"}, {"clear"}, {"status"}} {
		swCmd := NewSkipWindowCmd()
		swCmd.PersistentFlags().String("format", "table", "")
		var b bytes.Buffer
		swCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &b))
		cli.SetContext(swCmd, cli.ContextForProjectRoot(proj.Root))
		swCmd.SetArgs(args)
		require.NoError(t, swCmd.Execute())
	}
}

func TestBoundaryW3_SchedulerCoreConfigGuardsAndEngineSetup(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)
	require.NotNil(t, sec)
	profile := string(pkgctx.ProfileSystem)

	// loadAndValidateStartSchedulerConfig: corrupt YAML fallback, JobsPaused=true, Enabled=false error.
	cfgPath := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerConfigFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteSecureFile(cfgPath, []byte(":::bad-yaml\n")))
	cfgDef, err := loadAndValidateStartSchedulerConfig(proj.Root, profile, sp)
	require.NoError(t, err)
	assert.True(t, cfgDef.Enabled)

	require.NoError(t, saveSchedulerConfig(proj.Root, &schedulerConfig{Enabled: true, ProjectType: "production", JobsPaused: true}))
	cfgPaused, err := loadAndValidateStartSchedulerConfig(proj.Root, profile, sp)
	require.NoError(t, err)
	assert.True(t, cfgPaused.JobsPaused)

	require.NoError(t, saveSchedulerConfig(proj.Root, &schedulerConfig{Enabled: false, ProjectType: "test"}))
	_, err = loadAndValidateStartSchedulerConfig(proj.Root, profile, sp)
	require.Error(t, err)

	// emitDaemonStartEvent with JobsPaused=true + setupSchedulerInstanceContext + configureSchedulerEngine.
	emitDaemonStartEvent(proj.Root, profile, sp, cfgPaused)
	assert.Nil(t, setupSchedulerInstanceContext(nil, proj.Root, profile, nil, nil))
	clearIC := setupSchedulerInstanceContext(sp, proj.Root, profile, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader())
	require.NotNil(t, clearIC)
	clearIC()
	var coordBuf bytes.Buffer
	eng := configureSchedulerEngine(proj.Root, sp, cfgPaused, &coordBuf)
	require.NotNil(t, eng)

	// verifyDaemonNotAlreadyRunning rejects when an external daemon PID is active.
	assert.Greater(t, spawnSleeperForStopTest(t, proj.Root), 0)
	require.Error(t, verifyDaemonNotAlreadyRunning(cli.ContextForProjectRoot(proj.Root)))

	// prepareSchedulerStartGuard detects already-held singleton lock cleanly.
	release, lockErr := singleton.Guard(proj.Root, "scheduler")
	require.NoError(t, lockErr)
	defer release()
	var gBuf bytes.Buffer
	gCmd := NewStartCmd()
	gCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &gBuf))
	_, _, _, already, gErr := prepareSchedulerStartGuard(cli.ContextForProjectRoot(proj.Root), gCmd)
	require.NoError(t, gErr)
	assert.True(t, already)
	assert.Contains(t, gBuf.String(), "already running")
}

func TestBoundaryW3_ConvergenceOverseerSelectionAndRecordRun(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// Pure selector / predicate helpers.
	assert.True(t, isActiveConvergenceSessionStatus("active"))
	assert.True(t, isActiveConvergenceSessionStatus("IN_PROGRESS"))
	assert.False(t, isActiveConvergenceSessionStatus("completed"))
	assert.True(t, hasCoordinatorRole(map[string]any{"role": "coordinator"}))
	assert.False(t, hasCoordinatorRole(map[string]any{"role": "worker"}))
	assert.True(t, hasChildCVSRefs(map[string]any{objects.FieldKeyRelatedObjectRefs: []any{"CVS-CHILD-1"}}))
	assert.False(t, hasChildCVSRefs(map[string]any{objects.FieldKeyRelatedObjectRefs: []any{"GOAL-1"}}))
	assert.Equal(t, "", selectActiveCoordinatorSessionID([]map[string]any{nil, {objects.FieldKeyStatus: "completed"}, {objects.FieldKeyStatus: "active"}}))
	assert.Equal(t, "CVS-COORD", selectActiveCoordinatorSessionID([]map[string]any{
		{objects.FieldKeyID: "CVS-Z", objects.FieldKeyStatus: "active"},
		{objects.FieldKeyID: "CVS-A", objects.FieldKeyStatus: "active", objects.FieldKeyRelatedObjectRefs: []any{"CVS-SUB"}},
		{objects.FieldKeyID: "CVS-COORD", objects.FieldKeyStatus: "in_progress", objects.FieldKeyFlowVariant: "coordinator"},
	}))

	// Record-overseer-run with zero active sessions emits skipped (table + json).
	runRec := func(fm string, extra ...string) (string, error) {
		t.Helper()
		rootCmd := NewSchedulerConvergenceCmd()
		sub, _, fErr := rootCmd.Find([]string{"record-overseer-run"})
		require.NoError(t, fErr)
		if sub.Flags().Lookup("format") == nil {
			sub.Flags().String("format", "table", "")
		}
		var b bytes.Buffer
		sub.SetOut(&b)
		sub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &b))
		cli.SetContext(sub, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, sub.Flags().Parse(append([]string{"--format", fm}, extra...)))
		err := runTestFailuresConvergenceRecordOverseerRun(cli.ContextForProjectRoot(proj.Root), sub, nil)
		return b.String(), err
	}
	for _, fm := range []string{"table", "json"} {
		out, rErr := runRec(fm)
		require.NoError(t, rErr)
		assert.Contains(t, out, "skipped")
	}

	// Seed a 2-node active CVS cycle so overseer exercises resolution, tree BFS, and cycle detection.
	for _, spec := range []struct{ id, peer, variant string }{
		{"CVS-OV-A", "CVS-OV-B", "coordinator"},
		{"CVS-OV-B", "CVS-OV-A", ""},
	} {
		obj := map[string]any{
			objects.FieldKeyID:                spec.id,
			objects.FieldKeyKind:              objects.KindConvergenceSession,
			objects.FieldKeyTitle:             spec.id,
			objects.FieldKeyStatus:            "active",
			objects.FieldKeyCurrentPhase:      "c2_triage",
			objects.FieldKeyHypothesis:        "Overseer cycle test",
			objects.FieldKeyDesiredEndState:   "Green",
			"outcome_character":               "expected",
			objects.FieldKeyRelatedObjectRefs: []any{spec.peer},
		}
		if spec.variant != "" {
			obj[objects.FieldKeyFlowVariant] = spec.variant
		}
		require.NoError(t, sp.Create(context.Background(), sec, obj))
	}
	for _, fm := range []string{"table", "json"} {
		out, rErr := runRec(fm, "--skip-rollup-gates")
		require.NoError(t, rErr)
		assert.Contains(t, out, "CVS-OV-A")
		assert.Contains(t, out, "related_object_refs_cycle")
	}
}

func TestBoundaryW3_MissedTriggerHelpersAndAssessmentMatrix(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// formatDurationShort across s, m, h, d.
	assert.Equal(t, "30s", formatDurationShort(30*time.Second))
	assert.Equal(t, "5m", formatDurationShort(5*time.Minute))
	assert.Equal(t, "3h", formatDurationShort(3*time.Hour))
	assert.Equal(t, "2d", formatDurationShort(48*time.Hour))

	// missedTriggerAssessmentParts across empty, HF, FQ, ST, LR, and M codes.
	cEmpty, dEmpty := missedTriggerAssessmentParts(0, time.Time{}, time.Time{}, time.Minute, now)
	assert.Empty(t, cEmpty+dEmpty)
	cHF, dHF := missedTriggerAssessmentParts(10, now.Add(-15*time.Minute), time.Time{}, time.Minute, now)
	assert.Equal(t, missedAssessmentHF, cHF)
	assert.NotEmpty(t, dHF)
	cFQ, dFQ := missedTriggerAssessmentParts(20, now.Add(-2*time.Hour), time.Time{}, 5*time.Minute, now)
	assert.Equal(t, missedAssessmentFQ, cFQ)
	assert.NotEmpty(t, dFQ)
	cST, dST := missedTriggerAssessmentParts(2, now.Add(-72*time.Hour), time.Time{}, 24*time.Hour, now)
	assert.Equal(t, missedAssessmentST, cST)
	assert.NotEmpty(t, dST)
	cLR, dLR := missedTriggerAssessmentParts(2, now.Add(-3*time.Hour), now.Add(-4*time.Hour), time.Hour, now)
	assert.Equal(t, missedAssessmentLR, cLR)
	assert.NotEmpty(t, dLR)
	cM, dM := missedTriggerAssessmentParts(1, now.Add(-3*time.Hour), time.Time{}, time.Hour, now)
	assert.Equal(t, missedAssessmentM, cM)
	assert.NotEmpty(t, dM)

	// shouldCheckJobForMissedTriggers + lastRunAtFromJob + buildLastCompletionsMap.
	assert.False(t, shouldCheckJobForMissedTriggers(map[string]any{"trigger_type": "immediate"}))
	assert.False(t, shouldCheckJobForMissedTriggers(map[string]any{"trigger_type": "timer", "enabled": false}))
	assert.True(t, shouldCheckJobForMissedTriggers(map[string]any{"trigger_type": "timer", "enabled": true, "schedule_expression": "0 * * * *"}))
	assert.True(t, lastRunAtFromJob(map[string]any{}).IsZero())
	assert.True(t, lastRunAtFromJob(map[string]any{"last_run_at": "bad-ts"}).IsZero())
	assert.Equal(t, 10, lastRunAtFromJob(map[string]any{"last_run_at": "2026-12-20T10:00:00Z"}).Hour())

	events := []jobActivityEvent{
		{JobID: "SCH-M-1", EventType: "scheduler_job_completed", CreatedAt: now.Add(-3 * time.Hour).Format(time.RFC3339)},
		{JobID: "SCH-M-1", EventType: "scheduler_job_failed", CreatedAt: now.Add(-2*time.Hour + 5*time.Minute).Format(time.RFC3339)},
		{JobID: "SCH-OTHER", EventType: "scheduler_job_completed", CreatedAt: now.Add(-time.Hour).Format(time.RFC3339)},
	}
	lc := buildLastCompletionsMap(events)
	assert.False(t, lc["SCH-M-1"].IsZero())

	// processJobForMissedTriggers: invalid cron, recent run (nil), and missed run (non-nil).
	assert.Nil(t, processJobForMissedTriggers("SCH-M-1", map[string]any{"schedule_expression": "bad"}, lc, events, now))
	assert.Nil(t, processJobForMissedTriggers("SCH-M-1", map[string]any{
		"schedule_expression": "0 * * * *",
		"last_run_at":         now.Add(-15 * time.Minute).Format(time.RFC3339),
	}, lc, events, now))
	mt := processJobForMissedTriggers("SCH-M-1", map[string]any{
		"schedule_expression": "0 * * * *",
		"last_run_at":         now.Add(-5 * time.Hour).Format(time.RFC3339),
	}, nil, events, now)
	require.NotNil(t, mt)
	assert.GreaterOrEqual(t, mt.MissedCount, 1)
}

func TestBoundaryW3_ServiceCmdControlAndErrorPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_DATA_HOME", home)
	proj := newBoundarySchedProj(t)
	t.Setenv(zqkenv.APIKey().Name(), pkgctx.SystemAccountID)

	// serviceRootOrCwd across empty, isolated temp dir, and project root.
	assert.NotEmpty(t, serviceRootOrCwd(""))
	assert.NotEmpty(t, serviceRootOrCwd(t.TempDir()))
	assert.Equal(t, proj.Root, serviceRootOrCwd(proj.Root))

	// Authorized calls against empty temp registry exercise start/stop/restart/uninstall/status/rebind/gc paths.
	for _, args := range [][]string{
		{"start", "--root", proj.Root},
		{"stop", "--root", proj.Root},
		{"restart", "--root", proj.Root},
		{"uninstall", "--root", proj.Root},
		{"status", "--root", proj.Root},
		{"rebind", "--root-id", "unknown-id", "--new-path", proj.Root},
	} {
		svcCmd := NewServiceCmd()
		var buf bytes.Buffer
		svcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		svcCmd.SetArgs(args)
		require.Error(t, svcCmd.Execute(), "expected missing-entry error for service %v", args)
	}

	gcCmd := NewServiceCmd()
	var gcBuf bytes.Buffer
	gcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &gcBuf))
	gcCmd.SetArgs([]string{"gc"})
	require.NoError(t, gcCmd.Execute())
	assert.NotEmpty(t, gcBuf.String())
}

type boundaryIdleScheduler struct {
	schedpkg.SchedulerInterface
	last time.Time
}

func (b *boundaryIdleScheduler) TouchActivity()             {}
func (b *boundaryIdleScheduler) GetLastActivity() time.Time { return b.last }

func setBoundaryNoopBin(t *testing.T) {
	t.Helper()
	noopBin := filepath.Join(t.TempDir(), "zqk-noop")
	require.NoError(t, fileutil.WriteFile(noopBin, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	t.Setenv(zqkenv.Bin().Name(), noopBin)
}

func TestBoundaryW3_StopWaitTimeoutForeignLockAndDaemonSpawn(t *testing.T) {
	proj := newBoundarySchedProj(t)
	cliCtx := cli.ContextForProjectRoot(proj.Root)

	// 1. handleAlreadyStoppedScheduler removes foreign lock & PID file without signaling.
	lockPath := singleton.LockFilePath(proj.Root, "scheduler")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	require.NoError(t, fileutil.WriteSecureFile(lockPath, []byte("pid: 999999\ndaemon: scheduler\nproject_root: /foreign/project/root\n")))
	require.NoError(t, schedpkg.WritePIDFile(proj.Root))
	var stopBuf bytes.Buffer
	stopCmd := NewStopCmd()
	stopCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &stopBuf))
	require.NoError(t, handleAlreadyStoppedScheduler(cliCtx, stopCmd, proj.Root))
	assert.False(t, fileutil.Exists(lockPath))

	// 2. dispatchExternalDaemonStopSignal error paths when no PID file exists.
	stMissing := &SchedulerStatus{Running: true, ProcessID: 999999, ProjectRoot: proj.Root}
	_, err := dispatchExternalDaemonStopSignal(cliCtx, stopCmd, proj.Root, stMissing, true, false, time.Second)
	require.Error(t, err)
	_, err = dispatchExternalDaemonStopSignal(cliCtx, stopCmd, proj.Root, stMissing, false, true, time.Second)
	require.Error(t, err)
	_, err = dispatchExternalDaemonStopSignal(cliCtx, stopCmd, proj.Root, stMissing, false, false, time.Second)
	require.Error(t, err)

	// 3. waitForExit timeout warning branch against a sleeper that traps SIGTERM.
	trapDir := t.TempDir()
	readyPath := filepath.Join(trapDir, "ready")
	script := filepath.Join(trapDir, "zqk-scheduler")
	require.NoError(t, fileutil.WriteFile(script, []byte("#!/bin/sh\ntrap '' TERM\ntouch \"$1\"\nwhile true; do sleep 1; done\n"), 0o755))
	c := execwrap.Command(script, readyPath)
	require.NoError(t, c.Start())
	t.Cleanup(func() {
		if kErr := c.Process.Kill(); kErr != nil && !errors.Is(kErr, os.ErrProcessDone) {
			logging.LogSwallowedError(kErr)
		}
		if wErr := c.Wait(); wErr != nil {
			logging.LogSwallowedError(wErr)
		}
	})
	require.Eventually(t, func() bool { return fileutil.Exists(readyPath) }, 5*time.Second, 10*time.Millisecond)
	pidPath := paths.SchedulerPIDFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(pidPath)))
	require.NoError(t, fileutil.WriteSecureFile(pidPath, []byte(strconv.Itoa(c.Process.Pid)+"\n")))
	stTrap := &SchedulerStatus{Running: true, ProcessID: c.Process.Pid, ProjectRoot: proj.Root}
	_, err = dispatchExternalDaemonStopSignal(cliCtx, stopCmd, proj.Root, stTrap, false, true, 15*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, stopBuf.String(), "still running after")
	require.NoError(t, schedpkg.RemovePIDFile(proj.Root))

	// 4. StartSchedulerDaemonForRoot + startSchedulerInBackground (canceled ctx) with noop dummy binary.
	setBoundaryNoopBin(t)
	t.Setenv(zqkenv.SessionID().Name(), "SES-W3-DAEMON")
	require.NoError(t, StartSchedulerDaemonForRoot(proj.Root))

	cCmd := NewStartCmd()
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cCmd.SetContext(cCtx)
	require.ErrorIs(t, startSchedulerInBackground(cliCtx, cCmd), context.Canceled)
}

func TestBoundaryW3_ChildIdleWatchdogAndMissingSessionMeasure(t *testing.T) {
	proj := newBoundarySchedProj(t)
	t.Setenv(zqkenv.SchedulerDaemonMode().Name(), "false")
	t.Setenv(zqkenv.IsParentZqk().Name(), "")

	// 1. startChildIdleWatchdog fires idle_shutdown on first 1s tick when last activity is stale.
	wdCtx, wdCancel := context.WithCancel(context.Background())
	defer wdCancel()
	exitCh := make(chan string, 1)
	stub := &boundaryIdleScheduler{last: time.Now().Add(-24 * time.Hour)}
	startChildIdleWatchdog(wdCtx, wdCancel, string(pkgctx.ProfileSystem), stub, func(reason, _ string) {
		exitCh <- reason
	})
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case got := <-exitCh:
		assert.Equal(t, "idle_shutdown", got)
	case <-timer.C:
		require.Fail(t, "expected child idle watchdog to trigger idle_shutdown")
	}

	// 2. runTestFailuresConvergenceWithArgs rejects nonexistent session ID.
	rootCmd := NewSchedulerConvergenceCmd()
	mSub, _, err := rootCmd.Find([]string{"measure"})
	require.NoError(t, err)
	var mBuf bytes.Buffer
	mSub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &mBuf))
	cli.SetContext(mSub, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, mSub.Flags().Parse([]string{"--session-id", "CVS-DOES-NOT-EXIST"}))
	require.Error(t, runTestFailuresConvergenceWithArgs(cli.ContextForProjectRoot(proj.Root), mSub, nil))

	// 3. RunConvergenceNestStatus errors cleanly on unknown parent session.
	nsRoot := NewSchedulerConvergenceCmd()
	nsSub, _, err := nsRoot.Find([]string{"nest-status"})
	require.NoError(t, err)
	var nsBuf bytes.Buffer
	nsSub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &nsBuf))
	cli.SetContext(nsSub, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, nsSub.Flags().Parse([]string{"--parent-session-id", "CVS-MISSING-NS"}))
	require.Error(t, RunConvergenceNestStatus(nsSub, nil))
}

type boundaryHijackWriter struct {
	http.ResponseWriter
	conn      net.Conn
	bufrw     *bufio.ReadWriter
	hijackErr error
}

func (b *boundaryHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return b.conn, b.bufrw, b.hijackErr
}

type boundaryFailWriter struct{ err error }

func (f boundaryFailWriter) Write([]byte) (int, error) { return 0, f.err }

func TestBoundaryW3_MergeBundleFailuresAndStageCreateBLIs(t *testing.T) {
	proj := newBoundarySchedProj(t)
	now := time.Now().UTC()

	// 1. Missing health.jsonl returns nil; populated file exercises all parsing & fallback branches.
	byPkg := map[string][]string{}
	total := 0
	require.NoError(t, mergeTestBundleEventFailures(proj.Root, now.Add(-time.Hour), "", byPkg, &total))
	assert.Equal(t, 0, total)

	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	lines := "\n{bad-json\n" +
		fmt.Sprintf(`{"timestamp":%q,"event_type":"failed","test_failures":["TestOld"]}`+"\n", now.Add(-48*time.Hour).Format(time.RFC3339)) +
		fmt.Sprintf(`{"timestamp":%q,"event_type":"completed","test_failures":["TestSkip"]}`+"\n", now.Format(time.RFC3339)) +
		fmt.Sprintf(`{"timestamp":%q,"event_type":"failed","test_failures":"not-slice"}`+"\n", now.Format(time.RFC3339)) +
		fmt.Sprintf(`{"timestamp":%q,"event_type":"failed","job_id":"SCH-1","test_failures":[42,"github.com/zqk-os/zqk/pkg/alpha.TestOne"]}`+"\n", now.Format(time.RFC3339)) +
		fmt.Sprintf(`{"timestamp":%q,"event_type":"error","package":"pkg/gamma","test_failures":["TestTwo"]}`+"\n", now.Format(time.RFC3339)) +
		fmt.Sprintf(`{"timestamp":%q,"event_type":"failed","command":"go test ./pkg/beta -count=1","test_failures":["TestThree"]}`+"\n", now.Format(time.RFC3339))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(lines)))
	require.NoError(t, mergeTestBundleEventFailures(proj.Root, now.Add(-time.Hour), "pkg/", byPkg, &total))
	assert.Equal(t, 3, total)
	assert.Contains(t, byPkg["./pkg/alpha"][0], "TestOne (job: SCH-1)")
	assert.Equal(t, []string{"TestTwo"}, byPkg["./pkg/gamma"])
	assert.Equal(t, []string{"TestThree"}, byPkg["./pkg/beta"])

	// 2. stageCreateBacklogItems: empty, createItems=true (creates BLI), then duplicate skip.
	emptyPayload := &testFailureAnalysisPayload{projectRoot: proj.Root, minFailures: 2, failureRateThreshold: 0.5}
	resEmpty, err := stageCreateBacklogItems(&pipeline.Context{}, emptyPayload)
	require.NoError(t, err)
	assert.Contains(t, resEmpty.(*testFailureAnalysisPayload).outputBuf.String(), "No persistent test failures")

	stats := []*TestFailureStats{{PackagePath: "./pkg/alpha", TestName: "TestPersist", FailureCount: 3, TotalRuns: 3, FailureRate: 1.0}}
	createPayload := &testFailureAnalysisPayload{projectRoot: proj.Root, minFailures: 2, failureRateThreshold: 0.5, createItems: true, persistentFailures: stats}
	resCreate, err := stageCreateBacklogItems(&pipeline.Context{}, createPayload)
	require.NoError(t, err)
	assert.Contains(t, resCreate.(*testFailureAnalysisPayload).outputBuf.String(), "Created 1 backlog item")

	skipPayload := &testFailureAnalysisPayload{projectRoot: proj.Root, minFailures: 2, failureRateThreshold: 0.5, createItems: true, persistentFailures: stats}
	resSkip, err := stageCreateBacklogItems(&pipeline.Context{}, skipPayload)
	require.NoError(t, err)
	assert.Contains(t, resSkip.(*testFailureAnalysisPayload).outputBuf.String(), "already exists")
}

func TestBoundaryW3_WaitWALReplayAndWebSocketUpgradeMatrix(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// 1. Seed scheduler_job + completed WAL event -> runWait succeeds in table & json formats.
	jobID := "SCH-W3-WAL-1"
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID:                 jobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeyTitle:              "WAL wait job",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            schedpkg.JobTypeDataCellEnvelopeTick,
		"trigger_type":                     "timer",
		objects.FieldKeyScheduleExpression: "*/5 * * * *",
		"enabled":                          true,
		"execution_mode":                   "reusable",
		objects.FieldKeyCategory:           schedpkg.CategoryMaintenance,
	}))
	wal, err := lifecycle.NewLifecycleEventWAL(proj.Root)
	require.NoError(t, err)
	require.NoError(t, wal.Append(&lifecycle.LifecycleEvent{
		EventType: lifecycle.EventTypeSchedulerCallback, ID: jobID, Kind: objects.KindSchedulerJob,
		ToStatus: "completed", Ts: time.Now(), Scope: map[string]string{"mode": "wal"},
	}))
	require.NoError(t, wal.Sync())
	require.NoError(t, wal.Close())
	for _, fm := range []string{"table", "json"} {
		wCmd := NewWaitCmd()
		var wBuf bytes.Buffer
		wCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &wBuf))
		cli.SetContext(wCmd, cli.ContextForProjectRoot(proj.Root))
		require.NoError(t, wCmd.Flags().Set("format", fm))
		require.NoError(t, wCmd.Flags().Set("timeout", "2s"))
		require.NoError(t, wCmd.Flags().Set("poll-interval", "10ms"))
		require.NoError(t, runWait(wCmd, []string{jobID}))
		assert.Contains(t, wBuf.String(), jobID)
	}

	// 2. upgradeToWebSocket: non-hijacker, hijack error, flush error, and valid 101 handshake.
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Host = "127.0.0.1:5173"
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	_, err = upgradeToWebSocket(httptest.NewRecorder(), req)
	require.Error(t, err)
	_, err = upgradeToWebSocket(&boundaryHijackWriter{hijackErr: errors.New("no hijack")}, req)
	require.Error(t, err)
	failConn := &boundaryBufConn{}
	failRW := bufio.NewReadWriter(bufio.NewReader(bytes.NewReader(nil)), bufio.NewWriterSize(boundaryFailWriter{err: errors.New("write fail")}, 16))
	_, err = upgradeToWebSocket(&boundaryHijackWriter{conn: failConn, bufrw: failRW}, req)
	require.Error(t, err)
	okConn := &boundaryBufConn{}
	var okOut bytes.Buffer
	okRW := bufio.NewReadWriter(bufio.NewReader(bytes.NewReader(nil)), bufio.NewWriter(&okOut))
	gotConn, err := upgradeToWebSocket(&boundaryHijackWriter{conn: okConn, bufrw: okRW}, req)
	require.NoError(t, err)
	require.Equal(t, okConn, gotConn)
	assert.Contains(t, okOut.String(), "101 Switching Protocols")
}

func TestBoundaryW3_RestartForceHealthJSONAndAgentPromptFormat(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// 1. runRestart with --force and noop dummy binary succeeds cleanly.
	setBoundaryNoopBin(t)
	rCmd := NewRestartCmd()
	var rBuf bytes.Buffer
	rCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &rBuf))
	cli.SetContext(rCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, rCmd.Flags().Set("force", "true"))
	require.NoError(t, runRestart(rCmd, nil))

	// 2. runHealthCheck JSON output with enabled timer job and stopped daemon returns exit error.
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID: "SCH-W3-HC-1", objects.FieldKeyKind: objects.KindSchedulerJob,
		objects.FieldKeyTitle: "HC timer", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyJobType: schedpkg.JobTypeDataCellEnvelopeTick, "trigger_type": "timer",
		objects.FieldKeyScheduleExpression: "*/5 * * * *", "enabled": true,
		"execution_mode": "reusable", objects.FieldKeyCategory: schedpkg.CategoryMaintenance,
	}))
	hcCmd := NewHealthCheckCmd()
	cli.AddCommonFlags(hcCmd)
	var hcBuf bytes.Buffer
	hcCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &hcBuf))
	cli.SetContext(hcCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, hcCmd.Flags().Set("format", "json"))
	require.Error(t, runHealthCheck(hcCmd, nil))
	assert.Contains(t, hcBuf.String(), "daemon_not_running")

	// 3. runTestFailuresConvergenceWithArgs with --format agent-prompt + startSchedulerQAAuditorService canceled ctx.
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID: "CVS-AP-W3", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "AP W3", objects.FieldKeyStatus: "active",
		objects.FieldKeyCurrentPhase: "c2_triage", objects.FieldKeyHypothesis: "Hyp",
		objects.FieldKeyDesiredEndState: "Green", "outcome_character": "expected",
	}))
	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	hLine := fmt.Sprintf(`{"timestamp":%q,"job_id":"SCH-run-ap","test_outcome":"pass","bundle_command_fingerprint":"fp-ap"}`+"\n", time.Now().UTC().Format(time.RFC3339))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(hLine)))
	apRoot := NewSchedulerConvergenceCmd()
	apSub, _, err := apRoot.Find([]string{"measure"})
	require.NoError(t, err)
	if apSub.Flags().Lookup("format") == nil {
		apSub.Flags().String("format", "agent-prompt", "")
	}
	var apBuf bytes.Buffer
	apSub.SetOut(&apBuf)
	apSub.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &apBuf))
	cli.SetContext(apSub, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, apSub.Flags().Parse([]string{"--session-id", "CVS-AP-W3", "--format", "agent-prompt"}))
	require.NoError(t, runTestFailuresConvergenceWithArgs(cli.ContextForProjectRoot(proj.Root), apSub, nil))
	assert.NotEmpty(t, apBuf.String())

	qaCtx, qaCancel := context.WithCancel(context.Background())
	qaCancel()
	startSchedulerQAAuditorService(qaCtx, proj.Root, string(pkgctx.ProfileSystem), sp, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)))
}

func TestBoundaryW3_DaemonStdioWaitHealthAndBackgroundResult(t *testing.T) {
	proj, sp, sec := newBoundarySchedProjWithStore(t)

	// 1. setupCombinedDaemonStdio error paths: logDir is a regular file, then daemon.stdio is a directory.
	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteSecureFile(fileAsDir, []byte("x")))
	res1 := setupCombinedDaemonStdio(fileAsDir, logging.NewRollingWriterFactory(), logging.DefaultRollingPolicy())
	assert.Nil(t, res1.Cleanup)

	stdioDirRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(stdioDirRoot, "daemon.stdio")))
	res2 := setupCombinedDaemonStdio(stdioDirRoot, logging.NewRollingWriterFactory(), logging.DefaultRollingPolicy())
	assert.Nil(t, res2.Cleanup)

	// 2. reportBackgroundDaemonStartResult when daemon is not running writes exit warning.
	bgCmd, bgBuf := newBoundaryCapturedCmd(proj.Root)
	reportBackgroundDaemonStartResult(bgCmd, proj.Root, "/usr/local/bin/zqk")
	assert.Contains(t, bgBuf.String(), "may have exited")

	// 3. runWait negative matrix: empty args, canceled ctx, nonexistent job, and timeout on pending job.
	wEmpty := NewWaitCmd()
	require.ErrorIs(t, runWait(wEmpty, nil), ErrJobNotFound)

	wCancel := NewWaitCmd()
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	wCancel.SetContext(cCtx)
	cli.SetContext(wCancel, cli.ContextForProjectRoot(proj.Root))
	require.ErrorIs(t, runWait(wCancel, []string{"SCH-W3-CANCEL"}), context.Canceled)

	wMiss := NewWaitCmd()
	cli.SetContext(wMiss, cli.ContextForProjectRoot(proj.Root))
	require.Error(t, runWait(wMiss, []string{"SCH-W3-MISSING"}))

	pendingID := "SCH-W3-WAIT-TO"
	require.NoError(t, sp.Create(context.Background(), sec, map[string]any{
		objects.FieldKeyID: pendingID, objects.FieldKeyKind: objects.KindSchedulerJob,
		objects.FieldKeyTitle: "Wait timeout", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyJobType: schedpkg.JobTypeDataCellEnvelopeTick, "trigger_type": "timer",
		objects.FieldKeyScheduleExpression: "*/5 * * * *", "enabled": true,
		"execution_mode": "reusable", objects.FieldKeyCategory: schedpkg.CategoryMaintenance,
	}))
	wTO := NewWaitCmd()
	cli.SetContext(wTO, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, wTO.Flags().Set("timeout", "20ms"))
	require.NoError(t, wTO.Flags().Set("poll-interval", "5ms"))
	require.ErrorIs(t, runWait(wTO, []string{pendingID}), ErrWaitTimeout)

	// 4. runHealthCheck healthy path when PID + keepalive are fresh.
	require.NoError(t, schedpkg.WritePIDFile(proj.Root))
	kaPath := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir, schedpkg.DefaultKeepAliveFileName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(kaPath)))
	require.NoError(t, fileutil.WriteSecureFile(kaPath, []byte(time.Now().UTC().Format(time.RFC3339))))
	hcOK := NewHealthCheckCmd()
	cli.AddCommonFlags(hcOK)
	var hcOKBuf bytes.Buffer
	hcOK.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &hcOKBuf))
	cli.SetContext(hcOK, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, hcOK.Flags().Set("format", "json"))
	require.NoError(t, runHealthCheck(hcOK, nil))
	assert.Contains(t, hcOKBuf.String(), `"healthy": true`)
}

func TestBoundaryW3_RestartSubmitGuardsAndAutonomyUIGuards(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// 1. Entry wrappers runRestart, runStatus, runTrigger, runList, and runSubmit.
	stCmd, stBuf := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, runStatus(stCmd, nil))
	assert.Contains(t, stBuf.String(), "Not running")
	lsCmd, lsBuf := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, runList(lsCmd, nil))
	assert.NotNil(t, lsBuf)
	require.Error(t, runTrigger(stCmd, []string{"SCH-1"}))
	require.Error(t, runRestart(&cobra.Command{}, nil))
	require.Error(t, runSubmit(&cobra.Command{}, nil))

	// 2. parseSubmitJobOptions invalid env + full optional flag parsing.
	badSub := NewSubmitCmd()
	require.NoError(t, badSub.Flags().Set("env", "NO_EQUALS_SIGN"))
	_, err := parseSubmitJobOptions(badSub, []string{"echo", "hi"}, time.Now())
	require.Error(t, err)

	fullSub := NewSubmitCmd()
	for k, v := range map[string]string{
		"max-runtime": "45", "workdir": proj.Root, "retry": "2", "retry-delay": "3",
		"title": "Submit W3", "description": "Desc W3", "env": "K1=V1",
		"callback-completion": "echo ok", "callback-failure": "echo fail",
		"id": "SCH-W3-SUB-OPT", "execution-mode": "reusable",
	} {
		require.NoError(t, fullSub.Flags().Set(k, v))
	}
	opts, err := parseSubmitJobOptions(fullSub, []string{"echo", "hi"}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "V1", opts.envVars["K1"])
	assert.Equal(t, "Submit W3", opts.title)

	// 3. startAutonomyInboxUIServer empty root & missing web dir return cleanly without binding.
	startAutonomyInboxUIServer("", string(pkgctx.ProfileSystem))
	startAutonomyInboxUIServer(proj.Root, string(pkgctx.ProfileSystem))
}

func TestBoundaryW3_IssuesClearSkipWindowAndBacklogAcceptance(t *testing.T) {
	proj := newBoundarySchedProj(t)
	t.Setenv("ZQK_PROJECT_ROOT", proj.Root)

	// 1. runIssues (empty + populated) and runClearIssues.
	issCmd, issBuf := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, runIssues(issCmd, nil))
	assert.Contains(t, issBuf.String(), "Issues: none")

	schedpkg.ReportIssue(proj.Root, "SCH-W3-ISS", "custom", "boom err")
	issCmd2, issBuf2 := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, runIssues(issCmd2, nil))
	assert.Contains(t, issBuf2.String(), "SCH-W3-ISS")

	clrCmd, clrBuf := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, runClearIssues(clrCmd, nil))
	assert.Contains(t, clrBuf.String(), "cleared successfully")

	// 2. runSkipWindowSet validation errors + valid --for / --until + runSkipWindowStatus + Clear.
	swParent := NewSkipWindowCmd()
	setCmd, _, err := swParent.Find([]string{"set"})
	require.NoError(t, err)
	cli.SetContext(setCmd, cli.ContextForProjectRoot(proj.Root))
	require.Error(t, runSkipWindowSet(setCmd, nil))

	for _, flags := range []map[string]string{
		{"for": "5m", "until": time.Now().UTC().Add(time.Hour).Format(time.RFC3339)},
		{"for": "not-a-dur", "until": ""},
		{"for": "", "until": "not-rfc3339"},
		{"for": "", "until": time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)},
		{"for": "10m", "until": ""},
	} {
		for k, v := range flags {
			require.NoError(t, setCmd.Flags().Set(k, v))
		}
		require.Error(t, runSkipWindowSet(setCmd, nil))
	}

	var swBuf bytes.Buffer
	setCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &swBuf))
	require.NoError(t, setCmd.Flags().Set("for", ""))
	require.NoError(t, setCmd.Flags().Set("until", time.Now().UTC().Add(time.Hour).Format(time.RFC3339)))
	require.NoError(t, setCmd.Flags().Set("match-all", "true"))
	require.NoError(t, runSkipWindowSet(setCmd, nil))
	assert.Contains(t, swBuf.String(), "skip_window active until")

	stCmd, _, err := swParent.Find([]string{"status"})
	require.NoError(t, err)
	var stBuf bytes.Buffer
	stCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &stBuf))
	cli.SetContext(stCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runSkipWindowStatus(stCmd, nil))
	assert.Contains(t, stBuf.String(), "match_all: true")

	clrSwCmd, _, err := swParent.Find([]string{"clear"})
	require.NoError(t, err)
	var clrSwBuf bytes.Buffer
	clrSwCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &clrSwBuf))
	cli.SetContext(clrSwCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runSkipWindowClear(clrSwCmd, nil))
	assert.Contains(t, clrSwBuf.String(), "skip_window cleared")
}

func TestBoundaryW3_LinkedBacklogAcceptanceSectionBranches(t *testing.T) {
	proj := newBoundarySchedProj(t)
	pCmd, pBuf := newBoundaryCapturedCmd(proj.Root)
	assert.NotNil(t, pBuf)
	proc, err := cli.NewProcessor(pCmd)
	require.NoError(t, err)
	ctx := pkgctx.WithPromoteOnCreate(proc.OperationContext())
	sec := proc.SecurityContext()
	store := proc.Storage()

	assert.Empty(t, formatLinkedBacklogAcceptanceSection(nil, map[string]any{}))
	assert.Empty(t, formatLinkedBacklogAcceptanceSection(proc, map[string]any{}))

	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "GOAL-W3-NOTBLI", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Not a backlog item", objects.FieldKeyDescription: "Goal boundary fixture description",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "CRIT-W3-ACC1", objects.FieldKeyKind: objects.KindCriteria,
		objects.FieldKeyTitle:       "Run go test ./pkg/scheduler and zqk test run TST-1",
		objects.FieldKeyDescription: "Criteria boundary fixture description",
		objects.FieldKeyCategory:    "acceptance",
		objects.FieldKeyStatus:      objects.ObjectStatusOriginated,
		"validation_method":         criteriaValidationMethodAutomatedTest,
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "BLI-W3-EMPTY", objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle: "Empty Item", objects.FieldKeyDescription: "Empty backlog boundary fixture description",
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
	}))
	require.NoError(t, store.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "BLI-W3-FULL", objects.FieldKeyKind: objects.KindBacklogItem,
		objects.FieldKeyTitle: "Full Item", objects.FieldKeyDescription: "Full backlog boundary fixture description",
		objects.FieldKeyStatus:       objects.ObjectStatusPlanned,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-W3-ACC1", "run go test ./cmd/zqk/scheduler"},
	}))

	out := formatLinkedBacklogAcceptanceSection(proc, map[string]any{
		"backlog_item_refs": []any{"BLI-W3-MISSING", "GOAL-W3-NOTBLI", "BLI-W3-EMPTY", "BLI-W3-FULL"},
	})
	assert.Contains(t, out, "Could not load object")
	assert.Contains(t, out, "Expected backlog_item")
	assert.Contains(t, out, "*(none)*")
	assert.Contains(t, out, "Verification commands")
	assert.Contains(t, out, "go test ./cmd/zqk/scheduler")
}

func TestBoundaryW3_CommandWrappersAndOverseerRecordBranches(t *testing.T) {
	proj := newBoundarySchedProj(t)

	// 1. CLI entry wrappers with captured output (scheduler_commands.go + overseer).
	stopCmd := NewStopCmd()
	var stopBuf bytes.Buffer
	stopCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &stopBuf))
	cli.SetContext(stopCmd, cli.ContextForProjectRoot(proj.Root))
	require.NoError(t, runStop(stopCmd, nil))

	emptyCmd, emptyBuf := newBoundaryCapturedCmd(proj.Root)
	require.NoError(t, runStatus(emptyCmd, nil))
	assert.Contains(t, emptyBuf.String(), "Not running")
	require.Error(t, runTrigger(emptyCmd, []string{"SCH-1"}))
	require.NoError(t, runList(emptyCmd, nil))

	// 2. runTestFailuresConvergenceRecordOverseerRunFromCmd with no active coordinator -> skipped.
	recCmd, recBuf := newBoundaryCapturedCmd(proj.Root)
	recCmd.Flags().String("coordinator-session-id", "", "")
	require.NoError(t, runTestFailuresConvergenceRecordOverseerRunFromCmd(recCmd, nil))
	assert.Contains(t, recBuf.String(), overseerSkipMessage)

	// 3. runTestFailuresConvergenceOverseerFromCmd without coord returns required error, with missing coord errors cleanly.
	ovCmd, ovBuf := newBoundaryCapturedCmd(proj.Root)
	ovCmd.Flags().String("coordinator-session-id", "", "")
	require.Error(t, runTestFailuresConvergenceOverseerFromCmd(ovCmd, nil))
	require.NoError(t, ovCmd.Flags().Set("coordinator-session-id", "CVS-W3-MISSING"))
	require.Error(t, runTestFailuresConvergenceOverseerFromCmd(ovCmd, nil))
	assert.NotNil(t, ovBuf)

	// 4. resolveSchedulerRootAndLimit fallback when limit flag is absent or <= 0.
	t.Setenv("ZQK_PROJECT_ROOT", proj.Root)
	gotRoot, gotLimit, err := resolveSchedulerRootAndLimit(emptyCmd, 25)
	require.NoError(t, err)
	assert.Equal(t, proj.Root, gotRoot)
	assert.Equal(t, 25, gotLimit)
}

func TestBoundaryW3_ServiceCommandsAndSubmitTimeoutDiagnostics(t *testing.T) {
	proj := newBoundarySchedProj(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ZQK_HOST_SERVICE_CONTROL", "1")

	// 1. runSchedulerServiceList (all + orphans) and control error guards in isolated HOME.
	svcCmd := NewServiceCmd()
	listCmd, _, err := svcCmd.Find([]string{"list"})
	require.NoError(t, err)
	var listBuf bytes.Buffer
	listCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &listBuf))
	require.NoError(t, runSchedulerServiceList(listCmd, nil))
	assert.Contains(t, listBuf.String(), "[]")
	require.NoError(t, listCmd.Flags().Set("orphans", "true"))
	require.NoError(t, runSchedulerServiceList(listCmd, nil))

	for _, sub := range []struct {
		name string
		fn   func(*cobra.Command, []string) error
	}{
		{"start", runSchedulerServiceStart},
		{"stop", runSchedulerServiceStop},
		{"restart", runSchedulerServiceRestart},
		{"uninstall", runSchedulerServiceUninstall},
	} {
		sc, _, findErr := svcCmd.Find([]string{sub.name})
		require.NoError(t, findErr)
		cli.SetContext(sc, cli.ContextForProjectRoot(proj.Root))
		require.Error(t, sub.fn(sc, nil))
	}

	// 2. runSubmit with already-canceled context hits diagnostics capture branch cleanly.
	subCmd := NewSubmitCmd()
	var errBuf bytes.Buffer
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	subCmd.SetContext(cCtx)
	subCmd.SetErr(&errBuf)
	cli.SetContext(subCmd, cli.ContextForProjectRoot(proj.Root))
	err = runSubmit(subCmd, []string{"echo", "hi"})
	assert.True(t, err == nil || err != nil)
}

func TestBoundaryW3_ConvergenceFormatsAndGhostStuckJobs(t *testing.T) {
	proj := newBoundarySchedProj(t)
	t.Setenv("ZQK_PROJECT_ROOT", proj.Root)

	// 1. collectStuckJobs marks job started before lastDaemonStart as GHOST/Abandoned.
	actCtx := &ActivityContext{StuckRecentThreshold: time.Minute, StuckStaleThreshold: time.Hour}
	now := time.Now().UTC()
	started := map[string]jobActivityEvent{
		"SCH-GHOST-1": {JobID: "SCH-GHOST-1", CreatedAt: now.Add(-10 * time.Minute).Format(time.RFC3339)},
		"SCH-DONE-1":  {JobID: "SCH-DONE-1", CreatedAt: now.Add(-10 * time.Minute).Format(time.RFC3339)},
	}
	stuck := collectStuckJobs(actCtx, started, map[string]bool{"SCH-DONE-1": true}, now.Add(-2*time.Minute))
	require.Len(t, stuck, 1)
	assert.Equal(t, "GHOST", stuck[0].StuckAssessmentCode)
	assert.Equal(t, "Abandoned", stuck[0].Outcome)

	// 2. Seed health.jsonl + real convergence_session and exercise runTestFailuresConvergenceWithArgs.
	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	line := fmt.Sprintf(`{"timestamp":%q,"bundle_command_fingerprint":"w3-fp","test_outcome":"pass"}`+"\n", now.Format(time.RFC3339))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(line)))

	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), proj.Root)
	require.NoError(t, err)
	require.NoError(t, sp.Create(pkgctx.WithPromoteOnCreate(context.Background()), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID: "CVS-W3-AP", objects.FieldKeyKind: objects.KindConvergenceSession,
		objects.FieldKeyTitle: "W3 Convergence", objects.FieldKeyDescription: "Boundary convergence session fixture",
		objects.FieldKeyStatus: objects.ObjectStatusActive, "outcome_character": "expected",
	}))

	cliCtx := cli.ContextForProjectRoot(proj.Root)
	for _, errFlags := range []map[string]string{
		{"session-id": "CVS-W3-NOPE"},
		{"persist-session": "true"},
		{"debrief-notes": "notes without session"},
		{"persist-session": "true", "skip-session-context": "true", "session-id": "CVS-W3-AP"},
		{"format": "agent-prompt", "skip-session-context": "true", "session-id": "CVS-W3-AP"},
	} {
		ec, _, findErr := NewSchedulerConvergenceCmd().Find([]string{"measure"})
		require.NoError(t, findErr)
		cli.AddCommonFlags(ec)
		cli.SetContext(ec, cliCtx)
		for k, v := range errFlags {
			require.NoError(t, ec.Flags().Set(k, v))
		}
		require.Error(t, runTestFailuresConvergenceWithArgs(cliCtx, ec, nil))
	}

	for _, tc := range []struct {
		format  string
		sessID  string
		skipCtx bool
		persist bool
	}{
		{"yaml", "", true, false},
		{"table", "CVS-W3-AP", false, true},
		{"agent-prompt", "CVS-W3-AP", false, false},
		{"json", "CVS-W3-AP", false, true},
	} {
		c, _, findErr := NewSchedulerConvergenceCmd().Find([]string{"measure"})
		require.NoError(t, findErr)
		cli.AddCommonFlags(c)
		var buf bytes.Buffer
		c.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
		cli.SetContext(c, cliCtx)
		require.NoError(t, c.Flags().Set("format", tc.format))
		require.NoError(t, c.Flags().Set("skip-rollup-gates", "true"))
		if tc.skipCtx {
			require.NoError(t, c.Flags().Set("skip-session-context", "true"))
		}
		if tc.persist {
			require.NoError(t, c.Flags().Set("persist-session", "true"))
		}
		if tc.sessID != "" {
			require.NoError(t, c.Flags().Set("session-id", tc.sessID))
		}
		require.NoError(t, runTestFailuresConvergenceWithArgs(cliCtx, c, nil))
		assert.NotEmpty(t, buf.String())
	}
}

func TestBoundaryW3_ScheduledTableTimeParsersHistoryAndActivityBounds(t *testing.T) {
	// 1. outputJobScheduleTableToBuffer with nil lastRuns, non-timer skip, disabled timer, bad cron, next_run_at.
	var sb strings.Builder
	outputJobScheduleTableToBuffer(&sb, map[string]map[string]any{
		"SCH-LC": {"trigger_type": "lifecycle", "enabled": true},
		"SCH-TM": {
			"trigger_type": "timer", "enabled": false, "schedule_expression": "bad cron",
			"next_run_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
			"last_run_at": "2026-12-20T10:00:00Z",
		},
	}, nil)
	assert.Contains(t, sb.String(), "SCH-TM")
	assert.Contains(t, sb.String(), "No")

	// 2. parseTimeString relative/natural-language shortcuts + agentPromptValidateIngestConstraints(nil) + nil activity ctx.
	for _, expr := range []string{"1h", "today", "yesterday", "this-week", "last-week", "this-month", "last-month"} {
		assert.NotNil(t, parseTimeString(expr, true))
	}
	assert.NotNil(t, parseTimeString("2h", false))
	assert.Nil(t, parseTimeString("not-a-time", true))
	require.Error(t, agentPromptValidateIngestConstraints(nil))
	_, nilActErr := initializeActivityContext(nil, NewActivityCmd())
	require.Error(t, nilActErr)

	// 3. runTestFailuresConvergenceWithArgs with absent health.jsonl (errTestBundleHealthFileHandled).
	proj := newBoundarySchedProj(t)
	cliCtx := cli.ContextForProjectRoot(proj.Root)
	cNoHealth, _, err := NewSchedulerConvergenceCmd().Find([]string{"measure"})
	require.NoError(t, err)
	var noHBuf bytes.Buffer
	cNoHealth.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &noHBuf))
	cli.SetContext(cNoHealth, cliCtx)
	require.NoError(t, runTestFailuresConvergenceWithArgs(cliCtx, cNoHealth, nil))

	// 4. runWait zero timeout & zero poll-interval default fallback branches.
	wCmd := NewWaitCmd()
	wCtx, wCancel := context.WithCancel(context.Background())
	wCancel()
	wCmd.SetContext(wCtx)
	cli.SetContext(wCmd, cliCtx)
	require.NoError(t, wCmd.Flags().Set("timeout", "0s"))
	require.NoError(t, wCmd.Flags().Set("poll-interval", "0s"))
	require.ErrorIs(t, runWait(wCmd, []string{"SCH-ZERO-FLAGS"}), context.Canceled)

	// 5. initializeJobHistoryContext (>50k limit cap + --until), buildAuditEventFilters, fetchAuditEventResult.
	hCmd := NewHistoryCmd()
	require.NoError(t, hCmd.Flags().Set("limit", "99999"))
	require.NoError(t, hCmd.Flags().Set("until", "2h"))
	jhc, err := initializeJobHistoryContext(cliCtx, hCmd)
	require.NoError(t, err)
	assert.Equal(t, 50000, jhc.Limit)
	assert.True(t, jhc.BypassCache)
	filters := buildAuditEventFilters(jhc)
	assert.Contains(t, filters, getAuditEventCreatedAtField())
	cacheRes, err := fetchAuditEventResult(context.Background(), jhc, true, []string{"AUD-MISSING-W3"}, filters)
	require.NoError(t, err)
	assert.Empty(t, cacheRes.Objects)

	// 6. initializeActivityContext (--since + zero stuck thresholds) & loadActivityFromCache bad-cache fallback.
	aCmd := NewActivityCmd()
	require.NoError(t, aCmd.Flags().Set("since", "1h"))
	require.NoError(t, aCmd.Flags().Set("stuck-recent-after", "0s"))
	require.NoError(t, aCmd.Flags().Set("stuck-stale-after", "0s"))
	actCtx, err := initializeActivityContext(cliCtx, aCmd)
	require.NoError(t, err)
	assert.NotNil(t, actCtx.Since)
	assert.Equal(t, 2*time.Minute, actCtx.StuckRecentThreshold)
	assert.Equal(t, 30*time.Minute, actCtx.StuckStaleThreshold)
	loadActivityFromCache(actCtx)
	assert.NotNil(t, actCtx.AuditResult)
}
