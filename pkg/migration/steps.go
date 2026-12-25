package migration

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	objfield "github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// mstepKey* are migration step YAML config keys and StepResult Output/Metadata map keys
// that are not shared object FieldKey* constants.
const (
	mstepKeyArgs         = "args"
	mstepKeyBuilder      = "builder"
	mstepKeyCascade      = "cascade"
	mstepKeyCount        = "count"
	mstepKeyCreated      = "created"
	mstepKeyDeleted      = "deleted"
	mstepKeyDirectory    = "directory"
	mstepKeyEnv          = "env"
	mstepKeyErrors       = "errors"
	mstepKeyExclude      = "exclude"
	mstepKeyExitCode     = "exit_code"
	mstepKeyFile         = "file"
	mstepKeyFiles        = "files"
	mstepKeyIDs          = "ids"
	mstepKeyItems        = "items"
	mstepKeyPattern      = "pattern"
	mstepKeySkipExisting = "skip_existing"
	mstepKeyStderr       = "stderr"
	mstepKeyStdout       = "stdout"
	mstepKeyTransform    = "transform"
	mstepKeyWorkingDir   = "working_dir"
)

// FileInfo represents file information.
type FileInfo struct {
	Path string
	Name string
	Size int64
	Mode fileutil.FileMode
}

func newStepResult(stepID string) StepResult {
	return StepResult{
		StepID:   stepID,
		Output:   make(map[string]any),
		Metadata: make(map[string]any),
	}
}

func failStepResult(stepID string, err error) StepResult {
	res := newStepResult(stepID)
	res.Error = err
	res.Success = false
	return res
}

func succeedStepWithCount(stepID, outputKey string, outputVal any, count int) StepResult {
	res := newStepResult(stepID)
	res.Output[outputKey] = outputVal
	res.Output[mstepKeyCount] = count
	res.Metadata[mstepKeyCount] = count
	res.Success = true
	return res
}

func requireStepConfig(step *Step, stepType string) (map[string]any, error) {
	if step.Config == nil {
		return nil, errfmt.Errorf("%s step requires config", stepType)
	}
	return step.Config, nil
}

func resolveDependencyOutputMap(step *Step, stepOutputs map[string]any, stepType string) (map[string]any, error) {
	var sourceOutput any
	for _, dep := range step.DependsOn {
		if output, ok := stepOutputs[dep]; ok {
			sourceOutput = output
			break
		}
	}
	if sourceOutput == nil {
		return nil, errfmt.Errorf("%s step requires source from depends_on step", stepType)
	}
	sourceOutputMap, ok := sourceOutput.(map[string]any)
	if !ok {
		return nil, errfmt.Errorf("source step output is not a map")
	}
	return sourceOutputMap, nil
}

func extractStringSliceFromSource(sourceOutputMap map[string]any, key string) ([]string, error) {
	idsInterface, ok := sourceOutputMap[key]
	if !ok {
		return nil, errfmt.Errorf("source step output missing '%s' key", key)
	}
	if ids, ok := idsInterface.([]string); ok {
		return ids, nil
	}
	idsSlice, ok := idsInterface.([]any)
	if !ok {
		return nil, errfmt.Errorf("source step %s is not []string or []any", key)
	}
	ids := make([]string, len(idsSlice))
	for i, v := range idsSlice {
		idStr, ok := v.(string)
		if !ok {
			return nil, errfmt.Errorf("id at index %d is not a string", i)
		}
		ids[i] = idStr
	}
	return ids, nil
}

func extractItemsFromSource(sourceOutputMap map[string]any) ([]map[string]any, error) {
	itemsInterface, ok := sourceOutputMap[mstepKeyItems]
	if !ok {
		return nil, errfmt.Errorf("source step output missing 'items' key")
	}
	items, ok := itemsInterface.([]map[string]any)
	if !ok {
		return nil, errfmt.Errorf("source step items is not []map[string]any")
	}
	return items, nil
}

func extractStringSliceConfig(config map[string]any, key string) []string {
	raw, ok := config[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// executeScanFilesStep executes a scan_files step.
func (e *Executor) executeScanFilesStep(_ context.Context, step *Step, _ map[string]any) StepResult {
	config, err := requireStepConfig(step, "scan_files")
	if err != nil {
		return failStepResult(step.ID, err)
	}

	directory := objfield.GetString(config, mstepKeyDirectory)
	if directory == emptyValue {
		return failStepResult(step.ID, errfmt.Errorf("scan_files step requires directory in config"))
	}

	pattern := objfield.GetString(config, mstepKeyPattern)
	if pattern == emptyValue {
		pattern = "*"
	}

	var exclude []string
	if excl, ok := config[mstepKeyExclude].([]any); ok {
		exclude = make([]string, len(excl))
		for i, v := range excl {
			if s, ok := v.(string); ok {
				exclude[i] = s
			}
		}
	}

	dirPath := directory
	if !filepath.IsAbs(dirPath) {
		dirPath = filepath.Join(e.projectRoot, dirPath)
	}

	files, err := collectMatchingFiles(dirPath, pattern, exclude)
	if err != nil {
		return failStepResult(step.ID, err)
	}
	return succeedStepWithCount(step.ID, mstepKeyFiles, files, len(files))
}

func isExcludedFileName(name string, exclude []string) bool {
	for _, excl := range exclude {
		if matched, err := filepath.Match(excl, name); err == nil && matched {
			return true
		}
	}
	return false
}

func collectMatchingFiles(dirPath, pattern string, exclude []string) ([]FileInfo, error) {
	entries, err := fileutil.ReadDir(dirPath)
	if err != nil {
		return nil, errfmt.Errorf("failed to read directory %s: %w", dirPath, err)
	}

	var files []FileInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if isExcludedFileName(name, exclude) {
			continue
		}
		if matched, matchErr := filepath.Match(pattern, name); matchErr != nil || !matched {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		files = append(files, FileInfo{
			Path: filepath.Join(dirPath, name),
			Name: name,
			Size: info.Size(),
			Mode: info.Mode(),
		})
	}
	return files, nil
}

// executeTransformStep executes a transform step.
// Supports both file-based (from scan_files) and object-based (from read_objects) transformations.
func (e *Executor) executeTransformStep(_ context.Context, _ *Spec, step *Step, stepOutputs map[string]any) StepResult {
	sourceOutputMap, builderName, version, err := resolveTransformInputs(step, stepOutputs)
	if err != nil {
		return failStepResult(step.ID, err)
	}

	var transformed []map[string]any
	itemsInterface, hasItems := sourceOutputMap[mstepKeyItems]
	filesInterface, hasFiles := sourceOutputMap[mstepKeyFiles]

	switch {
	case hasItems:
		transformed, err = e.transformItemsStep(builderName, itemsInterface)
	case hasFiles:
		transformed, err = e.transformFilesStep(builderName, version, filesInterface)
	default:
		return failStepResult(step.ID, errfmt.Errorf("source step output missing both 'items' and 'files' keys"))
	}
	if err != nil {
		return failStepResult(step.ID, err)
	}

	return succeedStepWithCount(step.ID, mstepKeyItems, transformed, len(transformed))
}

func resolveTransformInputs(step *Step, stepOutputs map[string]any) (map[string]any, string, string, error) {
	if step.ForEach == emptyValue {
		return nil, "", "", errfmt.Errorf("transform step requires for_each")
	}
	sourceOutput, ok := stepOutputs[step.ForEach]
	if !ok {
		return nil, "", "", errfmt.Errorf("source step %s not found", step.ForEach)
	}
	sourceOutputMap, ok := sourceOutput.(map[string]any)
	if !ok {
		return nil, "", "", errfmt.Errorf("source step output is not a map")
	}
	config, err := requireStepConfig(step, "transform")
	if err != nil {
		return nil, "", "", err
	}
	transformConfig, ok := config[mstepKeyTransform].(map[string]any)
	if !ok {
		return nil, "", "", errfmt.Errorf("transform step requires transform config")
	}
	builderName := objfield.GetString(transformConfig, mstepKeyBuilder)
	if builderName == emptyValue {
		return nil, "", "", errfmt.Errorf("transform step requires builder in transform config")
	}
	version := objfield.GetString(transformConfig, objfield.FieldKeyVersion)
	if version == emptyValue {
		version = "v1_0_0"
	}
	return sourceOutputMap, builderName, version, nil
}

func (e *Executor) transformItemsStep(builderName string, itemsInterface any) ([]map[string]any, error) {
	items, ok := itemsInterface.([]map[string]any)
	if !ok {
		return nil, errfmt.Errorf("source step items is not []map[string]any")
	}

	switch builderName {
	case "lifecycle_id_transform":
		helper := &lifecycleMigrationHelper{
			storageProvider: e.storageProvider,
			projectRoot:     e.projectRoot,
			logger:          e.logger,
		}
		return transformSlice(items, helper.transformLifecycleID, "failed to transform lifecycle object ID")
	case "uuid_id_transform":
		helper, err := newUUIDMigrationHelper(e.storageProvider, e.projectRoot, e.logger)
		if err != nil {
			return nil, errfmt.Newf("failed to create UUID migration helper").Wrap(err)
		}
		return transformSlice(items, helper.transformToUUIDID, "failed to transform object ID to UUID format")
	default:
		return nil, errfmt.Errorf("unsupported builder for object-based transform: %s", builderName)
	}
}

func transformSlice(items []map[string]any, fn func(map[string]any) (map[string]any, error), errMsg string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(items))
	for _, obj := range items {
		transformedObj, err := fn(obj)
		if err != nil {
			return nil, errfmt.Newf("%s", errMsg).Wrap(err)
		}
		out = append(out, transformedObj)
	}
	return out, nil
}

func (e *Executor) transformFilesStep(builderName, version string, filesInterface any) ([]map[string]any, error) {
	files, ok := filesInterface.([]FileInfo)
	if !ok {
		return nil, errfmt.Errorf("source step files is not []FileInfo")
	}

	switch builderName {
	case "lifecycle_instance_builder":
		helper := &lifecycleMigrationHelper{
			storageProvider: e.storageProvider,
			projectRoot:     e.projectRoot,
			logger:          e.logger,
		}
		out := make([]map[string]any, 0, len(files))
		for _, file := range files {
			filename := filepath.Base(file.Name)
			objectType := strings.TrimSuffix(filename, "_lifecycle.yaml")
			objectType = strings.TrimSuffix(objectType, "_lifecycle.yml")
			lifecycleObj, err := helper.lifecycleToObjectFromFile(file.Path, objectType, version)
			if err != nil {
				return nil, errfmt.Errorf("failed to convert lifecycle file %s: %w", file.Path, err)
			}
			out = append(out, lifecycleObj)
		}
		return out, nil
	case "yaml_file_to_object":
		out := make([]map[string]any, 0, len(files))
		for _, file := range files {
			obj, err := readYAMLObjectFile(file.Path)
			if err != nil {
				return nil, err
			}
			out = append(out, obj)
		}
		return out, nil
	default:
		return nil, errfmt.Errorf("unsupported builder for file-based transform: %s", builderName)
	}
}

func readYAMLObjectFile(filePath string) (map[string]any, error) {
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, errfmt.Errorf("failed to read YAML file %s: %w", filePath, err)
	}
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		return nil, errfmt.Errorf("failed to unmarshal YAML file %s: %w", filePath, err)
	}
	if _, ok := obj[objfield.FieldKeyKind]; !ok {
		obj[objfield.FieldKeyKind] = filepath.Base(filepath.Dir(filePath))
	}
	return obj, nil
}

// executeCreateObjectsStep executes a create_objects step.
func (e *Executor) executeCreateObjectsStep(ctx context.Context, _ *Spec, step *Step, stepOutputs map[string]any, options ExecutionOptions) StepResult {
	config, err := requireStepConfig(step, "create_objects")
	if err != nil {
		return failStepResult(step.ID, err)
	}

	skipExisting := true
	if skip, ok := config[mstepKeySkipExisting].(bool); ok {
		skipExisting = skip
	}
	force := options.Force != nil && *options.Force
	dryRun := options.DryRun != nil && *options.DryRun

	sourceOutputMap, err := resolveDependencyOutputMap(step, stepOutputs, "create_objects")
	if err != nil {
		return failStepResult(step.ID, err)
	}
	items, err := extractItemsFromSource(sourceOutputMap)
	if err != nil {
		return failStepResult(step.ID, err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	created, skipped, errs := 0, 0, 0
	for _, obj := range items {
		c, s, er := e.createSingleObject(ctx, secCtx, obj, skipExisting, force, dryRun)
		created += c
		skipped += s
		errs += er
	}

	result := newStepResult(step.ID)
	result.recordCountStats(mstepKeyCreated, created, skipped, errs)
	return result
}

func (e *Executor) createSingleObject(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any, skipExisting, force, dryRun bool) (created, skipped, errs int) {
	objID := objfield.GetString(obj, objfield.FieldKeyID)
	if objID == emptyValue {
		return 0, 0, 1
	}

	objectExists := false
	if skipExisting && !force {
		_, err := e.storageProvider.Read(ctx, secCtx, objID)
		if err == nil {
			return 0, 1, 0
		}
		if err != storage.ErrObjectNotFound && !strings.Contains(err.Error(), "not found") {
			logging.Fluent(e.logger).Warn("Failed to check if object exists").
				ObjectID(objID).
				WithError(err).
				Log()
		}
	}

	if dryRun {
		if !objectExists {
			logging.Fluent(e.logger).Debug("DRY RUN: Would create object").ObjectID(objID).Log()
			return 1, 0, 0
		}
		return 0, 0, 0
	}

	if err := e.storageProvider.Create(ctx, secCtx, obj); err != nil {
		if err == storage.ErrObjectExists && skipExisting {
			logging.Fluent(e.logger).Debug("Object already exists, skipping").ObjectID(objID).Log()
			return 0, 1, 0
		}
		logging.Fluent(e.logger).Error("Failed to create object", err).
			ObjectID(objID).
			Kind(objfield.GetString(obj, objfield.FieldKeyKind)).
			Log()
		return 0, 0, 1
	}
	return 1, 0, 0
}

// executeReadIDListStep executes a read_id_list step.
// Reads a file containing object IDs (YAML list or one-per-line) and outputs them for batch processing.
func (e *Executor) executeReadIDListStep(_ context.Context, step *Step, _ map[string]any) StepResult {
	config, err := requireStepConfig(step, "read_id_list")
	if err != nil {
		return failStepResult(step.ID, err)
	}

	filePath := objfield.GetString(config, mstepKeyFile)
	if filePath == emptyValue {
		return failStepResult(step.ID, errfmt.Errorf("read_id_list step requires file in config"))
	}
	if !filepath.IsAbs(filePath) {
		filePath = filepath.Join(e.projectRoot, filePath)
	}

	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return failStepResult(step.ID, errfmt.Errorf("failed to read ID list file %s: %w", filePath, err))
	}

	ids, err := parseIDListData(data, filePath)
	if err != nil {
		return failStepResult(step.ID, err)
	}
	return succeedStepWithCount(step.ID, mstepKeyIDs, ids, len(ids))
}

func parseIDListData(data []byte, filePath string) ([]string, error) {
	var yamlList []string
	if err := yaml.Unmarshal(data, &yamlList); err == nil && len(yamlList) > 0 {
		return yamlList, nil
	}

	var ids []string
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != emptyValue && !strings.HasPrefix(line, "#") {
			ids = append(ids, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Errorf("failed to read ID list file %s: %w", filePath, err)
	}
	return ids, nil
}

// executeReadObjectsStep executes a read_objects step.
// Reads objects from storage by ID list and outputs them for transformation.
func (e *Executor) executeReadObjectsStep(ctx context.Context, step *Step, stepOutputs map[string]any) StepResult {
	sourceOutputMap, err := resolveDependencyOutputMap(step, stepOutputs, "read_objects")
	if err != nil {
		return failStepResult(step.ID, err)
	}
	ids, err := extractStringSliceFromSource(sourceOutputMap, mstepKeyIDs)
	if err != nil {
		return failStepResult(step.ID, err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	var objs []map[string]any
	errs := 0
	for _, id := range ids {
		obj, readErr := e.storageProvider.Read(ctx, secCtx, id)
		if readErr != nil {
			logging.Fluent(e.logger).Warn("Failed to read object").
				ObjectID(id).
				WithError(readErr).
				Log()
			errs++
			continue
		}
		objs = append(objs, obj)
	}

	result := newStepResult(step.ID)
	result.Output[mstepKeyItems] = objs
	result.recordStats(mstepKeyCount, len(objs), errs)
	return result
}

// executeDeleteObjectsStep executes a delete_objects step.
// Deletes objects from storage by ID list.
func (e *Executor) executeDeleteObjectsStep(ctx context.Context, step *Step, stepOutputs map[string]any, options ExecutionOptions) StepResult {
	cascade := false
	if step.Config != nil {
		if cascadeVal, ok := step.Config[mstepKeyCascade].(bool); ok {
			cascade = cascadeVal
		}
	}

	sourceOutputMap, err := resolveDependencyOutputMap(step, stepOutputs, "delete_objects")
	if err != nil {
		return failStepResult(step.ID, err)
	}
	ids, err := resolveDeleteTargetIDs(sourceOutputMap)
	if err != nil {
		return failStepResult(step.ID, err)
	}

	dryRun := options.DryRun != nil && *options.DryRun
	ctx = storage.WithCLIOperation(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx = pkgctx.WithSecurityContext(ctx, secCtx)
	ctx = pkgctx.WithAllowCoreObjectDelete(ctx)

	result := newStepResult(step.ID)
	deleted, skipped, errs := 0, 0, 0
	for _, id := range ids {
		d, s, delErr := e.deleteSingleObject(ctx, secCtx, id, cascade, dryRun)
		deleted += d
		skipped += s
		if delErr != nil {
			result.Error = delErr
			errs++
		}
	}

	result.recordCountStats(mstepKeyDeleted, deleted, skipped, errs)
	if errs > 0 {
		result.Error = errfmt.Errorf("failed to delete %d object(s); last error: %v", errs, result.Error)
	}
	return result
}

func resolveDeleteTargetIDs(sourceOutputMap map[string]any) ([]string, error) {
	if _, hasIDs := sourceOutputMap[mstepKeyIDs]; hasIDs {
		return extractStringSliceFromSource(sourceOutputMap, mstepKeyIDs)
	}
	if _, hasItems := sourceOutputMap[mstepKeyItems]; hasItems {
		items, err := extractItemsFromSource(sourceOutputMap)
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(items))
		for i, item := range items {
			id := objfield.GetString(item, objfield.FieldKeyID)
			if id == emptyValue {
				return nil, errfmt.Errorf("item at index %d missing id field", i)
			}
			ids[i] = id
		}
		return ids, nil
	}
	return nil, errfmt.Errorf("source step output missing both 'ids' and 'items' keys")
}

func isDeleteIgnorableNotFoundErr(err error) bool {
	if err == storage.ErrObjectNotFound {
		return true
	}
	errLower := strings.ToLower(err.Error())
	return strings.Contains(errLower, "not found") ||
		strings.Contains(errLower, "file not found") ||
		strings.Contains(errLower, "could not infer kind") ||
		strings.Contains(errLower, "could_not_infer_kind")
}

func (e *Executor) deleteSingleObject(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, cascade, dryRun bool) (deleted, skipped int, err error) {
	if dryRun {
		logging.Fluent(e.logger).Debug("DRY RUN: Would delete object").ObjectID(id).Log()
		return 1, 0, nil
	}

	if delErr := e.storageProvider.Delete(ctx, secCtx, id, cascade); delErr != nil {
		if isDeleteIgnorableNotFoundErr(delErr) {
			logging.Fluent(e.logger).Debug("Object not found or invalid ID, skipping").
				ObjectID(id).
				WithError(delErr).
				Log()
			return 0, 1, nil
		}
		logging.Fluent(e.logger).Error("Failed to delete object", delErr).ObjectID(id).Log()
		return 0, 0, delErr
	}
	return 1, 0, nil
}

// executeCommandStep executes an execute_command step.
// Config: command (required), args (optional []string), env (optional map[string]string), working_dir (optional).
// Runs the command with context cancellation; captures stdout, stderr, and exit code.
func (e *Executor) executeCommandStep(ctx context.Context, step *Step, _ map[string]any) StepResult {
	config, err := requireStepConfig(step, "execute_command")
	if err != nil {
		return failStepResult(step.ID, err)
	}

	command := objfield.GetString(config, objfield.FieldKeyCommand)
	if command == emptyValue {
		return failStepResult(step.ID, errfmt.Errorf("execute_command step requires command in config"))
	}

	args := extractStringSliceConfig(config, mstepKeyArgs)
	workingDir := e.projectRoot
	if wd := objfield.GetString(config, mstepKeyWorkingDir); wd != emptyValue {
		if filepath.IsAbs(wd) {
			workingDir = wd
		} else {
			workingDir = filepath.Join(e.projectRoot, wd)
		}
	}

	cmd := execwrap.CommandContext(ctx, command, args...)
	cmd.Dir = workingDir
	applyCommandEnv(cmd, config)

	stdout, err := cmd.CombinedOutput()
	return buildCommandStepResult(step.ID, stdout, err)
}

func applyCommandEnv(cmd *exec.Cmd, config map[string]any) {
	envMap, ok := config[mstepKeyEnv].(map[string]any)
	if !ok || len(envMap) == 0 {
		return
	}
	env := os.Environ()
	for k, v := range envMap {
		if s, ok := v.(string); ok {
			env = append(env, k+"="+s)
		}
	}
	cmd.Env = env
}

func buildCommandStepResult(stepID string, stdout []byte, err error) StepResult {
	result := newStepResult(stepID)
	result.Output[mstepKeyStdout] = string(stdout)
	result.Output[mstepKeyStderr] = ""

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode := exitErr.ExitCode()
			result.Output[mstepKeyExitCode] = exitCode
			result.Metadata[mstepKeyExitCode] = exitCode
			result.Success = exitCode == 0
			if exitCode != 0 {
				result.Error = errfmt.Errorf("command exited with code %d: %s", exitCode, strings.TrimSpace(string(stdout)))
			}
			return result
		}
		result.Error = errfmt.Newf("execute_command failed").Wrap(err)
		result.Success = false
		result.Output[mstepKeyExitCode] = -1
		result.Metadata[mstepKeyExitCode] = -1
		return result
	}

	result.Output[mstepKeyExitCode] = 0
	result.Metadata[mstepKeyExitCode] = 0
	result.Success = true
	return result
}

func (r *StepResult) recordStats(primaryKey string, primaryVal any, errors int) {
	r.Output[primaryKey] = primaryVal
	r.Output[mstepKeyErrors] = errors
	r.Metadata[primaryKey] = primaryVal
	r.Metadata[mstepKeyErrors] = errors
	r.Success = errors == 0
}

func (r *StepResult) recordCountStats(primaryKey string, primaryVal any, skipped, errors int) {
	r.recordStats(primaryKey, primaryVal, errors)
	r.Output[objfield.FieldKeySkipped] = skipped
	r.Metadata[objfield.FieldKeySkipped] = skipped
}
