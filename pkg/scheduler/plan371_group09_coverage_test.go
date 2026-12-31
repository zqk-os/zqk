package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

type plan371G09StorageCtx = storagepkg.StorageContext

type plan371G09StubStorage struct {
	storagepkg.ObjectStorageProvider
	listFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *plan371G09StorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error)
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
	existsFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error)
}

func (s *plan371G09StubStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *plan371G09StorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return s.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func (s *plan371G09StubStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return s.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

func (s *plan371G09StubStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return s.ObjectStorageProvider.Read(ctx, secCtx, id)
}

func (s *plan371G09StubStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return s.ObjectStorageProvider.Update(ctx, secCtx, id, updates)
}

func (s *plan371G09StubStorage) Exists(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error) {
	if s.existsFn != nil {
		return s.existsFn(ctx, secCtx, id)
	}
	return s.ObjectStorageProvider.Exists(ctx, secCtx, id)
}

type plan371G09ObsRecorder struct {
	recorded []string
}

func (r *plan371G09ObsRecorder) IsEnabled() bool { return true }
func (r *plan371G09ObsRecorder) Record(name string, _ observability.Builder) error {
	r.recorded = append(r.recorded, name)
	return nil
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", dir, err)
	}
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := fileutil.WriteFile(path, data, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile(%q) failed: %v", path, err)
	}
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	return b
}

func mustMarshalYAML(t *testing.T, v any) []byte {
	t.Helper()
	b, err := yaml.Marshal(v)
	if err != nil {
		t.Fatalf("yaml.Marshal failed: %v", err)
	}
	return b
}

func mustClose(t *testing.T, c interface{ Close() error }) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func newTestHourglassScheduler(t *testing.T, st storagepkg.ObjectStorageProvider) (string, *Scheduler, *pkgctx.SecurityContext) {
	t.Helper()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	secCtx := pkgctx.NewSystemSecurityContext()
	return root, &Scheduler{projectRoot: root, logger: logger, storage: st}, secCtx
}

func resetOverlayAndLogger(t *testing.T) logging.Logger {
	t.Helper()
	setJobTypeHandlerOverlay(nil)
	t.Cleanup(func() { setJobTypeHandlerOverlay(nil) })
	return logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func TestPlan371Group09_WatchdogEvaluation_Branches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	created := 0
	stub := &plan371G09StubStorage{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *plan371G09StorageCtx, f storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			if f.Kind == "watchdog_registration" {
				return &storagepkg.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyTargetKind: "", objects.FieldKeyConditionQuery: "status=error"},
					{objects.FieldKeyTargetKind: "agent_task", objects.FieldKeyConditionQuery: "bad_query_no_op"},
					{objects.FieldKeyTargetKind: "err_kind", objects.FieldKeyConditionQuery: "status=error"},
					{objects.FieldKeyTargetKind: "marshal_err", objects.FieldKeyConditionQuery: "status=error", objects.FieldKeyNotifyTargetRef: "feed"},
					{objects.FieldKeyTargetKind: "agent_task", objects.FieldKeyConditionQuery: "status=error", objects.FieldKeyNotifyTargetRef: "agent_feed"},
					{objects.FieldKeyTargetKind: "agent_task", objects.FieldKeyConditionQuery: "status=error"},
				}}, nil
			}
			if f.Kind == "err_kind" {
				return nil, errors.New("list target failed")
			}
			if f.Kind == "marshal_err" {
				return &storagepkg.QueryResult{Objects: []map[string]any{{"bad": make(chan int)}}}, nil
			}
			return &storagepkg.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "ATK-1"}}}, nil
		},
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			created++
			return errors.New("create audit failed")
		},
	}
	h := NewWatchdogEvaluationHandler(stub, logger, t.TempDir())
	if err := h.Execute(ctx, &ScheduledJob{ID: "wd-1", JobType: JobTypeWatchdogEvaluation}); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if created != 1 {
		t.Fatalf("expected 1 audit create attempt, got %d", created)
	}
}

func TestPlan371Group09_WatchdogEvaluation_ListError(t *testing.T) {
	t.Parallel()
	stub := &plan371G09StubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *plan371G09StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, errors.New("boom")
		},
	}
	h := NewWatchdogEvaluationHandler(stub, nil, t.TempDir()).(*WatchdogEvaluationHandler)
	err := h.executeWatchdogEvaluationCore(context.Background(), &ScheduledJob{ID: "wd-2"})
	if err == nil || !strings.Contains(err.Error(), "failed to list watchdog_registrations") {
		t.Fatalf("expected wrapped list error, got %v", err)
	}
}

func TestPlan371Group09_HumanInTheLoomInterrupt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := EmitHumanInTheLoomInterrupt(ctx, "", "S-1", "why", "POL-1", 0.5, false, "main"); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	root := t.TempDir()
	if err := EmitHumanInTheLoomInterrupt(ctx, root, "S-1", "needs review", "POL-1", 0.85, true, "feat"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	recs, err := policyinterrupt.LoadCriticalUnacked(root, nil, 10)
	if err != nil || len(recs) == 0 {
		t.Fatalf("expected persisted interrupt record, got len=%d err=%v", len(recs), err)
	}

	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	mustWriteFile(t, fileRoot, []byte("x"))
	if err := EmitHumanInTheLoomInterrupt(ctx, fileRoot, "S-2", "why", "POL-2", 0.5, false, "main"); err == nil {
		t.Fatal("expected error when projectRoot is a file")
	}
}

func TestPlan371Group09_JobCategoryLogs(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"", "uncategorized"},
		{"   ", "uncategorized"},
		{"---", "uncategorized"},
		{"Cache Prewarm!", "cache-prewarm-"},
		{"A--B  C_123", "a-b-c-123"},
	}
	for _, tc := range cases {
		if got := normalizeCategoryName(tc.in); got != tc.want {
			t.Errorf("normalizeCategoryName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	root := t.TempDir()
	appendCategoryLogEntry("", &ScheduledJob{ID: "J1"}, "start", 0, nil)
	appendCategoryLogEntry(root, nil, "start", 0, nil)

	dir := jobCategoryLogsDir(root)
	mustMkdirAll(t, dir)
	mustWriteFile(t, filepath.Join(dir, "maintenance.events.json"), []byte("{\"legacy\":true}\n"))
	job := &ScheduledJob{ID: "J2", JobType: "cleanup", Category: "Maintenance", TriggerType: "cron", Title: "Nightly"}
	appendCategoryLogEntry(root, job, "failed", 2*time.Second, errors.New("oops"))

	data, err := fileutil.ReadFile(filepath.Join(dir, "maintenance.events.jsonl"))
	if err != nil || !strings.Contains(string(data), "Nightly") || !strings.Contains(string(data), "oops") {
		t.Fatalf("expected migrated + appended category log, got err=%v data=%q", err, string(data))
	}

	fileRoot := filepath.Join(t.TempDir(), "blocker")
	mustWriteFile(t, fileRoot, []byte("x"))
	appendCategoryLogEntry(fileRoot, job, "completed", 0, nil)
}

func TestPlan371Group09_JobTypeBindingOverlay(t *testing.T) {
	logger := resetOverlayAndLogger(t)
	prewarmSchedulerHandlerBindingOverlay(context.Background(), nil, logger)

	errStub := &plan371G09StubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *plan371G09StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return nil, errors.New("list error")
		},
	}
	prewarmSchedulerHandlerBindingOverlay(context.Background(), errStub, logger)

	emptyStub := &plan371G09StubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *plan371G09StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{}, nil
		},
	}
	prewarmSchedulerHandlerBindingOverlay(context.Background(), emptyStub, logger)
	if b := resolveJobTypeHandlerBuilder(JobTypeCachePrewarm); b == nil {
		t.Fatal("expected static fallback builder")
	}
	if b := resolveJobTypeHandlerBuilder("nonexistent_job_type_xyz"); b != nil {
		t.Fatal("expected nil for unknown job type")
	}

	objs := []map[string]any{
		{objects.FieldKeyID: "B1", objects.FieldKeyPriority: int64(5), objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyJobType: "", objects.FieldKeyHandlerKey: "cache_prewarm"},
		{objects.FieldKeyID: "B2", objects.FieldKeyPriority: float64(10), objects.FieldKeyStatus: objects.ObjectStatusApproved, objects.FieldKeyJobType: "bad_type", objects.FieldKeyHandlerKey: "cache_prewarm"},
		{objects.FieldKeyID: "B3", objects.FieldKeyPriority: 10, objects.FieldKeyStatus: objects.ObjectStatusImplemented, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "bad_key"},
		{objects.FieldKeyID: "B4", objects.FieldKeyPriority: 15, objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "cache_invalidation"},
		{objects.FieldKeyID: "B5", objects.FieldKeyPriority: 20, objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "cache_prewarm"},
	}
	ov := buildOverlayFromBindingObjects(objs, handlerKeyRegistry(), logger)
	if len(ov) != 1 || ov[JobTypeCachePrewarm] == nil {
		t.Fatalf("expected 1 overlay entry, got %d", len(ov))
	}
}

func TestPlan371Group09_JobLock_LifecycleAndErrors(t *testing.T) {
	t.Parallel()
	if got := lockFilenameForJobID("short-id"); got != "short-id.lock" {
		t.Fatalf("unexpected short lock filename: %s", got)
	}
	longID := strings.Repeat("a", maxLockFilenameJobIDLen+10)
	if got := lockFilenameForJobID(longID); len(got) != 69 || !strings.HasSuffix(got, ".lock") {
		t.Fatalf("unexpected hashed lock filename: %s", got)
	}

	root := t.TempDir()
	jl, err := NewJobLock("job-a", root)
	if err != nil {
		t.Fatalf("NewJobLock failed: %v", err)
	}
	defer mustClose(t, jl)

	if err := jl.Acquire(); err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if !jl.IsLocked() || jl.AcquiredAt() == nil {
		t.Fatal("expected lock to be held with AcquiredAt")
	}

	cfg := DefaultJobLockConfig(root)
	cfg.LockTimeout = 20 * time.Millisecond
	jl2, err := NewJobLockWithConfig("job-a", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer mustClose(t, jl2)

	if acq, err := jl2.TryAcquire(); err != nil || acq {
		t.Fatalf("expected TryAcquire false while locked, got acq=%v err=%v", acq, err)
	}
	if err := jl2.Acquire(); err == nil {
		t.Fatal("expected Acquire timeout error while locked")
	}
	if err := jl.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if acq, err := jl2.TryAcquire(); err != nil || !acq {
		t.Fatalf("expected TryAcquire true after release, got acq=%v err=%v", acq, err)
	}

	uninit := &JobLock{}
	if uninit.IsLocked() || uninit.Release() == nil || uninit.Close() != nil {
		t.Fatal("unexpected behavior on uninitialized JobLock")
	}

	fileRoot := filepath.Join(t.TempDir(), "file")
	mustWriteFile(t, fileRoot, []byte("x"))
	if _, err := NewJobLock("job-b", fileRoot); err == nil {
		t.Fatal("expected error creating lock under regular file")
	}
}

func TestPlan371Group09_JobLogWriter_AndBundles(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()
	t.Cleanup(func() { CloseAllJobLogWriters("") })

	AppendTestBundleEvent("", "J1", map[string]any{"a": 1})
	AppendTestHealthEvent("", "J1", map[string]any{"a": 1})
	AppendTestBundleProgressEvent("", "J1", map[string]any{"a": 1})
	TrackAndAppendTestBundleProgress(root1, "J1", "done")

	AppendTestBundleEvent(root1, "", map[string]any{"a": 1})
	AppendTestBundleEvent(root1, "J1", nil)
	AppendTestBundleEvent(root1, "J1", map[string]any{"ev": "bundle"})
	AppendTestHealthEvent(root1, "J1", map[string]any{"ev": "health"})
	AppendTestBundleProgressEvent(root1, "J1", map[string]any{"ev": "progress"})

	if w, err := GetOrCreateJobLogWriter(root1, "SCH-run-bundle-1"); err != nil || w != nil {
		t.Fatalf("expected nil writer for bundle job, got w=%v err=%v", w, err)
	}
	CloseJobLogWriter(root1, "SCH-run-bundle-1")
	CloseJobLogWriter(root1, "nonexistent-job")

	w1, err := GetOrCreateJobLogWriter(root1, "job-1")
	if err != nil || w1 == nil {
		t.Fatalf("GetOrCreateJobLogWriter failed: %v", err)
	}
	w1Again, err := GetOrCreateJobLogWriter(root1, "job-1")
	if err != nil || w1Again != w1 {
		t.Fatal("expected cached writer instance")
	}
	if err := w1.WriteLine([]byte(`{"msg":"hello"}`)); err != nil {
		t.Fatalf("WriteLine failed: %v", err)
	}

	w2, err := GetOrCreateJobLogWriter(root2, "job-2")
	if err != nil || w2 == nil {
		t.Fatal(err)
	}
	CloseAllJobLogWriters(root1)
	if err := w2.WriteLine([]byte(`{"msg":"still open"}`)); err != nil {
		t.Fatalf("expected root2 writer still open, got %v", err)
	}
	CloseJobLogWriter(root2, "job-2")
	CloseAllJobLogWriters("")
}

func TestPlan371Group09_Hourglass_PureHelpers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		typ  string
		want expiredTimerAction
	}{
		{agentclaim.TimerTypeCheckin, actionWakeOrchestrator},
		{agentclaim.TimerTypeSeatHeartbeat, actionWakeOrchestrator},
		{timerTypeDeadline, actionEscalateDeadline},
		{"sync_task", actionKillStuckProcess},
		{"", actionKillStuckProcess},
	}
	for _, tc := range cases {
		if got := actionForExpiredTimer(tc.typ); got != tc.want {
			t.Errorf("actionForExpiredTimer(%q) = %v, want %v", tc.typ, got, tc.want)
		}
	}

	if computeTimerSilence("", "") != "unknown" || computeTimerSilence("bad", "") != "unknown" {
		t.Fatal("expected unknown for empty/invalid timestamps")
	}
	past := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
	if computeTimerSilence("", past) == "unknown" {
		t.Fatal("expected duration from armedAt")
	}

	if collectErroredTaskSteps(map[string]any{}) != nil || collectErroredTaskSteps(map[string]any{objects.FieldKeyTaskSteps: "bad"}) != nil {
		t.Fatal("expected nil for missing/invalid task_steps")
	}
	steps := collectErroredTaskSteps(map[string]any{
		objects.FieldKeyTaskSteps: []any{
			"skip-non-map",
			map[string]any{objects.FieldKeyStatus: "pending_verification"},
			map[string]any{objects.FieldKeyStatus: "completed"},
		},
	})
	if len(steps) != 2 || steps[0].(map[string]any)[objects.FieldKeyStatus] != "error" || steps[1].(map[string]any)[objects.FieldKeyStatus] != "completed" {
		t.Fatalf("unexpected collectErroredTaskSteps output: %#v", steps)
	}
	if !refsContainID([]string{"A", "B"}, "B") || !refsContainID([]any{"A", "B"}, "A") || refsContainID([]any{123}, "123") {
		t.Fatal("refsContainID mismatch")
	}
}

func TestPlan371Group09_Hourglass_WatcherAndTimers(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	(&Scheduler{logger: logger}).startHourglassWatcher(context.Background(), nil)

	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	bud := goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{})
	(&Scheduler{projectRoot: root, logger: logger}).startHourglassWatcher(ctx, bud)
	cancel()

	hgDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "hourglass")
	s := &Scheduler{projectRoot: root, logger: logger}
	s.checkHourglassTimers(context.Background())

	mustMkdirAll(t, filepath.Join(hgDir, "subdir"))
	mustWriteFile(t, filepath.Join(hgDir, "ignore.txt"), []byte("x"))
	mustWriteFile(t, filepath.Join(hgDir, "bad.json"), []byte("{bad"))
	mustWriteFile(t, filepath.Join(hgDir, "badtime.json"), []byte(`{"expires_at":"nope"}`))
	future := mustMarshalJSON(t, hourglassTimerInfo{TaskID: "T-fut", ExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339)})
	mustWriteFile(t, filepath.Join(hgDir, "future.json"), future)

	expired := mustMarshalJSON(t, hourglassTimerInfo{
		TaskID: "T-stuck", PID: 0, ExpiresAt: time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
	})
	expiredPath := filepath.Join(hgDir, "stuck.json")
	mustWriteFile(t, expiredPath, expired)

	updated := false
	s.storage = &plan371G09StubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyTaskSteps: []any{map[string]any{objects.FieldKeyStatus: "pending"}}}, nil
		},
		updateFn: func(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
			updated = true
			return nil
		},
	}
	s.coordinationChannel = NewCoordinationChannel(root)
	s.checkHourglassTimers(context.Background())
	if !updated {
		t.Fatal("expected stuck task update")
	}
	if _, err := fileutil.Stat(expiredPath); err == nil {
		t.Fatal("expected expired hourglass file removed")
	}
}

func TestPlan371Group09_Hourglass_DeadlineAndSeatHeartbeat(t *testing.T) {
	t.Parallel()
	created := 0
	deferred := false
	stub := &plan371G09StubStorage{
		existsFn: func(context.Context, *pkgctx.SecurityContext, string) (bool, error) { return true, nil },
		listFn: func(context.Context, *pkgctx.SecurityContext, *plan371G09StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyStatus: "archived", objects.FieldKeyRelatedObjectRefs: []string{"ATK-1"}},
			}}, nil
		},
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyStatus: "in_progress", objects.FieldKeyTitle: strings.Repeat("x", 60)}, nil
		},
		createFn: func(context.Context, *pkgctx.SecurityContext, map[string]any) error {
			created++
			return nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, u map[string]any) error {
			if u[objects.FieldKeyStatus] == objects.ObjectStatusDeferred {
				deferred = true
			}
			return nil
		},
	}
	root, s, secCtx := newTestHourglassScheduler(t, stub)
	dlPath := filepath.Join(root, "dl.json")
	mustWriteFile(t, dlPath, []byte(`{}`))
	s.processExpiredHourglassTimer(context.Background(), secCtx, "dl.json", dlPath, hourglassTimerInfo{
		TaskID: "ATK-1", Kind: objects.KindAgentTask, Type: timerTypeDeadline,
	})
	if created != 1 || !deferred {
		t.Fatalf("expected escalation create=1 and deferred=true, got created=%d deferred=%v", created, deferred)
	}

	hbBad := filepath.Join(root, "seat_empty.json")
	mustWriteFile(t, hbBad, []byte(`{"task_id":"","claimed_by":""}`))
	s.handleMissedSeatHeartbeat(context.Background(), hbBad)

	hbPath := filepath.Join(root, "seat_hb.json")
	hbJSON := mustMarshalJSON(t, agentclaim.CheckinTimer{
		ClaimedBy:     "seat-1",
		ArmedAt:       time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339),
		LastCheckinAt: time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339),
	})
	mustWriteFile(t, hbPath, hbJSON)
	s.processExpiredHourglassTimer(context.Background(), secCtx, "seat-heartbeat-1.json", hbPath, hourglassTimerInfo{
		Type: agentclaim.TimerTypeSeatHeartbeat,
	})
}

func TestPlan371Group09_Hourglass_MissedCheckinAndSweep(t *testing.T) {
	t.Parallel()
	blockerCreated := 0
	var statuses []string
	stub := &plan371G09StubStorage{
		existsFn: func(context.Context, *pkgctx.SecurityContext, string) (bool, error) { return true, nil },
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "ATK-TERM":
				return map[string]any{objects.FieldKeyStatus: objects.ObjectStatusImplemented}, nil
			case "ATK-UNHELD":
				return map[string]any{objects.FieldKeyStatus: objects.ObjectStatusInProgress, objects.FieldKeyClaimedBy: ""}, nil
			case "PRI-DONE":
				return map[string]any{objects.FieldKeyStatus: objects.ObjectStatusCompleted}, nil
			default:
				return map[string]any{objects.FieldKeyStatus: objects.ObjectStatusInProgress, objects.FieldKeyClaimedBy: "agent-1"}, nil
			}
		},
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *plan371G09StorageCtx, f storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			if f.Kind == objects.KindRiskBlocker {
				return &storagepkg.QueryResult{}, nil
			}
			oldTime := time.Now().UTC().Add(-3 * time.Hour).Format(time.RFC3339)
			return &storagepkg.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "ATK-ORPHAN", objects.FieldKeyPriorityPlanRef: "PRI-DONE"},
				{objects.FieldKeyID: "ATK-STALE", objects.FieldKeyClaimedAt: oldTime},
			}}, nil
		},
		createFn: func(context.Context, *pkgctx.SecurityContext, map[string]any) error {
			blockerCreated++
			return nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, u map[string]any) error {
			if st, ok := u[objects.FieldKeyStatus].(string); ok {
				statuses = append(statuses, st)
			}
			return nil
		},
	}
	root, s, secCtx := newTestHourglassScheduler(t, stub)
	for _, id := range []string{"ATK-TERM", "ATK-UNHELD", "ATK-ACTIVE"} {
		p := filepath.Join(root, id+".json")
		mustWriteFile(t, p, mustMarshalJSON(t, agentclaim.CheckinTimer{TaskID: id, ClaimedBy: "agent-1", Misses: 2}))
		s.handleMissedCheckin(context.Background(), secCtx, p)
	}
	if blockerCreated != 1 {
		t.Fatalf("expected 1 silent claim blocker, got %d", blockerCreated)
	}
	s.sweepStaleAgentTasks(context.Background())
	if len(statuses) != 2 || statuses[0] != objects.ObjectStatusArchived || statuses[1] != objects.ObjectStatusError {
		t.Fatalf("unexpected sweep statuses: %v", statuses)
	}
}

func TestPlan371Group09_JobStateRegistry_LeaseAndCache(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	var nilLease *JobExecutionLease
	if nilLease.IsValid(now) || !(&JobExecutionLease{}).IsValid(now) || (&JobExecutionLease{ExpiresAt: now.Add(-time.Second)}).IsValid(now) {
		t.Fatal("JobExecutionLease.IsValid mismatch")
	}

	var nilReg *JobStateRegistry
	nilReg.SetFullCleanupTestHook(nil)
	nilReg.SetRetentionForTest(time.Hour)
	nilReg.SetObservabilityRecorder(nil)
	nilReg.InvalidateJobCache("J1")
	if nilReg.FullCleanupInFlight() || nilReg.StateDirForTest() != "" || nilReg.LocksDirForTest() != "" {
		t.Fatal("nil registry accessors must return zero values")
	}

	reg := NewJobStateRegistry(t.TempDir()).(*JobStateRegistry)
	if reg.StateDirForTest() == "" || reg.LocksDirForTest() == "" || reg.FullCleanupInFlight() {
		t.Fatal("unexpected non-nil registry accessor values")
	}
	if _, err := reg.GetExecutionState(""); err == nil {
		t.Fatal("expected error for empty jobID")
	}

	st := &JobExecutionState{JobID: "J-cache", ExecutionID: "E-1", State: jobExecutionStateInProgress, StartedAt: now, ProcessID: 1}
	if err := reg.UpdateState("", st); err != nil {
		t.Fatalf("UpdateState failed: %v", err)
	}
	if got, err := reg.GetState("J-cache"); err != nil || got == nil || got.ExecutionID != "E-1" {
		t.Fatalf("GetState mismatch: got=%v err=%v", got, err)
	}
	if lease, err := reg.GetActiveLease("J-cache"); err != nil || lease == nil {
		t.Fatalf("expected fallback active lease, got lease=%v err=%v", lease, err)
	}
	if list, err := reg.ListStates(); err != nil || len(list) != 1 {
		t.Fatalf("expected 1 in-progress state, got len=%d err=%v", len(list), err)
	}
	reg.InvalidateJobCache("J-cache")
	if got, err := reg.GetState("J-cache"); err != nil || got == nil {
		t.Fatalf("expected disk reload after InvalidateJobCache, got=%v err=%v", got, err)
	}
}

func TestPlan371Group09_JobStateRegistry_CompleteDeferAndSummarize(t *testing.T) {
	t.Parallel()
	reg := NewJobStateRegistry(t.TempDir()).(*JobStateRegistry)
	if err := reg.RegisterExecution("", "E1", 1); err == nil {
		t.Fatal("expected error for empty jobID")
	}
	if _, err := reg.RegisterExecutionWithLease("J1", "", 1, 10); err == nil {
		t.Fatal("expected error for empty executionID")
	}
	if err := reg.CompleteExecution("J1", "", "ok"); err == nil {
		t.Fatal("expected error for empty executionID")
	}
	if err := reg.DeferExecution("", "why", nil); err == nil {
		t.Fatal("expected error for empty jobID")
	}

	for _, tc := range []struct{ job, exec, res string }{
		{"J-ok", "E-ok", "completed"},
		{"J-fail", "E-fail", "failed"},
		{"J-skip", "E-skip", "skipped"},
	} {
		if err := reg.RegisterExecution(tc.job, tc.exec, 1); err != nil {
			t.Fatal(err)
		}
		j := tc.job
		if tc.job == "J-ok" {
			j = ""
		}
		if err := reg.CompleteExecution(j, tc.exec, tc.res); err != nil {
			t.Fatalf("CompleteExecution(%s) failed: %v", tc.exec, err)
		}
	}
	if err := reg.RegisterExecution("J-def", "E-def", 1); err != nil {
		t.Fatal(err)
	}
	until := time.Now().UTC().Add(time.Minute)
	if err := reg.DeferExecution("J-def", "busy", &until); err != nil {
		t.Fatalf("DeferExecution failed: %v", err)
	}
	sum, err := reg.Summarize(time.Nanosecond)
	if err != nil || sum.TotalFiles != 4 || sum.ByState[jobExecutionStateDeferred] != 1 {
		t.Fatalf("unexpected summary: %+v err=%v", sum, err)
	}
}

func TestPlan371Group09_JobStateRegistry_MigrationsAndSanitize(t *testing.T) {
	t.Parallel()
	reg := NewJobStateRegistry(t.TempDir()).(*JobStateRegistry)
	if sanitizeJobIDForPathSegment("") != "_unknown" || len(sanitizeJobIDForPathSegment(strings.Repeat("x", 210))) != 32 {
		t.Fatal("sanitizeJobIDForPathSegment mismatch")
	}
	if p := reg.stateFilePathForJobExecution("J1", strings.Repeat("e", 225)); !strings.HasSuffix(p, ".yaml") {
		t.Fatalf("unexpected long exec path: %s", p)
	}

	mustMkdirAll(t, reg.stateDir)
	flatSt := mustMarshalYAML(t, &JobExecutionState{JobID: "SCH-run-cmd-1", ExecutionID: "E-flat", State: jobExecutionStateCompleted})
	mustWriteFile(t, filepath.Join(reg.stateDir, "SCH-run-cmd-1-E-flat.yaml"), flatSt)
	if moved, err := reg.MigrateLegacyFlatStateFilesBestEffort(); err != nil || moved != 1 {
		t.Fatalf("expected 1 flat migrated, got moved=%d err=%v", moved, err)
	}

	unbDir := filepath.Join(reg.stateDir, "SCH-run-cmd-1")
	mustMkdirAll(t, unbDir)
	mustWriteFile(t, filepath.Join(unbDir, "E-flat.yaml"), flatSt)
	flatSt2 := mustMarshalYAML(t, &JobExecutionState{JobID: "SCH-run-cmd-1", ExecutionID: "E-flat2", State: jobExecutionStateCompleted})
	mustWriteFile(t, filepath.Join(unbDir, "E-flat2.yaml"), flatSt2)
	if _, err := readJobIDFromJobStateDir(unbDir); err != nil {
		t.Fatalf("readJobIDFromJobStateDir failed: %v", err)
	}
	if moved, err := reg.MigrateUnbucketedJobStateDirsBestEffort(); err != nil || moved < 1 {
		t.Fatalf("expected unbucketed migration, got moved=%d err=%v", moved, err)
	}

	for i := range maxCachedFileStates + 5 {
		reg.setCachedFileState(filepath.Join(reg.stateDir, string(rune('a'+i%26)), "k", string(rune(i))), time.Now(), 1, &JobExecutionState{JobID: "J"})
	}
}

func TestPlan371Group09_JobStateRegistry_RetentionAndCleanStaleLocks(t *testing.T) {
	t.Parallel()
	reg := NewJobStateRegistry(t.TempDir()).(*JobStateRegistry)
	rec := &plan371G09ObsRecorder{}
	reg.SetObservabilityRecorder(rec)
	reg.SetRetentionForTest(time.Minute)

	oldDone := time.Now().UTC().Add(-2 * time.Hour)
	oldState := &JobExecutionState{
		JobID: "J-ret", ExecutionID: "E-ret", State: jobExecutionStateCompleted,
		StartedAt: oldDone, CompletedAt: &oldDone,
	}
	if err := reg.writeStateAtomically(oldState); err != nil {
		t.Fatal(err)
	}
	if err := reg.cleanupCompletedBestEffort(); err != nil {
		t.Fatalf("cleanupCompletedBestEffort failed: %v", err)
	}
	if len(rec.recorded) == 0 {
		t.Fatal("expected observability metric recorded for retention cleanup")
	}

	if cleaned, err := (*JobStateRegistry)(nil).CleanStaleLocks(time.Minute); err != nil || cleaned != 0 {
		t.Fatalf("expected 0 for nil reg, got %d err=%v", cleaned, err)
	}
	if cleaned, err := reg.CleanStaleLocks(time.Minute); err != nil || cleaned != 0 {
		t.Fatalf("expected 0 for missing locksDir, got %d err=%v", cleaned, err)
	}

	mustMkdirAll(t, reg.locksDir)
	mustWriteFile(t, filepath.Join(reg.locksDir, "old.lock"), []byte(""))
	if cleaned, err := reg.CleanStaleLocks(-time.Second); err != nil || cleaned != 1 {
		t.Fatalf("expected 1 stale lock cleaned, got %d err=%v", cleaned, err)
	}
}

func TestPlan371Group09_OverlayAndJobLogWriter_Extra(t *testing.T) {
	logger := resetOverlayAndLogger(t)
	activeStub := &plan371G09StubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *plan371G09StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "B-off", objects.FieldKeyEnabled: false, objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "cache_invalidation"},
				{objects.FieldKeyID: "B-prop", objects.FieldKeyEnabled: true, objects.FieldKeyStatus: "proposed", objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "cache_invalidation"},
				{objects.FieldKeyID: "B-z", objects.FieldKeyPriority: 10, objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "cache_prewarm"},
				{objects.FieldKeyID: "B-a", objects.FieldKeyPriority: 10, objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyJobType: JobTypeCachePrewarm, objects.FieldKeyHandlerKey: "cache_invalidation"},
			}}, nil
		},
	}
	prewarmSchedulerHandlerBindingOverlay(context.Background(), activeStub, logger)
	if b := resolveJobTypeHandlerBuilder(JobTypeCachePrewarm); b == nil {
		t.Fatal("expected overlay builder")
	}

	fileRoot := filepath.Join(t.TempDir(), "file")
	mustWriteFile(t, fileRoot, []byte("x"))
	if _, err := GetOrCreateJobLogWriter(fileRoot, "job-err"); err == nil {
		t.Fatal("expected error for unwritable projectRoot")
	}
}

func TestPlan371Group09_Hourglass_EscalationAndEdgePaths(t *testing.T) {
	t.Parallel()
	root, s, secCtx := newTestHourglassScheduler(t, nil)

	s.recordSilentClaimBlocker(context.Background(), secCtx, "")
	s.escalateMissedDeadline(context.Background(), secCtx, "", "agent_task", "t")
	if hasOpenMissedDeadlineEscalation(context.Background(), nil, secCtx, "ATK-1") {
		t.Fatal("expected false for nil store")
	}

	badTimer := filepath.Join(root, "bad_timer.json")
	mustWriteFile(t, badTimer, []byte("{bad"))
	s.handleMissedCheckin(context.Background(), secCtx, badTimer)

	s.storage = &plan371G09StubStorage{
		existsFn: func(context.Context, *pkgctx.SecurityContext, string) (bool, error) { return false, nil },
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return nil, errors.New("not found")
		},
	}
	s.recordSilentClaimBlocker(context.Background(), secCtx, "ATK-MISS")
	s.escalateMissedDeadline(context.Background(), secCtx, "ATK-MISS", "agent_task", "t")
	missingTimer := filepath.Join(root, "miss_timer.json")
	mustWriteFile(t, missingTimer, []byte(`{"task_id":"ATK-MISS"}`))
	s.handleMissedCheckin(context.Background(), secCtx, missingTimer)

	s.storage = &plan371G09StubStorage{
		existsFn: func(context.Context, *pkgctx.SecurityContext, string) (bool, error) { return true, nil },
		listFn: func(context.Context, *pkgctx.SecurityContext, *plan371G09StorageCtx, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
			return &storagepkg.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyStatus: "open", objects.FieldKeyTitle: missedDeadlineEscalationTitlePrefix + "x", objects.FieldKeyDescription: "about ATK-DUP"},
			}}, nil
		},
	}
	s.recordSilentClaimBlocker(context.Background(), secCtx, "ATK-DUP")
	s.ensureMissedDeadlineEscalation(context.Background(), secCtx, "ATK-DUP", "agent_task", "t")
}

func TestPlan371Group09_JobStateRegistry_LegacyLayoutsAndWait(t *testing.T) {
	t.Parallel()
	reg := NewJobStateRegistry(t.TempDir()).(*JobStateRegistry)

	mustMkdirAll(t, reg.stateDir)
	oldStart := time.Now().UTC().Add(-2 * time.Hour)
	flatInProg := mustMarshalYAML(t, &JobExecutionState{
		JobID: "J-flat", ExecutionID: "E-flat-1", State: jobExecutionStateInProgress, StartedAt: oldStart,
	})
	mustWriteFile(t, filepath.Join(reg.stateDir, "J-flat-E-flat-1.yaml"), flatInProg)
	if lease, err := reg.GetActiveLease("J-flat"); err != nil || lease != nil {
		t.Fatalf("expected nil lease for >1h fallback, got lease=%v err=%v", lease, err)
	}
	if err := reg.DeferExecution("J-flat", "legacy-defer", nil); err != nil {
		t.Fatalf("DeferExecution legacy flat failed: %v", err)
	}

	nestedDir := filepath.Join(reg.stateDir, "J-nested")
	mustMkdirAll(t, nestedDir)
	nestedSt := mustMarshalYAML(t, &JobExecutionState{
		JobID: "J-nested", ExecutionID: "E-nest-1", State: jobExecutionStateInProgress, StartedAt: time.Now().UTC(),
		Lease: &JobExecutionLease{JobID: "J-nested", ExecutionID: "E-nest-1", ExpiresAt: time.Now().UTC().Add(time.Minute)},
	})
	mustWriteFile(t, filepath.Join(nestedDir, "E-nest-1.yaml"), nestedSt)
	if lease, err := reg.GetActiveLease("J-nested"); err != nil || lease == nil {
		t.Fatalf("expected valid explicit lease from legacy nested dir, got %v err=%v", lease, err)
	}

	reg.SetRetentionForTest(time.Minute)
	reg.ScheduleFullRetentionCleanupForTest()
	reg.WaitForRetentionCleanup()
	(*JobStateRegistry)(nil).WaitForRetentionCleanup()
}
