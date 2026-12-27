package object

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	pinLongID     = "BLI-1798363097501313000-25f8850d"
	pinTitle57    = "Exactly fifty-seven runes in this title, ending in é ok!!"
	pinTitleLong  = "Résumé of a very long backlog title that keeps going well past the column limit"
	pinTitleShort = "Short"
	pinTitleCut   = "Résumé of a very long backlog title that keeps going w..."
)

func pinTableObjects() []map[string]any {
	return []map[string]any{
		{objects.FieldKeyID: pinLongID, objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: pinTitleLong},
		{objects.FieldKeyID: "REQ-1", objects.FieldKeyKind: "requirement", objects.FieldKeyTitle: pinTitle57},
		{objects.FieldKeyID: "GOAL-1", objects.FieldKeyTitle: pinTitleShort},
	}
}

func assertPinnedOutput(t *testing.T, want, got string) {
	t.Helper()
	if got != want {
		t.Fatalf("output drifted:\nwant %q\ngot  %q", want, got)
	}
}

func TestObjectTables_PathTablePinned(t *testing.T) {
	if len([]rune(pinTitle57)) != 57 {
		t.Fatalf("fixture title has %d runes", len([]rune(pinTitle57)))
	}
	cmd, buf := requirementsOutputCommand()
	if err := outputPathTable(cmd, nil); err != nil {
		t.Fatal(err)
	}
	assertPinnedOutput(t, "No path found.\n", buf.String())

	cmd, buf = requirementsOutputCommand()
	if err := outputPathTable(cmd, pinTableObjects()); err != nil {
		t.Fatal(err)
	}
	want := "Path (length: 3):\n\n" +
		fmt.Sprintf("%-5s %-15s %-20s %-60s\n", "Step", "ID", "Kind", "Title") +
		strings.Repeat("-", 100) + "\n" +
		fmt.Sprintf("%-5d %-15s %-20s %-60s\n", 1, pinLongID, objects.KindBacklogItem, pinTitleCut) +
		fmt.Sprintf("%-5d %-15s %-20s %-60s\n", 2, "REQ-1", "requirement", pinTitle57) +
		fmt.Sprintf("%-5d %-15s %-20s %-60s\n", 3, "GOAL-1", "", pinTitleShort)
	assertPinnedOutput(t, want, buf.String())
}

func TestObjectTables_RelatedTablePinned(t *testing.T) {
	cmd, buf := requirementsOutputCommand()
	if err := outputTableArray(cmd, nil); err != nil {
		t.Fatal(err)
	}
	assertPinnedOutput(t, "No related objects found.\n", buf.String())

	cmd, buf = requirementsOutputCommand()
	if err := outputTableArray(cmd, pinTableObjects()); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%-15s %-20s %-60s\n", "ID", "Kind", "Title") +
		strings.Repeat("-", 95) + "\n" +
		fmt.Sprintf("%-15s %-20s %-60s\n", pinLongID, objects.KindBacklogItem, pinTitleCut) +
		fmt.Sprintf("%-15s %-20s %-60s\n", "REQ-1", "requirement", pinTitle57) +
		fmt.Sprintf("%-15s %-20s %-60s\n", "GOAL-1", "", pinTitleShort) +
		"\nTotal: 3 object(s)\n"
	assertPinnedOutput(t, want, buf.String())
}

func TestObjectTables_RequirementsTablePinned(t *testing.T) {
	cmd, buf := requirementsOutputCommand()
	report := &ObjectRequirementsReport{
		ID: "BLI-2", Kind: "backlog_item", CurrentStatus: "originated", Target: "planned",
		Missing: []MissingRequirement{
			{Field: "criteria_refs", Kind: reqKindRef, Accepts: "CRIT-*", Reason: "missing criteria", Fix: "zqk object ref add BLI-2 CRIT-..."},
			{Field: "description_with_a_very_long_name", Kind: reqKindScalar, MinLen: 20, Reason: "too short"},
			{Field: "status", Kind: reqKindPrecondition, Reason: "blocked"},
		},
	}
	if err := outputRequirementsTable(cmd, report); err != nil {
		t.Fatal(err)
	}
	want := "Requirements for BLI-2 (backlog_item): originated -> planned\n" +
		"Ready: NO (3 missing)\n\n" +
		fmt.Sprintf("%-28s %-13s %-14s %s\n", "FIELD", "KIND", "ACCEPTS", "REASON") +
		strings.Repeat("-", 96) + "\n" +
		fmt.Sprintf("%-28s %-13s %-14s %s\n", "criteria_refs", reqKindRef, "CRIT-*", "missing criteria") +
		"  fix: zqk object ref add BLI-2 CRIT-...\n" +
		fmt.Sprintf("%-28s %-13s %-14s %s\n", "description_with_a_very_long_name", reqKindScalar, "min_len=20", "too short") +
		fmt.Sprintf("%-28s %-13s %-14s %s\n", "status", reqKindPrecondition, "-", "blocked")
	assertPinnedOutput(t, want, buf.String())
}
