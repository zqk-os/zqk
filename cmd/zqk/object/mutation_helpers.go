package object

import (
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func init() {
	clipkg.RegisterNonInteractiveOverrideHooks(clipkg.NonInteractiveOverrideHooks{
		AuthorizeDelegation: func(projectRoot, actorID string, personas []string, lifecycle bool, now time.Time) (string, error) {
			grant, err := guard.AuthorizeDelegationOverride(projectRoot, actorID, personas, lifecycle, now)
			if err != nil || grant == nil {
				return "", err
			}
			return grant.ID, nil
		},
		AppendAuditEntry: func(projectRoot, eventType, actor string, payload map[string]any) error {
			_, err := guard.AppendJournalEntry(projectRoot, eventType, actor, payload)
			return err
		},
	})
}

// processDryRunResult processes the result of a dry-run invocation and formats output if handled.
func processDryRunResult(cmd *cobra.Command, handled bool, result any, err error) (bool, error) {
	if err != nil {
		return handled, err
	}
	if handled && result != nil {
		return true, cli.FormatOutput(cmd, result)
	}
	return handled, nil
}

// enforceOverrideFrictionFromFlags checks the reason-code flag and enforces friction when --override is active.
// Under --dry-run only the side-effect-free preconditions run: no TTY prompt and no process-debt record.
func enforceOverrideFrictionFromFlags(cmd *cobra.Command, proc *cli.Processor, id, objKind, missingReasonMsg string) error {
	reasonCode, err := requireOverrideReasonCode(cmd, missingReasonMsg)
	if err != nil {
		return err
	}
	if isDryRunRequested(cmd) {
		return clipkg.CheckOverrideFrictionPreconditions(reasonCode)
	}
	if proc == nil {
		return nil
	}
	return clipkg.EnforceOverrideFriction(cmd, proc.OperationContext(), proc.SecurityContext(), proc.Storage(), id, objKind, reasonCode)
}

// enforceGuardOverrideFromFlags applies --override friction for the guard named in req.
// A non-TTY caller with a valid reason records technical debt and is still refused; under
// --dry-run nothing is prompted or recorded.
func enforceGuardOverrideFromFlags(cmd *cobra.Command, proc *cli.Processor, req clipkg.OverrideRequest, missingReasonMsg string) error {
	reasonCode, err := requireOverrideReasonCode(cmd, missingReasonMsg)
	if err != nil {
		return err
	}
	req.ReasonCode = reasonCode
	if proc != nil && req.ProjectRoot == "" {
		req.ProjectRoot = proc.ProjectRoot()
	}
	if isDryRunRequested(cmd) {
		if proc == nil {
			return clipkg.PreviewGuardOverride(req)
		}
		return clipkg.PreviewGuardOverrideWithContext(proc.OperationContext(), proc.SecurityContext(), req.ProjectRoot, req)
	}
	if proc == nil {
		return clipkg.EnforceGuardOverride(cmd, nil, nil, nil, req)
	}
	return clipkg.EnforceGuardOverride(cmd, proc.OperationContext(), proc.SecurityContext(), proc.Storage(), req)
}

func requireOverrideReasonCode(cmd *cobra.Command, missingReasonMsg string) (string, error) {
	reasonCode := readOptionalFlag(cmd, "reason-code", (*pflag.FlagSet).GetString)
	if reasonCode != emptyValue {
		return reasonCode, nil
	}
	if missingReasonMsg == "" {
		missingReasonMsg = "--reason-code is required when using --override"
	}
	return emptyValue, cli.Guard(cmd).Require(false, missingReasonMsg).Return()
}

func isDryRunRequested(cmd *cobra.Command) bool {
	return readOptionalFlag(cmd, "dry-run", (*pflag.FlagSet).GetBool)
}

// configureRelaxedMode enables batch relaxed mode when --relaxed is present.
func configureRelaxedMode(cmd *cobra.Command, proc *cli.Processor) {
	if cmd == nil || proc == nil {
		return
	}
	relaxed, err := cmd.Flags().GetBool("relaxed")
	if err == nil && relaxed {
		setCacheCheckerForBatchCreation(proc)
	}
}

// readRequiredFileFlag reads the content of the file specified by the --file flag.
func readRequiredFileFlag(cmd *cobra.Command) (string, []byte, error) {
	filePath, err := cmd.Flags().GetString("file")
	if err != nil {
		return "", nil, cli.Guard(cmd).Err(err).Return()
	}
	if filePath == emptyValue {
		return "", nil, cli.Guard(cmd).Require(false, "--file is required").Return()
	}
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return filePath, nil, cli.Guard(cmd).Err(err).Wrapf("failed to read file: %w").Return()
	}
	return filePath, data, nil
}

// resolveSingleObjectID resolves natural language intents or positional ID into a canonical ID.
func resolveSingleObjectID(cmd *cobra.Command, proc *cli.Processor, rawIDs []string) (string, error) {
	idArg := rawIDs[0]
	id, err := proc.ResolveSemanticArgument(proc.OperationContext(), "", idArg)
	if err != nil {
		return "", cli.Guard(cmd).Err(err).Wrapf("semantic routing failed").Return()
	}
	return id, nil
}

// handleDryRunAndRelaxed executes a dry-run check, returning true if handled, otherwise configures relaxed mode.
func handleDryRunAndRelaxed(cmd *cobra.Command, proc *cli.Processor, runDryRun func() (bool, error)) (bool, error) {
	handled, err := runDryRun()
	if err != nil {
		return false, cli.Guard(cmd).Err(err).Return()
	}
	if handled {
		return true, nil
	}
	configureRelaxedMode(cmd, proc)
	return false, nil
}

// resolveIDValidator returns the IDValidator used by the processor's storage backend
// (matching real storage.Create), falling back to the global validator.
func resolveIDValidator(proc *cli.Processor) *validation.IDValidator {
	if proc != nil && proc.Storage() != nil {
		if fs := storage.UnwrapToFileObjectStorage(proc.Storage()); fs != nil {
			if v := fs.GetIDValidator(); v != nil {
				return v
			}
		}
		if provider, ok := proc.Storage().(interface {
			GetIDValidator() *validation.IDValidator
		}); ok {
			if v := provider.GetIDValidator(); v != nil {
				return v
			}
		}
	}
	return validation.GetIDValidator()
}

// validateObjectIDIfProvided runs the same strict ID validation as storage.Create
// whenever the caller supplied an explicit ID, so --dry-run cannot report success
// for IDs that real creation will reject (#2704).
func validateObjectIDIfProvided(proc *cli.Processor, kind string, objData map[string]any) error {
	id, ok := objData[objects.FieldKeyID].(string)
	if !ok || id == emptyValue {
		return nil
	}
	return storage.ValidateIDFormatStrict(resolveIDValidator(proc), id, kind)
}

// prepareCreateAndDryRun validates kind matches and explicit ID format, then handles dry run.
// Returns true if dry-run handled the request.
func prepareCreateAndDryRun(cmd *cobra.Command, proc *cli.Processor, kind string, objData map[string]any) (bool, error) {
	if err := ensureKindMatches(objData, kind, proc); err != nil {
		return false, cli.Guard(cmd).Err(err).Return()
	}
	if err := validateObjectIDIfProvided(proc, kind, objData); err != nil {
		return false, cli.Guard(cmd).Err(err).Return()
	}
	return handleDryRunAndRelaxed(cmd, proc, func() (bool, error) {
		return handleDryRun(cmd, objData, kind, proc)
	})
}
