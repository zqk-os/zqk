package pm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/dna"
)

func TestEpicCanPromoteRejectsUnloadedReferencedBLIs(t *testing.T) {
	ctx := context.Background()
	ep, err := NewEpic("EPIC-PARTIAL", "Partial Load Epic", "Verifies all BacklogItemRefs must be loaded")
	if err != nil {
		t.Fatalf("NewEpic failed: %v", err)
	}

	bli1, err := NewBacklogItem("BLI-1", "Loaded BLI", "Complete unit")
	if err != nil {
		t.Fatalf("NewBacklogItem failed: %v", err)
	}
	bli1.Status = "complete"
	bli1.Plane = dna.PlanePromoted

	ep.AddMemberWorkUnit(bli1)
	// Reference a second BLI that was NOT loaded into MemberWorkUnits.
	ep.BacklogItemRefs = append(ep.BacklogItemRefs, "BLI-2")

	err = ep.CanPromote(ctx)
	if err == nil {
		t.Fatal("expected CanPromote to fail when a referenced BLI is not loaded")
	}
	if !strings.Contains(err.Error(), "BLI-2") {
		t.Fatalf("expected error to identify missing BLI-2, got: %v", err)
	}

	// Loading the second BLI in complete+promoted state should allow promotion.
	bli2, err := NewBacklogItem("BLI-2", "Second BLI", "Complete unit 2")
	if err != nil {
		t.Fatalf("NewBacklogItem failed: %v", err)
	}
	bli2.Status = "complete"
	bli2.Plane = dna.PlanePromoted
	ep.AddMemberWorkUnit(bli2)

	if err := ep.CanPromote(ctx); err != nil {
		t.Fatalf("expected CanPromote to succeed once all refs are loaded and promoted, got: %v", err)
	}
}

func TestBacklogItemTransitionToCaseInsensitivePlaneAndTimestamps(t *testing.T) {
	ctx := context.Background()
	bli, err := NewBacklogItem("BLI-CASE", "Case Test", "Mixed-case status transitions")
	if err != nil {
		t.Fatalf("NewBacklogItem failed: %v", err)
	}
	for _, step := range []string{"originated", "exploring", "planned", "IN_PROGRESS"} {
		if err := bli.TransitionTo(ctx, step); err != nil {
			t.Fatalf("TransitionTo(%q) failed: %v", step, err)
		}
	}
	if bli.Plane != dna.PlaneStaged {
		t.Fatalf("expected PlaneStaged after IN_PROGRESS, got %s", bli.Plane)
	}
	if bli.StartedAt == nil {
		t.Fatal("expected StartedAt to be populated after IN_PROGRESS")
	}

	if err := bli.TransitionTo(ctx, "Complete"); err != nil {
		t.Fatalf("TransitionTo(Complete) failed: %v", err)
	}
	if bli.Plane != dna.PlanePromoted {
		t.Fatalf("expected PlanePromoted after Complete, got %s", bli.Plane)
	}
	if bli.CompletedAt == nil {
		t.Fatal("expected CompletedAt to be populated after Complete")
	}

	if err := bli.TransitionTo(ctx, "ARCHIVED"); err != nil {
		t.Fatalf("TransitionTo(ARCHIVED) failed: %v", err)
	}
	if bli.Plane != dna.PlaneApoptotic {
		t.Fatalf("expected PlaneApoptotic after ARCHIVED, got %s", bli.Plane)
	}
}

func TestPMNilReceiverAndTypedNilSafety(t *testing.T) {
	ctx := context.Background()

	var nilBLI *BacklogItem
	if got := nilBLI.GetID(); got != "" {
		t.Fatalf("expected empty ID on nil BacklogItem, got %q", got)
	}
	if err := nilBLI.TransitionTo(ctx, "originated"); err == nil {
		t.Fatal("expected error calling TransitionTo on nil BacklogItem")
	}

	var nilGate *InvariantGate
	if err := nilGate.Evaluate(ctx, nil); err != nil {
		t.Fatalf("expected nil error evaluating nil InvariantGate, got %v", err)
	}

	var nilEpic *Epic
	nilEpic.AddMemberWorkUnit(nil)
	if nilEpic.CheckEnclaveScope("pkg/pm") {
		t.Fatal("expected false from CheckEnclaveScope on nil Epic")
	}
	if err := nilEpic.CanPromote(ctx); err == nil {
		t.Fatal("expected error calling CanPromote on nil Epic")
	}

	ep, err := NewEpic("EPIC-NIL-GATE", "Typed Nil Gate", "desc")
	if err != nil {
		t.Fatalf("NewEpic failed: %v", err)
	}
	for _, st := range []string{"originated", "active"} {
		if err := ep.Transition(ctx, ep, st); err != nil {
			t.Fatalf("Epic transition %s failed: %v", st, err)
		}
	}
	if err := ep.Transition(ctx, (*Epic)(nil), "complete"); err == nil {
		t.Fatal("expected error transitioning Epic with typed-nil *Epic")
	}

	adr, err := NewADR("ADR-NIL-GATE", "Typed Nil ADR", "ctx", "dec", "cons")
	if err != nil {
		t.Fatalf("NewADR failed: %v", err)
	}
	for _, st := range []string{"originated", "proposed", "accepted"} {
		if err := adr.Transition(ctx, adr, st); err != nil {
			t.Fatalf("ADR transition %s failed: %v", st, err)
		}
	}
	if err := adr.Transition(ctx, (*ADR)(nil), "superseded"); err == nil {
		t.Fatal("expected error transitioning ADR with typed-nil *ADR")
	}
}

func TestConvertLegacyBacklogItemClonesSlicesAndTimePointers(t *testing.T) {
	started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	completed := time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)
	origStarted := started
	origCompleted := completed
	legacy := &LegacyBacklogItem{
		ID:              "BLI-LEGACY-CLONE",
		Title:           "Legacy Clone Test",
		Status:          "DRAFT",
		StartedAt:       &started,
		CompletedAt:     &completed,
		CommitHashes:    []string{"abc123"},
		RequirementRefs: []string{"REQ-1"},
		GoalRefs:        []string{"GOAL-1"},
	}

	converted, err := ConvertLegacyBacklogItem(legacy, []byte("id: BLI-LEGACY-CLONE\n"))
	if err != nil {
		t.Fatalf("ConvertLegacyBacklogItem failed: %v", err)
	}
	if converted.Plane != dna.PlaneDraft {
		t.Fatalf("expected PlaneDraft for status DRAFT, got %s", converted.Plane)
	}

	// Mutate caller-owned slices and time pointers; converted item must not change.
	legacy.CommitHashes[0] = "mutated"
	legacy.RequirementRefs[0] = "REQ-MUTATED"
	legacy.GoalRefs[0] = "GOAL-MUTATED"
	*legacy.StartedAt = origStarted.Add(24 * time.Hour)
	*legacy.CompletedAt = origCompleted.Add(24 * time.Hour)

	if converted.CommitHashes[0] != "abc123" {
		t.Fatalf("CommitHashes aliased caller slice: got %q", converted.CommitHashes[0])
	}
	if converted.RequirementRefs[0] != "REQ-1" {
		t.Fatalf("RequirementRefs aliased caller slice: got %q", converted.RequirementRefs[0])
	}
	if converted.GoalRefs[0] != "GOAL-1" {
		t.Fatalf("GoalRefs aliased caller slice: got %q", converted.GoalRefs[0])
	}
	if !converted.StartedAt.Equal(origStarted) {
		t.Fatalf("StartedAt aliased caller pointer: got %v, want %v", converted.StartedAt, origStarted)
	}
	if !converted.CompletedAt.Equal(origCompleted) {
		t.Fatalf("CompletedAt aliased caller pointer: got %v, want %v", converted.CompletedAt, origCompleted)
	}
}
