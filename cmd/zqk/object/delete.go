package object

import (
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

// NewDeleteCmd creates a new delete command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewDeleteCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectDeleteCommandBuilder()
	cli.BindAsyncProgress(cmd, runDelete)
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Args = cobra.MinimumNArgs(0)
	return cmd
}

func runDelete(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		rawIDs := collectDeleteTargetIDs(cmd, proc, args)
		if len(rawIDs) == 0 {
			return cli.Guard(cmd).Require(false, "at least one object ID must be provided").Return()
		}

		if len(rawIDs) > 1 {
			return resolveAndRunBulkDelete(cmd, proc, rawIDs)
		}

		id, err := resolveSingleObjectID(cmd, proc, rawIDs)
		if err != nil {
			return err
		}

		delFlags, err := parseDeleteFlags(cmd, "")
		if err != nil {
			return err
		}

		logging.FluentEvent(proc.Logger()).Debug("Deleting object").
			ObjectID(id).
			Bool("cascade", delFlags.Cascade).
			Bool("unlink_references", delFlags.UnlinkRefs).
			Bool("dry_run", delFlags.DryRun).
			Log()

		// Verify object exists before evaluating delete preconditions so missing IDs
		// always report "object not found" instead of misleading delete refusals.
		preDeleteObj, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), id)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Error("Failed to read object for delete", err).
				ObjectID(id).
				Log()
			return cli.Guard(cmd).Err(err).Wrapf("failed to read object: %w").Return()
		}

		if delFlags.DryRun {
			handled, result, err := clipkg.HandleDeleteDryRun(cmd, id, preDeleteObj, delFlags.Cascade, proc.Logger(), "object")
			if err != nil {
				return cli.Guard(cmd).Err(err).Return()
			}
			if handled && result != nil {
				return cli.FormatOutput(cmd, result)
			}
		}

		return executeSingleDelete(cmd, proc, id, preDeleteObj, delFlags)
	})(cmd, args)
}

func collectDeleteTargetIDs(cmd *cobra.Command, proc *cli.Processor, args []string) []string {
	rawIDs := expandObjectIDArgs(cmd, args)
	// delete --file is an ID YAML array (unlike update --file = payload).
	// Prefer expandObjectIDArgs for --ids; load --file only when ids flag is unset
	// so LoadIDsFromFlags does not re-append the same --ids list.
	if cmd.Flags().Changed("file") && !cmd.Flags().Changed("ids") {
		if idsFromFlags, err := clipkg.LoadIDsFromFlags(cmd, proc.Logger()); err == nil {
			rawIDs = append(rawIDs, clipkg.ExpandCommaSeparatedIDs(idsFromFlags...)...)
		}
	}
	return rawIDs
}

func resolveAndRunBulkDelete(cmd *cobra.Command, proc *cli.Processor, rawIDs []string) error {
	resolvedIDs := make([]string, 0, len(rawIDs))
	for _, arg := range rawIDs {
		id, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", arg)
		if err != nil {
			return cli.Guard(cmd).Err(err).Wrapf("semantic routing failed").Return()
		}
		resolvedIDs = append(resolvedIDs, id)
	}
	return executeBulkDelete(cmd, resolvedIDs, proc)
}

func affectedKindsForDelete(proc *cli.Processor, id string, preDeleteObj map[string]any, delFlags deleteFlags) []string {
	var affectedKinds []string
	if kind, ok := preDeleteObj[objects.FieldKeyKind].(string); ok {
		affectedKinds = []string{kind}
	}
	if len(affectedKinds) == 0 {
		if inferred := validation.GetIDValidator().InferKindFromID(id); inferred != emptyValue {
			affectedKinds = []string{inferred}
		}
	}
	if delFlags.UnlinkRefs || delFlags.Cascade {
		if idx := objects.TryLoadSpecIndexForProjectRoot(proc.ProjectRoot()); idx != nil {
			affectedKinds = make([]string, 0, len(idx.Kinds))
			for k := range idx.Kinds {
				affectedKinds = append(affectedKinds, k)
			}
		}
	}
	return affectedKinds
}

func executeSingleDelete(cmd *cobra.Command, proc *cli.Processor, id string, preDeleteObj map[string]any, delFlags deleteFlags) error {
	cliCtx, reasonErr := prepareDeleteContext(cmd, proc, delFlags.UnlinkRefs, true)
	if reasonErr != nil {
		return reasonErr
	}

	affectedKinds := affectedKindsForDelete(proc, id, preDeleteObj, delFlags)

	if preDeleteObj != nil {
		clipkg.EmitContextHUD(proc.OperationContext(), proc.SecurityContext(), preDeleteObj, "deleting", id)
	}

	if err := proc.Storage().Delete(cliCtx, proc.SecurityContext(), id, delFlags.Cascade); err != nil {
		logging.FluentEvent(proc.Logger()).Error("Failed to delete object", err).
			ObjectID(id).
			Bool("cascade", delFlags.Cascade).
			Log()
		return cli.Guard(cmd).Err(err).Wrapf("failed to delete object: %w").Return()
	}

	ensureDur := flushDeleteVisibility(cmd, proc, id, delFlags.Cascade, affectedKinds)
	t1 := time.Now()
	if err := storage.FlushAllListingIndexesForProjectRoot(proc.ProjectRoot()); err != nil {
		logging.FluentEvent(proc.Logger()).Error("FlushAllListingIndexesForProjectRoot after delete failed", err).
			ObjectID(id).
			Bool("cascade", delFlags.Cascade).
			Log()
		return cli.Guard(cmd).Err(err).Wrapf("failed to flush listing indexes after delete: %w").Return()
	}
	logSlowCLIObjectMutationFlush(proc.Logger(), "delete", id, affectedKinds, ensureDur, time.Since(t1))

	proc.TriggerCacheFreshnessCheck("delete", affectedKinds)

	msg := clipkg.FormatDeleteSuccessMessage(id, false, delFlags.Cascade, "object", proc.Logger())
	return cli.WriteOutput(cmd, []byte(msg))
}
