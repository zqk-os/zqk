package system

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/maintenance"
)

func NewCleanBranchesCmd() *cobra.Command {
	var inactiveHours int
	var quarantineDays int
	var targets []string
	var dryRun bool

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemCleanBranchesCommandBuilder(), &cobra.Command{
		Use:   "clean-branches",
		Short: "Prune stale merged feature branches locally and remotely",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc := maintenance.NewGitMaintenanceService(".")

			dur := time.Duration(inactiveHours) * time.Hour
			logger := logging.GetLoggerFromContext(ctx)
			logging.FluentEvent(logger).Info(fmt.Sprintf("Running git cleanup sweep. Targets: %v, Inactive: %vh, Quarantine Retention: %vd, DryRun: %v", targets, inactiveHours, quarantineDays, dryRun)).Log()

			res, err := svc.PruneStaleBranchesWithOptions(ctx, maintenance.PruneOptions{
				InactiveDuration: dur,
				TargetBranches:   targets,
				DryRun:           dryRun,
			})
			if err != nil {
				cmd.PrintErrln("Error in PruneStaleBranches:", err)
				return err
			}

			for _, warn := range res.RemoteWarnings {
				cmd.PrintErrln("Warning:", warn)
			}
			for _, sw := range res.SkippedWorktree {
				cmd.Printf("Skipped branch %s (checked out in worktree %s).\n", sw.Branch, sw.WorktreePath)
			}

			if dryRun {
				for _, cand := range res.WouldDelete {
					cmd.Printf("[dry-run] Would prune branch %s (%s)\n", cand.Branch, cand.Reason)
				}
				cmd.Printf("[dry-run] %d stale branches would be pruned.\n", len(res.WouldDelete))
				return nil
			}

			cmd.Printf("Successfully pruned %d stale branches.\n", len(res.Deleted))

			// Purge ancient quarantined refs. Detach from the command deadline so a
			// slow PruneStaleBranches that nearly exhausted ctx does not surface
			// "context canceled" after the quarantine sweep already finished.
			// TRACK: tpm-clean-branches-quarantine-ctx
			qDur := time.Duration(quarantineDays) * 24 * time.Hour
			qCount, qErr := svc.PruneQuarantinedRefs(context.WithoutCancel(ctx), qDur)
			if qErr != nil {
				cmd.PrintErrln("Error in PruneQuarantinedRefs:", qErr)
			} else if qCount > 0 {
				cmd.Printf("Successfully pruned %d expired quarantined refs.\n", qCount)
			}

			return nil
		},
	})

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview stale branches that would be pruned without deleting them")
	cmd.Flags().IntVar(&inactiveHours, "inactive-hours", 24, "Minimum hours of inactivity required before deletion")
	cmd.Flags().IntVar(&quarantineDays, "quarantine-days", 90, "Retention limit in days for soft-deleted quarantine refs/archive/ branches")
	cmd.Flags().StringSliceVar(&targets, "targets", []string{"origin/main"}, "Target branches to check against")

	return cmd
}
