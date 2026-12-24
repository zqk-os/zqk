package pm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/dna"
)

func TestExtractCellID_EdgeBoundaries(t *testing.T) {
	if got := ExtractCellID("   "); got != "kernel" {
		t.Fatalf("expected kernel for whitespace namespace, got %q", got)
	}
	if got := ExtractCellID("custom-cell"); got != "custom-cell" {
		t.Fatalf("expected custom-cell for colonless namespace, got %q", got)
	}
	if got := ExtractCellID("zqk:"); got != "zqk" {
		t.Fatalf("expected zqk when suffix after colon is empty, got %q", got)
	}
	if got := ExtractCellID("zqk:project_mgmt"); got != "project_mgmt" {
		t.Fatalf("expected project_mgmt, got %q", got)
	}
}

func TestMigrateAndConvertLegacyBacklogItem_Boundaries(t *testing.T) {
	if _, err := MigrateLegacyBacklogItem(nil); err == nil {
		t.Fatal("expected error for empty raw data")
	}
	if _, err := MigrateLegacyBacklogItem([]byte("id: [\nunclosed")); err == nil {
		t.Fatal("expected YAML unmarshal error")
	}
	if _, err := ConvertLegacyBacklogItem(nil, nil); err == nil {
		t.Fatal("expected error for nil legacy item")
	}
	if _, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{Title: "Only title"}, nil); err == nil {
		t.Fatal("expected error for missing ID")
	}
	if _, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{ID: "BLI-1"}, nil); err == nil {
		t.Fatal("expected error for missing title")
	}

	// Fallback UpdatedBy, empty status -> planned, non-zero timestamps.
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	item, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{
		ID:          "BLI-LEGACY-1",
		Title:       "Legacy item",
		UpdatedBy:   "ACC-UPDATER",
		CreatedAt:   &ts,
		UpdatedAt:   &ts,
		NamespaceID: "standalone",
	}, []byte("raw"))
	if err != nil {
		t.Fatalf("ConvertLegacyBacklogItem failed: %v", err)
	}
	if item.Provenance.AgentID != "ACC-UPDATER" {
		t.Fatalf("expected AgentID fallback to UpdatedBy, got %q", item.Provenance.AgentID)
	}
	if item.Status != "planned" {
		t.Fatalf("expected default status planned, got %q", item.Status)
	}
	if !item.CreatedAt.Equal(ts) || !item.UpdatedAt.Equal(ts) {
		t.Fatalf("expected preserved timestamps, got created=%v updated=%v", item.CreatedAt, item.UpdatedAt)
	}

	// Both CreatedBy and UpdatedBy empty -> legacy-migrator, draft -> PlaneDraft.
	draftItem, err := ConvertLegacyBacklogItem(&LegacyBacklogItem{
		ID:     "BLI-LEGACY-DRAFT",
		Title:  "Draft item",
		Status: "draft",
	}, []byte("raw-draft"))
	if err != nil {
		t.Fatalf("ConvertLegacyBacklogItem draft failed: %v", err)
	}
	if draftItem.Provenance.AgentID != "legacy-migrator" {
		t.Fatalf("expected legacy-migrator fallback, got %q", draftItem.Provenance.AgentID)
	}
	if draftItem.Plane != dna.PlaneDraft {
		t.Fatalf("expected PlaneDraft, got %v", draftItem.Plane)
	}
}

func TestConstructorsAndTransitions_BacklogItemAndGateBoundaries(t *testing.T) {
	ctx := context.Background()

	if _, err := NewBacklogItem("", "t", "d"); err == nil {
		t.Fatal("expected error for empty BLI ID")
	}
	if _, err := NewBacklogItem("BLI-1", "", "d"); err == nil {
		t.Fatal("expected error for empty BLI title")
	}
	if _, err := NewBacklogItem("BLI-1", "t", ""); err == nil {
		t.Fatal("expected error for empty BLI description")
	}

	bli, err := NewBacklogItem("BLI-ARCHIVE", "Archive test", "Desc")
	if err != nil {
		t.Fatalf("NewBacklogItem failed: %v", err)
	}
	if err := bli.TransitionTo(ctx, "archived"); err != nil {
		t.Fatalf("TransitionTo archived failed: %v", err)
	}
	if bli.Plane != dna.PlaneApoptotic {
		t.Fatalf("expected PlaneApoptotic after archive, got %v", bli.Plane)
	}

	if _, err := NewInvariantGate("", "k", "s", nil); err == nil {
		t.Fatal("expected error for empty gate ID")
	}
	if _, err := NewInvariantGate("G-1", "", "s", nil); err == nil {
		t.Fatal("expected error for empty gate targetKind")
	}
	if _, err := NewInvariantGate("G-1", "k", "", nil); err == nil {
		t.Fatal("expected error for empty gate targetStatus")
	}
	if _, err := NewProvenanceInvariantGate("", "k", "s"); err == nil {
		t.Fatal("expected error propagating from NewInvariantGate")
	}
}

func TestConstructorsAndTransitions_EpicAndADRBoundaries(t *testing.T) {
	ctx := context.Background()

	if _, err := NewEpic("", "title", "desc"); err == nil {
		t.Fatal("expected error for empty epic ID")
	}
	if _, err := NewEpic("EPIC-1", "", "desc"); err == nil {
		t.Fatal("expected error for empty epic title")
	}

	ep, err := NewEpic("EPIC-EDGE", "Edge Epic", "Desc")
	if err != nil {
		t.Fatalf("NewEpic failed: %v", err)
	}
	// Nil work unit is a no-op.
	ep.AddMemberWorkUnit(nil)
	if len(ep.MemberWorkUnits) != 0 {
		t.Fatalf("expected 0 member work units after nil add, got %d", len(ep.MemberWorkUnits))
	}

	// Unit with empty ID falls back to URN.ID and deduplicates refs on second add.
	u, err := NewBacklogItem("BLI-URN-ONLY", "URN only", "Desc")
	if err != nil {
		t.Fatalf("NewBacklogItem failed: %v", err)
	}
	u.ID = ""
	ep.AddMemberWorkUnit(u)
	ep.AddMemberWorkUnit(u)
	if len(ep.BacklogItemRefs) != 1 || ep.BacklogItemRefs[0] != "BLI-URN-ONLY" {
		t.Fatalf("expected deduplicated URN.ID ref, got %v", ep.BacklogItemRefs)
	}

	// CheckEnclaveScope skips punctuation-only tokens.
	ep.EnclaveScope = ",,, ;;; pkg/pm"
	if !ep.CheckEnclaveScope("pkg/pm/pm.go") {
		t.Fatal("expected pkg/pm/pm.go to match enclave scope")
	}
	if ep.CheckEnclaveScope("pkg/other/file.go") {
		t.Fatal("expected pkg/other/file.go to be outside enclave scope")
	}

	// CanPromote skips nil units, uses URN.ID fallback, and rejects non-PlanePromoted complete unit.
	ep2, err := NewEpic("EPIC-PROMOTE", "Promote Epic", "Desc")
	if err != nil {
		t.Fatalf("NewEpic failed: %v", err)
	}
	u2, err := NewBacklogItem("BLI-NOT-PROMOTED", "Not promoted", "Desc")
	if err != nil {
		t.Fatalf("NewBacklogItem failed: %v", err)
	}
	u2.ID = ""
	u2.Status = "complete"
	u2.Plane = dna.PlaneStaged
	ep2.MemberWorkUnits = []*BacklogItem{nil, u2}
	err = ep2.CanPromote(ctx)
	if err == nil || !strings.Contains(err.Error(), "PlanePromoted") {
		t.Fatalf("expected PlanePromoted error, got %v", err)
	}

	// NewADR error boundaries.
	if _, err := NewADR("", "title", "ctx", "dec", "cons"); err == nil {
		t.Fatal("expected error for empty ADR ID")
	}
	if _, err := NewADR("ADR-1", "", "ctx", "dec", "cons"); err == nil {
		t.Fatal("expected error for empty ADR title")
	}
}
