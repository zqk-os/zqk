package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type bytecutFakeSurfaceGH3567 struct {
	result *ConvergenceMeasureResult
	err    error
}

func (a bytecutFakeSurfaceGH3567) Measure(context.Context, *ScheduledJob, string, map[string]any, *ConvergenceSessionTickHandler) (*ConvergenceMeasureResult, error) {
	return a.result, a.err
}

// newBytecutSurfaceTickGH3567 wires a session whose evaluation surface is a test-only adapter.
// A nil adapter leaves the surface unregistered.
func newBytecutSurfaceTickGH3567(t *testing.T, sessionID string, adapter EvaluationSurfaceAdapter) (*ConvergenceSessionTickHandler, *releaseRoutingStorage, string) {
	t.Helper()
	surface := "gh3567_fake_surface_" + sessionID
	if adapter != nil {
		RegisterEvaluationSurfaceAdapter(surface, adapter)
		t.Cleanup(func() {
			evalSurfaceAdaptersMu.Lock()
			delete(evalSurfaceAdapters, surface)
			evalSurfaceAdaptersMu.Unlock()
		})
	}
	store := &releaseRoutingStorage{objects: map[string]map[string]any{
		sessionID: {
			objects.FieldKeyID:                 sessionID,
			objects.FieldKeyKind:               objects.KindConvergenceSession,
			objects.FieldKeyStatus:             "active",
			objects.FieldKeyAfterStateSnapshot: map[string]any{convSugKeyEvaluationSurface: surface},
		},
	}}
	root := t.TempDir()
	return NewConvergenceSessionTickHandler(store, root).(*ConvergenceSessionTickHandler), store, root
}

func bytecutTickJobGH3567(sessionID string) *ScheduledJob {
	return &ScheduledJob{ID: "SCH-gh3567", EnvironmentVariables: map[string]string{EnvKeyConvergenceSessionID: sessionID}}
}

func readBytecutMeasurementEventsGH3567(t *testing.T, root string) string {
	t.Helper()
	data, err := fileutil.ReadFile(CVSMeasurementEventsFilePath(root))
	if err != nil {
		t.Fatalf("read measurement events: %v", err)
	}
	return string(data)
}

func TestConvergenceSessionTick_AppliesSurfaceMeasure_GH3567(t *testing.T) {
	t.Parallel()

	const id = "CVS-3567001-abcdef01"
	handler, store, root := newBytecutSurfaceTickGH3567(t, id, bytecutFakeSurfaceGH3567{result: &ConvergenceMeasureResult{
		ObjectUpdateBody:       map[string]any{convSugKeyHealthWatermarkRFC3339: "2026-12-27T00:00:00Z"},
		HealthWatermarkRFC3339: "2026-12-27T00:00:00Z",
		NextActionHint:         "  réessayer 日本  ",
	}})
	if err := handler.Execute(context.Background(), bytecutTickJobGH3567(id)); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := store.updates[id][objects.FieldKeyID]; got != id {
		t.Fatalf("update id = %v, want %s", got, id)
	}
	events := readBytecutMeasurementEventsGH3567(t, root)
	if !strings.Contains(events, CVSEventTypeMeasureApplied) || !strings.Contains(events, `"réessayer 日本"`) {
		t.Fatalf("measurement events = %q, want applied event with trimmed hint", events)
	}
}

func TestConvergenceSessionTick_SurfaceOutcomes_GH3567(t *testing.T) {
	t.Parallel()

	errMeasure := errors.New("measure failed")
	audit := map[string]any{"activity_log": []any{"audit"}}
	t.Run("adapter_error", func(t *testing.T) {
		t.Parallel()
		handler, _, _ := newBytecutSurfaceTickGH3567(t, "CVS-3567002-abcdef02", bytecutFakeSurfaceGH3567{err: errMeasure})
		if err := handler.Execute(context.Background(), bytecutTickJobGH3567("CVS-3567002-abcdef02")); !errors.Is(err, errMeasure) {
			t.Fatalf("Execute error = %v, want %v", err, errMeasure)
		}
	})
	t.Run("skip", func(t *testing.T) {
		t.Parallel()
		handler, store, _ := newBytecutSurfaceTickGH3567(t, "CVS-3567003-abcdef03", bytecutFakeSurfaceGH3567{result: &ConvergenceMeasureResult{Skip: true}})
		if err := handler.Execute(context.Background(), bytecutTickJobGH3567("CVS-3567003-abcdef03")); err != nil || len(store.updates) != 0 {
			t.Fatalf("Execute = %v with %d updates, want nil and no updates", err, len(store.updates))
		}
	})
	t.Run("duplicate_watermark", func(t *testing.T) {
		t.Parallel()
		const id = "CVS-3567004-abcdef04"
		handler, store, root := newBytecutSurfaceTickGH3567(t, id, bytecutFakeSurfaceGH3567{result: &ConvergenceMeasureResult{
			IsDuplicateWatermark: true, AuditUpdateBody: audit, HealthWatermarkRFC3339: "2026-12-27T00:00:00Z",
		}})
		if err := handler.Execute(context.Background(), bytecutTickJobGH3567(id)); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if _, ok := store.updates[id]["activity_log"]; !ok {
			t.Fatalf("updates = %v, want audit body", store.updates)
		}
		if events := readBytecutMeasurementEventsGH3567(t, root); !strings.Contains(events, CVSEventTypeMeasureNoNewWatermark) {
			t.Fatalf("measurement events = %q, want no-new-watermark event", events)
		}
	})
	t.Run("unregistered_surface", func(t *testing.T) {
		t.Parallel()
		handler, _, _ := newBytecutSurfaceTickGH3567(t, "CVS-3567005-abcdef05", nil)
		if err := handler.Execute(context.Background(), bytecutTickJobGH3567("CVS-3567005-abcdef05")); err == nil || !strings.Contains(err.Error(), "unhandled evaluation_surface") {
			t.Fatalf("Execute error = %v, want unhandled evaluation_surface", err)
		}
	})
}

func TestThresholdMaxTicksPerHour_NumericKinds_GH3567(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		v    any
		want int
	}{
		{"int64_unlimited", int64(0), 0},
		{"int64_limit", int64(7), 7},
		{"int64_negative_default", int64(-1), 4},
		{"float64_unlimited", float64(0), 0},
		{"float64_limit", float64(3), 3},
		{"float64_negative_default", float64(-2), 4},
		{"string_default", "6", 4},
	}
	for _, tc := range cases {
		if got := thresholdMaxTicksPerHour(map[string]any{"max_ticks_per_hour": tc.v}); got != tc.want {
			t.Errorf("%s: thresholdMaxTicksPerHour(%v) = %d, want %d", tc.name, tc.v, got, tc.want)
		}
	}
}

func TestCountMeasureTicksInLastHour_SkipsUnusableEntries_GH3567(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	entry := func(action, ts string) map[string]any { return map[string]any{"action": action, "timestamp": ts} }
	log := []any{
		"not-a-map",
		entry("other_action", now.Format(time.RFC3339)),
		entry("measure_test_bundle_health", ""),
		entry("measure_test_bundle_health", "yesterday"),
		entry("measure_test_bundle_health", now.Add(-2*time.Hour).Format(time.RFC3339)),
		entry("measure_test_bundle_health", now.Add(-10*time.Minute).Format(time.RFC3339)),
	}
	if got := countMeasureTicksInLastHour(log, now); got != 1 {
		t.Fatalf("countMeasureTicksInLastHour() = %d, want 1", got)
	}
}
