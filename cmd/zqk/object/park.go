package object

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	parkFlagTo             = "to"
	parkFlagDryRun         = "dry-run"
	parkFlagReason         = "reason"
	parkFlagMaxCluster     = "max-cluster"
	parkFlagConfirmCluster = "confirm-cluster"

	parkOpName              = "park"
	parkLogFieldFrom        = "from"
	parkFieldParked         = "parked"
	parkFieldFromStatus     = "from_status"
	parkFieldTo             = "to"
	parkFieldCluster        = "cluster"
	parkFieldSeeds          = "seeds"
	parkFieldShockwaveMode  = "shockwave_mode"
	parkFieldLineageParents = "lineage_parents"
	parkFieldDryRun         = "dry_run"
	parkFieldReason         = "reason"
	parkFieldClusterSize    = "cluster_size"
	parkFieldClusterLimit   = "cluster_limit"
	parkFieldBlastRadius    = "blast_radius"
	parkFieldBoundaries     = "boundaries"
)

// Park destinations are intentional lateral / sequencing exits — not promote (forward)
// and not demote (retreat). TRACK: park verb until full halt/sequencing CLI DNA.
var parkAllowedTargets = map[string]struct{}{
	objects.ObjectStatusDeferred: {},
	objects.ObjectStatusRoadmap:  {},
	objects.ObjectStatusArchived: {},
}

type parkOptions struct {
	to             string
	dryRun         bool
	reason         string
	maxCluster     int
	confirmCluster bool
	args           []string
}

// NewParkCmd creates object park — move to deferred, roadmap, or archived along a real lifecycle edge.
func NewParkCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectParkCommandBuilder()
	if err := cmd.MarkFlagRequired(parkFlagTo); err != nil {
		logging.LogSwallowedError(err)
	}
	cli.BindAsyncProgress(cmd, runPark)
	return cmd
}

func parseParkOptions(cmd *cobra.Command, args []string) (parkOptions, error) {
	var flags clipkg.FlagBag
	to := strings.TrimSpace(strings.ToLower(flags.String(cmd, parkFlagTo)))
	dryRun := flags.Bool(cmd, parkFlagDryRun)
	rawReason := flags.String(cmd, parkFlagReason)
	maxCluster := flags.Int(cmd, parkFlagMaxCluster)
	confirmCluster := flags.Bool(cmd, parkFlagConfirmCluster)
	if err := flags.Err(); err != nil {
		return parkOptions{}, err
	}
	if maxCluster <= 0 {
		return parkOptions{}, errfmt.Errorf("object park --%s must be a positive object count (got %d); use --%s to admit a large cluster", parkFlagMaxCluster, maxCluster, parkFlagConfirmCluster)
	}
	if to == emptyValue {
		return parkOptions{}, errfmt.Errorf("object park requires --%s (deferred|roadmap|archived)", parkFlagTo)
	}
	if _, ok := parkAllowedTargets[to]; !ok {
		return parkOptions{}, errfmt.Errorf("object park --%s must be deferred, roadmap, or archived (got %q)", parkFlagTo, to)
	}
	reason := strings.TrimSpace(rawReason)
	if cmd.Flags().Changed(parkFlagReason) && reason == emptyValue {
		return parkOptions{}, errfmt.Errorf("object park --%s must not be empty when specified", parkFlagReason)
	}
	expanded := expandObjectIDArgs(cmd, args)
	if len(expanded) == 0 {
		return parkOptions{}, errfmt.Errorf("object park requires at least one object id (positional, comma-separated, and/or --ids)")
	}
	return parkOptions{
		to:             to,
		dryRun:         dryRun,
		reason:         reason,
		maxCluster:     maxCluster,
		confirmCluster: confirmCluster,
		args:           expanded,
	}, nil
}

// checkParkClusterLimit applies identically to dry-run and apply, so a preview
// never reports a cluster that the real run would refuse.
func checkParkClusterLimit(plan *lifecycle.MembraneHopPlan, opts parkOptions) error {
	if opts.confirmCluster {
		return nil
	}
	if err := plan.CheckClusterLimit(opts.maxCluster); err != nil {
		return errfmt.Errorf(
			"object park refused: %w; review it with --%s --%s, then pass --%s to proceed",
			err, parkFlagDryRun, parkFlagConfirmCluster, parkFlagConfirmCluster,
		)
	}
	return nil
}

func resolveParkSeeds(ctx context.Context, proc *cli.Processor, args []string) ([]string, error) {
	seeds := make([]string, 0, len(args))
	for _, idArg := range args {
		id, err := proc.ResolveSemanticArgument(ctx, emptyValue, idArg)
		if err != nil {
			return nil, errfmt.Errorf("object park: failed to resolve ID %s: %w", idArg, err)
		}
		seeds = append(seeds, id)
	}
	return seeds, nil
}

func buildParkOutcome(
	proc *cli.Processor,
	plan *lifecycle.MembraneHopPlan,
	seeds []string,
	opts parkOptions,
) (map[string]any, []string) {
	flushTracker := newFlushKindTracker(len(plan.Members))
	parked := make([]map[string]any, 0, len(plan.Members))
	skipped := make([]string, 0)

	for _, m := range plan.Members {
		flushTracker.addWithBacklogCascade(m.Kind)
		if m.Skip {
			skipped = append(skipped, m.ID)
			if !opts.dryRun {
				logging.FluentEvent(proc.Logger()).Info("Already parked at target").
					ObjectID(m.ID).String(objects.FieldKeyStatus, opts.to).Log()
			}
			continue
		}
		if !opts.dryRun {
			ev := logging.FluentEvent(proc.Logger()).Info("Parked object").
				ObjectID(m.ID).String(parkLogFieldFrom, m.From).String(parkFieldTo, opts.to).Kind(m.Kind)
			if opts.reason != emptyValue {
				ev.String(parkFieldReason, opts.reason)
			}
			ev.Log()
		}
		parked = append(parked, map[string]any{
			objects.FieldKeyID:     m.ID,
			objects.FieldKeyKind:   m.Kind,
			parkFieldFromStatus:    m.From,
			objects.FieldKeyStatus: opts.to,
		})
	}

	result := map[string]any{
		parkFieldParked:         parked,
		objects.FieldKeySkipped: skipped,
		parkFieldTo:             opts.to,
		parkFieldCluster:        plan.ClusterIDs(),
		parkFieldSeeds:          seeds,
		parkFieldShockwaveMode:  plan.Policy.Mode,
		parkFieldLineageParents: plan.LineageParents,
		parkFieldClusterSize:    plan.ClusterSize(),
		parkFieldClusterLimit:   opts.maxCluster,
		parkFieldBlastRadius:    plan.FormatBlastRadiusSummary(),
		parkFieldBoundaries:     plan.Boundaries,
	}
	if opts.dryRun {
		result[parkFieldDryRun] = true
		ev := logging.FluentEvent(proc.Logger()).Info("Dry-run park preview completed").
			String(parkFieldTo, opts.to).Bool(parkFieldDryRun, true)
		if opts.reason != emptyValue {
			ev.String(parkFieldReason, opts.reason)
		}
		ev.Log()
	}
	if opts.reason != emptyValue {
		result[parkFieldReason] = opts.reason
	}
	return result, flushTracker.kinds()
}

func runPark(cmd *cobra.Command, args []string) error {
	opts, err := parseParkOptions(cmd, args)
	if err != nil {
		return err
	}
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()
		lifecyclesDir := filepath.Join(proc.ProjectRoot(), paths.ProcessInternalLifecyclesDir)
		lifecycleLoader := objects.NewLifecycleLoader(lifecyclesDir)

		seeds, err := resolveParkSeeds(ctx, proc, opts.args)
		if err != nil {
			return err
		}

		dependents := func(id string) []string {
			return storage.DependentsForID(ctx, proc.Storage(), id)
		}
		plan, err := lifecycle.PlanStageMembraneHop(ctx, secCtx, proc.Storage(), lifecycleLoader, dependents, seeds, opts.to)
		if err != nil {
			return err
		}
		if err := checkParkClusterLimit(plan, opts); err != nil {
			return err
		}

		if !opts.dryRun {
			if err := lifecycle.ApplyStageMembraneHop(ctx, secCtx, proc.Storage(), dependents, plan); err != nil {
				return err
			}
		}

		result, flushKinds := buildParkOutcome(proc, plan, seeds, opts)
		if !opts.dryRun {
			flushObjectMutationVisibility(proc, parkOpName, flushKinds)
		}
		return cli.FormatOutput(cmd, result)
	})(cmd, args)
}

func lifecycleAllowsTransition(lc *objects.Lifecycle, from, to string) bool {
	return lifecycle.TransitionAllowed(lc, from, to)
}
