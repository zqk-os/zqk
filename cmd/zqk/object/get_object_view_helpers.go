package object

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/objects"
)

// resolveGetViewAndHydration extracts view and link-hydration flags from the command.
func resolveGetViewAndHydration(cmd *cobra.Command) (string, objectget.LinkHydration, error) {
	var flags clipkg.FlagBag
	var viewName, linkHydrationRaw string
	if cmd != nil && cmd.Flags() != nil {
		if cmd.Flags().Lookup("view") != nil {
			viewName = flags.StringTrimmed(cmd, "view")
		}
		if cmd.Flags().Lookup("link-hydration") != nil {
			linkHydrationRaw = flags.String(cmd, "link-hydration")
		}
		if err := flags.Err(); err != nil {
			return "", objectget.HydrationUnspecified, err
		}
	}
	if viewName == emptyValue {
		viewName = objectget.ViewDefault
	}
	switch viewName {
	case objectget.ViewDefault,
		objectget.ViewMilestoneCompletionReport,
		objectget.ViewMilestoneProgressReport:
	default:
		return "", objectget.HydrationUnspecified, errfmt.Errorf(
			"unknown --view %q (allowed: %s, %s, %s)",
			viewName,
			objectget.ViewDefault,
			objectget.ViewMilestoneCompletionReport,
			objectget.ViewMilestoneProgressReport,
		)
	}

	hydration, parseErr := objectget.ParseLinkHydration(linkHydrationRaw)
	if parseErr != nil {
		return "", objectget.HydrationUnspecified, parseErr
	}
	return viewName, hydration, nil
}

// applyObjectGetOverlays applies the shared "reference resolver overlay" and any
// higher-level view overlays (e.g. milestone completion/progress).
//
// Hydration policy is centralized in pkg/objectget for CLI, MCP, and hooks.
func applyObjectGetOverlays(proc *cli.Processor, obj map[string]any, viewName string, hydration objectget.LinkHydration) {
	kind, _ := obj[objects.FieldKeyKind].(string)
	plan := objectget.OverlayPlanFor(kind, viewName, hydration)

	applyReferenceResolverOverlay(proc, obj, plan.ReferenceResolver)
	if plan.ApplyMilestoneCriteriaOverlay {
		applyMilestoneCriteriaOverlay(proc, obj)
	}
	if plan.ApplyChildRollupOverlay {
		applyChildRollupOverlay(proc, obj)
	}
}

func applyObjectViewProjection(viewName string, obj map[string]any) map[string]any {
	switch viewName {
	case objectget.ViewDefault, "":
		return obj
	case objectget.ViewMilestoneCompletionReport:
		return objects.PickTopLevelFields(obj, []string{
			objects.FieldKeyID,
			objects.FieldKeyKind,
			objects.FieldKeyTitle,
			objects.FieldKeyStatus,
			objects.FieldKeyPriorityTier,
			"child_rollup",
			"milestone_complete",
			"milestone_percent_complete",
			"milestone_complete_via_criteria_refs",
			"milestone_percent_complete_via_criteria_refs",
			"resolved_" + objects.FieldKeyCriteriaRefs,
		})
	case objectget.ViewMilestoneProgressReport:
		return objects.PickTopLevelFields(obj, []string{
			objects.FieldKeyID,
			objects.FieldKeyKind,
			objects.FieldKeyTitle,
			objects.FieldKeyStatus,
			objects.FieldKeyPriorityTier,
			"child_rollup",
			"milestone_complete",
			"milestone_percent_complete",
			"milestone_percent_complete_via_criteria_refs",
			"resolved_" + objects.FieldKeyCriteriaRefs,
		})
	default:
		// Unknown view: return full object rather than surprising users by dropping fields.
		return obj
	}
}
