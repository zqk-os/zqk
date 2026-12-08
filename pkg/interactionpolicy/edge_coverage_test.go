package interactionpolicy

import (
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestAmbientDriveEdgePaths(t *testing.T) {
	if got := HintTracePipeline(); !strings.Contains(got, "gen-trace-pipeline") {
		t.Fatalf("HintTracePipeline() = %q, want gen-trace-pipeline", got)
	}
	if got := HintOrchestratePlan("peer-1", ""); got != HintHourglass() {
		t.Fatalf("HintOrchestratePlan empty plan = %q, want %q", got, HintHourglass())
	}
	if got := HintOrchestratePlan("", "PRI-123"); !strings.Contains(got, "<seat>") || !strings.Contains(got, "ORCHESTRATE_PLAN PRI-123") {
		t.Fatalf("HintOrchestratePlan empty seat = %q", got)
	}
	if got := HintObjectGet("   "); got != "" {
		t.Fatalf("HintObjectGet blank = %q, want empty", got)
	}
	if got := HintObjectGet("PRI-123"); !strings.Contains(got, "PRI-123") {
		t.Fatalf("HintObjectGet valid = %q", got)
	}
	if got := FirstAmbientPlanID(nil); got != "" {
		t.Fatalf("FirstAmbientPlanID(nil) = %q, want empty", got)
	}
	if got := FirstAmbientPlanID([]string{"   "}); got != "" {
		t.Fatalf("FirstAmbientPlanID(blank) = %q, want empty", got)
	}
	if got := FirstAmbientPlanID([]string{"PRI-99 (grooming)"}); got != "PRI-99" {
		t.Fatalf("FirstAmbientPlanID = %q, want PRI-99", got)
	}
}

func TestFinalizeAlignFreshnessAndFormatAge(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// Nil receiver is a no-op.
	FinalizeAlignFreshness(nil, now)

	// AlignOK=false clears AlignFresh and AlignAge.
	notOK := &StratplanAmbient{AlignOK: false, AlignFresh: true, AlignAge: "5m"}
	FinalizeAlignFreshness(notOK, now)
	if notOK.AlignFresh || notOK.AlignAge != "" {
		t.Fatalf("AlignOK=false -> %+v", notOK)
	}

	// Missing AlignMeasuredAt with AlignOK=true is treated as fresh/"unknown".
	missing := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: "  "}
	FinalizeAlignFreshness(missing, now)
	if !missing.AlignFresh || missing.AlignAge != "unknown" {
		t.Fatalf("missing timestamp -> %+v", missing)
	}

	// Unparseable timestamp sets AlignFresh=false and AlignAge="unparsed".
	bad := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: "not-a-timestamp"}
	FinalizeAlignFreshness(bad, now)
	if bad.AlignFresh || bad.AlignAge != "unparsed" {
		t.Fatalf("bad timestamp -> %+v", bad)
	}

	// Future timestamp clamps negative age to 0m and fresh=true.
	future := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: now.Add(5 * time.Minute).Format(time.RFC3339)}
	FinalizeAlignFreshness(future, now)
	if !future.AlignFresh || future.AlignAge != "0m" {
		t.Fatalf("future timestamp -> %+v", future)
	}

	// Recent timestamp (<1h) formats minutes.
	recent := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: now.Add(-15 * time.Minute).Format(time.RFC3339)}
	FinalizeAlignFreshness(recent, now)
	if !recent.AlignFresh || recent.AlignAge != "15m" {
		t.Fatalf("recent timestamp -> %+v", recent)
	}

	// Old timestamp (>=1h) formats hours and is stale.
	old := &StratplanAmbient{AlignOK: true, AlignMeasuredAt: now.Add(-2 * time.Hour).Format(time.RFC3339)}
	FinalizeAlignFreshness(old, now)
	if old.AlignFresh || old.AlignAge != "2h" {
		t.Fatalf("old timestamp -> %+v", old)
	}
}

func TestStratplanAmbientFormattingAndHints(t *testing.T) {
	// Empty drive returns formatted ambient directly.
	a := StratplanAmbient{
		LeadID:          "PRI-1",
		LeadTitle:       "Lead Plan Title",
		LeadStatus:      "",
		Counts:          map[string]int{"planned": 0, "in_progress": 2},
		AlignOK:         true,
		AlignFresh:      false,
		AlignAge:        "",
		AlignScore:      98.5,
		GoalGaps:        1,
		DraftPlaneTotal: 3,
		NextPlans:       []string{"PRI-2 (grooming)", "PRI-3 (grooming)", "PRI-4 (planning)", "PRI-5 (backlog)"},
	}
	got := AppendStratplanAmbient("", a)
	if !strings.Contains(got, "lead_priority_plan PRI-1 [?]") || !strings.Contains(got, "STALE age=?") || !strings.Contains(got, "draft_plane=3") {
		t.Fatalf("AppendStratplanAmbient empty drive = %q", got)
	}
	if strings.Contains(got, "PRI-5") {
		t.Fatalf("expected NextPlans capped to MaxAmbientPlans, got %q", got)
	}

	// leadExecuting via Counts["in_progress"] > 0 when LeadStatus is not in_progress.
	if !leadExecuting(StratplanAmbient{LeadStatus: "planning", Counts: map[string]int{"in_progress": 1}}) {
		t.Fatalf("expected leadExecuting true when Counts[in_progress] > 0")
	}
	if leadExecuting(StratplanAmbient{LeadStatus: "planning", Counts: map[string]int{"in_progress": 0}}) {
		t.Fatalf("expected leadExecuting false")
	}

	// CompileStratplanCommandHint falls through to HintHourglass when fresh, no unshaped plans, not executing, and DraftPlaneTotal==0.
	if got := CompileStratplanCommandHint(StratplanAmbient{AlignOK: true, AlignFresh: true}); got != HintHourglass() {
		t.Fatalf("CompileStratplanCommandHint default = %q, want %q", got, HintHourglass())
	}

	// RankNextPlanLabels skips empty ID and leadID and truncates to MaxAmbientPlans.
	ranked := RankNextPlanLabels("PRI-LEAD", []AmbientPlanRef{
		{ID: "", Status: "grooming"},
		{ID: "PRI-LEAD", Status: "grooming"},
		{ID: "PRI-1", Status: "grooming", Shaped: true},
		{ID: "PRI-2", Status: "prioritizing"},
		{ID: "PRI-3", Status: "planning"},
		{ID: "PRI-4", Status: "backlog"},
	})
	if len(ranked) != MaxAmbientPlans {
		t.Fatalf("len(ranked) = %d, want %d (%v)", len(ranked), MaxAmbientPlans, ranked)
	}
}

func TestAmbienceAndHydrateEdgePaths(t *testing.T) {
	if got := StaleTestCatalystHint("   "); got != "" {
		t.Fatalf("StaleTestCatalystHint blank = %q", got)
	}
	if got := StaleTestCatalystHint("TST-1"); !strings.Contains(got, "TST-1") {
		t.Fatalf("StaleTestCatalystHint valid = %q", got)
	}

	// findMatchingTestCaseForBLI untyped wrapper + empty test case ID skip + criteria match.
	tcID := findMatchingTestCaseForBLI(
		map[string]any{"id": "BLI-1", "criteria_refs": []any{"CRIT-1", 42, ""}},
		[]map[string]any{
			{"id": ""},
			{"id": "TST-99", "criteria_refs": []string{"CRIT-1"}},
		},
	)
	if tcID != "TST-99" {
		t.Fatalf("findMatchingTestCaseForBLI = %q, want TST-99", tcID)
	}
	if got := stringSliceFromAny(12345); got != nil {
		t.Fatalf("stringSliceFromAny(int) = %v, want nil", got)
	}

	// DetectStaleInProgressTyped with missing timestamps (treated as stale) and CreatedAt fallback.
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	staleBLIs := DetectStaleInProgressTyped([]BacklogItemSummary{
		{ID: "BLI-NO-TS", Status: objects.ObjectStatusInProgress},
		{ID: "BLI-CREATED", Status: objects.ObjectStatusInProgress, CreatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339)},
	}, nil, now, time.Hour)
	if len(staleBLIs) != 2 {
		t.Fatalf("expected 2 stale BLIs, got %d", len(staleBLIs))
	}

	// DetectStaleAgentTasksTyped with ClaimedAt fallback, CreatedAt fallback, and missing timestamps.
	staleTasks := DetectStaleAgentTasksTyped([]AgentTaskSummary{
		{ID: "TSK-NO-TS", Status: objects.ObjectStatusInProgress},
		{ID: "TSK-CLAIMED", Status: objects.ObjectStatusInProgress, ClaimedAt: now.Add(-2 * time.Hour).Format(time.RFC3339)},
		{ID: "TSK-CREATED", Status: objects.ObjectStatusInProgress, CreatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339)},
	}, now, time.Hour)
	if len(staleTasks) != 3 {
		t.Fatalf("expected 3 stale tasks, got %d", len(staleTasks))
	}

	// Hydrate edge paths: nil step / nil policy / blank body / header-only body / clipRunes max<=0 / single-line Response header.
	if OverlayFromPolicy(nil, map[string]any{"body": "hello"}) {
		t.Fatalf("expected false for nil step")
	}
	if OverlayFromPolicy(&Step{}, nil) {
		t.Fatalf("expected false for nil policy")
	}
	if OverlayFromPolicyTyped(&Step{}, PolicyDocument{Body: "   "}) {
		t.Fatalf("expected false for blank body")
	}
	if OverlayFromPolicyTyped(&Step{}, PolicyDocument{Body: "# Only Heading\n## Subheading"}) {
		t.Fatalf("expected false for heading-only body")
	}
	if got := DriveFromPolicyBody(""); got != "" {
		t.Fatalf("DriveFromPolicyBody empty = %q", got)
	}
	if got := extractResponseSection("**Response:**"); got != "" {
		t.Fatalf("extractResponseSection single-line = %q, want empty", got)
	}
	if got := clipRunes("hello world", 0); got != "" {
		t.Fatalf("clipRunes max=0 = %q, want empty", got)
	}
}
