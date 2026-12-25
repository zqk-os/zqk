package object

import (
	"testing"

	"github.com/zqk-os/zqk/packs/decision/bldr_lifecycle_v1"
	releasebldr "github.com/zqk-os/zqk/packs/release/bldr_lifecycle_v1"
	workbldr "github.com/zqk-os/zqk/packs/work/bldr_lifecycle_v1"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestIsNonProgressLifecycleProbeCandidate_AllowsSuccessTerminals(t *testing.T) {
	t.Parallel()

	successMeta := objects.Status{Terminal: true}
	for _, status := range []string{
		objects.ObjectStatusComplete,
		objects.ObjectStatusCompleted,
		objects.ObjectStatusImplemented,
		objects.ObjectStatusSuccess,
	} {
		if isNonProgressLifecycleProbeCandidate(status, successMeta) {
			t.Fatalf("expected success terminal %q to remain probeable for promote", status)
		}
	}

	if !isNonProgressLifecycleProbeCandidate(objects.ObjectStatusRejected, objects.Status{Terminal: true}) {
		t.Fatal("expected rejected terminal to be skipped")
	}
	if !isNonProgressLifecycleProbeCandidate("archived", objects.Status{Archive: true, Terminal: true}) {
		t.Fatal("expected archive terminal to be skipped")
	}
	if !isNonProgressLifecycleProbeCandidate(objects.ObjectStatusError, objects.Status{System: true}) {
		t.Fatal("expected system error status to be skipped")
	}
}

func TestPromoteProbeOrderSkipsCurrentStatus(t *testing.T) {
	// * → draft recovery edges must not satisfy promote when already draft
	// (otherwise active is never probed).
	t.Parallel()
	lc := &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "draft"},
			{Value: "active"},
			{Value: "error", System: true},
		},
		Transitions: []objects.Transition{
			{From: "draft", To: "active", Manual: true},
			{From: "*", To: "draft", Manual: true},
			{From: "*", To: "error", Manual: false},
		},
		PercentComplete: objects.PercentCompleteConfig{
			DefaultByStatus: map[string]any{"draft": 0, "active": 50, "error": 0},
		},
	}
	neighbors := promoteTransitionTargets(lc, "draft")
	if _, ok := neighbors["active"]; !ok {
		t.Fatal("expected active neighbor")
	}
	currentPercent := getPercentComplete("draft", lc.PercentComplete)
	var probed []string
	for _, cand := range []string{"draft", "error", "active"} {
		if _, ok := neighbors[cand]; !ok {
			continue
		}
		if cand == "draft" {
			continue
		}
		pct := getPercentComplete(cand, lc.PercentComplete)
		if pct <= currentPercent && !isSuccessLifecycleTerminal(cand) {
			continue
		}
		if isNonProgressLifecycleProbeCandidate(cand, lifecycleStatusByValue(lc, cand)) {
			continue
		}
		probed = append(probed, cand)
	}
	if len(probed) != 1 || probed[0] != "active" {
		t.Fatalf("expected probe [active], got %v", probed)
	}
}

func TestPromoteProbeOrderForwardOnlyFromActive(t *testing.T) {
	t.Parallel()
	lc := &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "draft"},
			{Value: "active"},
			{Value: "complete", Terminal: true},
		},
		Transitions: []objects.Transition{
			{From: "active", To: "complete", Manual: true},
			{From: "*", To: "draft", Manual: true},
		},
		PercentComplete: objects.PercentCompleteConfig{
			DefaultByStatus: map[string]any{"draft": 0, "active": 50, "complete": 100},
		},
	}
	neighbors := promoteTransitionTargets(lc, "active")
	currentPercent := getPercentComplete("active", lc.PercentComplete)
	var probed []string
	for _, cand := range []string{"draft", "complete"} {
		if _, ok := neighbors[cand]; !ok {
			continue
		}
		if cand == "active" {
			continue
		}
		pct := getPercentComplete(cand, lc.PercentComplete)
		if pct <= currentPercent && !isSuccessLifecycleTerminal(cand) {
			continue
		}
		if isNonProgressLifecycleProbeCandidate(cand, lifecycleStatusByValue(lc, cand)) {
			continue
		}
		probed = append(probed, cand)
	}
	if len(probed) != 1 || probed[0] != "complete" {
		t.Fatalf("expected forward probe [complete] not draft, got %v", probed)
	}
}

// priority_plan: demote orders by percent_complete; missing in_progress sorted as 0 and
// inverted active ("calculated"→75) → in_progress into a false "demotion".
func TestPriorityPlanPercentCompleteOrdersExecutionLockedAfterActive(t *testing.T) {
	t.Parallel()
	lc := workbldr.NewPriorityPlanLifecycleBuilder().Build()
	if lc == nil {
		t.Fatal("build priority_plan lifecycle: nil")
	}
	pc := lc.PercentComplete
	active := getPercentComplete("active", pc)
	inProgress := getPercentComplete("in_progress", pc)
	complete := getPercentComplete("complete", pc)
	if !(active < inProgress && inProgress < complete) {
		t.Fatalf("expected active(%v) < in_progress(%v) < complete(%v)", active, inProgress, complete)
	}
	// Regression: omitted in_progress must not sort as 0 under active.
	missing := objects.PercentCompleteConfig{
		DefaultByStatus: map[string]any{"active": "calculated", "complete": 100},
	}
	if getPercentComplete("in_progress", missing) >= getPercentComplete("active", missing) {
		t.Fatal("sanity: missing in_progress should sort at 0 below calculated active")
	}
}

// Regression tests for #2705:
// - question originated -> open must strictly increase by percent_complete.
// - decision active -> approved must remain probeable (approved is terminal success on decision).
// - persona approved (non-terminal shovel_ready) must NOT be treated as terminal for archive-hop.
func TestQuestionAndDecisionPromoteProgression_GH2705(t *testing.T) {
	t.Parallel()

	qLC := bldr_lifecycle_v1.NewQuestionLifecycleBuilder().Build()
	if qLC == nil {
		t.Fatal("build question lifecycle: nil")
	}
	origPct := getPercentComplete("originated", qLC.PercentComplete)
	openPct := getPercentComplete("open", qLC.PercentComplete)
	answeredPct := getPercentComplete("answered", qLC.PercentComplete)
	resolvedPct := getPercentComplete("resolved", qLC.PercentComplete)
	if !(origPct < openPct && openPct < answeredPct && answeredPct < resolvedPct) {
		t.Fatalf("question percent_complete not strictly increasing: originated=%v open=%v answered=%v resolved=%v",
			origPct, openPct, answeredPct, resolvedPct)
	}

	dLC := bldr_lifecycle_v1.NewDecisionLifecycleBuilder().Build()
	if dLC == nil {
		t.Fatal("build decision lifecycle: nil")
	}
	approvedMeta := lifecycleStatusByValue(dLC, objects.ObjectStatusApproved)
	if !approvedMeta.Terminal {
		t.Fatal("expected decision approved status to be terminal")
	}
	if isNonProgressLifecycleProbeCandidate(objects.ObjectStatusApproved, approvedMeta) {
		t.Fatal("expected decision terminal status 'approved' to remain probeable for promote")
	}
	if !promoteAllowsArchiveHopForStatus(objects.ObjectStatusApproved, approvedMeta, objects.ObjectStatusArchived) {
		t.Fatal("expected decision terminal 'approved' to allow explicit --to archived")
	}
	// Non-terminal approved (e.g. persona/agent_task shovel_ready) must NOT allow archive hop.
	if promoteAllowsArchiveHopForStatus(objects.ObjectStatusApproved, objects.Status{Value: objects.ObjectStatusApproved, Terminal: false}, objects.ObjectStatusArchived) {
		t.Fatal("non-terminal approved must not allow promote --to archived")
	}
}

func TestReleasePromoteProgression_WorkDoneTerminal(t *testing.T) {
	t.Parallel()

	rLC := releasebldr.NewReleaseLifecycleBuilder().Build()
	if rLC == nil {
		t.Fatal("build release lifecycle: nil")
	}
	releasedMeta := lifecycleStatusByValue(rLC, "released")
	if !releasedMeta.Terminal || !releasedMeta.WorkDone {
		t.Fatalf("expected release/released to have Terminal=true and WorkDone=true, got %+v", releasedMeta)
	}
	if isNonProgressLifecycleProbeCandidate("released", releasedMeta) {
		t.Fatal("expected release/released to remain probeable for promote")
	}
	if !promoteAllowsArchiveHopForStatus("released", releasedMeta, objects.ObjectStatusArchived) {
		t.Fatal("expected release/released to allow explicit --to archived")
	}

	sorted := []statusWithPercent{
		{value: objects.ObjectStatusConceptual, percent: 0},
		{value: objects.ObjectStatusError, percent: 0},
		{value: objects.ObjectStatusOriginated, percent: 5},
		{value: objects.ObjectStatusPlanned, percent: 10},
		{value: objects.ObjectStatusInProgress, percent: 50},
		{value: "released", percent: 100},
		{value: objects.ObjectStatusCancelled, percent: 100},
		{value: objects.ObjectStatusArchived, percent: 100},
	}
	target := &loadedLifecycleTarget{
		id:             "REL-test",
		kind:           objects.KindRelease,
		currentStatus:  objects.ObjectStatusInProgress,
		lifecycle:      rLC,
		sortedStatuses: sorted,
		statuses:       []string{objects.ObjectStatusConceptual, objects.ObjectStatusError, objects.ObjectStatusOriginated, objects.ObjectStatusPlanned, objects.ObjectStatusInProgress, "released", objects.ObjectStatusCancelled, objects.ObjectStatusArchived},
		currentIdx:     4,
	}

	probeOrder, diag, err := buildPromoteProbeOrder(target, "released", false)
	if err != nil {
		t.Fatalf("buildPromoteProbeOrder(in_progress -> released): %v", err)
	}
	if len(probeOrder) != 1 || probeOrder[0] != "released" {
		t.Fatalf("probeOrder = %v, want [released] (skipped=%v)", probeOrder, diag.SkippedNonProgress)
	}
	for _, skipped := range diag.SkippedNonProgress {
		if skipped == "released" {
			t.Fatalf("released must not be reported in SkippedNonProgress: %v", diag.SkippedNonProgress)
		}
	}

	// From terminal released: explicit --to archived is allowed; bare promote yields archive hint.
	releasedTarget := &loadedLifecycleTarget{
		id:             "REL-test",
		kind:           objects.KindRelease,
		currentStatus:  "released",
		lifecycle:      rLC,
		sortedStatuses: sorted,
		statuses:       target.statuses,
		currentIdx:     5,
	}
	archiveOrder, _, err := buildPromoteProbeOrder(releasedTarget, objects.ObjectStatusArchived, true)
	if err != nil {
		t.Fatalf("buildPromoteProbeOrder(released -> archived): %v", err)
	}
	if len(archiveOrder) != 1 || archiveOrder[0] != objects.ObjectStatusArchived {
		t.Fatalf("archiveOrder = %v, want [archived]", archiveOrder)
	}
	hints := buildNoTransitionFixHints(releasedTarget, "released")
	if len(hints) == 0 || hints[0] == "" {
		t.Fatalf("expected non-empty fix hints from terminal released, got %v", hints)
	}
	if got := hints[0]; got != "to archive explicitly, run: zqk object promote REL-test --to archived" {
		t.Fatalf("expected archive fix hint from released, got %q", got)
	}
}
