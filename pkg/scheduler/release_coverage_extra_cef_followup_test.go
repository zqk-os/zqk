package scheduler

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func cefRow(role, complete, envelope, sha, assessed, run string) map[string]string {
	return map[string]string{
		cefColSeatRole:        role,
		cefColPackageComplete: complete,
		cefColEnvelopeMin:     envelope,
		cefColFreezeSHA:       sha,
		cefColAssessedAt:      assessed,
		"agent_run_id":        run,
	}
}

func TestReleaseCoverageExtraCEFThreshold(t *testing.T) {
	cases := []struct {
		thresholds map[string]any
		want       int
	}{
		{nil, 4},
		{map[string]any{}, 4},
		{map[string]any{"min_axis_grade": nil}, 4},
		{map[string]any{"min_axis_grade": 6}, 6},
		{map[string]any{"min_axis_grade": int64(5)}, 5},
		{map[string]any{"min_axis_grade": 3.0}, 3},
		{map[string]any{"min_axis_grade": " 7 "}, 7},
		{map[string]any{"min_axis_grade": "high"}, 4},
		{map[string]any{"min_axis_grade": true}, 4},
	}
	for _, tc := range cases {
		if got := thresholdMinAxisGrade(tc.thresholds); got != tc.want {
			t.Errorf("thresholdMinAxisGrade(%v) = %d, want %d", tc.thresholds, got, tc.want)
		}
	}
}

func TestReleaseCoverageExtraCEFMeasureFromRows(t *testing.T) {
	none, err := cefMeasureFromRows("matrix", "matrix.csv", nil, 4)
	if err != nil {
		t.Fatal(err)
	}
	if none.ReadyForSessionCompletion || none.DeltaAssessment != "unknown" || !reflect.DeepEqual(none.SessionCompletionBlockedReasons, []string{"no_complete_envelope_row"}) {
		t.Fatalf("empty matrix result = %+v", none)
	}

	ready, err := cefMeasureFromRows("matrix", "matrix.csv", []map[string]string{
		cefRow("envelope", "yes", "3", "sha-old", "2026-12-01T00:00:00Z", ""),
		cefRow("envelope", "yes", "5", "sha-new", "2026-12-02T00:00:00Z", ""),
		cefRow("envelope", "yes", "", "sha-empty", "2026-12-03T00:00:00Z", ""),
		cefRow("envelope", "yes", "bad", "sha-bad", "2026-12-04T00:00:00Z", ""),
		cefRow("reviewer", "yes", "9", "sha-review", "2026-12-05T00:00:00Z", ""),
		cefRow("reviewer", "na", "", "", "", ""),
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !ready.ReadyForSessionCompletion || ready.DeltaAssessment != "trending_toward" || ready.LastMeasurementAt != "2026-12-02T00:00:00Z" {
		t.Fatalf("ready result = %+v", ready)
	}
	if ready.AfterStateSnapshot["last_complete_freeze_sha"] != "sha-new" || ready.AfterStateSnapshot["last_complete_envelope_min"] != 5 {
		t.Errorf("latest complete envelope = %v", ready.AfterStateSnapshot)
	}
	if ready.AfterStateSnapshot["matrix_fully_done_rows"] != 6 {
		t.Errorf("fully done rows = %v", ready.AfterStateSnapshot["matrix_fully_done_rows"])
	}
	if ready.MatrixName != "matrix" || ready.CSVPath != "matrix.csv" {
		t.Errorf("matrix identity = %q %q", ready.MatrixName, ready.CSVPath)
	}

	below, err := cefMeasureFromRows("matrix", "matrix.csv", []map[string]string{
		cefRow("envelope", "yes", "2", "sha-low", "2026-12-02T00:00:00Z", ""),
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if below.ReadyForSessionCompletion || below.DeltaAssessment != "trending_away" || !reflect.DeepEqual(below.SessionCompletionBlockedReasons, []string{"envelope_min_below_4"}) {
		t.Fatalf("below-floor result = %+v", below)
	}

	pending := cefRow("reviewer", "pending", "", "sha-flight", "", "seat-a")
	pendingByRun := cefRow("reviewer", "PENDING", "", "sha-other", "", "")
	pendingByRun[cefColRunID] = "seat-b"
	inflight, err := cefMeasureFromRows("matrix", "matrix.csv", []map[string]string{
		pending,
		pendingByRun,
		cefRow("envelope", "pending", "", "sha-envelope", "", "envelope-seat"),
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if inflight.DeltaAssessment != "neutral" || inflight.LastMeasurementAt != "inflight" {
		t.Fatalf("inflight result = %+v", inflight)
	}
	if inflight.AfterStateSnapshot["inflight_freeze_sha"] != "sha-flight" {
		t.Errorf("inflight sha = %v", inflight.AfterStateSnapshot["inflight_freeze_sha"])
	}
	if !reflect.DeepEqual(inflight.AfterStateSnapshot["inflight_seats"], []string{"seat-a", "seat-b"}) {
		t.Errorf("inflight seats = %v", inflight.AfterStateSnapshot["inflight_seats"])
	}
	if !reflect.DeepEqual(inflight.SessionCompletionBlockedReasons, []string{"dual_seat_remesure_in_flight"}) {
		t.Errorf("inflight blockers = %v", inflight.SessionCompletionBlockedReasons)
	}

	inflightLow, err := cefMeasureFromRows("matrix", "matrix.csv", []map[string]string{
		cefRow("envelope", "yes", "1", "sha-low", "2026-12-02T00:00:00Z", ""),
		pending,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if inflightLow.DeltaAssessment != "trending_toward" || len(inflightLow.SessionCompletionBlockedReasons) != 2 {
		t.Fatalf("inflight below floor = %+v", inflightLow)
	}
}

func TestReleaseCoverageExtraFollowupDraftSession(t *testing.T) {
	prior := map[string]any{
		objects.FieldKeyTitle:           "  Release convergence  ",
		objects.FieldKeyHypothesis:      "coverage reaches threshold",
		objects.FieldKeyDesiredEndState: "all gates pass",
		objects.FieldKeyRequirementRefs: []string{"REQ-1"},
		objects.FieldKeyStakeholders:    nil,
	}
	obj := buildFollowupDraftConvergenceSessionObject("CVS-1-abcdef12", prior, &TestBundleConvergenceSnapshot{NextActionHint: "  Rerun failing bundles.  "})
	if obj[objects.FieldKeyKind] != objects.KindConvergenceSession {
		t.Errorf("kind = %v", obj[objects.FieldKeyKind])
	}
	if obj[objects.FieldKeyTitle] != "Follow-up: Release convergence" {
		t.Errorf("title = %v", obj[objects.FieldKeyTitle])
	}
	if obj[objects.FieldKeyNextAction] != "Rerun failing bundles." {
		t.Errorf("next action = %v", obj[objects.FieldKeyNextAction])
	}
	if obj[objects.FieldKeyHypothesis] != "coverage reaches threshold" || obj[objects.FieldKeyDesiredEndState] != "all gates pass" {
		t.Errorf("copied fields = %v", obj)
	}
	if !reflect.DeepEqual(obj[objects.FieldKeyRelatedObjectRefs], []string{"CVS-1-abcdef12"}) {
		t.Errorf("related refs = %#v", obj[objects.FieldKeyRelatedObjectRefs])
	}
	if _, ok := obj[objects.FieldKeyID]; ok {
		t.Errorf("draft retained id %v", obj[objects.FieldKeyID])
	}
	if status, _ := obj[objects.FieldKeyStatus].(string); status != "draft" {
		t.Errorf("status = %v", obj[objects.FieldKeyStatus])
	}

	defaults := buildFollowupDraftConvergenceSessionObject("CVS-2-abcdef12", map[string]any{}, nil)
	if defaults[objects.FieldKeyTitle] != "Follow-up convergence session" {
		t.Errorf("default title = %v", defaults[objects.FieldKeyTitle])
	}
	if next, _ := defaults[objects.FieldKeyNextAction].(string); !strings.Contains(next, "Review test-bundle health") {
		t.Errorf("default next action = %q", next)
	}
}
