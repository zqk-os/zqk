package system

import (
	stdcontext "context"
	"fmt"
	"strings"
	"time"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strategicalign"
	"github.com/zqk-os/zqk/pkg/teleology"

	"github.com/spf13/cobra"
)

// NewAlignCmd creates the system align command for strategic alignment validation.
// Implements BLI-780 (align), BLI-781 (alignment scoring) per
// docs/architecture/project-discovery-and-strategic-alignment-v1.0.md.
// Issue #2862: scores only the active strategic set unless --include-inactive / --vision.
func NewAlignCmd() *cobra.Command {
	var gaps bool
	var goalID string
	var scoreOnly bool
	var dashboard bool
	var includeInactive bool
	var visionID string

	helpBuilder := clipkg.DynamicHelpBuilder(
		"Validate strategic alignment (goal-work alignment)",
		"Validates that work items (e.g. backlog items) trace to active goals. Outputs alignment score (0-100).",
		"",
		"Alignment checks:",
		"  - Goal alignment: work items with goal_refs vs the active goal set",
		"  - Alignment score: 0-100 over non-parked items (BLI-781 / #2862)",
		"  - Work tracing only to inactive goals is listed as parked (not aligned, not a gap)",
		"  - Use --dashboard for a comprehensive alignment view (BLI-782)",
		"  - Use --gaps to list only items without goal alignment",
		"  - Use --goal to focus on a specific goal",
		"  - Use --vision to score against a specific vision's goals",
		"  - Use --include-inactive to include inactive goals in the scoring set",
		"  - Use --score to output only the alignment score (for scripting)",
	).
		AddExample("Check alignment", "%s system align").
		AddExample("Alignment dashboard", "%s system align --dashboard").
		AddExample("Show alignment gaps only", "%s system align --gaps").
		AddExample("Alignment for a specific goal", "%s system align --goal GOAL-001").
		AddExample("Include inactive strategic set", "%s system align --include-inactive").
		AddExample("Score a parked vision", "%s system align --vision VIS-001").
		AddExample("Score only (scripting)", "%s system align --score").
		ExcludeCommonFlags()

	alignCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemAlignCommandBuilder(), &cobra.Command{
		Use: "align",
	})
	cli.BindAsyncProgress(alignCmd, func(cmd *cobra.Command, args []string) error {
		return runAlign(cmd, gaps, goalID, scoreOnly, dashboard, includeInactive, visionID)
	})

	helpBuilder.ApplyToCommand(alignCmd)
	cli.AddCommonFlags(alignCmd)

	alignCmd.Flags().BoolVar(&gaps, "gaps", false, "Show only items without goal alignment")
	alignCmd.Flags().StringVar(&goalID, objects.KindGoal, "", "Filter by goal ID (e.g. GOAL-001); show only work aligned to this goal")
	alignCmd.Flags().BoolVar(&scoreOnly, "score", false, "Output only the alignment score (0-100) for scripting/dashboards")
	alignCmd.Flags().BoolVar(&dashboard, "dashboard", false, "Show comprehensive alignment dashboard (score, goal coverage, and metrics)")
	alignCmd.Flags().BoolVar(&includeInactive, "include-inactive", false, "Include inactive goals in the scoring set (label inactive separately)")
	alignCmd.Flags().StringVar(&visionID, "vision", "", "Score against goals belonging to this vision ID")

	return alignCmd
}

type wave7AlignOutputParams struct {
	result         map[string]any
	alignmentScore float64
	totalListed    int
	withCount      int
	gapCount       int
	parkedCount    int
	goalsCount     int
	activeVision   string
	scoreOnly      bool
	dashboard      bool
	gapsOnly       bool
	goalID         string
}

func runAlign(cmd *cobra.Command, gapsOnly bool, goalID string, scoreOnly bool, dashboard bool, includeInactive bool, visionID string) error {
	return withSystemStorageContext(cmd, func(sess *SystemStorageSession) error {
		ctx := cmd.Context()
		listResult, err := sess.List(ctx, storage.ListFilter{
			Kind: objects.KindBacklogItem,
			Filters: map[string]any{
				objects.FieldKeyStatus: map[string]any{
					"$ne": objects.ObjectStatusArchived,
				},
			},
			Fields:  []string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, "goal_ref", objects.FieldKeyGoalRefs, objects.FieldKeyRequirementRefs, "requirement_ref", objects.FieldKeyRelatedObjectRefs},
			Limit:   10000,
			SortBy:  "id",
			SortAsc: true,
		})
		if err != nil {
			return errfmt.Newf("list backlog_item").Wrap(err)
		}

		reqToGoalRefs := wave7LoadAlignReqToGoals(ctx, sess)
		activeVision, scoringGoals := wave7LoadAlignStrategicSet(ctx, sess, goalID, visionID, includeInactive)
		withGoals, withoutGoals, parked := wave7ClassifyAlignBacklogItems(ctx, sess, listResult.Objects, reqToGoalRefs, goalID, scoringGoals)

		totalListed := len(listResult.Objects)
		withCount := len(withGoals)
		parkedCount := len(parked)
		gapCount := len(withoutGoals)
		scorable := withCount + gapCount
		if goalID != emptyValue {
			gapCount = totalListed - withCount
			scorable = totalListed
		}
		var coveragePct float64
		if scorable > 0 {
			coveragePct = 100 * float64(withCount) / float64(scorable)
		}
		alignmentScore := RoundTwo(coveragePct)

		projectRoot := ProjectRootOrResolve(sess.Ctx.ProjectRoot)
		taxonomy, taxErr := teleology.LoadTaxonomy(projectRoot)
		if taxErr != nil {
			logging.LogSwallowedError(taxErr)
		}
		teleologyReport := teleology.EvaluateWorkItemsTeleologicalDrift(listResult.Objects, taxonomy)
		if teleologyReport != nil && taxonomy != nil && taxonomy.Enabled && teleologyReport.DriftCount > 0 {
			alignmentScore = RoundTwo(alignmentScore * (teleologyReport.TeleologicalScore / 100.0))
		}

		result := wave7BuildAlignResult(
			totalListed, withCount, gapCount, parkedCount, scorable,
			coveragePct, alignmentScore, len(scoringGoals), activeVision,
			visionID, goalID, includeInactive, gapsOnly,
			withGoals, withoutGoals, parked, taxonomy, teleologyReport,
		)

		if goalID == emptyValue {
			if persistErr := persistAlignCache(projectRoot, result); persistErr != nil {
				logging.Fluent(logging.GetLoggerFromProfile(sess.Ctx.Profile)).
					Warn("Failed to persist ambient alignment cache").
					WithError(persistErr).
					Log()
			}
		}

		return wave7RenderAlignOutput(cmd, sess, wave7AlignOutputParams{
			result:         result,
			alignmentScore: alignmentScore,
			totalListed:    totalListed,
			withCount:      withCount,
			gapCount:       gapCount,
			parkedCount:    parkedCount,
			goalsCount:     len(scoringGoals),
			activeVision:   activeVision,
			scoreOnly:      scoreOnly,
			dashboard:      dashboard,
			gapsOnly:       gapsOnly,
			goalID:         goalID,
		})
	})
}

func wave7LoadAlignReqToGoals(ctx stdcontext.Context, sess *SystemStorageSession) map[string]map[string]bool {
	reqList, err := sess.List(ctx, storage.ListFilter{
		Kind: objects.KindRequirement,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$ne": objects.ObjectStatusArchived,
			},
		},
		Fields: []string{objects.FieldKeyID, objects.FieldKeyGoalRefs, "goal_ref", objects.FieldKeyRelatedObjectRefs},
		Limit:  10000,
	})
	if err != nil {
		logging.LogSwallowedError(err)
	}
	reqToGoalRefs := make(map[string]map[string]bool)
	if reqList == nil {
		return reqToGoalRefs
	}
	for _, robj := range reqList.Objects {
		if rid := objects.GetString(robj, objects.FieldKeyID); rid != "" {
			if grefs := GoalRefsFromObject(robj); len(grefs) > 0 {
				reqToGoalRefs[rid] = grefs
			}
		}
	}
	return reqToGoalRefs
}

func wave7LoadAlignStrategicSet(ctx stdcontext.Context, sess *SystemStorageSession, goalID, visionID string, includeInactive bool) (string, map[string]bool) {
	visionList, visionErr := sess.List(ctx, storage.ListFilter{
		Kind: objects.KindVision,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$ne": objects.ObjectStatusArchived,
			},
		},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyStatus},
		Limit:   5000,
		SortBy:  "id",
		SortAsc: true,
	})
	if visionErr != nil {
		logging.LogSwallowedError(visionErr)
	}
	visions := strategicalign.VisionInfos(visionList == nil, func() []map[string]any {
		return visionList.Objects
	})
	activeVision := strategicalign.ActiveVisionID(visions)

	goalList, goalErr := sess.List(ctx, storage.ListFilter{
		Kind: objects.KindGoal,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$ne": objects.ObjectStatusArchived,
			},
		},
		Fields:  []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyVisionRef},
		Limit:   5000,
		SortBy:  "id",
		SortAsc: true,
	})
	if goalErr != nil {
		logging.LogSwallowedError(goalErr)
	}
	var goals []strategicalign.GoalInfo
	if goalList != nil {
		for _, obj := range goalList.Objects {
			goals = append(goals, strategicalign.GoalInfo{
				ID:        objects.GetString(obj, objects.FieldKeyID),
				Status:    objects.GetString(obj, objects.FieldKeyStatus),
				VisionRef: objects.GetString(obj, objects.FieldKeyVisionRef),
			})
		}
	}

	opts := strategicalign.Options{
		IncludeInactive: includeInactive,
		VisionID:        strings.TrimSpace(visionID),
	}
	scoringGoals := strategicalign.ScoringGoalIDs(goals, opts)
	if goalID != emptyValue {
		scoringGoals = map[string]bool{goalID: true}
	}
	return activeVision, scoringGoals
}

func wave7ClassifyAlignBacklogItems(
	ctx stdcontext.Context,
	sess *SystemStorageSession,
	items []map[string]any,
	reqToGoalRefs map[string]map[string]bool,
	goalID string,
	scoringGoals map[string]bool,
) (withGoals, withoutGoals, parked []map[string]any) {
	for _, obj := range items {
		refs := wave7ResolveAlignItemGoalRefs(ctx, sess, obj, reqToGoalRefs)
		if goalID != emptyValue {
			if refs[goalID] {
				withGoals = append(withGoals, obj)
			}
			continue
		}
		switch strategicalign.ClassifyRefs(refs, scoringGoals) {
		case strategicalign.WorkAligned:
			withGoals = append(withGoals, obj)
		case strategicalign.WorkParked:
			parked = append(parked, obj)
		default:
			withoutGoals = append(withoutGoals, obj)
		}
	}
	return withGoals, withoutGoals, parked
}

func wave7ResolveAlignItemGoalRefs(ctx stdcontext.Context, sess *SystemStorageSession, obj map[string]any, reqToGoalRefs map[string]map[string]bool) map[string]bool {
	refs := GoalRefsFromObject(obj)
	if len(refs) > 0 {
		return refs
	}
	var linkedReqs []string
	if rList, ok := obj[objects.FieldKeyRequirementRefs].([]any); ok {
		for _, item := range rList {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" && s != "<nil>" {
				linkedReqs = append(linkedReqs, s)
			}
		}
	} else if rList, ok := obj[objects.FieldKeyRequirementRefs].([]string); ok {
		linkedReqs = append(linkedReqs, rList...)
	}
	if rRef := strings.TrimSpace(objects.GetString(obj, "requirement_ref")); rRef != "" {
		linkedReqs = append(linkedReqs, rRef)
	}

	for _, reqID := range linkedReqs {
		if parentGoals, found := reqToGoalRefs[reqID]; found {
			for g := range parentGoals {
				refs[g] = true
			}
			continue
		}
		if reqObj, rerr := sess.Read(ctx, reqID); rerr == nil && reqObj != nil {
			parentGoals := GoalRefsFromObject(reqObj)
			if len(parentGoals) > 0 {
				reqToGoalRefs[reqID] = parentGoals
				for g := range parentGoals {
					refs[g] = true
				}
			}
		}
	}
	return refs
}

func wave7BuildAlignResult(
	totalListed, withCount, gapCount, parkedCount, scorable int,
	coveragePct, alignmentScore float64,
	goalsCount int,
	activeVision, visionID, goalID string,
	includeInactive, gapsOnly bool,
	withGoals, withoutGoals, parked []map[string]any,
	taxonomy *teleology.TaxonomyConfig,
	teleologyReport *teleology.TeleologicalAlignmentReport,
) map[string]any {
	computedAt := time.Now().UTC().Format(time.RFC3339)
	result := map[string]any{
		"alignment": map[string]any{
			"goal_work": map[string]any{
				"total_work_items":    totalListed,
				"items_with_goals":    withCount,
				"items_without_goals": gapCount,
				"items_parked":        parkedCount,
				"goal_coverage_pct":   RoundTwo(coveragePct),
				"scorable_items":      scorable,
			},
			"alignment_score": alignmentScore,
		},
		"alignment_score": alignmentScore,
		"goals_count":     goalsCount,
		"active_vision":   activeVision,
		"computed_at":     computedAt,
	}
	if trimmedVision := strings.TrimSpace(visionID); trimmedVision != "" {
		result["vision_filter"] = trimmedVision
	}
	if includeInactive {
		result["include_inactive"] = true
	}
	if parkedCount > 0 {
		result["parked"] = parked
		result["parked_sample"] = TruncateGaps(parked, 20)
	}
	if teleologyReport != nil && taxonomy != nil && taxonomy.Enabled {
		result["teleological_alignment"] = teleologyReport
		if alignMap, ok := result["alignment"].(map[string]any); ok {
			alignMap["teleological_alignment"] = teleologyReport
		}
		if teleologyReport.DriftCount > 0 {
			result["semantic_drift_warning"] = fmt.Sprintf("%d item(s) exhibit teleological drift outside registered taxonomy %s", teleologyReport.DriftCount, teleologyReport.TaxonomyBoundary)
		}
	}
	if goalID != emptyValue {
		result["goal_filter"] = goalID
		result["aligned_items"] = withGoals
	}
	if gapsOnly {
		if goalID != emptyValue {
			result["gaps"] = nil
		} else {
			result["gaps"] = withoutGoals
		}
	} else if goalID == emptyValue {
		result["gaps_sample"] = TruncateGaps(withoutGoals, 20)
	}
	return result
}

func wave7RenderAlignOutput(cmd *cobra.Command, sess *SystemStorageSession, p wave7AlignOutputParams) error {
	if p.scoreOnly {
		return cli.WriteOutput(cmd, []byte(fmt.Sprintf("%.1f\n", p.alignmentScore)))
	}
	if p.dashboard {
		return OutputAlignDashboard(cmd, p.result, p.alignmentScore, p.totalListed, p.withCount, p.gapCount, p.parkedCount, p.goalsCount, p.activeVision)
	}
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		if err := cli.FormatOutput(cmd, p.result); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(sess.Ctx.Profile)).Error("align format output", err).Log()
			return err
		}
		return nil
	default:
		return OutputAlignTable(cmd, p.result, p.gapsOnly, p.goalID)
	}
}
