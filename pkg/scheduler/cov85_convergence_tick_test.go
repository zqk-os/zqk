package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type cov85TickStorage struct {
	storagepkg.NoopObjectStorage
	mu      sync.Mutex
	session map[string]any
	updErr  error
	updates []map[string]any
}

func (s *cov85TickStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return s.session, nil
}

func (s *cov85TickStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, updates map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updErr != nil {
		return s.updErr
	}
	s.updates = append(s.updates, updates)
	return nil
}

func (s *cov85TickStorage) updateCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.updates)
}

type cov85FakeSurface struct {
	res    *ConvergenceMeasureResult
	err    error
	cancel context.CancelFunc
}

func (f cov85FakeSurface) Measure(context.Context, *ScheduledJob, string, map[string]any, *ConvergenceSessionTickHandler) (*ConvergenceMeasureResult, error) {
	if f.cancel != nil {
		f.cancel()
	}
	return f.res, f.err
}

type cov85TickFixture struct {
	h       *ConvergenceSessionTickHandler
	store   *cov85TickStorage
	job     *ScheduledJob
	session string
}

// newCov85TickFixture registers surface under a test-unique evaluation surface id so
// parallel tests never observe each other's adapters in the global registry.
func newCov85TickFixture(t *testing.T, surfaceID string, surface EvaluationSurfaceAdapter, env map[string]string) cov85TickFixture {
	t.Helper()
	if surface != nil {
		RegisterEvaluationSurfaceAdapter(surfaceID, surface)
	}
	store := &cov85TickStorage{session: map[string]any{
		objects.FieldKeyStatus:             "active",
		objects.FieldKeyAfterStateSnapshot: map[string]any{convSugKeyEvaluationSurface: surfaceID},
	}}
	const session = "CVS-1798367600000000001-c0f85000"
	jobEnv := map[string]string{EnvKeyConvergenceSessionID: session}
	for k, v := range env {
		jobEnv[k] = v
	}
	return cov85TickFixture{
		h: &ConvergenceSessionTickHandler{
			storage:     store,
			projectRoot: t.TempDir(),
			logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		},
		store:   store,
		job:     &ScheduledJob{ID: "SCH-cov85-tick", EnvironmentVariables: jobEnv},
		session: session,
	}
}

func readCov85CVSEvents(t *testing.T, root string) []map[string]any {
	t.Helper()
	path := CVSMeasurementEventsFilePath(root)
	if !fileutil.Exists(path) {
		return nil
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read cvs events: %v", err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("cvs events line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestCov85ConvergenceTickExecute_SurfaceAndAdapterFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	unhandled := newCov85TickFixture(t, "cov85-unregistered-surface", nil, nil)
	if err := unhandled.h.Execute(ctx, unhandled.job); err == nil || !strings.Contains(err.Error(), "unhandled evaluation_surface") {
		t.Fatalf("unregistered surface: got %v, want unhandled evaluation_surface error", err)
	}

	measureErr := errors.New("cov85 measure failed")
	failing := newCov85TickFixture(t, "cov85-failing-surface", cov85FakeSurface{err: measureErr}, nil)
	if err := failing.h.Execute(ctx, failing.job); !errors.Is(err, measureErr) {
		t.Fatalf("adapter error: got %v, want %v", err, measureErr)
	}

	skip := newCov85TickFixture(t, "cov85-skip-surface", cov85FakeSurface{res: &ConvergenceMeasureResult{Skip: true}}, nil)
	if err := skip.h.Execute(ctx, skip.job); err != nil {
		t.Fatalf("skip result: %v", err)
	}
	for name, fx := range map[string]cov85TickFixture{"unhandled": unhandled, "failing": failing, "skip": skip} {
		if n := fx.store.updateCount(); n != 0 {
			t.Fatalf("%s: expected no storage updates, got %d", name, n)
		}
		if ev := readCov85CVSEvents(t, fx.h.projectRoot); len(ev) != 0 {
			t.Fatalf("%s: expected no cvs events, got %v", name, ev)
		}
	}
}

func TestCov85ConvergenceTickExecute_AppliedMeasurePersistsAndEmitsEvent(t *testing.T) {
	t.Parallel()
	longHint := strings.Repeat("h", cvsMeasurementHintMaxRunes+50)
	fx := newCov85TickFixture(t, "cov85-applied-surface", cov85FakeSurface{res: &ConvergenceMeasureResult{
		ObjectUpdateBody:          map[string]any{objects.FieldKeyCurrentPhase: string(PhaseC2Triage)},
		HealthWatermarkRFC3339:    "2026-12-27T10:00:00Z",
		DeltaAssessment:           "improving",
		ReadyForSessionCompletion: true,
		NextActionHint:            longHint,
	}}, nil)

	if err := fx.h.Execute(context.Background(), fx.job); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(fx.store.updates) != 1 || fx.store.updates[0][objects.FieldKeyID] != fx.session {
		t.Fatalf("expected one update stamped with session id, got %#v", fx.store.updates)
	}
	events := readCov85CVSEvents(t, fx.h.projectRoot)
	if len(events) != 1 {
		t.Fatalf("expected one cvs event, got %d", len(events))
	}
	ev := events[0]
	if ev[KeyCVSEventType] != CVSEventTypeMeasureApplied || ev[objects.FieldKeySessionID] != fx.session {
		t.Fatalf("unexpected applied event: %#v", ev)
	}
	if ev[objects.FieldKeyWatermark] != "2026-12-27T10:00:00Z" || ev[objects.FieldKeyReadyForSessionCompletion] != true {
		t.Fatalf("event lost measurement fields: %#v", ev)
	}
	hint, _ := ev[objects.FieldKeyNextActionHint].(string)
	if body := strings.TrimSuffix(hint, "…"); body == hint || len([]rune(body)) != cvsMeasurementHintMaxRunes {
		t.Fatalf("hint not cut to %d runes plus ellipsis: %d runes", cvsMeasurementHintMaxRunes, len([]rune(hint)))
	}
	if cli, _ := ev[objects.FieldKeyAgentPromptCli].(string); !strings.Contains(cli, fx.session) {
		t.Fatalf("agent prompt cli %q does not reference session", cli)
	}
}

func TestCov85ConvergenceTickExecute_UpdateFailureAndCancellation(t *testing.T) {
	t.Parallel()
	updErr := errors.New("cov85 storage down")
	body := map[string]any{objects.FieldKeyCurrentPhase: string(PhaseC1Scope)}

	failing := newCov85TickFixture(t, "cov85-update-fail-surface", cov85FakeSurface{res: &ConvergenceMeasureResult{ObjectUpdateBody: body}}, nil)
	failing.store.updErr = updErr
	if err := failing.h.Execute(context.Background(), failing.job); !errors.Is(err, updErr) {
		t.Fatalf("update failure: got %v, want wrapped %v", err, updErr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := newCov85TickFixture(t, "cov85-cancel-surface", cov85FakeSurface{
		res:    &ConvergenceMeasureResult{ObjectUpdateBody: map[string]any{objects.FieldKeyCurrentPhase: string(PhaseC1Scope)}},
		cancel: cancel,
	}, nil)
	if err := canceled.h.Execute(ctx, canceled.job); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel during measure: got %v, want context.Canceled", err)
	}
	if n := canceled.store.updateCount(); n != 0 {
		t.Fatalf("canceled tick must not persist, got %d updates", n)
	}
	for name, fx := range map[string]cov85TickFixture{"update-fail": failing, "canceled": canceled} {
		if ev := readCov85CVSEvents(t, fx.h.projectRoot); len(ev) != 0 {
			t.Fatalf("%s: expected no cvs events, got %v", name, ev)
		}
	}
}

func TestCov85ConvergenceTickExecute_DuplicateWatermarkAuditPaths(t *testing.T) {
	t.Parallel()
	audit := map[string]any{objects.FieldKeyActivityLog: []any{map[string]any{"action": "audit"}}}

	dup := newCov85TickFixture(t, "cov85-dup-surface", cov85FakeSurface{res: &ConvergenceMeasureResult{
		IsDuplicateWatermark:   true,
		AuditUpdateBody:        audit,
		HealthWatermarkRFC3339: "2026-12-27T09:00:00Z",
	}}, nil)
	if err := dup.h.Execute(context.Background(), dup.job); err != nil {
		t.Fatalf("duplicate watermark: %v", err)
	}
	if len(dup.store.updates) != 1 {
		t.Fatalf("expected the audit body to be persisted once, got %d", len(dup.store.updates))
	}
	events := readCov85CVSEvents(t, dup.h.projectRoot)
	if len(events) != 1 || events[0][KeyCVSEventType] != CVSEventTypeMeasureNoNewWatermark {
		t.Fatalf("expected one no-new-watermark event, got %#v", events)
	}

	updErr := errors.New("cov85 audit append failed")
	quiet := newCov85TickFixture(t, "cov85-dup-fail-surface", cov85FakeSurface{res: &ConvergenceMeasureResult{
		IsDuplicateWatermark: true,
		AuditUpdateBody:      audit,
	}}, map[string]string{EnvKeyCVSMeasurementEvents: "false"})
	quiet.store.updErr = updErr
	if err := quiet.h.Execute(context.Background(), quiet.job); !errors.Is(err, updErr) {
		t.Fatalf("duplicate watermark update failure: got %v, want wrapped %v", err, updErr)
	}
	if ev := readCov85CVSEvents(t, quiet.h.projectRoot); len(ev) != 0 {
		t.Fatalf("failed audit append must not emit events, got %v", ev)
	}
}

func TestCov85ThresholdMaxTicksPerHour_NumericKinds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		v    any
		want int
	}{
		{"int64 unlimited", int64(0), 0},
		{"int64 positive", int64(7), 7},
		{"int64 negative falls back", int64(-1), 4},
		{"float64 unlimited", float64(0), 0},
		{"float64 positive", float64(3), 3},
		{"float64 negative falls back", float64(-2), 4},
		{"int negative falls back", -5, 4},
		{"string falls back", "6", 4},
	}
	for _, tc := range cases {
		if got := thresholdMaxTicksPerHour(map[string]any{"max_ticks_per_hour": tc.v}); got != tc.want {
			t.Errorf("%s: thresholdMaxTicksPerHour(%v) = %d, want %d", tc.name, tc.v, got, tc.want)
		}
	}
}

func TestCov85CountMeasureTicksInLastHour_SkipsUnparseableTimestamps(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	log := []any{
		map[string]any{"action": "measure_test_bundle_health", "timestamp": ""},
		map[string]any{"action": "measure_test_bundle_health", "timestamp": "yesterday-ish"},
		map[string]any{"action": "measure_test_bundle_health", "timestamp": now.Add(-90 * time.Minute).Format(time.RFC3339)},
		map[string]any{"action": "measure_test_bundle_health", "timestamp": now.Add(-10 * time.Minute).Format(time.RFC3339)},
	}
	if got := countMeasureTicksInLastHour(log, now); got != 1 {
		t.Fatalf("countMeasureTicksInLastHour = %d, want 1 (only the in-window parseable tick)", got)
	}
}

func TestCov85AppendCVSMeasurementEvent_FailClosedSinks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	AppendCVSMeasurementEvent(root, map[string]any{"bad": make(chan int)})
	if fileutil.Exists(CVSMeasurementEventsFilePath(root)) {
		t.Fatal("unmarshalable entry must not create the events file")
	}

	blockedRoot := t.TempDir()
	parent := filepath.Dir(CVSMeasurementEventsFilePath(blockedRoot))
	if err := fileutil.MkdirAll(filepath.Dir(parent), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(parent, []byte("not a directory")); err != nil {
		t.Fatal(err)
	}
	AppendCVSMeasurementEvent(blockedRoot, map[string]any{objects.FieldKeySessionID: "CVS-blocked"})
	if data, err := fileutil.ReadFile(parent); err != nil || string(data) != "not a directory" {
		t.Fatalf("blocking file was modified: %q, %v", data, err)
	}

	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(CVSMeasurementEventsFilePath(dirRoot), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	AppendCVSMeasurementEvent(dirRoot, map[string]any{objects.FieldKeySessionID: "CVS-dir"})
	if entries, err := fileutil.ReadDir(CVSMeasurementEventsFilePath(dirRoot)); err != nil || len(entries) != 0 {
		t.Fatalf("events path directory must stay empty: %v, %v", entries, err)
	}
}

// TestCov85AppendCVSMeasurementEvent_FullDeviceWriteErrors routes the events file to
// /dev/full (Linux), which accepts open but rejects every write with ENOSPC.
func TestCov85AppendCVSMeasurementEvent_FullDeviceWriteErrors(t *testing.T) {
	t.Parallel()
	const fullDevice = "/dev/full"
	root := t.TempDir()
	path := CVSMeasurementEventsFilePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if !fileutil.Exists(fullDevice) {
		AppendCVSMeasurementEvent(root, map[string]any{objects.FieldKeySessionID: "CVS-no-full-device"})
		if got := readCov85CVSEvents(t, root); len(got) != 1 {
			t.Fatalf("without %s the event must append normally, got %v", fullDevice, got)
		}
		return
	}
	if err := fileutil.Symlink(fullDevice, path); err != nil {
		t.Fatal(err)
	}
	AppendCVSMeasurementEvent(root, map[string]any{objects.FieldKeySessionID: "CVS-full"})
	if target, err := fileutil.Readlink(path); err != nil || target != fullDevice {
		t.Fatalf("events path must remain the %s symlink: %q, %v", fullDevice, target, err)
	}
}
