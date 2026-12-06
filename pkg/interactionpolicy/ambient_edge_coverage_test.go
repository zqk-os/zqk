package interactionpolicy

import (
	"strings"
	"testing"
	"time"
)

func TestAmbientDriveHintsAndFreshness_EdgePaths(t *testing.T) {
	if got := HintTracePipeline(); !strings.Contains(got, "trace") {
		t.Fatalf("unexpected HintTracePipeline: %q", got)
	}
	if got := HintOrchestratePlan("", "   "); got != HintHourglass() {
		t.Fatalf("expected HintHourglass for empty planID, got %q", got)
	}
	if got := HintOrchestratePlan("", "PRI-1"); !strings.Contains(got, "<seat>") || !strings.Contains(got, "PRI-1") {
		t.Fatalf("expected <seat> placeholder in HintOrchestratePlan, got %q", got)
	}
	if got := HintObjectGet("   "); got != "" {
		t.Fatalf("expected empty HintObjectGet for blank id, got %q", got)
	}
	if FirstAmbientPlanID(nil) != "" || FirstAmbientPlanID([]string{"   "}) != "" {
		t.Fatal("expected empty FirstAmbientPlanID for empty/blank labels")
	}
	if got := FirstAmbientPlanID([]string{"PRI-DEMO-1 (grooming)"}); got != "PRI-DEMO-1" {
		t.Fatalf("expected PRI-DEMO-1, got %q", got)
	}

	now := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)

	// Nil receiver must not panic.
	FinalizeAlignFreshness(nil, now)

	// AlignOK=false clears freshness and age.
	notOK := &StratplanAmbient{AlignOK: false, AlignFresh: true, AlignAge: "5m"}
	FinalizeAlignFreshness(notOK, now)
	if notOK.AlignFresh || notOK.AlignAge != "" {
		t.Fatalf("expected cleared freshness/age when AlignOK=false, got %#v", notOK)
	}

	// Missing AlignMeasuredAt with AlignOK=true -> fresh / "unknown".
	missingTS := &StratplanAmbient{AlignOK: true}
	FinalizeAlignFreshness(missingTS, now)
	if !missingTS.AlignFresh || missingTS.AlignAge != "unknown" {
		t.Fatalf("expected fresh/unknown, got %#v", missingTS)
	}

	// Unparseable AlignMeasuredAt -> not fresh / "unparsed".
	badTS := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: "not-rfc3339"}
	FinalizeAlignFreshness(badTS, now)
	if badTS.AlignFresh || badTS.AlignAge != "unparsed" {
		t.Fatalf("expected not-fresh/unparsed, got %#v", badTS)
	}

	// Future timestamp clamps age to 0m and stays fresh.
	futureTS := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: now.Add(5 * time.Minute).Format(time.RFC3339)}
	FinalizeAlignFreshness(futureTS, now)
	if !futureTS.AlignFresh || futureTS.AlignAge != "0m" {
		t.Fatalf("expected fresh/0m for future ts, got %#v", futureTS)
	}

	// 10m ago -> fresh / "10m".
	recentTS := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: now.Add(-10 * time.Minute).Format(time.RFC3339)}
	FinalizeAlignFreshness(recentTS, now)
	if !recentTS.AlignFresh || recentTS.AlignAge != "10m" {
		t.Fatalf("expected fresh/10m, got %#v", recentTS)
	}

	// 3h ago -> hours formatting "3h".
	oldTS := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: now.Add(-3 * time.Hour).Format(time.RFC3339)}
	FinalizeAlignFreshness(oldTS, now)
	if oldTS.AlignAge != "3h" {
		t.Fatalf("expected age 3h, got %#v", oldTS)
	}

	// AppendStratplanAmbient appends align-missing hint when AlignOK is false, and handles empty body.
	if got := AppendStratplanAmbient("keep", StratplanAmbient{}); !strings.Contains(got, "Ambient:") {
		t.Fatalf("expected Ambient suffix for empty StratplanAmbient, got %q", got)
	}
	if got := AppendStratplanAmbient("", StratplanAmbient{}); !strings.Contains(got, "align cache missing") {
		t.Fatalf("expected align cache missing output for empty body, got %q", got)
	}
}

func TestFindMatchingTestCaseForBLI_Wrapper(t *testing.T) {
	bli := map[string]any{
		"id":            "BLI-1",
		"criteria_refs": []any{"CRI-1"},
	}
	tcs := []map[string]any{
		{
			"id":            "TST-1",
			"criteria_refs": []any{"CRI-1"},
		},
	}
	if got := findMatchingTestCaseForBLI(bli, tcs); got != "TST-1" {
		t.Fatalf("expected TST-1, got %q", got)
	}
}
