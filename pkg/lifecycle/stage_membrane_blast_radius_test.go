package lifecycle

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestMembraneHopPlan_FormatBlastRadiusSummary(t *testing.T) {
	plan := &MembraneHopPlan{
		To: objects.ObjectStatusArchived,
		Members: []MembraneMember{
			{ID: "GOAL-1", Kind: objects.KindGoal},
			{ID: "PRI-1", Kind: objects.KindPriorityPlan},
			{ID: "PRI-2", Kind: objects.KindPriorityPlan},
			{ID: "REQ-1", Kind: objects.KindRequirement},
			{ID: "CRIT-SKIP", Kind: objects.KindCriteria, Skip: true},
		},
	}
	got := plan.FormatBlastRadiusSummary()
	want := "1 goal, 2 priority_plan, 1 requirement"
	if got != want {
		t.Fatalf("FormatBlastRadiusSummary() = %q, want %q", got, want)
	}

	var nilPlan *MembraneHopPlan
	if gotNil := nilPlan.FormatBlastRadiusSummary(); gotNil != "0 objects" {
		t.Fatalf("nil FormatBlastRadiusSummary() = %q, want %q", gotNil, "0 objects")
	}
}
