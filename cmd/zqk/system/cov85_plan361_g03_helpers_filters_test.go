package system

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestPlan361G03CheckAllHelpers_TierAndSurfaceFilters(t *testing.T) {
	plan361G03Isolate(t)
	results := []CheckResult{
		{
			ObjectID: "GOAL-TIER",
			Issues: []Issue{
				{Tier: 1, Category: "lifecycle", Message: "Precondition not met for transition from active"},
				{Tier: 2, Category: "metadata", Message: "field is empty"},
			},
		},
		{
			ObjectID: "GOAL-CLEAN",
			Issues:   []Issue{{Tier: 2, Category: "metadata", Message: "field is empty"}},
		},
	}

	noFlags := &cobra.Command{Use: "check"}
	got := filterResultsByTierIfNeeded(noFlags, results)
	if len(got) != 2 {
		t.Fatalf("missing flags should keep all results, got %d", len(got))
	}

	tierCmd := &cobra.Command{Use: "check"}
	tierCmd.Flags().Int("tier", 1, "")
	tierCmd.Flags().String("surface", "", "")
	filtered := filterResultsByTierIfNeeded(tierCmd, results)
	if len(filtered) != 1 || filtered[0].ObjectID != "GOAL-TIER" || len(filtered[0].Issues) != 1 || filtered[0].Issues[0].Tier != 1 {
		t.Fatalf("tier filter = %+v", filtered)
	}

	surfaceCmd := &cobra.Command{Use: "check"}
	surfaceCmd.Flags().Int("tier", 0, "")
	surfaceCmd.Flags().String("surface", "auth", "")
	surfaced := filterResultsBySurfaceIfNeeded(surfaceCmd, results)
	if len(surfaced) == 0 {
		t.Fatal("auth surface should keep process-failure issues")
	}
	for _, r := range surfaced {
		if len(r.Issues) == 0 {
			t.Fatalf("surface filter kept empty result %+v", r)
		}
	}

	hiddenCmd := &cobra.Command{Use: "check"}
	hiddenCmd.Flags().String("surface", "auth", "")
	hidden := filterResultsBySurfaceIfNeeded(hiddenCmd, []CheckResult{{
		ObjectID: "GOAL-HIDDEN",
		Issues:   []Issue{{Tier: 2, Category: "metadata", Message: "field is empty"}},
	}})
	if len(hidden) != 0 {
		t.Fatalf("data-completeness issue should be hidden on auth surface, got %+v", hidden)
	}
}
