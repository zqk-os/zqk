package object

import (
	stdcontext "context"
	"fmt"
	"maps"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// runUpdateAll handles updating all objects of a kind
func runUpdateAll(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		kind, err := resolveRequiredObjectKind(cmd, proc, args, true, "--kind is required when using --all")
		if err != nil {
			return err
		}

		var flagBag clipkg.FlagBag
		addMissingFields := flagBag.Bool(cmd, "add-missing-fields")
		dryRun := flagBag.Bool(cmd, "dry-run")
		var fields []string
		if cmd.Flags().Lookup("field") != nil {
			fields = flagBag.StringArray(cmd, "field")
		}
		if err := flagBag.Err(); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		// Build updates map from --field flags
		// For --all, we'll handle append operations per-object in the loop
		updates, err := buildUpdatesFromFieldFlags(cmd, proc, nil)
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		filters, err := buildUpdateAllFilters(cmd, proc)
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		result, err := proc.Storage().List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
			Kind:    kind,
			Filters: filters,
		})
		if err != nil {
			return cli.Guard(cmd).Err(err).Wrapf("failed to list objects: %w").Return()
		}
		if len(result.Objects) == 0 {
			return cli.WriteOutput(cmd, []byte(fmt.Sprintf("No objects of kind %s found\n", kind)))
		}

		logging.FluentEvent(proc.Logger()).Info("Updating all objects").
			Kind(kind).
			Int("count", len(result.Objects)).
			Log()

		objectsToUpdate := countObjectsToUpdate(result, kind, updates, addMissingFields, proc)
		useBulkInvalidation := shouldUseBulkInvalidation(objectsToUpdate, len(result.Objects), dryRun)

		successCount, errorCount, errors, fatalErr := applyUpdateAllItems(
			cmd, proc, result.Objects, kind, updates, fields, addMissingFields, dryRun, useBulkInvalidation,
		)
		if fatalErr != nil {
			return fatalErr
		}

		if !dryRun && successCount > 0 {
			flushUpdateAllVisibility(cmd, proc, kind, useBulkInvalidation)
		}

		output := formatUpdateAllResults(kind, successCount, errorCount, errors, dryRun)
		return cli.WriteOutput(cmd, output)
	})(cmd, args)
}

func applyUpdateAllItems(
	cmd *cobra.Command,
	proc *cli.Processor,
	objs []map[string]any,
	kind string,
	updates map[string]any,
	fields []string,
	addMissingFields, dryRun, useBulkInvalidation bool,
) (successCount, errorCount int, errors []string, fatalErr error) {
	hasAppend := hasAppendFieldFlag(fields)
	for _, obj := range objs {
		objID, _ := obj[objects.FieldKeyID].(string)
		if objID == emptyValue {
			continue
		}

		objUpdates := buildObjectUpdates(obj, kind, updates, addMissingFields, proc)
		if hasAppend {
			fp := cli.NewFieldParser(proc.Logger())
			appendUpdates, err := fp.ParseFieldFlagsWithAppend(fields, obj)
			if err != nil {
				logging.FluentEvent(proc.Logger()).Error("Failed to parse append operations", err).
					ObjectID(objID).
					Log()
				errors = append(errors, fmt.Sprintf("%s: %v", objID, err))
				errorCount++
				continue
			}
			maps.Copy(objUpdates, appendUpdates)
		}

		if len(objUpdates) == 0 {
			continue
		}

		if dryRun {
			if _, err := guardUpdateAllMutation(cmd, proc, objID, obj, objUpdates, proc.OperationContext()); err != nil {
				return successCount, errorCount, errors, err
			}
			logging.FluentEvent(proc.Logger()).Info("Would update object").
				ObjectID(objID).
				Int("field_count", len(objUpdates)).
				Log()
			successCount++
			continue
		}

		if err := applySingleUpdateAllMutation(cmd, proc, objID, obj, objUpdates, useBulkInvalidation); err != nil {
			if isUpdateAllItemError(err) {
				errors = append(errors, fmt.Sprintf("%s: %v", objID, err))
				errorCount++
				continue
			}
			return successCount, errorCount, errors, err
		}
		successCount++
	}
	return successCount, errorCount, errors, nil
}

func hasAppendFieldFlag(fields []string) bool {
	for _, fieldStr := range fields {
		if strings.Contains(fieldStr, "+=") {
			return true
		}
	}
	return false
}

type updateAllMutationErr struct{ err error }

func (e updateAllMutationErr) Error() string { return e.err.Error() }

func isUpdateAllItemError(err error) bool {
	_, ok := err.(updateAllMutationErr)
	return ok
}

func applySingleUpdateAllMutation(
	cmd *cobra.Command,
	proc *cli.Processor,
	objID string,
	obj map[string]any,
	objUpdates map[string]any,
	useBulkInvalidation bool,
) error {
	opCtx := proc.OperationContext()
	if !useBulkInvalidation {
		opCtx = pkgctx.WithCacheUpdate(opCtx, objID, objects.GetString(obj, objects.FieldKeyKind), "")
	}
	guardedCtx, guardErr := guardUpdateAllMutation(cmd, proc, objID, obj, objUpdates, opCtx)
	if guardErr != nil {
		return guardErr
	}
	if err := proc.Storage().Update(guardedCtx, proc.SecurityContext(), objID, objUpdates); err != nil {
		logging.FluentEvent(proc.Logger()).Error("Failed to update object", err).
			ObjectID(objID).
			Log()
		return updateAllMutationErr{err: err}
	}
	return nil
}

// guardUpdateAllMutation runs the manual status/ref/provenance guards and arms break-glass
// for one --all item. Shared by commit and --dry-run; it performs no writes.
func guardUpdateAllMutation(
	cmd *cobra.Command,
	proc *cli.Processor,
	objID string,
	obj, objUpdates map[string]any,
	opCtx stdcontext.Context,
) (stdcontext.Context, error) {
	objKind := objects.GetString(obj, objects.FieldKeyKind)
	if err := guardUpdateManualMutations(cmd, proc, objID, objKind, obj, objUpdates); err != nil {
		return nil, err
	}
	guardedCtx, glassErr := withUpdateBreakGlass(cmd, opCtx, objKind)
	if glassErr != nil {
		return nil, cli.Guard(cmd).Require(false, glassErr.Error()).Return()
	}
	return guardedCtx, nil
}

func flushUpdateAllVisibility(cmd *cobra.Command, proc *cli.Processor, kind string, useBulkInvalidation bool) {
	// Write-behind: update --all performs many Updates; flush once after a non-dry run so the next
	// zqk process sees CAS (same contract as object update, bulk create, bulk update, bulk delete).
	duration, err := executeDurabilityFlush(proc, []string{kind})
	if err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Persist flush after object update --all timed out, but objects are updated").
			WithError(err).
			Kind(kind).
			Log()
		fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString("Warning: Update all completed, but index refresh is delayed."))
	}
	logSlowCLIObjectMutationFlush(proc.Logger(), "update_all", "(bulk)", []string{kind}, duration, 0)
	if useBulkInvalidation {
		performBulkCacheInvalidation(kind, proc)
	}
	proc.TriggerCacheFreshnessCheck("update_all", []string{kind})
}
