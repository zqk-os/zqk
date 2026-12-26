package object

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func buildWave2SampleProjection(id string) SemanticAgentProjection {
	return SemanticAgentProjection{
		ID:        id,
		Kind:      objects.KindBacklogItem,
		Status:    "in_progress",
		Priority:  "P1",
		ClaimedBy: "ACC-OP",
		Title:     "Sample object " + id,
		StorageProfile: &StorageProfileProjection{
			StoragePlane: "cas",
			CASHash:      strings.Repeat("a", 64),
			ByteSize:     512,
			Permissions:  "0644",
			LastModified: "2026-01-01T00:00:00Z",
			FilePath:     ".zqk/process/backlog_items/sample.yaml",
		},
		Ontology: &OntologyProjection{
			Namespace:             "zqk:kernel",
			VersionContext:        "1.0.0",
			StorageProfile:        "cas",
			RegisteredFieldsCount: 12,
			Traits:                []string{"auditable", "identifiable"},
		},
		Lineage: &LineageRadarProjection{
			Goal:         "GOAL-1",
			Milestone:    "MIL-1",
			Requirement:  "REQ-1",
			PriorityPlan: "PRI-1",
			TestCases:    []string{"TST-1"},
			IsIntact:     false,
		},
		CriteriaSummary: &CriteriaSummary{Total: 4, Satisfied: 2, Pending: 2},
	}
}

func TestWave2ObjectInspectTUIViews_ProfilesAndTableRendering(t *testing.T) {
	projs := make([]SemanticAgentProjection, 0, 12)
	for i := range 12 {
		projs = append(projs, buildWave2SampleProjection("ITEM-"+string(rune('A'+i))))
	}
	base := &InspectTUIModel{
		ActiveKind:         objects.KindBacklogItem,
		AllObjects:         make([]map[string]any, 12),
		VisibleProjections: projs,
		SelectedIndex:      10,
		Width:              50, // triggers < 60 clamp -> 80
		Height:             10, // triggers < 20 clamp -> 24
		FilterPill:         "active",
		SortBy:             "updated_at",
		SortAsc:            true,
		SearchQuery:        "sample",
		StatusMessage:      "Long status banner message that triggers visible width truncation in pro mode",
		StatusExpiresAt:    time.Now().Add(time.Hour),
	}

	for _, profile := range []string{"newb", "pro", "jedi"} {
		base.EditorProfile = profile
		rendered := base.Render()
		if rendered == "" {
			t.Fatalf("expected non-empty render for profile %s", profile)
		}
	}

	// Searching footer + empty projections
	emptyModel := &InspectTUIModel{
		ActiveKind:    objects.KindGoal,
		EditorProfile: "jedi",
		IsSearching:   true,
		SearchBuffer:  "foo",
		Width:         80,
		Height:        24,
	}
	if out := emptyModel.Render(); !strings.Contains(out, "[EMPTY]") || !strings.Contains(out, "foo") {
		t.Fatalf("expected empty table and search prompt, got:\n%s", out)
	}
	emptyModel.EditorProfile = "newb"
	emptyModel.IsSearching = false
	if out := emptyModel.Render(); !strings.Contains(out, "No object selected") {
		t.Fatalf("expected empty lower pane, got:\n%s", out)
	}
}

func TestWave2ObjectInspectTUIViews_OverlaysDetailActionAndPolicyStudio(t *testing.T) {
	proj := buildWave2SampleProjection("ITEM-Z")
	raw := map[string]any{
		"id":      "ITEM-Z",
		"_hidden": "skip",
		"summary": strings.Repeat("x", 80),
	}
	m := &InspectTUIModel{
		ActiveKind:         objects.KindBacklogItem,
		VisibleProjections: []SemanticAgentProjection{proj},
		RawVisibleObjects:  []map[string]any{raw},
		SelectedIndex:      0,
		Width:              100,
		Height:             30,
		SecCtx: &pkgctx.SecurityContext{
			AccountID:   "ACC-VIEWER",
			Roles:       []string{"viewer"},
			Permissions: []string{"read:*"},
		},
	}

	// Detail modal with lineage and without lineage
	m.DetailModalOpen = true
	detail := m.Render()
	if !strings.Contains(detail, "DEEP OBJECT INSPECTION") || !strings.Contains(detail, "...") {
		t.Fatalf("unexpected detail modal:\n%s", detail)
	}
	m.VisibleProjections[0].Lineage = nil
	if !strings.Contains(m.Render(), "No upstream or downstream lineage") {
		t.Fatal("expected nil-lineage fallback text")
	}
	m.DetailModalOpen = false

	// Action palette overlay (contains gated and ungated actions)
	m.ActionPaletteOpen = true
	m.ActionIndex = 0
	palette := m.Render()
	if !strings.Contains(palette, "ACTION PALETTE") || !strings.Contains(palette, "LOCKED") {
		t.Fatalf("unexpected action palette:\n%s", palette)
	}
	m.ActionPaletteOpen = false
	if m.renderActionPaletteOverlay(100, 30) == "" {
		t.Fatal("expected non-empty direct action palette render")
	}
	m.SelectedIndex = 5
	if m.renderActionPaletteOverlay(100, 30) != "" {
		t.Fatal("expected empty action palette when SelectedIndex out of range")
	}
	m.SelectedIndex = 0

	// Policy studio overlay: view mode + DSL edit mode with >8 suggestions
	m.PolicyStudioOpen = true
	m.PolicyRules = []PolicyRule{{ID: "POL-1", Name: "Rule One", Expression: "status == \"active\""}}
	m.DryRunResults = []RuleEvaluationResult{{Passed: false, ViolationsCount: 1, OffendingIDs: []string{"ITEM-Z"}, Summary: "1 violation"}}
	if out := m.Render(); !strings.Contains(out, "LIVE POLICY RULE STUDIO") || !strings.Contains(out, "1 violations") {
		t.Fatalf("unexpected policy studio view:\n%s", out)
	}
	m.DSLEditMode = true
	m.DSLInputBuffer = "status"
	m.DSLSuggestions = make([]DSLTokenSuggestion, 10)
	for i := range 10 {
		m.DSLSuggestions[i] = DSLTokenSuggestion{Token: "tok" + string(rune('0'+i)), Description: "desc"}
	}
	if out := m.Render(); !strings.Contains(out, "+2 more") {
		t.Fatalf("expected +2 more overflow indicator in DSL editor:\n%s", out)
	}
}

func TestWave2ObjectTransitionHelpers_IDsVerbsTrackersAndTimeouts(t *testing.T) {
	demoteCmd := &cobra.Command{Use: "demote"}
	demoteCmd.Flags().StringSlice("ids", nil, "")
	promoteCmd := &cobra.Command{Use: "promote"}
	promoteCmd.Flags().StringSlice("ids", nil, "")

	if lifecycleCommandVerb(demoteCmd) != "demote" || lifecycleCommandVerb(promoteCmd) != "promote" || lifecycleCommandVerb(nil) != "promote" {
		t.Fatal("unexpected lifecycleCommandVerb results")
	}
	if _, err := parseTargetObjectIDs(promoteCmd, nil); err == nil {
		t.Fatal("expected error for empty target object IDs")
	}
	if ids, err := parseTargetObjectIDs(promoteCmd, []string{"GOAL-1", "GOAL-1", "GOAL-2"}); err != nil || len(ids) != 2 {
		t.Fatalf("dedup failed: ids=%v err=%v", ids, err)
	}
	// Rejects status keyword or stray non-ID token alongside ID
	if _, err := parseTargetObjectIDs(promoteCmd, []string{"GOAL-1", "active"}); err == nil {
		t.Fatal("expected error when status keyword passed positionally")
	}
	if _, err := parseTargetObjectIDs(promoteCmd, []string{"GOAL-1", "not_an_id_token"}); err == nil {
		t.Fatal("expected error when non-ID token passed alongside object ID")
	}
	if isKernelObjectID("   ") || firstKernelObjectID([]string{"not-an-id"}) != "" {
		t.Fatal("unexpected isKernelObjectID / firstKernelObjectID")
	}

	// flushKindTracker & candidateProbeState
	ft := newFlushKindTracker(2)
	ft.add("")
	ft.addWithBacklogCascade(objects.KindBacklogItem)
	ft.add(objects.KindBacklogItem)
	if len(ft.kinds()) != 2 {
		t.Fatalf("expected backlog_item + priority_plan cascade, got %v", ft.kinds())
	}
	ps := newCandidateProbeState("draft")
	ps.recordRejection("active", "missing field")
	if ps.rejectionByStatus["active"] != "missing field" || len(ps.rejectedOrder) != 1 {
		t.Fatalf("unexpected candidateProbeState: %+v", ps)
	}

	// Timeout / cancel formatters and nil-proc readback
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if !isTransitionTimeoutOrCancel(cancelledCtx, nil) || !isTransitionTimeoutOrCancel(context.Background(), context.DeadlineExceeded) || isTransitionTimeoutOrCancel(context.Background(), errors.New("other")) {
		t.Fatal("unexpected isTransitionTimeoutOrCancel")
	}
	if formatStatusWithTarget("active", "") != "active" || !strings.Contains(formatStatusWithTarget("active", "ACTIVE"), "reached target") || !strings.Contains(formatStatusWithTarget("draft", "active"), "target: active") {
		t.Fatal("unexpected formatStatusWithTarget")
	}
	if !strings.Contains(formatSkippedTimeoutMessage("GOAL-1", "draft", "active", context.DeadlineExceeded), "skipped due to context timeout") {
		t.Fatal("unexpected formatSkippedTimeoutMessage")
	}
	if id, st := readBackTransitionFinalStatus(context.Background(), nil, nil, "GOAL-1"); id != "GOAL-1" || !strings.Contains(st, "storage unavailable") {
		t.Fatalf("unexpected nil-proc readback: id=%q st=%q", id, st)
	}
	if formatFinalTransitionStates(context.Background(), nil, nil, nil, "active") != "" {
		t.Fatal("expected empty summary for nil ids")
	}
	if sum := formatFinalTransitionStates(context.Background(), nil, nil, []string{"GOAL-1"}, "active"); !strings.Contains(sum, "final object states:") {
		t.Fatalf("unexpected final states summary: %q", sum)
	}
	plainErr := errors.New("plain")
	if got := formatAbortedTransitionTimeoutError(promoteCmd, nil, []string{"GOAL-1"}, "promote", "active", plainErr); !errors.Is(got, plainErr) {
		t.Fatalf("expected pass-through for non-timeout error, got %v", got)
	}
	if got := formatAbortedTransitionTimeoutError(promoteCmd, nil, []string{"GOAL-1"}, "promote", "active", context.DeadlineExceeded); got == nil || !strings.Contains(got.Error(), "aborted due to context timeout") {
		t.Fatalf("expected timeout abort summary, got %v", got)
	}
}
