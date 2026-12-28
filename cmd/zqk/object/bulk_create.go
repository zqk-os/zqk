package object

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	objkeys "github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/when"
)

// NewBulkCreateCmd creates a bulk create command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewBulkCreateCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectBulkCreateCommandBuilder()
	// Add RunE implementation
	cli.BindAsyncProgress(cmd, runBulkCreate)

	// Mark file flag as required (not handled by codegen yet)
	if err := cmd.MarkFlagRequired("file"); err != nil {
		logging.LogSwallowedError(err)
	}

	configureKindPositionalValidation(cmd, false)

	return cmd
}

func runBulkCreate(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		kind, err := resolvePositional0Kind(cmd, proc, args, "")
		if err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		objects, err := parseAndNormalizeBulkCreateObjects(cmd, proc, kind)
		if err != nil {
			return err
		}

		var flagBag clipkg.FlagBag
		dryRun := flagBag.Bool(cmd, "dry-run")
		force := flagBag.Bool(cmd, "force")
		if err := flagBag.Err(); err != nil {
			return cli.Guard(cmd).Err(err).Return()
		}

		// Auto-detect relaxed mode: bulk operations are always batch operations
		// Set cache checker automatically to enable non-blocking reference validation
		// The --relaxed flag is still available for explicit control but not required
		setCacheCheckerForBatchCreation(proc)

		if dryRun {
			return writeBulkCreateDryRun(cmd, proc, objects)
		}

		if force {
			objects = applyForceUpsertBeforeBulkCreate(proc, objects)
		}

		result, err := proc.Storage().BulkCreate(proc.OperationContext(), proc.SecurityContext(), objects)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Error("Bulk create failed", err).Log()
			return cli.Guard(cmd).Err(err).Wrapf("bulk create failed: %w").Return()
		}

		if force && len(result.Errors) > 0 {
			retryBulkCreateErrorsWithForce(proc, objects, result)
		}

		return flushAndReportBulkCreate(cmd, proc, kind, objects, result)
	})(cmd, args)
}

func parseAndNormalizeBulkCreateObjects(cmd *cobra.Command, proc *cli.Processor, kind string) ([]map[string]any, error) {
	filePath, data, err := readRequiredFileFlag(cmd)
	if err != nil {
		logging.FluentEvent(proc.Logger()).Error("Failed to read file", err).
			File(filePath).
			Log()
		return nil, err
	}

	var objects []map[string]any
	if err := yaml.Unmarshal(data, &objects); err != nil {
		logging.FluentEvent(proc.Logger()).Error("Failed to parse YAML", err).Log()
		return nil, cli.Guard(cmd).Err(err).Wrapf("failed to parse YAML: %w").Return()
	}

	for i, obj := range objects {
		if obj[objkeys.FieldKeyKind] == nil {
			obj[objkeys.FieldKeyKind] = kind
		} else if obj[objkeys.FieldKeyKind] != kind {
			return nil, cli.Guard(cmd).Err(errfmt.Errorf("object at index %d has kind %v, expected %s", i, obj[objkeys.FieldKeyKind], kind)).Return()
		}
		// Normalize object values to ensure correct types (especially for number fields)
		// This handles cases where YAML parsing converts whole-number floats to ints
		normalizedObj, normErr := NormalizeObjectValues(obj, kind)
		when.When(func() bool { return normErr != nil }).Then(func() {
			logging.FluentEvent(proc.Logger()).Warn("Failed to normalize object values").
				WithError(normErr).
				Int("index", i).
				Log()
		}).OrElse(func() {
			objects[i] = normalizedObj
		}).Run()
	}

	return objects, nil
}

func writeBulkCreateDryRun(cmd *cobra.Command, proc *cli.Processor, objects []map[string]any) error {
	logging.FluentEvent(proc.Logger()).Info("Dry-run mode: showing what would be created").
		Int("count", len(objects)).
		Log()
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Would create %d objects:\n", len(objects))
	for i, obj := range objects {
		fmt.Fprintf(&buf, "\nObject %d:\n", i+1)
		output, err := yaml.Marshal(obj)
		if err != nil {
			fmt.Fprintf(&buf, "Error marshaling object: %v\n", err)
			continue
		}
		buf.Write(output)
	}
	return cli.WriteOutput(cmd, buf.Bytes())
}

func applyForceUpsertBeforeBulkCreate(proc *cli.Processor, objects []map[string]any) []map[string]any {
	newObjects := make([]map[string]any, 0)
	existingObjects := make([]map[string]any, 0)

	for _, obj := range objects {
		objID, _ := obj[objkeys.FieldKeyID].(string)
		when.When(func() bool { return objID != emptyValue }).Then(func() {
			_, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), objID)
			when.When(func() bool { return err == nil }).Then(func() {
				existingObjects = append(existingObjects, obj)
			}).OrElse(func() {
				newObjects = append(newObjects, obj)
			}).Run()
		}).OrElse(func() {
			newObjects = append(newObjects, obj)
		}).Run()
	}

	for _, obj := range existingObjects {
		objID, _ := obj[objkeys.FieldKeyID].(string)
		objKind, _ := obj[objkeys.FieldKeyKind].(string)
		updateCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), objID, objKind, "")
		if updateErr := proc.Storage().Update(updateCtx, proc.SecurityContext(), objID, obj); updateErr != nil {
			logging.FluentEvent(proc.Logger()).Warn("Failed to update existing object with --force").
				WithError(updateErr).
				String("object_id", objID).
				Log()
		}
	}

	return newObjects
}

func bulkErrorMessage(bulkErr storagepkg.BulkOperationError) string {
	if bulkErr.Error != nil {
		return bulkErr.Error.Error()
	}
	return bulkErr.Message
}

func retryBulkCreateErrorsWithForce(proc *cli.Processor, objects []map[string]any, result *storagepkg.BulkResult) {
	logging.FluentEvent(proc.Logger()).Info("Retrying failed objects with --force (update instead of create)").
		Int("failed_count", len(result.Errors)).
		Log()

	for _, bulkErr := range result.Errors {
		errMsg := bulkErrorMessage(bulkErr)
		if !strings.Contains(errMsg, "already exists") && !strings.Contains(errMsg, "duplicate") {
			continue
		}
		if bulkErr.Index < 0 || bulkErr.Index >= len(objects) {
			continue
		}
		obj := objects[bulkErr.Index]
		objID, _ := obj[objkeys.FieldKeyID].(string)
		if objID == emptyValue {
			continue
		}
		objKind, _ := obj[objkeys.FieldKeyKind].(string)
		updateCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), objID, objKind, "")
		if updateErr := proc.Storage().Update(updateCtx, proc.SecurityContext(), objID, obj); updateErr == nil {
			result.SuccessCount++
			result.FailureCount--
			logging.FluentEvent(proc.Logger()).Info("Updated existing object with --force").
				String("object_id", objID).
				Int("index", bulkErr.Index).
				Log()
		}
	}

	newErrors := make([]storagepkg.BulkOperationError, 0)
	for _, bulkErr := range result.Errors {
		errMsg := bulkErrorMessage(bulkErr)
		if !strings.Contains(errMsg, "already exists") && !strings.Contains(errMsg, "duplicate") {
			newErrors = append(newErrors, bulkErr)
			continue
		}
		if bulkErr.Index >= 0 && bulkErr.Index < len(objects) {
			obj := objects[bulkErr.Index]
			objID, _ := obj[objkeys.FieldKeyID].(string)
			if objID != emptyValue {
				if _, readErr := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), objID); readErr == nil {
					continue
				}
			}
		}
		newErrors = append(newErrors, bulkErr)
	}
	result.Errors = newErrors
}

func flushAndReportBulkCreate(cmd *cobra.Command, proc *cli.Processor, kind string, objects []map[string]any, result *storagepkg.BulkResult) error {
	// Write-behind: BulkCreate returns after WAL+buffer enqueue; flush so the next
	// zqk process (e.g. `object get`) sees the CAS changes immediately.
	flushCtx, cancelFlush := storagepkg.DurabilityFlushContext()
	defer cancelFlush()
	t0 := time.Now()
	if err := storagepkg.EnsureCLIObjectMutationVisibleForProvider(flushCtx, proc.Storage(), proc.ProjectRoot(), []string{kind}); err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Persist flush after bulk create timed out, but objects are durable").
			WithError(err).
			Kind(kind).
			Log()
		// Emit warning but don't fail, the objects are safely on disk.
		fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString("Warning: Bulk create completed, but index refresh is delayed."))
	}
	logSlowCLIObjectMutationFlush(proc.Logger(), "bulk_create", "(bulk)", []string{kind}, time.Since(t0), 0)

	// Trigger cache freshness check (async, non-blocking)
	affectedKinds := make(map[string]bool)
	for _, obj := range objects {
		if k, ok := obj[objkeys.FieldKeyKind].(string); ok {
			affectedKinds[k] = true
		}
	}
	kindsList := make([]string, 0, len(affectedKinds))
	for k := range affectedKinds {
		kindsList = append(kindsList, k)
	}
	proc.TriggerCacheFreshnessCheck("bulk_create", kindsList)

	annotateBulkCreateDraftResults(proc, kind, result)
	if err := projectAndOutputBulkResult(cmd, proc, result, "create"); err != nil {
		return err
	}
	writeBulkCreateDraftNotice(cmd, result)

	if len(result.Errors) > 0 {
		return cli.Guard(cmd).Err(errfmt.Errorf("bulk create failed with %d errors", len(result.Errors))).Return()
	}

	return nil
}

func annotateBulkCreateDraftResults(proc *cli.Processor, kind string, result *storagepkg.BulkResult) {
	if proc == nil || result == nil {
		return
	}
	root := proc.ProjectRoot()
	for _, obj := range result.Results {
		id := objkeys.GetString(obj, objkeys.FieldKeyID)
		objKind := objkeys.GetString(obj, objkeys.FieldKeyKind)
		if objKind == emptyValue {
			objKind = kind
		}
		if id == emptyValue || objKind == emptyValue {
			continue
		}
		if storagepkg.IsDraftPlaneOnly(root, objKind, id) {
			obj["draft"] = true
		}
	}
}

func writeBulkCreateDraftNotice(cmd *cobra.Command, result *storagepkg.BulkResult) {
	if cmd == nil || result == nil {
		return
	}
	n := 0
	for _, obj := range result.Results {
		if listedObjectMarkedDraft(obj) {
			n++
		}
	}
	if n == 0 {
		return
	}
	if cli.GetFormat(cmd) == cli.FormatJSON || cli.GetFormat(cmd) == cli.FormatYAML {
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Wrote %d draft-plane object(s); promote to materialize into CAS.\n", n)
}
