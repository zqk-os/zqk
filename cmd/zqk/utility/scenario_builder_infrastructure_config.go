package utility

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

const (
	infraMetricDirectorySearch      = "directory_search"
	infraMetricConfigFileCopy       = "config_file_copy"
	infraMetricProfileCreation      = "profile_creation"
	infraMetricBootstrapConfigCopy  = "bootstrap_config_copy"
	infraMetricBootstrapConfigSkip  = "bootstrap_config_skip"
	infraFieldDepth                 = "depth"
	infraFieldFound                 = "found"
	infraFieldFilename              = "filename"
	infraFieldIsUpdate              = "is_update"
	infraFieldSourcePath            = "source_path"
	infraFieldTargetPath            = "target_path"
	infraFieldProfileName           = "profile_name"
	infraFieldFile                  = "file"
	infraFieldTarget                = "target"
	infraFieldUpdated               = "updated"
	infraTagInfrastructure          = "infrastructure"
	infraTagConfig                  = "config"
	infraTagBootstrap               = "bootstrap"
	infraTagCopy                    = "copy"
	infraTagSkip                    = "skip"
	infraTagFileCopy                = "file_copy"
	infraTagProfile                 = "profile"
	infraTagCreation                = "creation"
	infraProfilePathPkg             = "pkg"
	infraProfilePathCLI             = "cli"
	infraProfilePathProfiles        = "profiles"
	infraProfileExtendsHuman        = "human"
	infraProfileFormatTable         = "table"
	infraProfileLevelInfo           = "info"
	infraErrNoBootstrapConfigToCopy = "no bootstrap config files found to copy"
)

// getInfrastructureMetricsRecorder gets the metrics recorder for infrastructure operations
// Uses the factory pattern to get a self-registering, decoupled metrics recorder
func (sb *ScenarioBuilder) getInfrastructureMetricsRecorder() MetricRecorder {
	// For now, return no-op - can be extended to get from coordinator or factory
	// This allows the new API to be in place without requiring full implementation
	return GetNoOpMetricRecorder()
}

func recordInfraMetric(recorder MetricRecorder, name string, builder MetricBuilder) {
	if err := recorder.Record(name, builder); err != nil {
		logging.LogSwallowedError(err)
	}
}

func recordProfileCreationMetric(recorder MetricRecorder, startTime time.Time, err error) {
	builder := NewMetricBuilder(infraMetricProfileCreation).
		WithField(infraFieldProfileName, ScenarioBuilderProfileName).
		WithDuration(time.Since(startTime)).
		WithTags(infraTagInfrastructure, infraTagProfile, infraTagCreation)
	if err != nil {
		builder = builder.WithError(err)
	}
	recordInfraMetric(recorder, infraMetricProfileCreation, builder)
}

func recordConfigCopyMetric(recorder MetricRecorder, sourcePath, targetPath string, startTime time.Time, err error) {
	builder := NewMetricBuilder(infraMetricConfigFileCopy).
		WithField(infraFieldSourcePath, sourcePath).
		WithField(infraFieldTargetPath, targetPath).
		WithDuration(time.Since(startTime)).
		WithTags(infraTagInfrastructure, infraTagConfig, infraTagFileCopy)
	if err != nil {
		builder = builder.WithError(err)
	}
	recordInfraMetric(recorder, infraMetricConfigFileCopy, builder)
}

func walkUpForProcessInternal(startDir string) (string, int, bool) {
	dir := startDir
	for depth := 0; ; depth++ {
		testPath := filepath.Join(dir, paths.ProcessInternalDir)
		if _, err := fileutil.Stat(testPath); err == nil {
			return testPath, depth, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return emptyValue, depth, false
		}
		dir = parent
	}
}

func (sb *ScenarioBuilder) findBootstrapSourceDir(recorder MetricRecorder) (string, error) {
	searchStart := time.Now()
	dir := sb.projectRoot
	if dir == emptyValue {
		var err error
		dir, err = fileutil.Getwd()
		if err != nil {
			return emptyValue, errfmt.Newf("failed to get current directory").Wrap(err)
		}
	}

	sourceInternalDir, depth, found := walkUpForProcessInternal(dir)
	if found {
		recordInfraMetric(recorder, infraMetricDirectorySearch, NewMetricBuilder(infraMetricDirectorySearch).
			WithField(infraFieldDepth, depth).
			WithField(infraFieldFound, true).
			WithDuration(time.Since(searchStart)).
			WithTags(infraTagInfrastructure, infraMetricDirectorySearch))
		return sourceInternalDir, nil
	}

	if absTarget, err := filepath.Abs(sb.config.TargetDir); err == nil {
		searchStart = time.Now()
		sourceInternalDir, depth, found = walkUpForProcessInternal(filepath.Dir(absTarget))
		recordInfraMetric(recorder, infraMetricDirectorySearch, NewMetricBuilder(infraMetricDirectorySearch).
			WithField(infraFieldDepth, depth).
			WithField(infraFieldFound, found).
			WithDuration(time.Since(searchStart)).
			WithTags(infraTagInfrastructure, infraMetricDirectorySearch))
	} else {
		recordInfraMetric(recorder, infraMetricDirectorySearch, NewMetricBuilder(infraMetricDirectorySearch).
			WithField(infraFieldDepth, depth).
			WithField(infraFieldFound, false).
			WithDuration(time.Since(searchStart)).
			WithTags(infraTagInfrastructure, infraMetricDirectorySearch))
	}

	if sourceInternalDir == emptyValue {
		return emptyValue, errfmt.Errorf("cannot find source bootstrap directory (%s)", paths.ProcessInternalDir)
	}
	return sourceInternalDir, nil
}

func bootstrapRequiredFiles() map[string]func() error {
	return map[string]func() error{
		"id_prefixes_config.yaml": func() error {
			validation.ResetGlobalIDPrefixesConfig()
			return nil
		},
		"kind_mappings_config.yaml": func() error {
			objects.ResetGlobalKindMappingsConfig()
			return nil
		},
		"namespaces_config.yaml": func() error {
			return nil
		},
		"paths_config.yaml": func() error {
			validation.ResetGlobalPathsConfig()
			return nil
		},
	}
}

func (sb *ScenarioBuilder) checkBootstrapFileCopy(sourcePath, targetPath, filename string) (time.Time, bool, bool, bool, error) {
	sourceInfo, err := fileutil.Stat(sourcePath)
	if fileutil.IsNotExist(err) {
		logging.FluentEvent(sb.logger).Debug("Bootstrap source file not found, skipping").
			String(infraFieldFile, filename).
			Log()
		return time.Time{}, false, false, true, nil
	}
	if err != nil {
		return time.Time{}, false, false, false, errfmt.Errorf("failed to stat source file %s: %w", filename, err)
	}

	targetInfo, err := fileutil.Stat(targetPath)
	if fileutil.IsNotExist(err) {
		return sourceInfo.ModTime(), false, true, false, nil
	}
	if err != nil {
		return time.Time{}, false, false, false, errfmt.Errorf("failed to stat target file %s: %w", filename, err)
	}

	return sourceInfo.ModTime(), true, sourceInfo.ModTime().After(targetInfo.ModTime()), false, nil
}

func (sb *ScenarioBuilder) copySingleBootstrapFile(
	recorder MetricRecorder,
	sourceInternalDir, targetInternalDir, filename string,
	reloadHandler func() error,
) (bool, error) {
	sourcePath := filepath.Join(sourceInternalDir, filename)
	targetPath := filepath.Join(targetInternalDir, filename)

	sourceMTime, isUpdate, needsCopy, skip, err := sb.checkBootstrapFileCopy(sourcePath, targetPath, filename)
	if err != nil {
		return false, err
	}
	if skip {
		return false, nil
	}

	if !needsCopy {
		logging.FluentEvent(sb.logger).Debug("Bootstrap config file up to date, skipping").
			String(infraFieldFile, filename).
			Log()
		recordInfraMetric(recorder, infraMetricBootstrapConfigSkip, NewMetricBuilder(infraMetricBootstrapConfigSkip).
			WithField(infraFieldFilename, filename).
			WithTags(infraTagInfrastructure, infraTagConfig, infraTagBootstrap, infraTagSkip))
		return false, nil
	}

	copyStart := time.Now()
	if err := sb.copyConfigFile(sourcePath, targetPath); err != nil {
		recordInfraMetric(recorder, infraMetricBootstrapConfigCopy, NewMetricBuilder(infraMetricBootstrapConfigCopy).
			WithField(infraFieldFilename, filename).
			WithField(infraFieldIsUpdate, isUpdate).
			WithDuration(time.Since(copyStart)).
			WithError(err).
			WithTags(infraTagInfrastructure, infraTagConfig, infraTagBootstrap, infraTagCopy))
		return false, errfmt.Errorf("failed to copy bootstrap file %s: %w", filename, err)
	}

	recordInfraMetric(recorder, infraMetricBootstrapConfigCopy, NewMetricBuilder(infraMetricBootstrapConfigCopy).
		WithField(infraFieldFilename, filename).
		WithField(infraFieldIsUpdate, isUpdate).
		WithDuration(time.Since(copyStart)).
		WithTags(infraTagInfrastructure, infraTagConfig, infraTagBootstrap, infraTagCopy))

	logging.FluentEvent(sb.logger).Debug("Copied bootstrap config file").
		String(infraFieldFile, filename).
		String(infraFieldTarget, targetPath).
		Bool(infraFieldUpdated, isUpdate).
		Log()

	sb.notifyBootstrapFileCopied(filename, sourcePath, targetPath, sourceMTime, isUpdate, reloadHandler)
	return true, nil
}

func (sb *ScenarioBuilder) notifyBootstrapFileCopied(
	filename, sourcePath, targetPath string,
	sourceMTime time.Time,
	isUpdate bool,
	reloadHandler func() error,
) {
	if sb.coordinator == nil {
		return
	}

	eventType := "config_file_copied"
	actionVerb := "copied"
	if isUpdate {
		eventType = "config_file_updated"
		actionVerb = "updated"
	}

	sb.emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, eventType,
		fmt.Sprintf("Config file %s %s", filename, actionVerb),
		map[string]any{
			infraFieldFile:         filename,
			objects.FieldKeySource: sourcePath,
			objects.FieldKeyTarget: targetPath,
			"mtime":                sourceMTime,
			"reloaded":             false, // Will be reloaded on next access
		})

	if reloadHandler != nil {
		if err := reloadHandler(); err != nil {
			logging.FluentEvent(sb.logger).Warn("Failed to trigger config reload").
				String("file", filename).
				WithError(err).
				Log()
		}
	}
}

// copyBootstrapConfigFiles copies essential configuration files from the main project
// to the scenario's _internal directory. These files are required for ID validation
// and other system operations to work correctly.
// This operation is idempotent - it only copies files if the source is newer than the target
// (based on mtime comparison), preventing unnecessary copies.
func (sb *ScenarioBuilder) copyBootstrapConfigFiles(targetInternalDir string) error {
	startTime := time.Now()
	recorder := sb.getInfrastructureMetricsRecorder()

	sourceInternalDir, err := sb.findBootstrapSourceDir(recorder)
	if err != nil {
		return err
	}

	copiedCount := 0
	for filename, reloadHandler := range bootstrapRequiredFiles() {
		copied, err := sb.copySingleBootstrapFile(recorder, sourceInternalDir, targetInternalDir, filename, reloadHandler)
		if err != nil {
			return err
		}
		if copied {
			copiedCount++
		}
	}

	if copiedCount == 0 {
		recordInfraMetric(recorder, infraMetricBootstrapConfigCopy, NewMetricBuilder(infraMetricBootstrapConfigCopy).
			WithDuration(time.Since(startTime)).
			WithError(errors.New(infraErrNoBootstrapConfigToCopy)).
			WithTags(infraTagInfrastructure, infraTagConfig, infraTagBootstrap, infraTagCopy))
		return errors.New(infraErrNoBootstrapConfigToCopy)
	}

	return nil
}

// copyScenarioBuilderProfile creates the scenario_builder profile programmatically
// and writes it to the target scenario's pkg/cli/profiles/ directory.
// This ensures the scenario can bootstrap itself independently without walking up to the main project.
func (sb *ScenarioBuilder) copyScenarioBuilderProfile(targetDir string) error {
	startTime := time.Now()
	recorder := sb.getInfrastructureMetricsRecorder()

	targetProfilesDir := filepath.Join(targetDir, infraProfilePathPkg, infraProfilePathCLI, infraProfilePathProfiles)
	targetProfilePath := filepath.Join(targetProfilesDir, ScenarioBuilderProfileName+".yaml")

	if err := fileutil.MkdirAll(targetProfilesDir, paths.DirPerm755); err != nil {
		recordProfileCreationMetric(recorder, startTime, err)
		return errfmt.Newf("failed to create target profiles directory").Wrap(err)
	}

	profile := map[string]any{
		objects.FieldKeySchemaVersion: objects.InitialFieldVersion,
		objects.FieldKeyNamespaceID:   paths.CLINamespaceID, // Use dynamic namespace ID from paths package
		objects.FieldKeyName:          ScenarioBuilderProfileName,
		objects.FieldKeyExtends:       infraProfileExtendsHuman,
		objects.FieldKeyDescription: `Scenario builder profile with Info-level logging for progress visibility.
Extends human profile but overrides logging level to show info messages.`,
		objects.FieldKeySpec: map[string]any{
			objects.FieldKeyFlags: map[string]any{
				objects.FieldKeyFormat: infraProfileFormatTable,
			},
			objects.FieldKeyFormat: infraProfileFormatTable,
			"quiet":                false,
			"verbose":              false,
			"logging": map[string]any{
				"level": infraProfileLevelInfo,
			},
		},
	}

	data, err := yaml.Marshal(profile)
	if err != nil {
		recordProfileCreationMetric(recorder, startTime, err)
		return errfmt.Errorf("failed to marshal %s profile: %w", ScenarioBuilderProfileName, err)
	}

	if err := fileutil.WriteFileAtomic(targetProfilePath, data, paths.FilePerm600); err != nil {
		recordProfileCreationMetric(recorder, startTime, err)
		return errfmt.Errorf("failed to write %s profile: %w", ScenarioBuilderProfileName, err)
	}

	recordProfileCreationMetric(recorder, startTime, nil)

	logging.FluentEvent(sb.logger).Debug(fmt.Sprintf("Created %s profile", ScenarioBuilderProfileName)).
		String("target", targetProfilePath).
		Log()

	return nil
}

// copyConfigFile copies a single config file from source to target
// Preserves mtime from source so file watchers can detect changes correctly
func (sb *ScenarioBuilder) copyConfigFile(sourcePath, targetPath string) error {
	startTime := time.Now()
	recorder := sb.getInfrastructureMetricsRecorder()
	sourceFile, err := fileutil.Open(sourcePath)
	if err != nil {
		recordConfigCopyMetric(recorder, sourcePath, targetPath, startTime, err)
		return errfmt.Newf("failed to open source file").Wrap(err)
	}
	defer sourceFile.Close()

	sourceInfo, err := sourceFile.Stat()
	if err != nil {
		recordConfigCopyMetric(recorder, sourcePath, targetPath, startTime, err)
		return errfmt.Newf("failed to stat source file").Wrap(err)
	}

	if err := fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm755); err != nil {
		recordConfigCopyMetric(recorder, sourcePath, targetPath, startTime, err)
		return errfmt.Newf("failed to create target directory").Wrap(err)
	}

	targetFile, err := fileutil.Create(targetPath)
	if err != nil {
		recordConfigCopyMetric(recorder, sourcePath, targetPath, startTime, err)
		return errfmt.Newf("failed to create target file").Wrap(err)
	}
	defer targetFile.Close()

	if _, err := io.Copy(targetFile, sourceFile); err != nil {
		recordConfigCopyMetric(recorder, sourcePath, targetPath, startTime, err)
		return errfmt.Newf("failed to copy file content").Wrap(err)
	}

	// Preserve mtime from source so file watchers can detect changes
	if err := fileutil.Chtimes(targetPath, sourceInfo.ModTime(), sourceInfo.ModTime()); err != nil {
		// Log warning but don't fail - mtime preservation is best effort
		logging.FluentEvent(sb.logger).Debug("Failed to preserve mtime on copied file").
			String("target", targetPath).
			WithError(err).
			Log()
	}

	recordConfigCopyMetric(recorder, sourcePath, targetPath, startTime, nil)

	return nil
}
