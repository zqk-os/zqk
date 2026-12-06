package pm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/dna"
)

func TestExtractCellID_SingleSegment(t *testing.T) {
	t.Parallel()

	if got := ExtractCellID("custom-cell"); got != "custom-cell" {
		t.Fatalf("expected custom-cell, got %q", got)
	}
	if got := ExtractCellID("onlyprefix:"); got != "onlyprefix" {
		t.Fatalf("expected onlyprefix, got %q", got)
	}
}

func TestMigrateLegacyBacklogItem_InvalidYAML(t *testing.T) {
	t.Parallel()

	if _, err := MigrateLegacyBacklogItem([]byte(":\n\t[invalid")); err == nil {
		t.Fatalf("expected unmarshal error for invalid YAML")
	}
}

func TestConvertLegacyBacklogItem_EdgeBranches(t *testing.T) {
	t.Parallel()

	t.Run("invalid URN ID returns error", func(t *testing.T) {
		t.Parallel()
		_, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{
			ID:    "bad:id",
			Title: "Invalid URN",
		}, []byte("raw"))
		if err == nil {
			t.Fatalf("expected error for invalid URN ID")
		}
	})

	t.Run("draft status, UpdatedBy fallback, empty status default, timestamps", func(t *testing.T) {
		t.Parallel()
		created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("PST", -8*3600))
		updated := time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)

		draftItem, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{
			ID:          "BLI-DRAFT-001",
			NamespaceID: "zqk:pm",
			Status:      "draft",
			Title:       "Draft Item",
			UpdatedBy:   "agent-updater",
			CreatedAt:   &created,
			UpdatedAt:   &updated,
			GoalRefs:    []string{"GOAL-1"},
		}, []byte("draft-payload"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if draftItem.Plane != dna.PlaneDraft {
			t.Fatalf("expected PlaneDraft, got %s", draftItem.Plane)
		}
		if draftItem.Provenance.AgentID != "agent-updater" {
			t.Fatalf("expected UpdatedBy fallback, got %q", draftItem.Provenance.AgentID)
		}
		if len(draftItem.GoalRefs) != 1 || draftItem.GoalRefs[0] != "GOAL-1" {
			t.Fatalf("expected GoalRefs preserved, got %v", draftItem.GoalRefs)
		}

		defaultItem, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{
			ID:    "BLI-DEFAULT-002",
			Title: "Default Status",
		}, []byte("default-payload"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if defaultItem.Status != "planned" {
			t.Fatalf("expected default status planned, got %q", defaultItem.Status)
		}
		if defaultItem.Provenance.AgentID != "legacy-migrator" {
			t.Fatalf("expected legacy-migrator fallback, got %q", defaultItem.Provenance.AgentID)
		}
	})
}

func TestPMConstructors_InvalidURNAndEdgePaths(t *testing.T) {
	t.Parallel()

	if _, err := NewBacklogItem("bad:id", "Title", "Desc"); err == nil {
		t.Fatalf("expected NewBacklogItem invalid URN error")
	}
	if _, err := NewInvariantGate("bad:id", "backlog_item", "complete", nil); err == nil {
		t.Fatalf("expected NewInvariantGate invalid URN error")
	}
	if _, err := NewProvenanceInvariantGate("", "backlog_item", "complete"); err == nil {
		t.Fatalf("expected NewProvenanceInvariantGate error on empty ID")
	}
	if _, err := NewEpic("bad:id", "Title", "Desc"); err == nil {
		t.Fatalf("expected NewEpic invalid URN error")
	}
	if _, err := NewADR("bad:id", "Title", "Ctx", "Dec", "Cons"); err == nil {
		t.Fatalf("expected NewADR invalid URN error")
	}
}

func TestBacklogItem_TransitionToArchived(t *testing.T) {
	t.Parallel()

	bli, err := NewBacklogItem("BLI-ARCH-001", "Archive Test", "Testing archive plane")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := bli.TransitionTo(context.Background(), "archived"); err != nil {
		t.Fatalf("TransitionTo archived failed: %v", err)
	}
	if bli.Plane != dna.PlaneApoptotic {
		t.Fatalf("expected PlaneApoptotic, got %s", bli.Plane)
	}
}

func TestEpic_EdgeCoverage(t *testing.T) {
	t.Parallel()

	ep, err := NewEpic("EPIC-EDGE-001", "Edge Epic", "Testing epic edge paths")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// AddMemberWorkUnit with empty ID falls back to URN.ID and deduplicates.
	bli, err := NewBacklogItem("BLI-URN-FALLBACK", "Fallback", "Desc")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	bli.ID = ""
	ep.AddMemberWorkUnit(bli)
	ep.AddMemberWorkUnit(bli)
	if len(ep.BacklogItemRefs) != 1 || ep.BacklogItemRefs[0] != "BLI-URN-FALLBACK" {
		t.Fatalf("expected deduplicated URN.ID ref, got %v", ep.BacklogItemRefs)
	}

	// CheckEnclaveScope skips punctuation-only tokens.
	ep.EnclaveScope = ",,, [pkg/pm]"
	if !ep.CheckEnclaveScope("pkg/pm/pm.go") {
		t.Fatalf("expected pkg/pm/pm.go to match enclave scope")
	}

	// CanPromote skips nil member and rejects complete unit not on PlanePromoted.
	bli.Status = "complete"
	bli.Plane = dna.PlaneStaged
	ep.MemberWorkUnits = []*BacklogItem{nil, bli}
	err = ep.CanPromote(context.Background())
	if err == nil || !strings.Contains(err.Error(), "PlanePromoted") {
		t.Fatalf("expected PlanePromoted error, got %v", err)
	}

	// Promotion invariant gate rejects non-*Epic target object.
	ctx := context.Background()
	if err := ep.Lifecycle.Transition(ctx, ep, "originated"); err != nil {
		t.Fatalf("originated transition failed: %v", err)
	}
	if err := ep.Lifecycle.Transition(ctx, ep, "active"); err != nil {
		t.Fatalf("active transition failed: %v", err)
	}
	if err := ep.Lifecycle.Transition(ctx, "not-an-epic", "complete"); err == nil || !strings.Contains(err.Error(), "expected *Epic") {
		t.Fatalf("expected *Epic type error from promotion gate, got %v", err)
	}
}

func TestADR_SupersededGateWrongType(t *testing.T) {
	t.Parallel()

	adr, err := NewADR("ADR-EDGE-001", "Edge ADR", "Ctx", "Dec", "Cons")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctx := context.Background()
	for _, next := range []string{"originated", "proposed", "accepted"} {
		if err := adr.Lifecycle.Transition(ctx, adr, next); err != nil {
			t.Fatalf("transition to %s failed: %v", next, err)
		}
	}
	if err := adr.Lifecycle.Transition(ctx, "not-an-adr", "superseded"); err == nil || !strings.Contains(err.Error(), "expected *ADR") {
		t.Fatalf("expected *ADR type error from superseded gate, got %v", err)
	}
}
