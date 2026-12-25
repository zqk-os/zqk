package object

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clitool "github.com/zqk-os/zqk/pkg/cli" // Re-add this import
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging" // Keep for GetCanonicalKind
	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewBulkUpdateCmd creates a new bulk update command (spec: .zqk/cli/specs/object/bulk/update_command.yaml).
//
// bulkUpdateFileEntry matches YAML for `object bulk update <kind> --file`: a list of
// { id, updates: { field: value } } entries (per-object field merges).
type bulkUpdateFileEntry struct {
	ID      string         `yaml:"id"`
	Updates map[string]any `yaml:"updates"`
	Unset   []string       `yaml:"unset,omitempty"`
}

func NewBulkUpdateCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewObjectBulkUpdateCommandBuilder()
	cli.EnsureCmdAnnotations(cmd)
	cmd.Annotations[cli.AnnotationKeyObjectKindValidate] = cli.KindValidateBulkUpdateFileKind
	cli.BindAsyncProgress(cmd, runBulkUpdate)

	return cmd
}

func runBulkUpdate(cmd *cobra.Command, args []string) error {
	cliContext := cli.GetContext(cmd)
	logger := logging.GetLoggerFromContext(cmd.Context())
	secCtx := pkgctx.NewSystemSecurityContext()

	filePath := wave2OptionalStringFlag(cmd, "file")
	filterStrings := wave2OptionalStringArrayFlag(cmd, "filter")
	setStrings := wave2OptionalStringArrayFlag(cmd, "set")
	dryRun := wave2OptionalBoolFlag(cmd, "dry-run")
	kindFlag := wave2OptionalStringFlag(cmd, "kind")

	kind := strings.TrimSpace(kindFlag)
	if len(args) > 0 && strings.TrimSpace(args[0]) != emptyValue {
		kind = strings.TrimSpace(args[0])
	}

	if filePath != emptyValue {
		if len(filterStrings) > 0 || len(setStrings) > 0 {
			return errfmt.Errorf("--file cannot be combined with --filter or --set")
		}
		if kind == emptyValue {
			return errfmt.Errorf("kind is required when using --file (e.g. zqk-admin object bulk update <kind> --file <file>)")
		}
	}

	if wave2OptionalBoolFlag(cmd, "relaxed") {
		setCacheCheckerForBatchCreation(nil)
	}

	if filePath != emptyValue {
		return runBulkUpdateFromFile(cmd, cliContext, logger, secCtx, kind, filePath, dryRun)
	}

	return runBulkUpdateByFilter(cmd, cliContext, logger, secCtx, args, kind, filterStrings, setStrings, dryRun)
}

func runBulkUpdateByFilter(
	cmd *cobra.Command,
	cliContext *cli.Context,
	logger *logging.EventLogger,
	secCtx *pkgctx.SecurityContext,
	args []string,
	kind string,
	filterStrings, setStrings []string,
	dryRun bool,
) error {
	kind, rawFilterMap, err := resolveBulkUpdateKindAndFilters(logger, args, kind, filterStrings)
	if err != nil {
		return err
	}

	projectRoot := cli.ResolveProjectRoot(".")
	logging.FluentEvent(logger).Debug("BulkUpdateCmd: Resolved projectRoot for storage").
		ProjectRoot(projectRoot).
		Log()
	if projectRoot == emptyValue {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Project root not available", errfmt.Errorf("project root not available")).Log()
		return errfmt.Errorf("project root not available")
	}

	validatedKind, err := objects.ResolveAndValidateKindForProject(projectRoot, kind)
	if err != nil {
		return err
	}
	kind = validatedKind

	setMap, err := parseBulkUpdateSetMap(cmd, logger, kind, setStrings)
	if err != nil {
		return err
	}

	storageProvider, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Failed to get storage provider", err).
			ProjectRoot(projectRoot).
			Log()
		return errfmt.Newf("failed to get storage provider").Wrap(err)
	}

	storageCtx := &pkgctx.StorageContext{}
	listFilter := storage.ListFilter{Kind: kind, Filters: rawFilterMap}
	queryResult, err := storageProvider.List(cmd.Context(), secCtx, storageCtx, listFilter)
	if err != nil {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Failed to list objects", err).
			Kind(kind).
			String("filters", fmt.Sprintf("%v", rawFilterMap)).
			Log()
		return errfmt.Newf("failed to list objects").Wrap(err)
	}

	if len(queryResult.Objects) == 0 {
		msg := color.YellowString("No objects found matching the filter to update.")
		logging.FluentEvent(logger).Warn(msg).Log()
		return cli.WriteOutput(cmd, append([]byte(msg), '\n'))
	}

	updatedCount, updatedObjectMaps, bulkErrors := applyBulkUpdateFilterObjects(cmd, logger, secCtx, storageProvider, kind, queryResult.Objects, setMap, dryRun)
	return finalizeBulkUpdateExecution(
		cmd, cliContext, logger, storageProvider, projectRoot, kind,
		"bulk_update", "Bulk update", len(queryResult.Objects),
		updatedCount, updatedObjectMaps, bulkErrors, dryRun,
	)
}

func resolveBulkUpdateKindAndFilters(
	logger *logging.EventLogger,
	args []string,
	kind string,
	filterStrings []string,
) (string, map[string]any, error) {
	// Treat explicit empty kind argument as "not specified" (do not infer from filter)
	if len(args) > 0 && strings.TrimSpace(kind) == emptyValue {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Kind specified as empty string", errfmt.Errorf("kind must be specified as an argument or within a filter")).Log()
		return "", nil, errfmt.Errorf("kind must be specified as an argument or within a filter")
	}
	if kind == emptyValue && len(filterStrings) == 0 {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Kind not specified and no filters provided", errfmt.Errorf("kind must be specified as an argument or within a filter")).Log()
		return "", nil, errfmt.Errorf("kind must be specified as an argument or within a filter")
	}

	if kind == emptyValue && len(filterStrings) > 0 {
		inferred, err := inferBulkUpdateKindFromFilters(logger, filterStrings)
		if err != nil {
			return "", nil, err
		}
		kind = inferred
	}

	rawFilterMap := make(map[string]any, len(filterStrings))
	for _, f := range filterStrings {
		parts := strings.SplitN(f, "=", 2)
		if len(parts) != 2 {
			return "", nil, errfmt.Errorf("invalid filter format: %s. Expected key=value", f)
		}
		rawFilterMap[parts[0]] = parts[1]
	}

	filterKind := objects.GetString(rawFilterMap, objects.FieldKeyKind)
	switch {
	case kind != emptyValue && rawFilterMap[objects.FieldKeyKind] == nil:
		rawFilterMap[objects.FieldKeyKind] = kind
	case kind == emptyValue && rawFilterMap[objects.FieldKeyKind] != nil:
		kind = filterKind
	case kind != emptyValue && rawFilterMap[objects.FieldKeyKind] != nil && filterKind != kind:
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Kind conflict", errfmt.Errorf("kind specified in argument (%s) conflicts with kind in filter (%s)", kind, filterKind)).Log()
		return "", nil, errfmt.Errorf("kind specified in argument (%s) conflicts with kind in filter (%s)", kind, filterKind)
	}

	if kind == emptyValue {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: Final kind check failed", errfmt.Errorf("kind must be specified")).Log()
		return "", nil, errfmt.Errorf("kind must be specified")
	}
	return kind, rawFilterMap, nil
}

func inferBulkUpdateKindFromFilters(logger *logging.EventLogger, filterStrings []string) (string, error) {
	for _, f := range filterStrings {
		if !strings.HasPrefix(f, "id=") {
			continue
		}
		id := strings.TrimPrefix(f, "id=")
		inferredKind := objects.GetCanonicalKind(id)
		if inferredKind != emptyValue && inferredKind != id {
			return inferredKind, nil
		}
	}
	logging.FluentEvent(logger).Error("BulkUpdateCmd: Could not infer kind from filter", errfmt.Errorf("could not infer kind from filter; please specify kind as an argument")).Log()
	return "", errfmt.Errorf("could not infer kind from filter; please specify kind as an argument")
}

func parseBulkUpdateSetMap(cmd *cobra.Command, logger *logging.EventLogger, kind string, setStrings []string) (map[string]any, error) {
	if len(setStrings) == 0 {
		logging.FluentEvent(logger).Error("BulkUpdateCmd: No set flags provided", errfmt.Errorf("at least one --set flag must be provided")).Log()
		return nil, errfmt.Errorf("at least one --set flag must be provided")
	}
	setMap := make(map[string]any, len(setStrings))
	for _, s := range setStrings {
		parts := strings.SplitN(s, "=", 2)
		if len(parts) != 2 {
			return nil, errfmt.Errorf("invalid set format: %s. Expected key=value", s)
		}
		setMap[parts[0]] = parts[1]
	}
	if err := guardManualStatusUpdate(cmd, nil, "", kind, nil, setMap); err != nil {
		return nil, err
	}
	if err := guardManualRefFieldUpdates(cmd, nil, "", kind, nil, setMap); err != nil {
		return nil, err
	}
	if err := guardManualSystemProvenanceFields(cmd, nil, "", kind, nil, setMap); err != nil {
		return nil, err
	}
	return setMap, nil
}

func stripUnsetFieldsFromObjectMap(objectData map[string]any) {
	for k, v := range objectData {
		if storage.IsFieldUnset(v) {
			delete(objectData, k)
		}
	}
}

func applyBulkUpdateFilterObjects(
	cmd *cobra.Command,
	logger *logging.EventLogger,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	kind string,
	matchedObjects []map[string]any,
	setMap map[string]any,
	dryRun bool,
) (int, []map[string]any, []clitool.BulkErrorInfo) {
	updatedCount := 0
	var updatedObjectMaps []map[string]any
	var bulkErrors []clitool.BulkErrorInfo

	stopHeartbeat := wave2StartActivityHeartbeat("bulk_update_filter_heartbeat", "keep idle watchdog awake during bulk update")
	defer stopHeartbeat()

	for _, originalObjMap := range matchedObjects {
		process.TouchMeaningfulActivity()
		objectData := make(map[string]any, len(originalObjMap))
		maps.Copy(objectData, originalObjMap)

		originalID, ok := objectData[objects.FieldKeyID].(string)
		if !ok {
			bulkErrors = append(bulkErrors, clitool.BulkErrorInfo{Message: fmt.Sprintf("object missing ID field or ID is not a string: %v", objectData)})
			continue
		}
		originalKind, ok := objectData[objects.FieldKeyKind].(string)
		if !ok {
			bulkErrors = append(bulkErrors, clitool.BulkErrorInfo{ID: originalID, Message: fmt.Sprintf("object %s missing kind field or kind is not a string: %v", originalID, objectData)})
			continue
		}

		pruneUnknownFields(objectData, kind)
		for field, value := range setMap {
			objectData[field] = value
		}
		objectget.StripReferenceResolverOverlayFields(objectData)

		if dryRun {
			stripUnsetFieldsFromObjectMap(objectData)
			logging.FluentEvent(logger).Info("Dry run: Would update object.").
				ObjectID(originalID).
				String("kind", originalKind).
				String("changes", fmt.Sprintf("%v", setMap)).
				Log()
			updatedObjectMaps = append(updatedObjectMaps, objectData)
			updatedCount++
			continue
		}

		if err := storageProvider.Update(cmd.Context(), secCtx, originalID, objectData); err != nil {
			bulkErrors = append(bulkErrors, clitool.BulkErrorInfo{ID: originalID, Message: fmt.Sprintf("failed to update %s:%s: %v", originalKind, originalID, err)})
			continue
		}
		stripUnsetFieldsFromObjectMap(objectData)
		updatedCount++
		updatedObjectMaps = append(updatedObjectMaps, objectData)
		logging.FluentEvent(logger).Info("Updated object.").
			ObjectID(originalID).
			String("kind", originalKind).
			String("changes", fmt.Sprintf("%v", setMap)).
			Log()
	}
	return updatedCount, updatedObjectMaps, bulkErrors
}

func runBulkUpdateFromFile(cmd *cobra.Command, cliContext *cli.Context, logger *logging.EventLogger, secCtx *pkgctx.SecurityContext, kind, filePath string, dryRun bool) error {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == emptyValue {
		return errfmt.Errorf("project root not available")
	}
	if k, ok := kindCanonicalFromPRERun(cmd); ok {
		kind = k
	} else {
		validatedKind, err := objects.ResolveAndValidateKindForProject(projectRoot, kind)
		if err != nil {
			return err
		}
		kind = validatedKind
	}

	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return errfmt.Newf("failed to read file").Wrap(err)
	}
	var entries []bulkUpdateFileEntry
	if err := yaml.Unmarshal(data, &entries); err != nil {
		return errfmt.Newf("failed to parse YAML").Wrap(err)
	}
	if len(entries) == 0 {
		msg := color.YellowString("No entries in file; nothing to update.")
		logging.FluentEvent(logger).Warn(msg).Log()
		return cli.WriteOutput(cmd, append([]byte(msg), '\n'))
	}

	storageProvider, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil {
		return errfmt.Newf("failed to get storage provider").Wrap(err)
	}

	updatedCount, updatedObjectMaps, bulkErrors, guardErr := applyBulkUpdateFileEntries(cmd, logger, secCtx, storageProvider, kind, entries, dryRun)
	if guardErr != nil {
		return guardErr
	}

	return finalizeBulkUpdateExecution(
		cmd, cliContext, logger, storageProvider, projectRoot, kind,
		"bulk_update_file", "Bulk update (file)", len(entries),
		updatedCount, updatedObjectMaps, bulkErrors, dryRun,
	)
}

func applyBulkUpdateFileEntries(
	cmd *cobra.Command,
	logger *logging.EventLogger,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	kind string,
	entries []bulkUpdateFileEntry,
	dryRun bool,
) (int, []map[string]any, []clitool.BulkErrorInfo, error) {
	var updatedObjectMaps []map[string]any
	var bulkErrors []clitool.BulkErrorInfo
	updatedCount := 0

	stopHeartbeat := wave2StartActivityHeartbeat("bulk_update_file_heartbeat", "keep idle watchdog awake during bulk update")
	defer stopHeartbeat()

	for _, entry := range entries {
		process.TouchMeaningfulActivity()
		objectData, id, skipErr, guardErr := prepareBulkUpdateFileEntry(cmd, logger, secCtx, storageProvider, kind, entry)
		if guardErr != nil {
			return 0, nil, nil, guardErr
		}
		if skipErr != nil {
			bulkErrors = append(bulkErrors, *skipErr)
			continue
		}

		if dryRun {
			stripUnsetFieldsFromObjectMap(objectData)
			logging.FluentEvent(logger).Info("Dry run: Would update object.").
				ObjectID(id).
				String("kind", kind).
				String("changes", fmt.Sprintf("%v", entry.Updates)).
				Log()
			updatedObjectMaps = append(updatedObjectMaps, objectData)
			updatedCount++
			continue
		}

		if err := storageProvider.Update(cmd.Context(), secCtx, id, objectData); err != nil {
			bulkErrors = append(bulkErrors, clitool.BulkErrorInfo{ID: id, Message: fmt.Sprintf("failed to update: %v", err)})
			continue
		}
		stripUnsetFieldsFromObjectMap(objectData)
		updatedCount++
		updatedObjectMaps = append(updatedObjectMaps, objectData)
		logging.FluentEvent(logger).Info("Updated object.").
			ObjectID(id).
			String("kind", kind).
			Log()
	}
	return updatedCount, updatedObjectMaps, bulkErrors, nil
}

func prepareBulkUpdateFileEntry(
	cmd *cobra.Command,
	logger *logging.EventLogger,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	kind string,
	entry bulkUpdateFileEntry,
) (map[string]any, string, *clitool.BulkErrorInfo, error) {
	id := strings.TrimSpace(entry.ID)
	if id == emptyValue {
		return nil, "", &clitool.BulkErrorInfo{Message: "entry missing id"}, nil
	}
	if len(entry.Updates) == 0 && len(entry.Unset) == 0 {
		return nil, id, &clitool.BulkErrorInfo{ID: id, Message: "entry missing updates"}, nil
	}
	if err := guardManualStatusUpdate(cmd, nil, id, kind, nil, entry.Updates); err != nil {
		return nil, id, nil, err
	}
	if err := guardManualRefFieldUpdates(cmd, nil, id, kind, nil, entry.Updates); err != nil {
		return nil, id, nil, err
	}
	if err := guardManualSystemProvenanceFields(cmd, nil, id, kind, nil, entry.Updates); err != nil {
		return nil, id, nil, err
	}

	objectData, err := storageProvider.Read(cmd.Context(), secCtx, id)
	if err != nil {
		return nil, id, &clitool.BulkErrorInfo{ID: id, Message: fmt.Sprintf("read failed: %v", err)}, nil
	}
	objKind := objects.GetString(objectData, objects.FieldKeyKind)
	if objKind != kind {
		return nil, id, &clitool.BulkErrorInfo{ID: id, Message: fmt.Sprintf("object kind %q does not match %q", objKind, kind)}, nil
	}

	for _, u := range entry.Unset {
		objectData[u] = storage.FieldUnset
	}
	for k, v := range entry.Updates {
		if v == nil || v == "<UNSET>" || storage.IsFieldUnset(v) {
			objectData[k] = storage.FieldUnset
		} else {
			objectData[k] = v
		}
	}

	pruneUnknownFields(objectData, kind)
	if normalized, normErr := NormalizeObjectValues(objectData, kind); normErr != nil {
		logging.FluentEvent(logger).Warn("NormalizeObjectValues warning").
			ObjectID(id).
			WithError(normErr).
			Log()
	} else {
		objectData = normalized
	}
	return objectData, id, nil, nil
}

func finalizeBulkUpdateExecution(
	cmd *cobra.Command,
	cliContext *cli.Context,
	logger *logging.EventLogger,
	storageProvider storage.ObjectStorageProvider,
	projectRoot, kind, flushOpName, flushLabel string,
	totalCount, updatedCount int,
	updatedObjectMaps []map[string]any,
	bulkErrors []clitool.BulkErrorInfo,
	dryRun bool,
) error {
	if !dryRun && updatedCount > 0 && len(bulkErrors) == 0 {
		flushCtx, cancelFlush := storage.DurabilityFlushContext()
		defer cancelFlush()
		t0 := time.Now()
		if err := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, storageProvider, projectRoot, []string{kind}); err != nil {
			logging.FluentEvent(logger).Warn("Persist flush after bulk update timed out, but objects are updated").
				WithError(err).
				Kind(kind).
				Log()
			fmt.Fprintln(cmd.ErrOrStderr(), color.YellowString(fmt.Sprintf("Warning: %s completed, but index refresh is delayed.", flushLabel)))
		}
		logSlowCLIObjectMutationFlush(logger, flushOpName, "(bulk)", []string{kind}, time.Since(t0), 0)
	}

	if !dryRun {
		logging.FluentEvent(logger).Info(color.GreenString("Successfully updated %d of %d objects.", updatedCount, totalCount)).Log()
	} else {
		logging.FluentEvent(logger).Info(color.CyanString("Dry run complete. Would have updated %d of %d objects.", updatedCount, totalCount)).Log()
	}

	if len(bulkErrors) > 0 {
		logging.FluentEvent(logger).Error("Bulk update operation completed with errors.", errfmt.Errorf("bulk update operation failed with %d errors", len(bulkErrors))).
			String("total_errors", fmt.Sprintf("%d", len(bulkErrors))).
			Log()
		for _, bErr := range bulkErrors {
			fmt.Fprintf(cmd.ErrOrStderr(), "Error for ID %s: %s\n", bErr.ID, bErr.Message)
			logging.FluentEvent(logger).Error("Individual error during bulk update.", errfmt.Errorf("error for ID %s: %s", bErr.ID, bErr.Message)).
				String("error_id", bErr.ID).
				String("error_message", bErr.Message).
				Log()
		}
		return errfmt.Errorf("bulk update failed with %d errors", len(bulkErrors))
	}

	if len(updatedObjectMaps) == 0 {
		return nil
	}
	projectFields, ferr := clitool.FieldsFromCmd(cmd)
	if ferr != nil {
		return cli.Guard(cmd).Err(ferr).Return()
	}
	applyHybridProjectionToObjectMaps(updatedObjectMaps, projectFields)

	outputBytes, err := clitool.OutputBulkResult(
		totalCount,
		updatedCount,
		len(bulkErrors),
		updatedObjectMaps,
		bulkErrors,
		"update",
		string(cliContext.Format),
	)
	if err != nil {
		return errfmt.Newf("failed to format bulk output").Wrap(err)
	}
	return cli.WriteOutput(cmd, outputBytes)
}

// pruneUnknownFields strips top-level fields not recognized by the kind specification to ensure
// strict-mode validation passes on objects created with legacy unvalidated attributes.
func pruneUnknownFields(obj map[string]any, kind string) {
	specLoader := objects.GetGlobalSpecLoader()
	if specLoader == nil {
		return
	}
	schemaVersion, _ := obj[objects.FieldKeySchemaVersion].(string)
	var spec *objects.Spec
	var err error
	if schemaVersion != "" {
		spec, err = specLoader.LoadSpecByVersion(kind, schemaVersion)
	}
	if spec == nil || err != nil {
		spec, err = specLoader.LoadSpecWithInheritance(kind + ".yaml")
	}
	if err != nil || spec == nil || spec.ResolvedFields == nil {
		return
	}
	for k, v := range obj {
		if k == objects.FieldKeyID || k == objects.FieldKeyKind {
			continue
		}
		if storage.IsFieldUnset(v) {
			continue
		}
		if _, ok := spec.ResolvedFields[k]; !ok {
			if !objects.IsCompositionFieldAllowed(kind, k, spec) {
				obj[k] = storage.FieldUnset
			}
		}
	}
}
