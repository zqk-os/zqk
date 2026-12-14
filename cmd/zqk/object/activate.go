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

// NewActivateCmd creates object activate — mark vision/mission/goal active for alignment.
func NewActivateCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectActivateCommandBuilder()
	cli.BindAsyncProgress(cmd, runActivate)
	return cmd
}

func runActivate(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		if len(args) != 1 {
			return errfmt.Errorf("object activate requires exactly one object id")
		}
		switchFlag, _ := cmd.Flags().GetBool("switch")
		ctx := proc.OperationContext()
		secCtx := proc.SecurityContext()

		id, obj, err := loadStrategicObject(proc, args[0])
		if err != nil {
			return err
		}
		kind := koi.Kind(obj)
		from := koi.Status(obj)
		to := strategicalign.ActivateStatus()

		var mutations []strategicMutation

		if kind == objects.KindVision {
			visions, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindVision)
			if lerr != nil {
				return errfmt.Errorf("list visions: %w", lerr)
			}
			missions, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindMission)
			if lerr != nil {
				return errfmt.Errorf("list missions: %w", lerr)
			}
			goals, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindGoal)
			if lerr != nil {
				return errfmt.Errorf("list goals: %w", lerr)
			}

			others := otherActiveVisions(visions, id)
			if !switchFlag {
				if err := refuseVisionActivationWithoutSwitch(id, others); err != nil {
					return err
				}
			}
			if switchFlag {
				for _, prev := range others {
					prevID, _ := prev[objects.FieldKeyID].(string)
					prevFrom := koi.Status(prev)
					mut, aerr := applyStrategicStatus(ctx, secCtx, proc, prevID, objects.KindVision, prevFrom, strategicalign.DeactivateStatus(objects.KindVision), "vision_switch")
					if aerr != nil {
						return aerr
					}
					mutations = append(mutations, mut)
					children := linkedStrategicChildren(prev, missions, goals)
					cascaded, cerr := cascadeStrategicStatus(ctx, secCtx, proc, children, false, "vision_switch_cascade")
					if cerr != nil {
						return cerr
					}
					mutations = append(mutations, cascaded...)
				}
			}
		}

		mut, err := applyStrategicStatus(ctx, secCtx, proc, id, kind, from, to, "activate")
		if err != nil {
			return err
		}
		mutations = append(mutations, mut)

		if kind == objects.KindVision {
			// Re-read after possible prior mutations for accurate cascade source.
			fresh, rerr := proc.Storage().Read(ctx, secCtx, id)
			if rerr != nil {
				return errfmt.Errorf("re-read %s: %w", id, rerr)
			}
			missions, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindMission)
			if lerr != nil {
				return errfmt.Errorf("list missions: %w", lerr)
			}
			goals, lerr := listStrategicByKind(ctx, secCtx, proc.Storage(), objects.KindGoal)
			if lerr != nil {
				return errfmt.Errorf("list goals: %w", lerr)
			}
			children := linkedStrategicChildren(fresh, missions, goals)
			cascaded, cerr := cascadeStrategicStatus(ctx, secCtx, proc, children, true, "vision_inherit")
			if cerr != nil {
				return cerr
			}
			mutations = append(mutations, cascaded...)
		}

		flushTracker := newFlushKindTracker(len(mutations))
		for _, m := range mutations {
			flushTracker.addWithBacklogCascade(m.Kind)
			logging.FluentEvent(proc.Logger()).Info("Strategic activation").
				ObjectID(m.ID).String("from", m.FromStatus).String("to", m.ToStatus).
				Kind(m.Kind).String("reason", m.Reason).Log()
		}
		flushObjectMutationVisibility(proc, "activate", flushTracker.kinds())

		return cli.FormatOutput(cmd, map[string]any{
			"activated": id,
			"kind":      kind,
			"mutations": mutations,
			"switch":    switchFlag,
		})
	})(cmd, args)
}
