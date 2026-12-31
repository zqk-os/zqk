package scheduler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingCloser371 struct {
	err error
}

func (f failingCloser371) Close() error {
	return f.err
}

type failingWriter371 struct {
	err error
}

func (f failingWriter371) Write([]byte) (int, error) {
	return 0, f.err
}

type errCreateStorage371 struct {
	storagepkg.ObjectStorageProvider
	createErr error
}

func (e *errCreateStorage371) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if e.createErr != nil {
		return e.createErr
	}
	if e.ObjectStorageProvider == nil {
		return nil
	}
	return e.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

type nilHandlerFactory371 struct{}

func (nilHandlerFactory371) CreateHandler(*ScheduledJob) JobHandler {
	return nil
}

func (nilHandlerFactory371) BindScheduler(SchedulerInterface) {}

func (nilHandlerFactory371) SetValidationScanner(ValidationScanner) {}

func TestPlan371Group06_DirectExecution_TriggerImmediate(t *testing.T) {
	sched, _, teardown := setupTestScheduler(t)
	defer teardown()

	newDirectJob := func(id string) *ScheduledJob {
		return &ScheduledJob{
			ID:          id,
			JobType:     "lifecycle_check",
			TriggerType: "manual",
			Enabled:     true,
		}
	}

	t.Run("nil storage returns error", func(t *testing.T) {
		s := &Scheduler{secCtx: sched.secCtx}
		if err := s.TriggerImmediate(context.Background(), newDirectJob("SCH-371-direct-1")); err == nil || !strings.Contains(err.Error(), "storage provider not available") {
			t.Fatalf("expected storage unavailable error, got %v", err)
		}
	})

	t.Run("storage create error propagates", func(t *testing.T) {
		boom := errors.New("create boom")
		s := &Scheduler{
			storage: &errCreateStorage371{ObjectStorageProvider: sched.storage, createErr: boom},
			secCtx:  sched.secCtx,
		}
		if err := s.TriggerImmediate(context.Background(), newDirectJob("SCH-371-direct-err")); !errors.Is(err, boom) {
			t.Fatalf("expected wrapped create error, got %v", err)
		}
	})

	t.Run("nil handler from factory returns error", func(t *testing.T) {
		s := &Scheduler{
			storage:        &errCreateStorage371{},
			secCtx:         sched.secCtx,
			handlerFactory: nilHandlerFactory371{},
		}
		if err := s.TriggerImmediate(context.Background(), newDirectJob("SCH-371-direct-nil-handler")); err == nil || !strings.Contains(err.Error(), "failed to create handler") {
			t.Fatalf("expected nil handler error, got %v", err)
		}
	})

	t.Run("valid job persists and reaches submitTriggeredJob", func(t *testing.T) {
		origStorage := sched.storage
		sched.storage = &errCreateStorage371{}
		defer func() { sched.storage = origStorage }()
		if err := sched.TriggerImmediate(context.Background(), newDirectJob("SCH-371-direct-ok")); err != nil && !strings.Contains(err.Error(), "triggered pool not started") {
			t.Fatalf("unexpected TriggerImmediate error: %v", err)
		}
	})
}

func TestPlan371Group06_ExitDiagnostics_AppendAndRead(t *testing.T) {
	wave5CloseWithDebugLog(nil, "nil closer")
	wave5CloseWithDebugLog(failingCloser371{err: errors.New("close err")}, "failing closer")
	wave5LogBestEffortErr("no err", nil)
	wave5LogBestEffortErr("with err", errors.New("boom"))

	if err := AppendExitDiagnostic("", ExitDiagnosticRecord{}); err != nil {
		t.Fatalf("empty root append should return nil, got %v", err)
	}
	if rec, err := ReadLastExitDiagnostic(""); err != nil || rec != nil {
		t.Fatalf("empty root read should return (nil, nil), got (%v, %v)", rec, err)
	}

	root := t.TempDir()
	if rec, err := ReadLastExitDiagnostic(root); err != nil || rec != nil {
		t.Fatalf("missing file read should return (nil, nil), got (%v, %v)", rec, err)
	}

	if err := AppendExitDiagnostic(root, ExitDiagnosticRecord{UptimeSeconds: -5.1234}); err != nil {
		t.Fatalf("append default record failed: %v", err)
	}
	got, err := ReadLastExitDiagnostic(root)
	if err != nil || got == nil {
		t.Fatalf("expected valid record, got (%v, %v)", got, err)
	}
	if got.Event != ExitDiagnosticEventName || got.Reason != "shutdown" || got.PID <= 0 || got.UptimeSeconds != 0 {
		t.Fatalf("unexpected defaulted record: %+v", got)
	}

	rec := NewExitDiagnosticRecord("signal", "SIGTERM", time.Now().Add(-2*time.Second))
	if rec.UptimeSeconds <= 0 || rec.Signal != "SIGTERM" {
		t.Fatalf("expected positive uptime and SIGTERM, got %+v", rec)
	}
	futureRec := NewExitDiagnosticRecord("signal", "SIGINT", time.Now().Add(10*time.Second))
	if futureRec.UptimeSeconds != 0 {
		t.Fatalf("expected clamped 0 uptime for future startedAt, got %v", futureRec.UptimeSeconds)
	}
}

func TestPlan371Group06_ExitDiagnostics_ErrorsAndMalformedLines(t *testing.T) {
	root := t.TempDir()
	diagPath := SchedulerDiagnosticsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(diagPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	payload := "\nnot-json\n{\"event\":\"other\"}\n{bad-json\n{\"event\":\"scheduler_exit\",\"ts\":\"2026-01-01T00:00:00Z\",\"reason\":\"\"}\n"
	if err := fileutil.WriteFile(diagPath, []byte(payload), paths.FilePerm644); err != nil {
		t.Fatalf("write malformed file failed: %v", err)
	}
	if rec, err := ReadLastExitDiagnostic(root); err != nil || rec != nil {
		t.Fatalf("expected (nil, nil) for malformed-only lines, got (%v, %v)", rec, err)
	}

	// File as projectRoot triggers MkdirAll error.
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write fileRoot failed: %v", err)
	}
	if err := AppendExitDiagnostic(fileRoot, ExitDiagnosticRecord{Reason: "test"}); err == nil {
		t.Fatalf("expected MkdirAll error when projectRoot is a file")
	}

	// Directory at diagnostics.jsonl triggers OpenFile / read errors.
	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(SchedulerDiagnosticsPath(dirRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir diag dir failed: %v", err)
	}
	if err := AppendExitDiagnostic(dirRoot, ExitDiagnosticRecord{Reason: "test"}); err == nil {
		t.Fatalf("expected OpenFile error when diagnostics.jsonl is a directory")
	}
	if _, err := ReadLastExitDiagnostic(dirRoot); err == nil {
		t.Fatalf("expected read error when diagnostics.jsonl is a directory")
	}
}

func TestPlan371Group06_HandlersAndAgentSync(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	syncHandler := NewAgentSyncHandler(t.TempDir(), logger)
	if err := syncHandler.Execute(context.Background(), &ScheduledJob{ID: "SCH-sync-ok"}); err != nil {
		t.Fatalf("expected nil on missing agents dir, got %v", err)
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := syncHandler.Execute(cancelledCtx, &ScheduledJob{ID: "SCH-sync-cancel"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	lc := NewLifecycleCheckHandler(nil)
	if err := lc.Execute(context.Background(), &ScheduledJob{ID: "SCH-lc-1"}); err != nil {
		t.Fatalf("expected nil from LifecycleCheckHandler, got %v", err)
	}

	noop := NewNoOpHandler()
	if err := noop.Execute(context.Background(), &ScheduledJob{ID: "SCH-noop-ok", JobType: "maintenance"}); err != nil {
		t.Fatalf("expected nil for intentional no-handler job type, got %v", err)
	}
	if err := noop.Execute(context.Background(), &ScheduledJob{ID: "SCH-noop-err", JobType: "unregistered_type_371"}); err == nil {
		t.Fatalf("expected error for unimplemented job type")
	}
}

func TestPlan371Group06_Executor_NativeMockAndInProcess(t *testing.T) {
	native := &NativeExecutor{}
	out, err := native.Execute(context.Background(), t.TempDir(), nil, "echo", "native-ok")
	if err != nil || !strings.Contains(string(out), "native-ok") {
		t.Fatalf("NativeExecutor.Execute failed: out=%q err=%v", string(out), err)
	}
	nc := native.CommandContext(context.Background(), "echo", "pid-check")
	if nc.GetPid() != 0 {
		t.Fatalf("expected pid 0 before Start, got %d", nc.GetPid())
	}
	nc.SetStdin(strings.NewReader(""))
	nc.SetStderr(io.Discard)
	nc.SetSysProcAttr(nil)
	if err := nc.Start(); err != nil {
		t.Fatalf("NativeCmd.Start failed: %v", err)
	}
	if nc.GetPid() <= 0 {
		t.Fatalf("expected positive pid after Start, got %d", nc.GetPid())
	}
	if err := nc.Wait(); err != nil {
		t.Fatalf("NativeCmd.Wait failed: %v", err)
	}

	if _, err := (&MockExecutor{}).Execute(context.Background(), "", nil, "noop"); err != nil {
		t.Fatalf("MockExecutor.Execute failed: %v", err)
	}
	mc := &MockCmd{OutputBytes: []byte("hi"), Stdout: failingWriter371{err: errors.New("write fail")}}
	if err := mc.Start(); err == nil {
		t.Fatalf("expected Start write error")
	}
	if err := mc.Run(); err == nil {
		t.Fatalf("expected Run write error")
	}
	mcRunFn := &MockCmd{OutputBytes: []byte("x"), RunFn: func() error { return errors.New("runfn err") }}
	if _, err := mcRunFn.Output(); err == nil {
		t.Fatalf("expected Output RunFn error")
	}
	if mcRunFn.GetPid() != 999999 {
		t.Fatalf("expected mock pid 999999, got %d", mcRunFn.GetPid())
	}
}

func TestPlan371Group06_Executor_InProcessPaths(t *testing.T) {
	inproc := NewInProcessExecutor(nil)
	inproc.RegisterHandler("exact cmd", func(_ context.Context, dir string, env []string, _ io.Reader, stdout, _ io.Writer, args ...string) error {
		_, err := stdout.Write([]byte("exact:" + dir + ":" + strings.Join(args, ",")))
		return err
	})
	inproc.RegisterHandler("binonly", func(_ context.Context, _ string, _ []string, _ io.Reader, stdout, _ io.Writer, _ ...string) error {
		_, err := stdout.Write([]byte("binonly"))
		return err
	})

	cmdExact := inproc.CommandContext(context.Background(), "exact", "cmd")
	cmdExact.SetDir("/tmp")
	cmdExact.SetEnv([]string{"A=1"})
	cmdExact.SetStdin(strings.NewReader(""))
	cmdExact.SetStderr(io.Discard)
	cmdExact.SetSysProcAttr(nil)
	if err := cmdExact.Start(); err != nil {
		t.Fatalf("InProcessCmd.Start failed: %v", err)
	}
	if err := cmdExact.Wait(); err != nil {
		t.Fatalf("InProcessCmd.Wait failed: %v", err)
	}
	out, err := cmdExact.Output()
	if err != nil || !strings.Contains(string(out), "exact:/tmp:cmd") {
		t.Fatalf("unexpected exact Output: %q err=%v", string(out), err)
	}

	outBin, err := inproc.CommandContext(context.Background(), "binonly", "arg1").Output()
	if err != nil || string(outBin) != "binonly" {
		t.Fatalf("unexpected binonly Output: %q err=%v", string(outBin), err)
	}

	var nilCmd InProcessCmd
	if err := nilCmd.Run(); err != nil {
		t.Fatalf("nil handler Run should return nil, got %v", err)
	}

	mem := NewMemoryExecutor(map[string]*MockCmd{"echo a": {OutputBytes: []byte("matched")}})
	if b, err := mem.CommandContext(context.Background(), "echo", "a").Output(); err != nil || string(b) != "matched" {
		t.Fatalf("MemoryExecutor full match failed: %q err=%v", string(b), err)
	}
}

func TestPlan371Group06_EventsAggregationPipeline(t *testing.T) {
	if _, ok := schedulerEventsAggPayloadForCommit(nil); ok {
		t.Fatalf("expected false for nil payload")
	}
	if _, ok := schedulerEventsAggPayloadForCommit(&schedulerEventsAggPayload{}); ok {
		t.Fatalf("expected false for nil Summary")
	}
	if _, ok := schedulerEventsAggPayloadForCommit(&schedulerEventsAggPayload{Summary: &SchedulerMetricsSummary{}}); !ok {
		t.Fatalf("expected true for non-nil Summary")
	}

	root := t.TempDir()
	eventsPath := filepath.Join(root, "events.jsonl")
	summaryPath := filepath.Join(root, "summary.json")
	eventLine := `{"ts":"2026-01-01T00:00:00Z","job_id":"SCH-1","event":"job_completed","duration_ms":12}` + "\n"
	if err := fileutil.WriteFile(eventsPath, []byte(eventLine), paths.FilePerm644); err != nil {
		t.Fatalf("write events failed: %v", err)
	}

	summary, lines, err := RunAggregationViaPipeline(context.Background(), root, eventsPath, summaryPath, nil)
	if err != nil || summary == nil || lines != 1 {
		t.Fatalf("RunAggregationViaPipeline failed: summary=%v lines=%d err=%v", summary, lines, err)
	}

	// Unreadable eventsPath (directory) fails NORMALIZE stage.
	if _, _, err := RunAggregationViaPipeline(context.Background(), root, root, summaryPath, nil); err == nil {
		t.Fatalf("expected error when eventsPath is a directory")
	}

	// Directory as summaryPath fails COMMIT stage.
	badSummary := filepath.Join(root, "summary_dir")
	if err := fileutil.MkdirAll(badSummary, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir badSummary failed: %v", err)
	}
	if _, _, err := RunAggregationViaPipeline(context.Background(), root, eventsPath, badSummary, nil); err == nil {
		t.Fatalf("expected error when summaryPath is a directory")
	}
}

func TestPlan371Group06_DispatchPressureEvents_BackoffAndReenqueue(t *testing.T) {
	cases := []struct {
		retries int
		want    time.Duration
	}{
		{0, 1 * time.Second},
		{1, 1 * time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{4, 8 * time.Second},
		{10, 8 * time.Second},
	}
	for _, tc := range cases {
		if got := dispatchDropBackoffDuration(tc.retries); got != tc.want {
			t.Fatalf("dispatchDropBackoffDuration(%d) = %v, want %v", tc.retries, got, tc.want)
		}
	}

	if !isConcurrencyDropReason(jobExecReasonPackageConcurrencyLimit) || !isConcurrencyDropReason(jobExecReasonGlobalTestConcurrencyLimit) {
		t.Fatalf("expected concurrency drop reasons to return true")
	}
	if isConcurrencyDropReason(jobExecReasonConflict) {
		t.Fatalf("expected conflict reason to return false")
	}

	root := t.TempDir()
	s := &Scheduler{
		projectRoot: root,
		logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
	job := &ScheduledJob{ID: "SCH-371-reenq", JobType: jobTypeRunWrapper, ConcurrentAllowed: false}
	s.reenqueueTriggerAfterDispatchDrop(nil, jobExecReasonConflict)
	s.reenqueueTriggerAfterDispatchDrop(job, "other_reason")
	s.reenqueueTriggerAfterDispatchDrop(job, jobExecReasonConflict)

	s.recordDispatchAttemptDropped("trigger_job_submit", dispatchPressureReasonResourceWaitDeadlineExceeded, job, errors.New("wait err"))
	s.recordDispatchAttemptDropped("unknown_src", "unknown_reason", nil)

	var nilSched *Scheduler
	nilSched.enrichDispatchPressureTriggeredPoolSnapshot(job, map[string]any{})
	(&Scheduler{}).doEnqueueTriggerAfterDrop(job, jobExecReasonConflict, 0)
}

func TestPlan371Group06_EvaluationSurfaceAdapters_Branches(t *testing.T) {
	root := t.TempDir()
	h := NewConvergenceSessionTickHandler(nil, root).(*ConvergenceSessionTickHandler)

	// Rate limit exceeded returns true.
	nowStr := time.Now().UTC().Format(time.RFC3339)
	objLimited := map[string]any{
		objects.FieldKeyStatus: "active",
		objects.FieldKeyActivityLog: []any{
			map[string]any{convSugKeyActivityTimestamp: nowStr, convSugKeyActivityAction: "measure_test_bundle_health"},
		},
		objects.FieldKeyThresholds: map[string]any{"max_ticks_per_hour": 1},
	}
	if !checkRateLimitTicksPerHour(h, &ScheduledJob{ID: "SCH-rl"}, "CVS-rl", objLimited, objLimited[objects.FieldKeyThresholds].(map[string]any)) {
		t.Fatalf("expected rate limit check to return true")
	}

	// cefDiamondEvaluationAdapter non-persisting status and rate-limited active status.
	cef := cefDiamondEvaluationAdapter{}
	resTerm, err := cef.Measure(context.Background(), &ScheduledJob{ID: "SCH-cef-1"}, "CVS-1", map[string]any{objects.FieldKeyStatus: "completed"}, h)
	if err != nil || !resTerm.Skip {
		t.Fatalf("expected Skip=true for terminal status, got res=%+v err=%v", resTerm, err)
	}
	resRL, err := cef.Measure(context.Background(), &ScheduledJob{ID: "SCH-cef-2"}, "CVS-2", objLimited, h)
	if err != nil || !resRL.Skip {
		t.Fatalf("expected Skip=true for rate-limited status, got res=%+v err=%v", resRL, err)
	}

	// testBundleEvaluationAdapter with missing health.jsonl returns error, and with health.jsonl exercises terminal/rate-limit/cancel paths.
	tb := testBundleEvaluationAdapter{}
	job := &ScheduledJob{ID: "SCH-tb-1", EnvironmentVariables: map[string]string{EnvKeyHealthLimit: "50"}}
	if _, err := tb.Measure(context.Background(), job, "CVS-tb", map[string]any{objects.FieldKeyStatus: "active"}, h); err == nil {
		t.Fatalf("expected error when health.jsonl is missing")
	}
	healthPath := TestHealthFilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(healthPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir health dir failed: %v", err)
	}
	if err := fileutil.WriteFile(healthPath, []byte(`{"ts":"2026-01-01T00:00:00Z","status":"pass"}`+"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write health.jsonl failed: %v", err)
	}
	if res, err := tb.Measure(context.Background(), job, "CVS-tb", objLimited, h); err != nil || !res.Skip {
		t.Fatalf("expected Skip=true for rate-limited testBundle, got res=%+v err=%v", res, err)
	}
	if res, err := tb.Measure(context.Background(), job, "CVS-tb", map[string]any{objects.FieldKeyStatus: "completed"}, h); err != nil || !res.Skip {
		t.Fatalf("expected Skip=true for terminal testBundle, got res=%+v err=%v", res, err)
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tb.Measure(cancelledCtx, job, "CVS-tb", map[string]any{objects.FieldKeyStatus: "active"}, h); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPlan371Group06_Executor_AdditionalBranches(t *testing.T) {
	native := &NativeExecutor{}
	if out, err := native.CommandContext(context.Background(), "echo", "nat-out").Output(); err != nil || !strings.Contains(string(out), "nat-out") {
		t.Fatalf("NativeCmd.Output failed: %q err=%v", string(out), err)
	}

	mc := &MockCmd{
		OutputBytes: []byte("ok"),
		StartFn:     func() error { return nil },
		WaitFn:      func() error { return nil },
		RunFn:       func() error { return nil },
	}
	mc.SetDir("/tmp")
	mc.SetEnv(nil)
	mc.SetStdin(nil)
	mc.SetSysProcAttr(nil)
	var buf bytes.Buffer
	mc.SetStdout(&buf)
	mc.SetStderr(&buf)
	if err := mc.Start(); err != nil {
		t.Fatalf("MockCmd.StartFn failed: %v", err)
	}
	if err := mc.Run(); err != nil || buf.String() != "ok" {
		t.Fatalf("MockCmd.RunFn failed: %q err=%v", buf.String(), err)
	}
	mcFailW := &MockCmd{OutputBytes: []byte("x"), Stdout: failingWriter371{err: errors.New("w")}, RunFn: func() error { return nil }}
	if err := mcFailW.Run(); err == nil {
		t.Fatalf("expected MockCmd.Run write error with RunFn")
	}

	mem := NewMemoryExecutor(map[string]*MockCmd{"echo": {OutputBytes: []byte("bin-hit")}})
	if out, err := mem.CommandContext(context.Background(), "echo", "unmatched").Output(); err != nil || string(out) != "bin-hit" {
		t.Fatalf("MemoryExecutor binary hit failed: %q err=%v", string(out), err)
	}
	if out, err := mem.CommandContext(context.Background(), "other").Output(); err != nil || len(out) != 0 {
		t.Fatalf("MemoryExecutor fallback failed: %q err=%v", string(out), err)
	}

	inproc := NewInProcessExecutor(&MockExecutor{})
	inproc.RegisterHandler("sub cmd", func(_ context.Context, _ string, _ []string, _ io.Reader, stdout, _ io.Writer, _ ...string) error {
		_, err := stdout.Write([]byte("contained"))
		return err
	})
	cmd := inproc.CommandContext(context.Background(), "bin/zqk", "sub", "cmd", "--flag")
	var outBuf bytes.Buffer
	cmd.SetStdout(&outBuf)
	cmd.SetSysProcAttr(nil)
	if err := cmd.Run(); err != nil || outBuf.String() != "contained" || cmd.GetPid() != 0 {
		t.Fatalf("InProcessCmd containment failed: %q pid=%d err=%v", outBuf.String(), cmd.GetPid(), err)
	}
	if out, err := inproc.CommandContext(context.Background(), "unregistered").Output(); err != nil || len(out) != 0 {
		t.Fatalf("InProcessExecutor fallback failed: %q err=%v", string(out), err)
	}
}

func TestPlan371Group06_DispatchPressureEvents_AdditionalBranches(t *testing.T) {
	if got := dispatchWaitStageForDrop("cron", dispatchPressureReasonResourceWaitDeadlineExceeded); got != dispatchWaitStageGoroutineCeiling {
		t.Fatalf("expected goroutine_ceiling, got %q", got)
	}
	if got := dispatchWaitStageForDrop("execute_job", jobExecReasonDispatchDeadline); got != dispatchWaitStageExecuteJobOuterCtx {
		t.Fatalf("expected execute_job_outer_context, got %q", got)
	}
	if got := dispatchWaitStageForDrop("other", "other"); got != "" {
		t.Fatalf("expected empty stage, got %q", got)
	}

	root := t.TempDir()
	s := &Scheduler{projectRoot: root}
	job := &ScheduledJob{
		ID:          "SCH-371-pkg",
		JobType:     jobTypeRunWrapper,
		Command:     "zqk",
		CommandArgs: []string{"test", "run", "./pkg/scheduler"},
	}
	(&Scheduler{}).recordDispatchAttemptDropped("cron", jobExecReasonDispatchDeadline, job)
	s.recordDispatchAttemptDropped("cron", jobExecReasonPackageConcurrencyLimit, job)
	s.recordDispatchAttemptDropped("execute_job", jobExecReasonDispatchDeadline, job)
	s.recordDispatchAttemptDropped("cron", dispatchPressureReasonResourceWaitDeadlineExceeded, job)
	if shouldReenqueueTriggerAfterDispatchDrop(nil, "") {
		t.Fatalf("expected false for nil job")
	}

	// EnsureDir error when projectRoot is a file, and json.Marshal error.
	fileRoot := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write fileRoot failed: %v", err)
	}
	appendDispatchPressureJSONL(fileRoot, map[string]any{"k": "v"})
	appendDispatchPressureJSONL(root, map[string]any{"bad": func() {}})
	(&Scheduler{projectRoot: fileRoot}).doEnqueueTriggerAfterDrop(job, jobExecReasonConflict, 0)

	// OpenFile error when dispatch_pressure.jsonl is a directory.
	root2 := t.TempDir()
	dpDir := filepath.Join(root2, paths.ProjectDataDir, paths.SchedulerDir, dispatchPressureJSONLFile)
	if err := fileutil.MkdirAll(dpDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dpDir failed: %v", err)
	}
	appendDispatchPressureJSONL(root2, map[string]any{"k": "v"})

	// EnqueueTriggerRequest success with nil logger, then failure when trigger_queue.jsonl is a directory.
	if shouldReenqueueTriggerAfterDispatchDrop(nil, jobExecReasonConflict) {
		t.Fatalf("expected false for nil job")
	}
	s.doEnqueueTriggerAfterDrop(job, jobExecReasonConflict, 0)

	tqDir := filepath.Join(root2, paths.ProjectDataDir, paths.SchedulerDir, "trigger_queue.jsonl")
	if err := fileutil.MkdirAll(tqDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir tqDir failed: %v", err)
	}
	(&Scheduler{projectRoot: root2}).doEnqueueTriggerAfterDrop(job, jobExecReasonConflict, 0)
}

func TestPlan371Group06_EvaluationSurfaceAdapters_SuccessAndDuplicateWatermark(t *testing.T) {
	root := t.TempDir()
	qualityDir := filepath.Join(root, "docs", "quality")
	if err := fileutil.MkdirAll(qualityDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"matrix_registry.yaml":                      "default: cef_diamond_scorecard\nmatrices:\n  cef_diamond_scorecard:\n    csv: docs/quality/CEF_DIAMOND_SCORECARD_MATRIX.csv\n    profile: docs/quality/cef_diamond_scorecard_matrix_profile.yaml\n    session_ref_column: cvs_id\n",
		"CEF_DIAMOND_SCORECARD_MATRIX.csv":          "run_id,seat_role,agent_run_id,seat_agent_id,freeze_sha,assessed_at,RDB,MNT,TST,REL,OBS,RCV,SEC,ROB,envelope_min,package_complete,output_home,scorecard_path,cvs_id,bli_ref,notes\nENV,envelope,min,,sha1,2026-08-31,3,3,3,3,3,3,3,3,3,yes,,,CVS-TEST,,\n",
		"cef_diamond_scorecard_matrix_profile.yaml": "schema_version: 1\nfieldnames: [run_id]\ncompletion:\n  gate_columns: [package_complete]\n  done_values: [yes, na]\n",
	}
	for name, content := range files {
		if err := fileutil.WriteFile(filepath.Join(qualityDir, name), []byte(content), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
	}

	h := NewConvergenceSessionTickHandler(nil, root).(*ConvergenceSessionTickHandler)
	res, err := (cefDiamondEvaluationAdapter{}).Measure(context.Background(), &ScheduledJob{ID: "SCH-cef-ok"}, "CVS-TEST", map[string]any{objects.FieldKeyStatus: "active"}, h)
	if err != nil || res == nil || res.Skip || res.ObjectUpdateBody[objects.FieldKeyActivityLog] == nil {
		t.Fatalf("expected successful CEF diamond measure, got res=%+v err=%v", res, err)
	}

	healthPath := TestHealthFilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(healthPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	line := `{"timestamp":"2026-01-01T00:00:00Z","status":"pass"}`
	if err := fileutil.WriteFile(healthPath, []byte(line+"\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	snap := BuildTestConvergenceSnapshot(root, []map[string]any{{"timestamp": "2026-01-01T00:00:00Z", "status": "pass"}})
	dupObj := map[string]any{
		objects.FieldKeyStatus:            "active",
		objects.FieldKeyLastMeasurementAt: snap.HealthWatermarkRFC3339,
	}
	dupRes, err := (testBundleEvaluationAdapter{}).Measure(context.Background(), &ScheduledJob{ID: "SCH-tb-dup"}, "CVS-TEST", dupObj, h)
	if err != nil || dupRes == nil || !dupRes.IsDuplicateWatermark {
		t.Fatalf("expected IsDuplicateWatermark=true, got res=%+v err=%v", dupRes, err)
	}
}
