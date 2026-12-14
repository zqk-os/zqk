package system

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// persistAlignCache atomically writes the latest alignment result to
// .zqk/state/ambient/align-latest.json so diagnostics (e.g. zqk system doctor)
// and ambient consumers observe the fresh alignment score and computed_at timestamp.
func persistAlignCache(projectRoot string, result map[string]any) error {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil
	}
	cachePath := filepath.Join(projectRoot, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	if err := fileutil.MkdirAll(filepath.Dir(cachePath), paths.DirPerm755); err != nil {
		return errfmt.Newf("create ambient alignment directory").Wrap(err)
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return errfmt.Newf("marshal alignment cache").Wrap(err)
	}
	data = append(data, '\n')
	if err := fileutil.WriteFileAtomic(cachePath, data, paths.FilePerm644); err != nil {
		return errfmt.Newf("write alignment cache").Wrap(err)
	}
	return nil
}

// GoalRefsFromObject extracts goal references from an object
func GoalRefsFromObject(obj map[string]any) map[string]bool {
	refs := make(map[string]bool)
	for _, g := range objects.ExtractGoalRefs(obj) {
		refs[g] = true
	}
	return refs
}

// RoundTwo rounds a float to two decimal places
func RoundTwo(f float64) float64 {
	return float64(int(f*100+0.5)) / 100
}

// TruncateGaps truncates a list of gaps to a maximum size
func TruncateGaps(items []map[string]any, max int) []map[string]any {
	if len(items) <= max {
		return items
	}
	return items[:max]
}

// OutputAlignDashboard writes a comprehensive alignment dashboard
func OutputAlignDashboard(cmd *cobra.Command, result map[string]any, alignmentScore float64, total, withCount, gapCount, parkedCount, goalsCount int, activeVision string) error {
	format := cli.GetFormat(cmd)
	scorable := withCount + gapCount
	coverage := 0.0
	if scorable > 0 {
		coverage = 100 * float64(withCount) / float64(scorable)
	}
	dashboardData := map[string]any{
		"dashboard":               true,
		"overall_alignment_score": alignmentScore,
		"goal_coverage_pct":       coverage,
		"goal_work": map[string]any{
			"total_work_items":    total,
			"items_with_goals":    withCount,
			"items_without_goals": gapCount,
			"items_parked":        parkedCount,
			"scorable_items":      scorable,
		},
		"goals_count":   goalsCount,
		"active_vision": activeVision,
	}

	switch format {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, dashboardData)
	default:
		var buf strings.Builder
		headers := []string{"METRIC", "VALUE", "DETAILS"}
		var rows [][]string

		rows = append(rows, []string{"Overall Alignment", fmt.Sprintf("%.1f / 100", alignmentScore), "Aggregate system score (active set)"})
		rows = append(rows, []string{"Goal Coverage", fmt.Sprintf("%.1f%%", coverage), fmt.Sprintf("%d of %d scorable items aligned", withCount, scorable)})
		rows = append(rows, []string{"Goals Defined", fmt.Sprintf("%d", goalsCount), "Active strategic goals in scoring set"})
		activeLabel := activeVision
		if activeLabel == "" {
			activeLabel = "(none)"
		}
		rows = append(rows, []string{"Active Vision", activeLabel, "Vision in force for alignment"})
		rows = append(rows, []string{"Alignment Gaps", fmt.Sprintf("%d", gapCount), "Items missing goal alignment"})
		rows = append(rows, []string{"Parked Items", fmt.Sprintf("%d", parkedCount), "Items tracing only to inactive goals"})

		buf.WriteString(clipkg.RenderTableWithTitle("SYSTEM ALIGNMENT DASHBOARD", headers, nil, rows))
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}
}

// OutputAlignTable writes a basic alignment table
func OutputAlignTable(cmd *cobra.Command, result map[string]any, gapsOnly bool, goalID string) error {
	var buf strings.Builder

	align, _ := result["alignment"].(map[string]any)
	gw, _ := align["goal_work"].(map[string]any)
	total, _ := gw["total_work_items"].(int)
	withCount, _ := gw["items_with_goals"].(int)
	gapCount, _ := gw["items_without_goals"].(int)
	parkedCount, _ := gw["items_parked"].(int)
	coverage, _ := gw["goal_coverage_pct"].(float64)
	score, _ := result["alignment_score"].(float64)
	activeVision, _ := result["active_vision"].(string)

	buf.WriteString("Strategic alignment (goal-work)\n")
	buf.WriteString("--------------------------------\n")
	fmt.Fprintf(&buf, "  Alignment score:       %.1f (0-100)\n", score)
	fmt.Fprintf(&buf, "  Total work items:     %d\n", total)
	fmt.Fprintf(&buf, "  Items with goals:     %d\n", withCount)
	fmt.Fprintf(&buf, "  Items without goals:  %d\n", gapCount)
	fmt.Fprintf(&buf, "  Items parked:         %d\n", parkedCount)
	fmt.Fprintf(&buf, "  Goal coverage:         %.1f%%\n", coverage)
	if activeVision != "" {
		fmt.Fprintf(&buf, "  Active vision:         %s\n", activeVision)
	} else {
		buf.WriteString("  Active vision:         (none)\n")
	}
	if goalID != "" {
		fmt.Fprintf(&buf, "  Goal filter:           %s\n", goalID)
	}
	if vf, ok := result["vision_filter"].(string); ok && vf != "" {
		fmt.Fprintf(&buf, "  Vision filter:         %s\n", vf)
	}
	buf.WriteString("\n")

	if gapsOnly {
		gaps, _ := result["gaps"].([]map[string]any)
		if len(gaps) > 0 {
			buf.WriteString("Items without goal alignment (gaps):\n")
			for _, obj := range gaps {
				id, _ := obj[objects.FieldKeyID].(string)
				title, _ := obj[objects.FieldKeyTitle].(string)
				if title == "" {
					title = "(no title)"
				}
				fmt.Fprintf(&buf, "  - %s %s\n", id, title)
			}
		}
	} else if goalID != "" {
		items, _ := result["aligned_items"].([]map[string]any)
		if len(items) > 0 {
			fmt.Fprintf(&buf, "Items aligned to %s:\n", goalID)
			for _, obj := range items {
				id, _ := obj[objects.FieldKeyID].(string)
				title, _ := obj[objects.FieldKeyTitle].(string)
				if title == "" {
					title = "(no title)"
				}
				fmt.Fprintf(&buf, "  - %s %s\n", id, title)
			}
		}
	}

	if parked, ok := result["parked_sample"].([]map[string]any); ok && len(parked) > 0 && !gapsOnly {
		buf.WriteString("Parked items (inactive goals only):\n")
		for _, obj := range parked {
			id, _ := obj[objects.FieldKeyID].(string)
			title, _ := obj[objects.FieldKeyTitle].(string)
			if title == "" {
				title = "(no title)"
			}
			fmt.Fprintf(&buf, "  - %s %s\n", id, title)
		}
	}

	return cli.WriteOutput(cmd, []byte(buf.String()))
}
