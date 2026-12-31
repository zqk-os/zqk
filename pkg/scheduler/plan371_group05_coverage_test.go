package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pipeline"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func mustNoErr(t *testing.T, err error, msg string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", msg, err)
	}
}

func writePlan371File(t *testing.T, path string, data []byte) {
	t.Helper()
	mustNoErr(t, fileutil.EnsureDir(filepath.Dir(path)), "ensure dir")
	mustNoErr(t, fileutil.WriteSecureFile(path, data), "write file")
}

func newPlan371TickHandler(t *testing.T) (*ConvergenceSessionTickHandler, string) {
	t.Helper()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	return &ConvergenceSessionTickHandler{projectRoot: root, logger: logger}, root
}

func newPlan371Storage(t *testing.T) (storagepkg.ObjectStorageProvider, string) {
	t.Helper()
	env := setupSchedulerCompleteTestEnvironment(t, &schedulerTestEnvOptions{
		NoopStorageMetrics: true,
		DisableAuditBuffer: true,
	})
	sp, ok := env.Storage.(storagepkg.ObjectStorageProvider)
	if !ok {
		t.Fatal("storage is not ObjectStorageProvider")
	}
	return sp, env.TestRoot
}

func createPlan371CVS(t *testing.T, sp storagepkg.ObjectStorageProvider, id, status, title, updatedAt string) map[string]any {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyID:               id,
		objects.FieldKeyKind:             objects.KindConvergenceSession,
		objects.FieldKeySchemaVersion:    objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:           status,
		objects.FieldKeyTitle:            title,
		objects.FieldKeyCurrentPhase:     "c1_scope",
		objects.FieldKeyHypothesis:       "hypothesis",
		objects.FieldKeyDesiredEndState:  "desired end state",
		objects.FieldKeyOutcomeCharacter: "pending",
		objects.FieldKeyDeltaAssessment:  "unknown",
	}
	if updatedAt != "" {
		obj[objects.FieldKeyUpdatedAt] = updatedAt
	}
	ctx := storagepkg.WithSyncCreateForKind(context.Background(), objects.KindConvergenceSession)
	mustNoErr(t, sp.Create(ctx, pkgctx.NewSystemSecurityContext(), obj), "create CVS "+id)
	return obj
}

func createPlan371TickJob(t *testing.T, sp storagepkg.ObjectStorageProvider, envVars map[string]any) {
	t.Helper()
	job := map[string]any{
		objects.FieldKeyID:                   CVSPipelineTickJobID,
		objects.FieldKeyKind:                 objects.KindSchedulerJob,
		objects.FieldKeySchemaVersion:        objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:               "active",
		objects.FieldKeyTitle:                "CVS Pipeline Tick",
		objects.FieldKeyJobType:              JobTypeConvergenceSessionTick,
		objects.FieldKeyEnvironmentVariables: envVars,
	}
	ctx := storagepkg.WithSyncCreateForKind(context.Background(), objects.KindSchedulerJob)
	mustNoErr(t, sp.Create(ctx, pkgctx.NewSystemSecurityContext(), job), "create tick job")
}

func updatePlan371TickEnv(t *testing.T, sp storagepkg.ObjectStorageProvider, envVars map[string]any) {
	t.Helper()
	err := sp.Update(context.Background(), pkgctx.NewSystemSecurityContext(), CVSPipelineTickJobID, map[string]any{
		objects.FieldKeyEnvironmentVariables: envVars,
	})
	mustNoErr(t, err, "update tick job env")
}

func assertTickJobTarget(t *testing.T, sp storagepkg.ObjectStorageProvider, want string) {
	t.Helper()
	job, err := sp.Read(context.Background(), pkgctx.NewSystemSecurityContext(), CVSPipelineTickJobID)
	mustNoErr(t, err, "read tick job")
	env, _ := job[objects.FieldKeyEnvironmentVariables].(map[string]any)
	if got := FieldAsString(env[EnvKeyConvergenceSessionID]); got != want {
		t.Fatalf("CONVERGENCE_SESSION_ID = %q, want %q", got, want)
	}
}

func TestPlan371Group05_ConvergenceHealthMissing_StreakAndBudget(t *testing.T) {
	t.Parallel()
	if got := parseHealthFileMissingSkipBudget(&ScheduledJob{}); got != 0 {
		t.Fatalf("empty budget = %d, want 0", got)
	}
	for _, bad := range []string{"abc", "-3"} {
		job := &ScheduledJob{EnvironmentVariables: map[string]string{EnvKeyHealthFileMissingSkipBudget: bad}}
		if got := parseHealthFileMissingSkipBudget(job); got != 0 {
			t.Fatalf("budget(%q) = %d, want 0", bad, got)
		}
	}
	withHealthMissingStreakMap("", func(string, map[string]int) {
		t.Fatal("expected no-op for empty projectRoot")
	})
	root := t.TempDir()
	p := healthMissingStreakFilePath(root)
	writePlan371File(t, p, []byte("not-json"))
	if m := loadHealthMissingStreakMap(p); len(m) != 0 {
		t.Fatalf("expected empty map on bad json, got %v", m)
	}
	if n := bumpHealthMissingSkipStreak(root, ""); n != 0 {
		t.Fatalf("empty job bump = %d, want 0", n)
	}
	bumpHealthMissingSkipStreak(root, "job-a")
	bumpHealthMissingSkipStreak(root, "job-b")
	resetHealthMissingStreakForJob(root, "")
	resetHealthMissingStreakForJob(root, "job-missing")
	resetHealthMissingStreakForJob(root, "job-a")
	if m := loadHealthMissingStreakMap(p); len(m) != 1 || m["job-b"] != 1 {
		t.Fatalf("expected only job-b remaining, got %v", m)
	}
}

func TestPlan371Group05_ConvergenceHealthMissing_ResolveModes(t *testing.T) {
	t.Parallel()
	h, root := newPlan371TickHandler(t)
	cases := []struct {
		name     string
		mode     string
		wantDone bool
		wantErr  bool
	}{
		{name: "empty_baseline", mode: healthFileMissingModeEmptyBaseline, wantDone: false, wantErr: false},
		{name: "skip_with_logger", mode: healthFileMissingModeSkip, wantDone: true, wantErr: false},
		{name: "invalid_mode", mode: "bogus_mode", wantDone: false, wantErr: true},
	}
	for _, tc := range cases {
		job := &ScheduledJob{ID: "SCH-m", EnvironmentVariables: map[string]string{EnvKeyHealthFileMissing: tc.mode}}
		_, done, err := h.ResolveTestBundleHealthLinesForTickForTest(context.Background(), job, 10)
		if (err != nil) != tc.wantErr || done != tc.wantDone {
			t.Fatalf("%s: got done=%v err=%v, want done=%v err=%v", tc.name, done, err, tc.wantDone, tc.wantErr)
		}
	}
	mustNoErr(t, fileutil.EnsureDir(TestHealthFilePath(root)), "mkdir health dir")
	if _, _, err := h.ResolveTestBundleHealthLinesForTickForTest(context.Background(), &ScheduledJob{ID: "SCH-dir"}, 10); err == nil {
		t.Fatal("expected error when health.jsonl is a directory")
	}
	badRoot := t.TempDir()
	writePlan371File(t, filepath.Dir(TestHealthFilePath(badRoot)), []byte("file"))
	h2 := &ConvergenceSessionTickHandler{projectRoot: badRoot, logger: h.logger}
	if _, _, err := h2.ResolveTestBundleHealthLinesForTickForTest(context.Background(), &ScheduledJob{ID: "SCH-stat"}, 10); err == nil {
		t.Fatal("expected stat error when parent is a file")
	}
}

func TestPlan371Group05_ConvergencePhaseRouter_ProfilesAndDeltas(t *testing.T) {
	t.Parallel()
	if res := RouteConvergencePhase(nil, string(PhaseC1Scope), ""); res.MeasurementImpliedPhase != PhaseC1Scope || len(res.Notes) == 0 {
		t.Fatalf("unexpected nil-snap result: %+v", res)
	}
	if notes := schedulerFastNotes(nil); notes != nil {
		t.Fatalf("expected nil notes for nil snap, got %v", notes)
	}
	variants := []string{
		"", "default", "scheduler_fast", "coordinator_async", "code_quality_go_matrix",
		"code_quality_drift_and_standardization", "vetting_matrix_c6",
		"expertise_docs_and_alpha_prep", "bli_documentation_delivery", "product_delivery_datacell", "custom_xyz",
	}
	for _, fv := range variants {
		snap := &TestConvergenceSnapshot{DeltaAssessment: "trending_away"}
		res := RouteConvergencePhase(snap, string(PhaseC1Scope), fv)
		if res.MeasurementImpliedPhase != PhaseC4Act || res.PhaseAlignment != "session_behind" {
			t.Fatalf("variant %q: got %+v", fv, res)
		}
		if fv == "coordinator_async" && !res.RequestAsyncEvaluation {
			t.Fatalf("expected RequestAsyncEvaluation for coordinator_async")
		}
	}
}

func TestPlan371Group05_ConvergencePhaseRouter_AlignmentsAndMap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		delta, cur, wantAlign string
		ready                 bool
		wantPhase             ConvergencePhase
	}{
		{delta: "unknown", cur: "", wantPhase: PhaseC1Scope, wantAlign: ""},
		{delta: "trending_toward", cur: string(PhaseC5Verify), wantPhase: PhaseC5Verify, wantAlign: "aligned"},
		{delta: "neutral", ready: true, cur: string(PhaseC6Exit), wantPhase: PhaseC6Exit, wantAlign: "aligned"},
		{delta: "neutral", ready: false, cur: string(PhaseC6Exit), wantPhase: PhaseC5Verify, wantAlign: "session_ahead"},
		{delta: "other", cur: "bad_phase", wantPhase: PhaseC1Scope, wantAlign: "unknown"},
	}
	for _, tc := range cases {
		res := RouteConvergencePhase(&TestConvergenceSnapshot{DeltaAssessment: tc.delta, ReadyForSessionCompletion: tc.ready}, tc.cur, "default")
		if res.MeasurementImpliedPhase != tc.wantPhase || res.PhaseAlignment != tc.wantAlign {
			t.Fatalf("%+v: got phase=%q align=%q", tc, res.MeasurementImpliedPhase, res.PhaseAlignment)
		}
	}
	if got := phaseAlignment("invalid", PhaseC1Scope); got != "unknown" {
		t.Fatalf("expected unknown alignment, got %q", got)
	}
	if next := allowedNextPhases(PhaseC6Exit); next != nil {
		t.Fatalf("expected nil next for C6, got %v", next)
	}
	if next := allowedNextPhases("invalid"); next != nil {
		t.Fatalf("expected nil next for invalid, got %v", next)
	}
	if m, err := PhaseRouterResultAsMap(nil); err != nil || m != nil {
		t.Fatalf("nil as map: got m=%v err=%v", m, err)
	}
	m, err := PhaseRouterResultAsMap(RouteConvergencePhase(&TestConvergenceSnapshot{DeltaAssessment: "unknown"}, "", ""))
	if err != nil || m["routing_profile"] != "default" {
		t.Fatalf("as map failed: m=%v err=%v", m, err)
	}
}

func TestPlan371Group05_ConvergenceTerminalTick_FollowUpReasons(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		snap       *TestConvergenceSnapshot
		wantReason string
	}{
		{name: "failing_fps", snap: &TestConvergenceSnapshot{FailingFingerprintsNow: []string{"fp1"}, PrimaryMeasurementOutcome: "yields_convergence"}, wantReason: "failing_fingerprints_now"},
		{name: "queue_pending", snap: &TestConvergenceSnapshot{TriggerQueuePending: 2, PrimaryMeasurementOutcome: "yields_convergence"}, wantReason: "trigger_queue_pending"},
		{name: "not_ready_note", snap: &TestConvergenceSnapshot{ReadyForSessionCompletion: false, SessionCompletionNote: "blocked", PrimaryMeasurementOutcome: "yields_convergence"}, wantReason: "session_completion_not_ready"},
		{name: "trending_away", snap: &TestConvergenceSnapshot{DeltaAssessment: "trending_away", PrimaryMeasurementOutcome: "yields_convergence"}, wantReason: "delta_trending_away"},
		{name: "primary_outcome", snap: &TestConvergenceSnapshot{PrimaryMeasurementOutcome: "diverging"}, wantReason: "primary_measurement:diverging"},
	}
	for _, tc := range cases {
		ok, reasons := convergenceTerminalFollowUpNeeded(tc.snap)
		if !ok || len(reasons) == 0 || reasons[0] != tc.wantReason {
			t.Fatalf("%s: got ok=%v reasons=%v, want %q", tc.name, ok, reasons, tc.wantReason)
		}
	}
}

func TestPlan371Group05_ConvergenceTerminalTick_ExecuteAndMarker(t *testing.T) {
	t.Parallel()
	h, root := newPlan371TickHandler(t)
	mustNoErr(t, h.ExecuteTerminalConvergenceSessionTickForTest(context.Background(), nil, nil, "CVS-1", nil, nil), "nil job")
	job := &ScheduledJob{ID: "SCH-term", EnvironmentVariables: map[string]string{EnvKeyConvergenceTickSpawnFollowupDraft: "true"}}
	snap := &TestConvergenceSnapshot{
		HealthWatermarkRFC3339: "2026-08-02T12:00:00Z", HadFailureInWindow: true,
		NextActionHint: "rerun failing suite", SuggestedRerunByFingerprint: map[string][]string{"fp1": {"go test ./..."}},
	}
	obj := map[string]any{objects.FieldKeyStatus: "completed"}
	mustNoErr(t, h.ExecuteTerminalConvergenceSessionTickForTest(context.Background(), nil, job, "CVS-1", obj, snap), "followup warn")
	quietSnap := &TestConvergenceSnapshot{HealthWatermarkRFC3339: "2026-08-02T12:01:00Z", ReadyForSessionCompletion: true}
	mustNoErr(t, h.ExecuteTerminalConvergenceSessionTickForTest(context.Background(), nil, job, "CVS-1", obj, quietSnap), "quiet")
	dupObj := map[string]any{objects.FieldKeyStatus: "completed", objects.FieldKeyLastMeasurementAt: "2026-08-02T12:01:00Z"}
	mustNoErr(t, h.ExecuteTerminalConvergenceSessionTickForTest(context.Background(), nil, job, "CVS-1", dupObj, quietSnap), "duplicate watermark")
	mp := terminalFollowupSpawnMarkerFile(root, "CVS-1", "2026-08-02T12:00:00Z")
	if _, err := readTerminalFollowupMarker(mp); err == nil {
		t.Fatal("expected error reading missing marker")
	}
	mustNoErr(t, writeTerminalFollowupMarker(mp, &terminalFollowupMarker{PriorSessionID: "CVS-1", NewSessionID: "CVS-2", HealthWatermark: "wm"}), "write marker")
	if m, err := readTerminalFollowupMarker(mp); err != nil || m.NewSessionID != "CVS-2" {
		t.Fatalf("marker roundtrip: m=%+v err=%v", m, err)
	}
	if draft := buildFollowupDraftConvergenceSessionObject("CVS-1", map[string]any{}, nil); draft[objects.FieldKeyTitle] != "Follow-up convergence session" {
		t.Fatalf("unexpected default title: %v", draft[objects.FieldKeyTitle])
	}
}

func TestPlan371Group05_ConvergenceTerminalTick_SpawnDraftStorage(t *testing.T) {
	sp, root := newPlan371Storage(t)
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	h := &ConvergenceSessionTickHandler{storage: sp, projectRoot: root, logger: logger}
	if id, err := h.MaybeSpawnTerminalFollowupDraftForTest(ctx, secCtx, nil, "CVS-1", map[string]any{}, &TestConvergenceSnapshot{}); err != nil || id != "" {
		t.Fatalf("empty wm: id=%q err=%v", id, err)
	}
	nilStorageH := &ConvergenceSessionTickHandler{storage: nil, projectRoot: root, logger: logger}
	if id, err := nilStorageH.MaybeSpawnTerminalFollowupDraftForTest(ctx, secCtx, &ScheduledJob{ID: "SCH-1"}, "CVS-1", map[string]any{}, &TestConvergenceSnapshot{HealthWatermarkRFC3339: "2026-08-02T12:00:00Z"}); err != nil || id != "" {
		t.Fatalf("nil storage: id=%q err=%v", id, err)
	}
	priorID := "CVS-1776000000000000011-a1b2c3d4"
	prior := createPlan371CVS(t, sp, priorID, "completed", "Prior", "")
	job := &ScheduledJob{ID: "SCH-term", EnvironmentVariables: map[string]string{EnvKeyConvergenceTickSpawnFollowupDraft: "true"}}
	snap := &TestConvergenceSnapshot{HealthWatermarkRFC3339: "2026-08-02T13:00:00Z", HadFailureInWindow: true}
	mustNoErr(t, h.ExecuteTerminalConvergenceSessionTickForTest(ctx, secCtx, job, priorID, prior, snap), "execute spawn")
	id1, err := h.MaybeSpawnTerminalFollowupDraftForTest(ctx, secCtx, job, priorID, prior, snap)
	if err != nil || id1 == "" {
		t.Fatalf("expected existing marker id, got id=%q err=%v", id1, err)
	}
	if _, err := h.MaybeSpawnTerminalFollowupDraftForTest(ctx, secCtx, job, "CVS-1776000000000000099-deadbeef", prior, &TestConvergenceSnapshot{HealthWatermarkRFC3339: "2026-08-02T14:00:00Z"}); err == nil {
		t.Fatal("expected reference error for missing prior session")
	}
}

func TestPlan371Group05_CoordinationChannel_EdgeAndMigration(t *testing.T) {
	t.Parallel()
	var nilCC *CoordinationChannel
	if ch := nilCC.Subscribe(); ch == nil {
		t.Fatal("expected closed channel from nil Subscribe")
	} else if _, ok := <-ch; ok {
		t.Fatal("expected closed channel")
	}
	if err := nilCC.PublishEvent(Event{Type: "x"}); err == nil {
		t.Fatal("expected error from nil PublishEvent")
	}
	if err := nilCC.WatchEvents(context.Background()); err == nil {
		t.Fatal("expected error from nil WatchEvents")
	}
	if err := migrateLegacyEventLog("", "/tmp/a"); err != nil {
		t.Fatalf("empty path migrate: %v", err)
	}
	root := t.TempDir()
	eventsDir := filepath.Join(root, ".zqk", "scheduler", "events")
	writePlan371File(t, filepath.Join(eventsDir, "events.log"), []byte(`{"type":"legacy"}`+"\n"))
	cc := NewCoordinationChannel(root)
	if _, err := fileutil.Stat(filepath.Join(eventsDir, "coordination-bus.jsonl")); err != nil {
		t.Fatalf("expected migrated coordination-bus.jsonl: %v", err)
	}
	if err := cc.PublishEvent(Event{Type: "bad", Metadata: map[string]any{"ch": make(chan int)}}); err == nil {
		t.Fatal("expected marshal error for chan in metadata")
	}
}

func startPlan371Watch(t *testing.T) (*CoordinationChannel, string, context.CancelFunc, <-chan error) {
	t.Helper()
	root := t.TempDir()
	cc := NewCoordinationChannel(root).(*CoordinationChannel)
	ready := make(chan struct{})
	cc.onWatchReady = func() { close(ready) }
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("scheduler_test", "watch plan371").StartSimple(func() {
		errCh <- cc.WatchEvents(ctx)
	})
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("watch not ready")
	}
	return cc, root, cancel, errCh
}

func TestPlan371Group05_CoordinationChannel_WatchMalformedAndNormalize(t *testing.T) {
	t.Parallel()
	cc, _, cancel, errCh := startPlan371Watch(t)
	sub := cc.Subscribe()
	f, err := fileutil.OpenFile(cc.eventLog, fileutil.O_WRONLY|fileutil.O_APPEND, 0o644)
	mustNoErr(t, err, "open event log")
	_, werr1 := f.WriteString("not-valid-json\n")
	mustNoErr(t, werr1, "write malformed line")
	_, werr2 := f.WriteString(`{"type":"normalized","job_id":"SCH-norm"}` + "\n")
	mustNoErr(t, werr2, "write normalized line")
	mustNoErr(t, f.Close(), "close event log")
	select {
	case ev := <-sub:
		if ev.Type != "normalized" || ev.Timestamp.IsZero() {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for normalized event")
	}
	cancel()
	if werr := <-errCh; werr != nil && !errors.Is(werr, context.Canceled) {
		t.Fatalf("WatchEvents: %v", werr)
	}
}

func TestPlan371Group05_CVSOrchestrateRunEvents_And_RollupRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := AppendCVSOrchestrateRunV1(root, "", nil); err == nil {
		t.Fatal("expected nil record error")
	}
	if err := AppendCVSOrchestrateRunV1("", "", &CVSOrchestrateRunV1{SchemaVersion: CVSOrchestrateRunSchemaVersion}); err == nil {
		t.Fatal("expected empty projectRoot error")
	}
	if err := AppendCVSOrchestrateRunV1(root, "", &CVSOrchestrateRunV1{SchemaVersion: "bad_v0"}); err == nil || !strings.Contains(err.Error(), "bad_v0") {
		t.Fatalf("expected invalid schema error, got %v", err)
	}
	mustNoErr(t, AppendCVSOrchestrateRunV1(root, "", &CVSOrchestrateRunV1{SchemaVersion: CVSOrchestrateRunSchemaVersion, CvsID: "CVS-1"}), "default path append")
	dirPath := filepath.Join(root, "adir")
	mustNoErr(t, fileutil.EnsureDir(dirPath), "ensure dirPath")
	if err := AppendCVSOrchestrateRunV1(root, dirPath, &CVSOrchestrateRunV1{SchemaVersion: CVSOrchestrateRunSchemaVersion}); err == nil {
		t.Fatal("expected error writing to directory")
	}
	if _, _, matched, err := ReadCVSRollupLatestSummary("", dirPath); err != nil || matched {
		t.Fatalf("empty sessionID: matched=%v err=%v", matched, err)
	}
	badJSON := filepath.Join(root, "bad.json")
	writePlan371File(t, badJSON, []byte("{bad"))
	if _, _, _, err := ReadCVSRollupLatestSummary("CVS-1", badJSON); err == nil {
		t.Fatal("expected json error")
	}
	goodJSON := filepath.Join(root, "good.json")
	b, err := json.Marshal(rollupLatestFileV1{SchemaVersion: "v1", ParentConvergenceSessionID: "CVS-1", RollupStatus: "green", ReadyForParentCompletion: true})
	mustNoErr(t, err, "marshal rollup")
	writePlan371File(t, goodJSON, b)
	if _, _, matched, err := ReadCVSRollupLatestSummary("CVS-other", goodJSON); err != nil || matched {
		t.Fatalf("mismatched session: matched=%v err=%v", matched, err)
	}
	st, ready, matched, err := ReadCVSRollupLatestSummary("CVS-1", goodJSON)
	if err != nil || !matched || st != "green" || !ready {
		t.Fatalf("matched read: st=%q ready=%v matched=%v err=%v", st, ready, matched, err)
	}
}

func TestPlan371Group05_CVSPipelineTickSync_GuardsAndTerminal(t *testing.T) {
	sp, _ := newPlan371Storage(t)
	ctx := context.Background()
	if shouldRepointOnTerminalTransition(nil, "completed") {
		t.Fatal("expected false for nil lifecycle loader")
	}
	if !convergenceSessionUpdatedAt(map[string]any{objects.FieldKeyUpdatedAt: "bad-ts"}).IsZero() {
		t.Fatal("expected zero time for invalid updated_at")
	}
	cvs1 := "CVS-1776000000000000001-a1b2c3d4"
	createPlan371TickJob(t, sp, map[string]any{
		EnvKeyPipelineTickAutoRepoint: "0", EnvKeyConvergenceSessionID: cvs1, EnvKeyPipelineTickTitleSubstring: "alpha",
	})
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{objects.FieldKeyID: cvs1}), "sync disabled")
	assertTickJobTarget(t, sp, cvs1)

	updatePlan371TickEnv(t, sp, map[string]any{
		EnvKeyPipelineTickAutoRepoint: "true", EnvKeyConvergenceSessionID: cvs1, EnvKeyPipelineTickTitleSubstring: "alpha",
	})
	cvsOld := "CVS-1776000000000000002-a1b2c3d4"
	cvsNew := "CVS-1776000000000000003-a1b2c3d4"
	createPlan371CVS(t, sp, cvsOld, "active", "Alpha Old", "2026-01-01T00:00:00Z")
	createPlan371CVS(t, sp, cvsNew, "active", "Alpha New", "2026-02-01T00:00:00Z")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{objects.FieldKeyID: cvs1}), "sync terminal")
	assertTickJobTarget(t, sp, cvsNew)
}

func TestPlan371Group05_CVSPipelineTickSync_ActivatePaths(t *testing.T) {
	sp, _ := newPlan371Storage(t)
	ctx := context.Background()
	createPlan371TickJob(t, sp, map[string]any{EnvKeyPipelineTickTitleSubstring: "beta"})
	cvsB1 := "CVS-1776000000000000004-a1b2c3d4"
	s1 := createPlan371CVS(t, sp, cvsB1, "active", "Beta One", "")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "paused", "active", s1), "sync activate empty")
	assertTickJobTarget(t, sp, cvsB1)

	cvsB2 := "CVS-1776000000000000005-a1b2c3d4"
	s2 := createPlan371CVS(t, sp, cvsB2, "active", "Beta Two", "")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "draft", "active", s2), "sync active prior")
	assertTickJobTarget(t, sp, cvsB1)

	updatePlan371TickEnv(t, sp, map[string]any{
		EnvKeyPipelineTickTitleSubstring: "beta", EnvKeyConvergenceSessionID: "CVS-1776000000000000099-a1b2c3d4",
	})
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "draft", "active", s2), "sync missing prior")
	assertTickJobTarget(t, sp, cvsB2)
}

func TestPlan371Group05_HealthMissingAndTerminalEdgeErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bumpHealthMissingSkipStreak(root, "only-job")
	resetHealthMissingStreakForJob(root, "only-job")
	if _, err := fileutil.Stat(healthMissingStreakFilePath(root)); err == nil {
		t.Fatal("expected streak file removed when last job reset")
	}
	badMarker := filepath.Join(root, "bad_marker.json")
	writePlan371File(t, badMarker, []byte("{bad"))
	if _, err := readTerminalFollowupMarker(badMarker); err == nil {
		t.Fatal("expected unmarshal error for bad marker")
	}
	regFile := filepath.Join(root, "regfile")
	writePlan371File(t, regFile, []byte("x"))
	if err := writeTerminalFollowupMarker(filepath.Join(regFile, "m.json"), &terminalFollowupMarker{}); err == nil {
		t.Fatal("expected EnsureDir error when parent is file")
	}
	if err := AppendCVSOrchestrateRunV1(root, filepath.Join(regFile, "r.jsonl"), &CVSOrchestrateRunV1{SchemaVersion: CVSOrchestrateRunSchemaVersion}); err == nil {
		t.Fatal("expected EnsureDir error for orchestrate run")
	}
	if _, _, matched, err := ReadCVSRollupLatestSummary("CVS-1", filepath.Join(root, "missing.json")); err != nil || matched {
		t.Fatalf("missing rollup file: matched=%v err=%v", matched, err)
	}
}

func TestPlan371Group05_CoordinationChannel_FSErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	eventsDir := filepath.Join(root, ".zqk", "scheduler", "events")
	writePlan371File(t, filepath.Join(eventsDir, "events.log"), []byte(`{"type":"old"}`+"\n"))
	writePlan371File(t, filepath.Join(eventsDir, "coordination-bus.jsonl"), []byte(`{"type":"new"}`+"\n"))
	if cc := NewCoordinationChannel(root); cc == nil {
		t.Fatal("expected non-nil CoordinationChannel")
	}
	if _, err := fileutil.Stat(filepath.Join(eventsDir, "events.log")); err != nil {
		t.Fatalf("expected events.log preserved when coordination-bus.jsonl exists: %v", err)
	}
	regFile := filepath.Join(root, "file_as_dir")
	writePlan371File(t, regFile, []byte("x"))
	ccBadDir := &CoordinationChannel{eventLog: filepath.Join(regFile, "bus.jsonl")}
	if err := ccBadDir.PublishEvent(Event{Type: "x"}); err == nil {
		t.Fatal("expected PublishEvent MkdirAll error")
	}
	if err := ccBadDir.WatchEvents(context.Background()); err == nil {
		t.Fatal("expected WatchEvents MkdirAll error")
	}
	dirAsFile := filepath.Join(root, "dir_as_file")
	mustNoErr(t, fileutil.EnsureDir(dirAsFile), "ensure dir_as_file")
	ccBadFile := &CoordinationChannel{eventLog: dirAsFile}
	if err := ccBadFile.PublishEvent(Event{Type: "x"}); err == nil {
		t.Fatal("expected PublishEvent OpenFile error")
	}
	if err := ccBadFile.WatchEvents(context.Background()); err == nil {
		t.Fatal("expected WatchEvents OpenFile error")
	}
}

func TestPlan371Group05_CVSPipelineTickSync_ExtraBranches(t *testing.T) {
	sp, _ := newPlan371Storage(t)
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, nil, "active", "completed", map[string]any{"id": "x"}), "nil storage")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", nil), "empty session")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{"id": "x"}), "missing job")

	createPlan371TickJob(t, sp, map[string]any{EnvKeyConvergenceSessionID: "CVS-1"})
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{}), "empty sessionID")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "draft", "draft", map[string]any{objects.FieldKeyID: "CVS-1"}), "non-transition")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{objects.FieldKeyID: "CVS-other"}), "mismatched terminal")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{objects.FieldKeyID: "CVS-1"}), "no replacement")

	termID := "CVS-1776000000000000015-a1b2c3d4"
	createPlan371CVS(t, sp, termID, "completed", "Gamma Term", "")
	actID := "CVS-1776000000000000016-a1b2c3d4"
	actObj := createPlan371CVS(t, sp, actID, "active", "Gamma Act", "")
	updatePlan371TickEnv(t, sp, map[string]any{EnvKeyPipelineTickTitleSubstring: "gamma", EnvKeyConvergenceSessionID: termID})
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "draft", "active", actObj), "repoint terminal prior")
	assertTickJobTarget(t, sp, actID)
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "draft", "active", actObj), "already targeting session")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "draft", "active", map[string]any{objects.FieldKeyID: "x", objects.FieldKeyTitle: "Other"}), "title mismatch")
	mustNoErr(t, sp.Update(ctx, secCtx, CVSPipelineTickJobID, map[string]any{objects.FieldKeyJobType: "maintenance", objects.FieldKeyEnvironmentVariables: map[string]any{}}), "update wrong type")
	mustNoErr(t, SyncCVSPipelineTickJobOnLifecycle(ctx, sp, "active", "completed", map[string]any{objects.FieldKeyID: actID}), "wrong job type")
}

func TestPlan371Group05_CoordinationChannel_CancelAndPipeline(t *testing.T) {
	t.Parallel()
	cc, root, cancel, errCh := startPlan371Watch(t)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	pl := cc.buildWatchEventsPipeline(logger)
	if _, err := pl.Run(&pipeline.Context{Ctx: context.Background()}, []byte{}); err != nil {
		t.Fatalf("empty payload pipeline: %v", err)
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("expected nil on EOF cancel, got %v", err)
	}
	unreadable := filepath.Join(root, "unreadable.jsonl")
	writePlan371File(t, unreadable, []byte("x\n"))
	mustNoErr(t, fileutil.Chmod(unreadable, 0o000), "chmod 000")
	t.Cleanup(func() {
		if err := fileutil.Chmod(unreadable, 0o600); err != nil {
			t.Logf("cleanup chmod: %v", err)
		}
	})
	if err := (&CoordinationChannel{eventLog: unreadable}).WatchEvents(context.Background()); err == nil {
		t.Fatal("expected OpenFile error on unreadable file")
	}
}
