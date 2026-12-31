package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type stubNegotiatorPlan371 struct {
	results []*NegotiationResult
	errs    []error
	calls   int
}

func (s *stubNegotiatorPlan371) Propose(_ context.Context, _ Proposal) (*NegotiationResult, error) {
	idx := s.calls
	s.calls++
	if idx < len(s.errs) && s.errs[idx] != nil {
		return nil, s.errs[idx]
	}
	if idx < len(s.results) {
		return s.results[idx], nil
	}
	return &NegotiationResult{Accepted: false, Reason: "exhausted"}, nil
}

type stubTSDBProviderPlan371 struct {
	points []storage.TSDBPoint
	err    error
}

var _ storage.TSDBProvider = (*stubTSDBProviderPlan371)(nil)

func (s *stubTSDBProviderPlan371) Initialize(_ context.Context) error { return nil }

func (s *stubTSDBProviderPlan371) WritePoint(_ context.Context, pt storage.TSDBPoint) error {
	s.points = append(s.points, pt)
	return s.err
}

func (s *stubTSDBProviderPlan371) WriteBatch(_ context.Context, pts []storage.TSDBPoint) error {
	s.points = append(s.points, pts...)
	return s.err
}

func (s *stubTSDBProviderPlan371) Query(_ context.Context, _ storage.TSDBQuery) (*storage.TSDBQueryResult, error) {
	return &storage.TSDBQueryResult{}, s.err
}

func (s *stubTSDBProviderPlan371) Close(_ context.Context) error { return nil }

type plan371StorageCtx = storage.StorageContext

type stubEmptyStoragePlan371 struct {
	storage.ObjectStorageProvider
}

func (s *stubEmptyStoragePlan371) List(_ context.Context, _ *pkgctx.SecurityContext, _ *plan371StorageCtx, _ storage.ListFilter) (*storage.QueryResult, error) {
	return &storage.QueryResult{}, nil
}

func (s *stubEmptyStoragePlan371) EnsureCASIndexPopulatedFromScan(_ context.Context, _ string) error {
	return nil
}

func TestPlan371Group10_GatherHealthSignals(t *testing.T) {
	emptyRoot := t.TempDir()
	zeroSig := gatherHealthSignals(emptyRoot)
	if zeroSig.FailingTestCount != 0 || len(zeroSig.DriftIndicators) != 0 {
		t.Fatalf("expected zero signals for missing file, got %+v", zeroSig)
	}

	root := t.TempDir()
	healthDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerSubdir)
	if err := fileutil.EnsureDir(healthDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	lines := strings.Join([]string{
		"",
		"{bad-json",
		`{"level":"info","event":"ok","message":"ignored"}`,
		`{"level":"error","event":"test_failure","message":"unit failed"}`,
		`{"level":"error","event":"test_failure","message":"unit failed"}`,
		`{"level":"error","event":"sync","msg":"fallback msg"}`,
		`{"level":"error","event":"","message":"no event prefix"}`,
		`{"level":"error","event":"noise","message":"context canceled"}`,
		`{"level":"error","event":"noise2","message":"signal: killed"}`,
	}, "\n")
	if err := fileutil.WriteFile(filepath.Join(healthDir, "health.jsonl"), []byte(lines), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sig := gatherHealthSignals(root)
	if sig.FailingTestCount != 2 {
		t.Fatalf("expected FailingTestCount=2, got %d", sig.FailingTestCount)
	}
	if len(sig.DriftIndicators) != 3 {
		t.Fatalf("expected 3 unique non-noise indicators, got %v", sig.DriftIndicators)
	}
}

func TestPlan371Group10_NegotiatorPropose(t *testing.T) {
	neg := NewNegotiator(nil)
	cases := []struct {
		name     string
		proposal Proposal
		accepted bool
		substr   string
	}{
		{"defer missing until", Proposal{Type: ProposalDefer}, false, "missing required metadata"},
		{"defer empty until", Proposal{Type: ProposalDefer, Metadata: map[string]any{MetadataKeyUntil: ""}}, false, "missing required metadata"},
		{"defer valid", Proposal{Type: ProposalDefer, Metadata: map[string]any{MetadataKeyUntil: "2027-01-01"}}, true, "deferral registered"},
		{"throttle", Proposal{Type: ProposalThrottle}, true, "throttling policy updated"},
		{"unknown", Proposal{Type: ProposalType("Unknown")}, false, "unknown proposal type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := neg.Propose(context.Background(), tc.proposal)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Accepted != tc.accepted || !strings.Contains(res.Reason, tc.substr) {
				t.Fatalf("got %+v, want accepted=%v reason~%q", res, tc.accepted, tc.substr)
			}
		})
	}
	res, err := neg.Propose(context.Background(), Proposal{Type: ProposalOverride})
	if err != nil || res == nil || res.Reason == "" {
		t.Fatalf("expected non-nil result with reason for override, got res=%+v err=%v", res, err)
	}
}

func TestPlan371Group10_NegotiationLoop(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		neg        PolicyNegotiator
		maxRetries int
		wantAccept bool
		wantErr    bool
	}{
		{"accepted immediately", NewNegotiator(nil), 1, true, false},
		{"rejected after retries", &stubNegotiatorPlan371{results: []*NegotiationResult{{Accepted: false, Reason: "no"}, {Accepted: false, Reason: "still no"}}}, 1, false, false},
		{"accepted on retry", &stubNegotiatorPlan371{results: []*NegotiationResult{{Accepted: false, Reason: "no"}, {Accepted: true, Reason: "ok"}}}, 1, true, false},
		{"propose error", &stubNegotiatorPlan371{errs: []error{errors.New("boom")}}, 1, false, true},
		{"negative max retries", &stubNegotiatorPlan371{}, -1, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loop := NewNegotiationLoop(tc.neg, tc.maxRetries)
			res, err := loop.Execute(ctx, Proposal{Type: ProposalThrottle})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && res.Accepted != tc.wantAccept {
				t.Fatalf("accepted=%v, want %v", res.Accepted, tc.wantAccept)
			}
		})
	}
}

func TestPlan371Group10_RollupStatusCoreEvents(t *testing.T) {
	root := t.TempDir()
	AppendRollupStatusCoreEvent("", "sess-1", map[string]any{"k": "v"})
	AppendRollupStatusCoreEvent(root, "sess-1", nil)
	path := RollupStatusCoreEventsFilePath(root)
	if fileutil.Exists(path) {
		t.Fatalf("expected no file for empty root or nil map")
	}
	AppendRollupStatusCoreEvent(root, "sess-1", map[string]any{"open": 3})
	AppendRollupStatusCoreEvent(root, "", map[string]any{"open": 0})
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 jsonl lines, got %d", len(lines))
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("Unmarshal line 0: %v", err)
	}
	if first["convergence_session_id"] != "sess-1" {
		t.Fatalf("expected convergence_session_id sess-1, got %v", first["convergence_session_id"])
	}
}

func TestPlan371Group10_PIDFileLifecycle(t *testing.T) {
	root := t.TempDir()
	if cwdRoot := ResolveProjectRootFromCWD(); cwdRoot == "" {
		t.Fatalf("expected non-empty project root from CWD")
	}
	if _, err := readPIDFile(root); !isPIDFileNotExist(err) {
		t.Fatalf("expected not-exist error, got %v", err)
	}
	if isPIDFileNotExist(nil) {
		t.Fatalf("expected false for nil error")
	}
	if err := WritePIDFile(root); err != nil {
		t.Fatalf("WritePIDFile: %v", err)
	}
	pid, err := readPIDFile(root)
	if err != nil || pid != os.Getpid() {
		t.Fatalf("readPIDFile got pid=%d err=%v", pid, err)
	}
	if err := removePIDFileIfOwned(root, 0); err != nil {
		t.Fatalf("removePIDFileIfOwned(0): %v", err)
	}
	if err := removePIDFileIfOwned(root, os.Getpid()+99999); err != nil {
		t.Fatalf("removePIDFileIfOwned(other): %v", err)
	}
	if !fileutil.Exists(getPIDFilePath(root)) {
		t.Fatalf("expected PID file retained when owned by another PID")
	}
	if err := removePIDFileIfOwned(root, os.Getpid()); err != nil {
		t.Fatalf("removePIDFileIfOwned(self): %v", err)
	}
	if err := RemovePIDFile(root); err != nil {
		t.Fatalf("RemovePIDFile on missing: %v", err)
	}
}

func TestPlan371Group10_KeepAliveAndProcessHelpers(t *testing.T) {
	root := t.TempDir()
	if _, err := readKeepAlive(root); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected keep-alive not exist error, got %v", err)
	}
	if err := writeKeepAlive(root); err != nil {
		t.Fatalf("writeKeepAlive: %v", err)
	}
	ts, err := readKeepAlive(root)
	if err != nil || ts.IsZero() {
		t.Fatalf("readKeepAlive failed: ts=%v err=%v", ts, err)
	}
	if err := fileutil.WriteFile(getKeepAliveFilePath(root), []byte("bad-ts"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile bad-ts: %v", err)
	}
	if _, err := readKeepAlive(root); err == nil {
		t.Fatalf("expected invalid timestamp error")
	}
	if err := RemoveKeepAlive(root); err != nil {
		t.Fatalf("RemoveKeepAlive: %v", err)
	}
	if !IsDaemonProcessAlive(os.Getpid()) || IsDaemonProcessAlive(-1) {
		t.Fatalf("unexpected IsDaemonProcessAlive result")
	}
	if isTrackedSchedulerPID(0) || !isTrackedSchedulerPID(os.Getpid()) {
		t.Fatalf("unexpected isTrackedSchedulerPID result")
	}
	if processBelongsToProjectRoot(os.Getpid(), "") {
		t.Fatalf("expected false for empty rootNorm")
	}
}

func TestPlan371Group10_IsSchedulerAliveAndSignals(t *testing.T) {
	root := t.TempDir()
	alive, _, err := IsSchedulerAlive(root)
	if err != nil || alive {
		t.Fatalf("expected not alive on empty root, got alive=%v err=%v", alive, err)
	}
	if err := StopSchedulerByPIDWithWait(root, time.Millisecond); !errors.Is(err, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown, got %v", err)
	}
	if _, err := SignalSchedulerByPID(root, syscall.SIGTERM); !errors.Is(err, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown on Signal, got %v", err)
	}
	if err := ForceKillSchedulerByPID(root); !errors.Is(err, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown on ForceKill, got %v", err)
	}
	if err := WritePIDFile(root); err != nil {
		t.Fatalf("WritePIDFile: %v", err)
	}
	if err := writeKeepAlive(root); err != nil {
		t.Fatalf("writeKeepAlive: %v", err)
	}
	alive, ts, err := IsSchedulerAlive(root)
	if err != nil || !alive || ts.IsZero() {
		t.Fatalf("expected alive with self PID and fresh keep-alive, got alive=%v ts=%v err=%v", alive, ts, err)
	}
	stale := time.Now().UTC().Add(-DefaultKeepAliveTimeout - time.Minute).Format(time.RFC3339)
	if err := fileutil.WriteFile(getKeepAliveFilePath(root), []byte(stale), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile stale: %v", err)
	}
	if alive, _, err := IsSchedulerAlive(root); err != nil || alive {
		t.Fatalf("expected stale keep-alive -> alive=false, got alive=%v err=%v", alive, err)
	}
	if err := WaitForSchedulerDaemonExit(root, 99999999, time.Millisecond); err != nil {
		t.Fatalf("expected nil for dead PID exit wait, got %v", err)
	}
}

func TestPlan371Group10_PolicyEnginePersistenceAndGate(t *testing.T) {
	root := t.TempDir()
	reg := NewJobStateRegistry(root)
	peEmpty := NewPolicyEngine(nil, "", nil).(*PolicyEngine)
	if _, err := peEmpty.EvaluateWithContext(nil, "job-1", nil); err == nil { //nolint:staticcheck // intentional nil ctx test
		t.Fatalf("expected error with nil registry")
	}
	peNoDir := NewPolicyEngine(reg, "", nil).(*PolicyEngine)
	if err := peNoDir.SavePolicy(&ExecutionPolicy{JobID: "j1"}); err == nil {
		t.Fatalf("expected error saving with empty projectRoot")
	}
	pe := NewPolicyEngine(reg, root, nil).(*PolicyEngine)
	if _, err := pe.Evaluate("   ", nil); err == nil {
		t.Fatalf("expected error for empty jobID")
	}
	dec, err := pe.Evaluate("BLI-123", nil)
	if err != nil || dec.Action != decisionSkip || !strings.Contains(dec.Reason, "QA Gate is not configured") {
		t.Fatalf("unexpected BLI nil gate decision: %+v err=%v", dec, err)
	}
	pe.qaGate = qa.NewAuditorGate(nil)
	dec, err = pe.Evaluate("BLI-123", nil)
	if err != nil || dec.Action != decisionSkip || !strings.Contains(dec.Reason, "QA Gate Fail:") {
		t.Fatalf("unexpected BLI gate fail decision: %+v err=%v", dec, err)
	}
	longID := strings.Repeat("x", maxPolicyFilenameJobIDLen+10)
	if err := pe.SavePolicy(&ExecutionPolicy{JobID: longID, DefaultAction: decisionSkip}); err != nil {
		t.Fatalf("SavePolicy longID: %v", err)
	}
	dec, err = pe.Evaluate(longID, nil)
	if err != nil || dec.Action != decisionSkip {
		t.Fatalf("expected skip from saved policy, got %+v err=%v", dec, err)
	}
}

func newTestPolicyEnginePlan371(t *testing.T) (string, JobStateRegistryInterface, *PolicyEngine) {
	t.Helper()
	root := t.TempDir()
	reg := NewJobStateRegistry(root)
	return root, reg, NewPolicyEngine(reg, root, nil).(*PolicyEngine)
}

func newRunningTestSchedulerPlan371(t *testing.T, jobsPaused string) (string, *Scheduler) {
	t.Helper()
	root := t.TempDir()
	sp := &stubEmptyStoragePlan371{}
	sched := NewScheduler(sp, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader()).(*Scheduler)
	sched.projectRoot = root
	sched.running = true
	if err := fileutil.EnsureDir(schedulerConfigDir(root)); err != nil {
		t.Fatalf("EnsureDir config: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir, "scheduler_jobs")); err != nil {
		t.Fatalf("EnsureDir jobs: %v", err)
	}
	if err := fileutil.WriteFile(schedulerConfigFilePath(root), []byte("jobs_paused: "+jobsPaused+"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile config: %v", err)
	}
	return root, sched
}

func TestPlan371Group10_PolicyEngineStaleStates(t *testing.T) {
	_, _, pe := newTestPolicyEnginePlan371(t)
	if err := pe.SavePolicy(nil); err == nil {
		t.Fatalf("expected error for nil policy")
	}
	if err := pe.SavePolicy(&ExecutionPolicy{}); err == nil {
		t.Fatalf("expected error for empty JobID")
	}
	if _, err := pe.LoadPolicy(""); err == nil {
		t.Fatalf("expected error for empty LoadPolicy")
	}
	now := time.Now().UTC()
	cases := []struct {
		name  string
		state *JobExecutionState
		job   *ScheduledJob
		stale bool
	}{
		{"nil state", nil, nil, false},
		{"completed state", &JobExecutionState{State: "completed"}, nil, false},
		{"other dead pid past grace", &JobExecutionState{State: jobExecutionStateInProgress, ProcessID: 99999999, StartedAt: now.Add(-10 * time.Second)}, nil, true},
		{"same pid active lease", &JobExecutionState{State: jobExecutionStateInProgress, ProcessID: os.Getpid(), StartedAt: now, Lease: &JobExecutionLease{ProcessID: os.Getpid(), ExpiresAt: now.Add(time.Minute)}}, nil, false},
		{"same pid beyond limit", &JobExecutionState{State: jobExecutionStateInProgress, ProcessID: os.Getpid(), StartedAt: now.Add(-30 * time.Minute)}, &ScheduledJob{MaxRuntimeSeconds: 60}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pe.inProgressStateIsStale(tc.state, tc.job); got != tc.stale {
				t.Fatalf("inProgressStateIsStale=%v, want %v", got, tc.stale)
			}
		})
	}
}

func TestPlan371Group10_MetricsCollectorDisabledAndEnabled(t *testing.T) {
	disabled := NewSchedulerMetricsCollectorWithConfig(DisabledSchedulerMetricsConfig())
	disabled.RecordJobLoaded("j", "t", "c")
	disabled.RecordJobScheduled("j", "t", "c")
	disabled.RecordJobExecutionStarted("j", "t")
	disabled.RecordJobExecutionCompleted("j", "t", time.Second, true)
	disabled.RecordJobExecutionFailed("j", "t", time.Second, errors.New("e"))
	disabled.RecordHandlerCreated("t")
	disabled.RecordHandlerCreationFailed("t", errors.New("e"))
	disabled.RecordTriggerValidation("j", "c", false, "bad")
	disabled.RecordScheduleAttempt("j", "c", false)
	disabled.RecordScheduleError("j", "c", errors.New("e"))
	disabled.RecordConflictCheck("j", false)
	disabled.RecordConflictDetected("j", "t")
	disabled.RecordSchedulerStart(time.Second)
	disabled.RecordSchedulerStop(time.Second)
	disabled.RecordJobLoadError(errors.New("e"))
	disabled.RecordPoolCreationDeclined("p", "r", "full")
	disabled.RecordTriggerQueueDequeued(2)
	disabled.RecordTriggerQueueTriggerFailed("j", errors.New("e"))
	disabled.RecordTriggerQueueReloadRetry("j")
	disabled.RecordTriggerQueueReloadFailed("j", errors.New("e"))
	disabled.RecordDispatchPressureDropped("cron", "busy")
	if snap := disabled.GetMetrics(); snap.Jobs.Loaded != 0 || snap.DispatchPressure.Total != 0 {
		t.Fatalf("expected zero metrics when disabled, got %+v", snap)
	}
}

func TestPlan371Group10_MetricsCollectorRecordingAndTSDB(t *testing.T) {
	m := NewDefaultSchedulerMetricsCollector()
	tsdb := &stubTSDBProviderPlan371{}
	m.SetTSDBProvider(tsdb)
	m.RecordJobLoaded("j1", "cmd", "cron")
	m.RecordJobScheduled("j1", "cmd", "cron")
	m.RecordJobExecutionStarted("j1", "cmd")
	m.RecordJobExecutionCompleted("j1", "cmd", 10*time.Millisecond, true)
	m.RecordJobExecutionFailed("j2", "cmd", 20*time.Millisecond, errors.New("fail"))
	m.RecordHandlerCreated("cmd")
	m.RecordHandlerCreationFailed("cmd", errors.New("err"))
	m.RecordTriggerValidation("j1", "cron", false, "bad")
	m.RecordScheduleAttempt("j1", "cron", true)
	m.RecordScheduleAttempt("j2", "cron", false)
	m.RecordScheduleError("j2", "cron", errors.New("err"))
	m.RecordConflictCheck("j1", false)
	m.RecordConflictDetected("j1", "cmd")
	m.RecordSchedulerStart(time.Millisecond)
	m.RecordSchedulerStop(time.Millisecond)
	m.RecordJobLoadError(errors.New("load"))
	m.RecordPoolCreationDeclined("pool", "exec", "limit")
	m.RecordTriggerQueueDequeued(0)
	m.RecordTriggerQueueDequeued(3)
	m.RecordTriggerQueueTriggerFailed("j1", nil)
	m.RecordTriggerQueueReloadRetry("j1")
	m.RecordTriggerQueueReloadFailed("j1", errors.New("reload"))
	for _, src := range []string{"cron", "missed_job_recovery", "trigger_job_submit", "immediate_job_submit", "custom"} {
		m.RecordDispatchPressureDropped(src, "budget")
	}
	snap := m.GetMetrics()
	if snap.Jobs.Succeeded != 1 || snap.Jobs.Failed != 1 || snap.DispatchPressure.Total != 5 || len(tsdb.points) != 2 {
		t.Fatalf("unexpected snapshot or tsdb points: snap=%+v pts=%d", snap, len(tsdb.points))
	}
}

func TestPlan371Group10_LifecycleWatchersHelpers(t *testing.T) {
	if fp, ok := schedulerJobsTreeFingerprint(""); ok || fp != "" {
		t.Fatalf("expected false for empty root, got %q %v", fp, ok)
	}
	root := t.TempDir()
	if _, ok := schedulerJobsTreeFingerprint(root); ok {
		t.Fatalf("expected false when scheduler_jobs dir missing")
	}
	jobsDir := filepath.Join(root, paths.ProcessDir, "scheduler_jobs")
	if err := fileutil.EnsureDir(jobsDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if fp, ok := schedulerJobsTreeFingerprint(root); !ok || fp == "" {
		t.Fatalf("expected non-empty fingerprint, got %q %v", fp, ok)
	}
	evCases := []struct {
		ev   fsnotify.Event
		want bool
	}{
		{fsnotify.Event{}, false},
		{fsnotify.Event{Name: "/tmp/other.yaml", Op: fsnotify.Write}, false},
		{fsnotify.Event{Name: "/tmp/" + paths.SchedulerConfigFile, Op: fsnotify.Write}, true},
		{fsnotify.Event{Name: "/tmp/" + ReloadConfigRequestFile, Op: fsnotify.Create}, true},
		{fsnotify.Event{Name: "/tmp/" + ReloadConfigRequestFile, Op: fsnotify.Chmod}, false},
	}
	for _, tc := range evCases {
		if got := isSchedulerConfigWatchEvent(tc.ev); got != tc.want {
			t.Fatalf("isSchedulerConfigWatchEvent(%+v)=%v, want %v", tc.ev, got, tc.want)
		}
	}
}

func TestPlan371Group10_LifecycleWatchersConfigAndLoops(t *testing.T) {
	var nilSched *Scheduler
	nilSched.maybeReconcileSchedulerJobCASIndexBeforeReload(context.Background())
	if nilSched.maybeReloadJobsOnWatchTick(context.Background(), nil) {
		t.Fatalf("expected false for nil scheduler")
	}
	if res := nilSched.applySchedulerConfigWatchTick(context.Background()); res.Loaded || res.Applied {
		t.Fatalf("expected zero result for nil scheduler")
	}

	root, sched := newRunningTestSchedulerPlan371(t, "true")
	if err := fileutil.WriteFile(filepath.Join(schedulerConfigDir(root), ReloadConfigRequestFile), []byte("1"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile reload req: %v", err)
	}
	res := sched.applySchedulerConfigWatchTick(context.Background())
	if !res.ReloadRequested || !res.Loaded || !res.Applied {
		t.Fatalf("expected ReloadRequested, Loaded, Applied; got %+v", res)
	}

	ctx, cancel := context.WithCancel(context.Background())
	sched.TestHookConfigWatchReady = cancel
	sched.watchSchedulerConfig(ctx)
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	sched.keepAliveHeartbeat(ctx2)
}

func TestPlan371Group10_LifecycleWatchersUnpauseAndThrottle(t *testing.T) {
	root, sched := newRunningTestSchedulerPlan371(t, "true")
	if res1 := sched.applySchedulerConfigWatchTick(context.Background()); !res1.Loaded {
		t.Fatalf("expected Loaded=true on first tick, got %+v", res1)
	}
	resPeek := sched.applySchedulerConfigWatchTick(context.Background())
	if !resPeek.PeekHit {
		t.Fatalf("expected PeekHit=true on second tick, got %+v", resPeek)
	}
	if err := fileutil.WriteFile(schedulerConfigFilePath(root), []byte("jobs_paused: false\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile unpause: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(schedulerConfigDir(root), ReloadConfigRequestFile), []byte("1"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile reload: %v", err)
	}
	resUnpause := sched.applySchedulerConfigWatchTick(context.Background())
	if !resUnpause.Applied {
		t.Fatalf("expected Applied=true on unpause, got %+v", resUnpause)
	}
	sched.maybeReconcileSchedulerJobCASIndexBeforeReload(context.Background())
	sched.maybeReconcileSchedulerJobCASIndexBeforeReload(context.Background())
	fp := "stale-fp"
	if reloaded := sched.maybeReloadJobsOnWatchTick(context.Background(), &fp); reloaded {
		t.Log("reloaded jobs on watch tick")
	}
	if sched.maybeReloadJobsOnWatchTick(context.Background(), &fp) {
		t.Fatalf("expected false when fingerprint unchanged")
	}
}

func TestPlan371Group10_PolicyEngineDiskLoadAndStates(t *testing.T) {
	root, reg, pe := newTestPolicyEnginePlan371(t)
	if err := pe.SavePolicy(&ExecutionPolicy{JobID: "job-exec", DefaultAction: decisionExecute}); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	pe2 := NewPolicyEngine(reg, root, nil).(*PolicyEngine)
	dec, err := pe2.Evaluate("job-exec", nil)
	if err != nil || dec.Action != decisionExecute || dec.Reason != "policy default_action=execute" {
		t.Fatalf("unexpected execute decision: %+v err=%v", dec, err)
	}
	badPath := pe2.policyFilePath("bad-yaml")
	if err := fileutil.WriteFile(badPath, []byte(":::bad"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile bad-yaml: %v", err)
	}
	if _, err := pe2.LoadPolicy("bad-yaml"); err == nil {
		t.Fatalf("expected unmarshal error for bad yaml")
	}
	if err := reg.RegisterExecution("job-inprog", "exec-1", os.Getpid()); err != nil {
		t.Fatalf("RegisterExecution: %v", err)
	}
	if dec, err := pe2.Evaluate("job-inprog", nil); err != nil || dec.Action != decisionSkip {
		t.Fatalf("expected skip for in_progress job, got %+v err=%v", dec, err)
	}
	if err := reg.RegisterExecution("job-def", "exec-def", os.Getpid()); err != nil {
		t.Fatalf("RegisterExecution job-def: %v", err)
	}
	until := time.Now().UTC().Add(time.Hour)
	if err := reg.DeferExecution("job-def", "later", &until); err != nil {
		t.Fatalf("DeferExecution: %v", err)
	}
	if dec, err := pe2.Evaluate("job-def", nil); err != nil || dec.Action != decisionSkip {
		t.Fatalf("expected skip for deferred job, got %+v err=%v", dec, err)
	}
}

func TestPlan371Group10_PIDFileAdditionalPaths(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Dir(getPIDFilePath(root))); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if err := fileutil.WriteFile(getPIDFilePath(root), []byte("not-a-number"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := readPIDFile(root); err == nil || isPIDFileNotExist(err) {
		t.Fatalf("expected parse error (not not-exist), got %v", err)
	}
	if err := fileutil.WriteFile(getPIDFilePath(root), []byte("99999999"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile dead pid: %v", err)
	}
	if err := writeKeepAlive(root); err != nil {
		t.Fatalf("writeKeepAlive: %v", err)
	}
	if running, _, err := IsSchedulerRunning(root); err != nil || running {
		t.Fatalf("expected not running for dead PID, got running=%v err=%v", running, err)
	}
	if fileutil.Exists(getPIDFilePath(root)) {
		t.Fatalf("expected stale PID file cleaned up")
	}
	if err := StopSchedulerByPID(root); !errors.Is(err, ErrSchedulerDown) {
		t.Fatalf("expected ErrSchedulerDown, got %v", err)
	}
	if isSchedulerDaemonProcess(os.Getpid()) {
		t.Fatalf("expected false for test process")
	}
	if toks := tokenizeCommandLine("zqk 'scheduler start'"); len(toks) != 2 {
		t.Fatalf("expected 2 tokens, got %v", toks)
	}
	if CmdLineBelongsToProjectRoot("other cmd", "scheduler start --foreground", root) {
		t.Fatalf("expected false for unrelated cmdline")
	}
}
