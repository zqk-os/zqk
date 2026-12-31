package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type p371StorageCtx = storagepkg.StorageContext

type p371G07StorageStub struct {
	storagepkg.ObjectStorageProvider
	data      map[string]map[string]any
	createErr error
	updateErr error
	listErr   error
	failOnID  string
}

func newP371G07StorageStub() *p371G07StorageStub {
	return &p371G07StorageStub{data: make(map[string]map[string]any)}
}

func (s *p371G07StorageStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ *p371StorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []map[string]any
	for _, obj := range s.data {
		if filter.Kind == "" || obj[objects.FieldKeyKind] == filter.Kind {
			out = append(out, obj)
		}
	}
	return &storagepkg.QueryResult{Objects: out}, nil
}

func (s *p371G07StorageStub) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	id, _ := obj[objects.FieldKeyID].(string)
	if s.createErr != nil && (s.failOnID == "" || strings.Contains(id, s.failOnID)) {
		return s.createErr
	}
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Create(ctx, secCtx, obj)
	}
	s.data[id] = obj
	return nil
}

func (s *p371G07StorageStub) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Read(ctx, secCtx, id)
	}
	if obj, ok := s.data[id]; ok {
		return obj, nil
	}
	return nil, fileutil.ErrNotExist
}

func (s *p371G07StorageStub) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, obj map[string]any) error {
	if s.updateErr != nil && (s.failOnID == "" || strings.Contains(id, s.failOnID)) {
		return s.updateErr
	}
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Update(ctx, secCtx, id, obj)
	}
	s.data[id] = obj
	return nil
}

func (s *p371G07StorageStub) Delete(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, hard bool) error {
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Delete(ctx, secCtx, id, hard)
	}
	delete(s.data, id)
	return nil
}

func p371MustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func newP371G07EmergencyHandler(t *testing.T) (string, *EmergencyManagerHandler) {
	t.Helper()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	return root, NewEmergencyManagerHandler(root, logger).(*EmergencyManagerHandler)
}

func TestPlan371Group07_CapacityScaling_CreateUpdateAndErrors(t *testing.T) {
	root := t.TempDir()
	st := newP371G07StorageStub()
	h := NewCapacityScalingHandler(st, root)
	ctx := context.Background()

	p371MustNoErr(t, h.Execute(ctx, &ScheduledJob{ID: "SCH-CAP-1"}))
	p371MustNoErr(t, h.Execute(ctx, &ScheduledJob{ID: "SCH-CAP-1"}))

	stErr := newP371G07StorageStub()
	stErr.createErr = errors.New("create boom")
	stErr.failOnID = "COMPUTE"
	if err := NewCapacityScalingHandler(stErr, root).Execute(ctx, nil); err == nil {
		t.Fatal("expected compute create error")
	}

	stErr2 := newP371G07StorageStub()
	stErr2.createErr = errors.New("storage boom")
	stErr2.failOnID = "STORAGE"
	if err := NewCapacityScalingHandler(stErr2, root).Execute(ctx, nil); err == nil {
		t.Fatal("expected storage create error")
	}

	stUpdErr := newP371G07StorageStub()
	p371MustNoErr(t, NewCapacityScalingHandler(stUpdErr, root).Execute(ctx, nil))
	stUpdErr.updateErr = errors.New("update boom")
	if err := NewCapacityScalingHandler(stUpdErr, root).Execute(ctx, nil); err == nil {
		t.Fatal("expected update error")
	}
}

func TestPlan371Group07_FileLockMetrics_Paths(t *testing.T) {
	ctx := context.Background()
	st := newP371G07StorageStub()
	h := NewFileLockMetricsCollectionHandler(st).(*FileLockMetricsCollectionHandler)

	job := &ScheduledJob{
		ID:                   "SCH-FLM-1",
		JobType:              JobTypeMetricsCollection,
		MaxRuntimeSeconds:    10,
		EnvironmentVariables: map[string]string{EnvKeyCollectionWindow: "30m"},
	}
	p371MustNoErr(t, h.Execute(ctx, job))
	p371MustNoErr(t, h.executeMetricsCollectionCore(ctx, job))

	jobBadEnv := &ScheduledJob{
		ID:                   "SCH-FLM-2",
		JobType:              JobTypeMetricsCollection,
		EnvironmentVariables: map[string]string{EnvKeyCollectionWindow: "not-a-duration"},
	}
	p371MustNoErr(t, h.executeMetricsCollectionCore(ctx, jobBadEnv))

	dlCtx, dlCancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer dlCancel()
	if err := h.executeMetricsCollectionCore(dlCtx, job); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}

	cCtx, cCancel := context.WithCancel(ctx)
	cCancel()
	if err := h.executeMetricsCollectionCore(cCtx, job); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPlan371Group07_CapSentinel_ErrorAndFallbackPaths(t *testing.T) {
	tempDir := t.TempDir()
	st := newP371G07StorageStub()
	stateDir := filepath.Join(tempDir, paths.ProjectDataDir, paths.StateDir)
	p371MustNoErr(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	p371MustNoErr(t, fileutil.WriteFile(filepath.Join(stateDir, CapStagePendingFile), []byte("{bad json"), paths.FilePerm600))
	secCtx := pkgctx.NewSystemSecurityContext()
	p371MustNoErr(t, st.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:         "PROMPT-SENTINEL",
		objects.FieldKeyKind:       "prompt",
		objects.FieldKeyTitle:      "CAP Sentinel",
		objects.FieldKeyPromptBody: "DIRECTIVE:",
	}))
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	h := NewCapOrchestratorHandler(st, tempDir, logger).(*CapOrchestratorHandler)

	dummyExe := filepath.Join(tempDir, "zqk-dummy")
	p371MustNoErr(t, fileutil.WriteDurableExecutableFile(dummyExe, []byte("#!/bin/sh\necho '{\"status\":\"ok\"}'\n")))

	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	p371MustNoErr(t, h.executeSentinelStage(cCtx, dummyExe))

	stErr := newP371G07StorageStub()
	stErr.listErr = errors.New("list boom")
	hErr := NewCapOrchestratorHandler(stErr, tempDir, logger).(*CapOrchestratorHandler)
	p371MustNoErr(t, hErr.executeSentinelStage(context.Background(), "/nonexistent/zqk"))
	if _, err := hErr.readStateFile(capMorningReportFile); err != nil {
		t.Fatalf("expected morning report to be written: %v", err)
	}
}

func TestPlan371Group07_EmergencyManager_Branches(t *testing.T) {
	var nilH *EmergencyManagerHandler
	if err := nilH.Execute(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil handler")
	}

	cases := []struct {
		name      string
		job       *ScheduledJob
		wantAllow bool
	}{
		{"nil_job", nil, false},
		{"bool_true", &ScheduledJob{Metadata: map[string]any{"allow_stash": true}}, true},
		{"str_1", &ScheduledJob{Metadata: map[string]any{"allow_stash": "1"}}, true},
		{"str_true", &ScheduledJob{Metadata: map[string]any{"allow_stash": "TRUE"}}, true},
		{"int_default", &ScheduledJob{Metadata: map[string]any{"allow_stash": 42}}, false},
	}
	for _, tc := range cases {
		if got := emergencyAllowStash(tc.job); got != tc.wantAllow {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.wantAllow)
		}
	}

	_, h := newP371G07EmergencyHandler(t)
	now := time.Date(2026, 8, 5, 12, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	h.readFailure = func() (capFailureSnapshot, error) {
		return capFailureSnapshot{ConsecutiveFailures: 1, LastFailure: "2026-08-05T11:00:00Z"}, nil
	}
	h.lastCAPSuccess = func() (time.Time, bool) { return now.Add(-2 * time.Hour), true }
	h.gitStatusDirty = func() (bool, error) { return true, errors.New("git status failed") }
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: "SCH-EM-1"}))

	h.lastCAPSuccess = func() (time.Time, bool) { return time.Time{}, false }
	h.gitStatusDirty = func() (bool, error) { return true, nil }
	h.gitStash = func(string) error { return errors.New("stash failed") }
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: "SCH-EM-2", Metadata: map[string]any{"allow_stash": "true"}}))

	h.gitStatusDirty = func() (bool, error) { return false, nil }
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: "SCH-EM-3"}))
}

func TestPlan371Group07_EmergencyManager_ReadersAndGit(t *testing.T) {
	root, h := newP371G07EmergencyHandler(t)

	if _, err := h.readCAPFailureTracker(); err == nil {
		t.Fatal("expected error for missing tracker")
	}
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	p371MustNoErr(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	p371MustNoErr(t, fileutil.WriteFile(filepath.Join(stateDir, capFailureTrackerFile), []byte("{bad"), paths.FilePerm600))
	if _, err := h.readCAPFailureTracker(); err == nil {
		t.Fatal("expected error for invalid json")
	}

	if _, ok := h.readLastCAPSuccessFromEvents(); ok {
		t.Fatal("expected false for missing events file")
	}
	evPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "scheduler", CapOrchestratorJobID, CapOrchestratorJobID+".events.jsonl")
	p371MustNoErr(t, fileutil.MkdirAll(filepath.Dir(evPath), paths.DirPerm755))
	lines := strings.Join([]string{
		"",
		"{not-json",
		`{"event_type":"started","timestamp":"2026-08-05T10:00:00Z"}`,
		`{"event_type":"completed","timestamp":"2026-08-05T11:00:00.123456Z"}`,
	}, "\n")
	p371MustNoErr(t, fileutil.WriteFile(evPath, []byte(lines), paths.FilePerm600))
	if ts, ok := h.readLastCAPSuccessFromEvents(); !ok || ts.Year() != 2026 {
		t.Fatalf("expected valid timestamp, got ok=%v ts=%v", ok, ts)
	}

	if _, err := h.gitStatusDirtyDefault(); err == nil {
		t.Fatal("expected git status error in non-git dir")
	}
	if err := h.gitStashDefault("test"); err == nil {
		t.Fatal("expected git stash error in non-git dir")
	}
	if out, err := execwrap.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}
	if dirty, err := h.gitStatusDirtyDefault(); err != nil || !dirty {
		t.Fatalf("expected dirty git repo with untracked .zqk, got dirty=%v err=%v", dirty, err)
	}
}

func TestPlan371Group07_HourglassCleanup_Paths(t *testing.T) {
	h := NewHourglassCleanupHandler()
	h.SetProjectRoot("")
	p371MustNoErr(t, h.Execute(context.Background(), nil))

	root := t.TempDir()
	h2 := NewHourglassCleanupHandlerForProject(root)
	h2.slog = nil
	if h2.schedulerLog() == nil {
		t.Fatal("expected fallback schedulerLog")
	}

	job := &ScheduledJob{
		ID: "SCH-HG-1",
		EnvironmentVariables: map[string]string{
			"HOURGLASS_CUTOFF_MINUTES":    "10",
			"HOURGLASS_TARGET_SUBSTRINGS": "zqk_nonexistent_target_xyz, another_nonexistent",
		},
	}
	p371MustNoErr(t, h2.Execute(context.Background(), job))

	h3 := NewHourglassCleanupHandler()
	jobEnvRoot := &ScheduledJob{
		ID:                   "SCH-HG-2",
		EnvironmentVariables: map[string]string{zqkenv.ProjectRoot().Name(): root},
	}
	p371MustNoErr(t, h3.Execute(context.Background(), jobEnvRoot))

	if pathWithinProjectRoot("/foo", "") || pathWithinProjectRoot("", "/root") {
		t.Fatal("expected false for empty root/cand")
	}
	if !pathWithinProjectRoot("/foo", "/") || !pathWithinProjectRoot("/a/b", "/a/b") {
		t.Fatal("expected true for root match")
	}
	if pathWithinProjectRoot("/tmp/proj2/x", "/tmp/proj") {
		t.Fatal("expected false for sibling prefix")
	}
	if hourglassProcessBelongsToProjectRoot("go test", "/other", "") {
		t.Fatal("expected false for empty projectRoot")
	}
	if !hourglassProcessBelongsToProjectRoot("cmd --dir=/tmp/proj/sub rel", "", "/tmp/proj") {
		t.Fatal("expected true for =path arg inside root")
	}
}

func TestPlan371Group07_Aggregation_HelpersAndLock(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if aggregationHealthLogRoot(logger, "change_journal_entries") == nil {
		t.Fatal("expected non-nil change journal log root")
	}
	if healthLogEventListFailed("change_journal") == healthLogEventListFailed("audit") {
		t.Fatal("expected distinct list failed events")
	}
	if healthLogEventHashMismatchSample("change_journal") == healthLogEventHashMismatchSample("audit") {
		t.Fatal("expected distinct hash mismatch events")
	}
	if healthLogEventMetricsPotentialIssues("change_journal") == healthLogEventMetricsPotentialIssues("audit") {
		t.Fatal("expected distinct potential issues events")
	}

	if got := catchUpAgeLookback(0, 10*time.Minute); got != 10*time.Minute {
		t.Fatalf("catchUpAgeLookback got %v", got)
	}
	if got := metricLimitAuditEventLookback(time.Hour, 0, 5*time.Minute); got != 5*time.Minute {
		t.Fatalf("metricLimitAuditEventLookback(0) got %v", got)
	}
	if got := metricLimitAuditEventLookback(time.Hour, 2*time.Hour, 20*time.Minute); got != 20*time.Minute {
		t.Fatalf("metricLimitAuditEventLookback(2h,20m) got %v", got)
	}

	fields := auditAggregationRetentionOutcomeFields(time.Hour, 24*time.Hour, 12*time.Hour, 5, nil)
	if fields[OutcomeKeyAuditEventCountAtStart] != 5 {
		t.Fatalf("expected early count 5, got %v", fields)
	}
	if patch := auditAggregationDegradedSuccessOutcomePatch("", nil); patch != nil {
		t.Fatalf("expected nil patch for empty note, got %v", patch)
	}
	patch := auditAggregationDegradedSuccessOutcomePatch("partial", errors.New("hash err"))
	if patch[OutcomeKeyAggregationDegraded] != true || patch[OutcomeKeyAggregationDegradedError] != "hash err" {
		t.Fatalf("unexpected degraded patch: %v", patch)
	}

	if got := metricCreationTimeoutFromJobRuntime(0); got != "90s" {
		t.Fatalf("got %s, want 90s", got)
	}
	if got := metricCreationTimeoutFromJobRuntime(1200); got != "120s" {
		t.Fatalf("got %s, want 120s", got)
	}
	if normalizeDurationEnv("") != "" || normalizeDurationEnv("60") != "60s" || normalizeDurationEnv("12.5") != "12s" || normalizeDurationEnv("bad") != "bad" {
		t.Fatal("unexpected normalizeDurationEnv result")
	}
}

func TestPlan371Group07_Aggregation_SingletonAndPartialOutcome(t *testing.T) {
	root := t.TempDir()
	st := newP371G07StorageStub()
	h := NewAuditAggregationHandlerWithProjectRoot(st, root).(*AuditAggregationHandler)
	job := &ScheduledJob{ID: "SCH-AGG-1"}

	h.writeAuditAggregationPartialOutcome(job, map[string]float64{"p1": 1.0}, map[string]any{"k": "v"}, 1, 2, 3, 4, 0.5, map[string]any{"extra": true})
	logPhaseDurations(nil, "x", nil)

	rel, ok := h.acquireSingletonLock(job, job.ID)
	if !ok || rel == nil {
		t.Fatal("expected first lock acquire to succeed")
	}
	defer rel()

	if _, ok2 := h.acquireSingletonLock(job, job.ID); ok2 {
		t.Fatal("expected second lock acquire to be skipped")
	}

	hNoRoot := NewAuditAggregationHandler(st).(*AuditAggregationHandler)
	if rel3, ok3 := hNoRoot.acquireSingletonLock(job, job.ID); !ok3 || rel3 != nil {
		t.Fatal("expected empty root to proceed without lock")
	}

	if !runWithTimeout(context.Background(), time.Second, func() bool { return true }) {
		t.Fatal("expected runWithTimeout true")
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if runWithTimeout(cCtx, time.Second, func() bool { <-cCtx.Done(); return true }) {
		t.Fatal("expected runWithTimeout false on cancelled ctx")
	}
	if runWithTimeout(context.Background(), time.Millisecond, func() bool {
		<-time.After(50 * time.Millisecond)
		return true
	}) {
		t.Fatal("expected runWithTimeout false on timeout")
	}
}

type p371G07OIDBuilder struct{ err error }

func (b *p371G07OIDBuilder) BuildCache(_ context.Context, _ string, _ bool) error { return b.err }

type p371G07Scanner struct {
	n   int
	err error
}

func (s *p371G07Scanner) EnqueueAll(_ context.Context, _ string) (int, error) { return s.n, s.err }

func TestPlan371Group07_CachePrewarm_TiersAndEdgePaths(t *testing.T) {
	root := t.TempDir()
	st := newP371G07StorageStub()
	h := NewCachePrewarmHandler(nil, nil, st, root, nil).(*CachePrewarmHandler)

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shortCancel()
	p371MustNoErr(t, h.executeCachePrewarmCore(shortCtx, &ScheduledJob{ID: "SCH-PW-1"}))

	if d := tierTimeoutFromJob(shortCtx, time.Minute, 10*time.Second); d != time.Second {
		t.Fatalf("expected 1s clamp, got %v", d)
	}

	h.runParallelTier(context.Background(), "SCH-PW-2", 2, "test-tier", 5*time.Millisecond, 0, []tierTask{
		{
			GoroutineName: "p371_timeout_task",
			LogLabel:      "timeout task",
			Fn: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
		},
	})

	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	for _, fn := range []func(context.Context) error{
		h.prewarmObjectIDCache,
		h.prewarmEnqueueValidation,
		h.prewarmValidationStateCache,
		h.prewarmReverseReferenceIndex,
		h.prewarmFieldRegistry,
		h.prewarmSystemFieldsRegistry,
		h.prewarmJobTypeViewCache,
		h.prewarmPathAliasCache,
	} {
		p371MustNoErr(t, fn(cCtx))
	}

	h.objectIDCacheBuilder = &p371G07OIDBuilder{err: errors.New("oid err")}
	p371MustNoErr(t, h.prewarmObjectIDCache(context.Background()))
	h.objectIDCacheBuilder = &p371G07OIDBuilder{}
	p371MustNoErr(t, h.prewarmObjectIDCache(context.Background()))

	h.WithValidationScanner(&p371G07Scanner{err: errors.New("scan err")})
	p371MustNoErr(t, h.prewarmEnqueueValidation(context.Background()))
	h.WithValidationScanner(&p371G07Scanner{n: 0})
	p371MustNoErr(t, h.prewarmEnqueueValidation(context.Background()))
	h.WithValidationScanner(&p371G07Scanner{n: 3})
	p371MustNoErr(t, h.prewarmEnqueueValidation(context.Background()))

	hEmpty := NewCachePrewarmHandler(nil, nil, st, "", &p371G07OIDBuilder{}).(*CachePrewarmHandler)
	hEmpty.WithValidationScanner(&p371G07Scanner{n: 1})
	p371MustNoErr(t, hEmpty.prewarmObjectIDCache(context.Background()))
	p371MustNoErr(t, hEmpty.prewarmValidationStateCache(context.Background()))
	p371MustNoErr(t, hEmpty.prewarmEnqueueValidation(context.Background()))
	p371MustNoErr(t, hEmpty.prewarmReverseReferenceIndex(context.Background()))
}

func TestPlan371Group07_CapHeartbeat_GuardsAndStages(t *testing.T) {
	var nilH *CapHeartbeatHandler
	if err := nilH.Execute(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil CapHeartbeatHandler")
	}

	root := t.TempDir()
	st := newP371G07StorageStub()
	h := NewCapHeartbeatHandler(st, root, nil)
	now := time.Date(2026, 8, 5, 14, 30, 0, 0, time.UTC)
	h.now = func() time.Time { return now }

	jobWin := &ScheduledJob{
		ID:       CapHeartbeatJobID,
		Metadata: map[string]any{capHeartbeatMetadataSkipWindowsKey: "22:00-06:00, 14:00-15:00"},
	}
	p371MustNoErr(t, h.Execute(context.Background(), jobWin))
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	p371MustNoErr(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{Vendor: "codex", AgentID: "PER-1", AllowedTools: []string{"read"}})
	p371MustNoErr(t, err)
	_, err = gov.SetOperatorEngaged(true, "op", "testing")
	p371MustNoErr(t, err)
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}))

	_, err = gov.SetOperatorEngaged(false, "op", "done")
	p371MustNoErr(t, err)
	h.wakeFn = func(context.Context, string, primaryorch.Binding, primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		return primaryorch.WakeResult{}, errors.New("wake failed")
	}
	if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err == nil {
		t.Fatal("expected wake error")
	}

	budget := capHeartbeatDispatchBudget{Dispatches: []string{now.Add(-5 * time.Minute).Format(time.RFC3339)}}
	bBytes, err := json.Marshal(budget)
	p371MustNoErr(t, err)
	p371MustNoErr(t, fileutil.MkdirAll(filepath.Dir(h.dispatchBudgetPath()), paths.DirPerm755))
	p371MustNoErr(t, fileutil.WriteFile(h.dispatchBudgetPath(), bBytes, paths.FilePerm600))
	jobBudget := &ScheduledJob{
		ID:                   CapHeartbeatJobID,
		EnvironmentVariables: map[string]string{EnvKeyCAPHeartbeatMaxDispatchesPerHour: "1"},
	}
	p371MustNoErr(t, h.Execute(context.Background(), jobBudget))

	// Success dispatch when budget allows
	h.wakeFn = func(context.Context, string, primaryorch.Binding, primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		return primaryorch.WakeResult{DeliveredTo: "codex:PER-1", PermissionPosture: "default"}, nil
	}
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}))

	// Active turn lock -> SkippedBusy
	lockPath := paths.AgentRuntimeFile(root, capHeartbeatActiveTurnLockFile)
	p371MustNoErr(t, fileutil.MkdirAll(filepath.Dir(lockPath), paths.DirPerm755))
	p371MustNoErr(t, fileutil.WriteFile(lockPath, []byte("12345"), paths.FilePerm600))
	p371MustNoErr(t, h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}))
}

func TestPlan371Group07_CapHeartbeat_NextStepAndActionableWork(t *testing.T) {
	root := t.TempDir()
	st := newP371G07StorageStub()
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()
	p371MustNoErr(t, st.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "PRI-1",
		objects.FieldKeyKind:            objects.KindPriorityPlan,
		objects.FieldKeyBacklogItemRefs: []any{"BLI-1"},
	}))
	p371MustNoErr(t, st.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:     "BLI-1",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
	}))
	p371MustNoErr(t, st.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-2",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeyPriorityPlanRef: "priority_plan:PRI-1",
	}))
	p371MustNoErr(t, st.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:             "AGT-1",
		objects.FieldKeyKind:           objects.KindAgentTask,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeyBacklogItemRef: "BLI-1",
	}))

	h := NewCapHeartbeatHandler(st, root, nil)
	blis, tasks := h.inspectPlanActionableWork(ctx, "PRI-1")
	if len(blis) != 2 || len(tasks) != 1 {
		t.Fatalf("expected 2 BLIs and 1 task, got blis=%v tasks=%v", blis, tasks)
	}

	for _, stage := range []string{"cap_stage_review", "cap_stage_metrics", "cap_stage_self_improvement", "cap_stage_sentinel", "other"} {
		_, step := h.computeNextStepForStage(ctx, nil, stage, "hold")
		if step == "" {
			t.Fatalf("expected non-empty next step for stage %s", stage)
		}
	}

	if got := formatCAPNextStepIDs([]string{"a", "b", "c", "d"}, 2); !strings.Contains(got, "+2 more") {
		t.Fatalf("unexpected formatCAPNextStepIDs: %s", got)
	}
	if got := sanitizeCAPHeartbeatSeatToken("PER/seat:1!"); got != "PER_seat_1" {
		t.Fatalf("unexpected seat token: %s", got)
	}
	if _, ok := matchCAPHeartbeatSkipWindow(time.Date(2026, 8, 5, 23, 30, 0, 0, time.UTC), "bad, 10:00-10:00, 22:00-06:00"); !ok {
		t.Fatal("expected midnight wrap-around skip window match")
	}
}
