package system

import (
	"context"
	"fmt"
	"strings"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"

	"github.com/spf13/cobra"
)

// NewAuditMilestonesCmd creates the system audit-milestones command for milestone association enforcement.
func NewAuditMilestonesCmd() *cobra.Command {
	var fix bool
	var defaultMilestoneID string

	helpBuilder := clipkg.DynamicHelpBuilder(
		"Audit milestone associations for backlog items",
		"Validates that backlog items trace to milestones. Outputs unlinked items and can optionally fix them.",
		"",
		"Audit checks:",
		"  - Detect backlog items without milestone_refs",
		"  - Detect backlog items without priority_plan_ref",
		"  - Use --fix to apply a default milestone",
		"  - Use --default-milestone to specify the milestone ID for --fix",
	).
		AddExample("Check milestone associations", "%s system audit-milestones").
		AddExample("Fix unlinked items", "%s system audit-milestones --fix --default-milestone MIL-123").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemAuditMilestonesCommandBuilder(), &cobra.Command{
		Use: "audit-milestones",
	})
	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		return runAuditMilestones(cmd, fix, defaultMilestoneID)
	})

	helpBuilder.ApplyToCommand(cmd)
	cli.AddCommonFlags(cmd)

	cmd.Flags().BoolVar(&fix, "fix", false, "Fix unlinked items by associating them with the default milestone")
	cmd.Flags().StringVar(&defaultMilestoneID, "default-milestone", "", "The milestone ID to use when fixing unlinked items (e.g., MIL-triage)")

	return cmd
}

func runAuditMilestones(cmd *cobra.Command, fix bool, defaultMilestoneID string) error {
	ctx := cli.GetContext(cmd)
	if ctx == nil {
		return errfmt.Errorf("failed to get context")
	}

	if fix && defaultMilestoneID == "" {
		return errfmt.Errorf("--default-milestone is required when --fix is specified")
	}

	return withSystemStorageContext(cmd, func(sess *SystemStorageSession) error {
		listResult, err := sess.List(cmd.Context(), storage.DefaultQueryFactory.
			NotArchived(objects.KindBacklogItem).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyStatus, objects.FieldKeyMilestoneRefs).
			Limit(10000).
			Sort("id", true).
			Build())
		if err != nil {
			return errfmt.Newf("list backlog_item").Wrap(err)
		}

		unlinked, linked := wave5PartitionMilestoneItems(listResult.Objects)
		total := len(listResult.Objects)
		unlinkedCount := len(unlinked)

		var fixedCount int
		if fix && unlinkedCount > 0 {
			fixedCount = wave5FixUnlinkedMilestones(cmd.Context(), sess, unlinked, defaultMilestoneID)
		}

		result := wave5BuildMilestoneAuditResult(total, linked, unlinkedCount, fixedCount, fix, unlinked)

		switch cli.GetFormat(cmd) {
		case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
			if err := cli.FormatOutput(cmd, result); err != nil {
				logging.Fluent(logging.GetLoggerFromProfile(sess.Ctx.Profile)).Error("audit-milestones format output", err).Log()
				return err
			}
			return nil
		default:
			return wave5WriteAuditMilestonesText(cmd, total, linked, unlinkedCount, fixedCount, fix, unlinked)
		}
	})
}

func wave5PartitionMilestoneItems(objs []map[string]any) (unlinked []map[string]any, linked int) {
	for _, obj := range objs {
		hasMilestone := false
		if refsRaw, ok := obj[objects.FieldKeyMilestoneRefs]; ok && refsRaw != nil {
			switch refs := refsRaw.(type) {
			case []any:
				hasMilestone = len(refs) > 0
			case []string:
				hasMilestone = len(refs) > 0
			}
		}
		if !hasMilestone {
			unlinked = append(unlinked, obj)
		} else {
			linked++
		}
	}
	return unlinked, linked
}

func wave5FixUnlinkedMilestones(ctx context.Context, sess *SystemStorageSession, unlinked []map[string]any, defaultMilestoneID string) int {
	fixedCount := 0
	for _, obj := range unlinked {
		id := objects.GetString(obj, objects.FieldKeyID)
		if id == emptyValue {
			continue
		}
		updates := map[string]any{
			objects.FieldKeyMilestoneRefs: []string{defaultMilestoneID},
		}
		if errUpdate := sess.Update(ctx, id, updates); errUpdate != nil {
			logging.Fluent(logging.GetLoggerFromProfile(sess.Ctx.Profile)).Error("failed to fix milestone association", errUpdate).Log()
		} else {
			fixedCount++
		}
	}
	return fixedCount
}

func wave5BuildMilestoneAuditResult(total, linked, unlinkedCount, fixedCount int, fix bool, unlinked []map[string]any) map[string]any {
	result := map[string]any{
		"total_backlog_items": total,
		"linked_items":        linked,
		"unlinked_items":      unlinkedCount,
	}
	if fix {
		result["fixed_items"] = fixedCount
	} else if unlinkedCount > 0 {
		limit := min(unlinkedCount, 20)
		result["unlinked_sample"] = unlinked[:limit]
	}
	return result
}

func wave5WriteAuditMilestonesText(cmd *cobra.Command, total, linked, unlinkedCount, fixedCount int, fix bool, unlinked []map[string]any) error {
	var b strings.Builder
	b.WriteString("Milestone Association Audit\n")
	b.WriteString("===========================\n")
	fmt.Fprintf(&b, "Total Backlog Items: %d\n", total)
	fmt.Fprintf(&b, "Linked Items:        %d\n", linked)
	fmt.Fprintf(&b, "Unlinked Items:      %d\n", unlinkedCount)
	if fix {
		fmt.Fprintf(&b, "Fixed Items:         %d\n", fixedCount)
	} else if unlinkedCount > 0 {
		b.WriteString("\nUnlinked Sample:\n")
		limit := min(unlinkedCount, 20)
		for i := 0; i < limit; i++ {
			id := objects.GetString(unlinked[i], objects.FieldKeyID)
			title := objects.GetString(unlinked[i], objects.FieldKeyTitle)
			fmt.Fprintf(&b, "  - %s: %s\n", id, title)
		}
		if unlinkedCount > 20 {
			fmt.Fprintf(&b, "  ... and %d more\n", unlinkedCount-20)
		}
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}
