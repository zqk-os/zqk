package object

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/strategicalign"
)

// NewDeactivateCmd creates object deactivate — park vision/mission/goal without archiving.
func NewDeactivateCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectDeactivateCommandBuilder()
	cli.BindAsyncProgress(cmd, runDeactivate)
	return cmd
}

func runDeactivate(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		if len(args) != 1 {
			return errfmt.Errorf("object deactivate requires exactly one object id")
		}
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()

		id, obj, err := loadStrategicObject(proc, args[0])
		if err != nil {
			return err
		}
		kind := koi.Kind(obj)
		from := koi.Status(obj)
		to := strategicalign.DeactivateStatus(kind)

		var mutations []strategicMutation
		mut, err := applyStrategicStatus(ctx, secCtx, proc, id, kind, from, to, "deactivate")
		if err != nil {
			return err
		}
		mutations = append(mutations, mut)

		if kind == objects.KindVision {
			missions, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindMission)
			if lerr != nil {
				return errfmt.Errorf("list missions: %w", lerr)
			}
			goals, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindGoal)
			if lerr != nil {
				return errfmt.Errorf("list goals: %w", lerr)
			}
			children := linkedStrategicChildren(obj, missions, goals)
			cascaded, cerr := cascadeStrategicStatus(ctx, secCtx, proc, children, false, "vision_deactivate_cascade")
			if cerr != nil {
				return cerr
			}
			mutations = append(mutations, cascaded...)
		}

		flushTracker := newFlushKindTracker(len(mutations))
		for _, m := range mutations {
			flushTracker.addWithBacklogCascade(m.Kind)
			logging.FluentEvent(proc.Logger()).Info("Strategic deactivation").
				ObjectID(m.ID).String("from", m.FromStatus).String("to", m.ToStatus).
				Kind(m.Kind).String("reason", m.Reason).Log()
		}
		flushObjectMutationVisibility(proc, "deactivate", flushTracker.kinds())

		return cli.FormatOutput(cmd, map[string]any{
			"deactivated": id,
			"kind":        kind,
			"mutations":   mutations,
		})
	})(cmd, args)
}
