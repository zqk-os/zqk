package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSchedulerMaintenanceLoader_BoundaryErrors(t *testing.T) {
	t.Setenv("ZQK_SCHEDULER_MAINTENANCE_CONFIG", "")

	emptyLoader := NewSchedulerMaintenanceLoader("")
	cfg, err := emptyLoader.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "empty")

	dirPath := t.TempDir()
	dirLoader := &SchedulerMaintenanceLoader{configPath: dirPath}
	cfg, err = dirLoader.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "read scheduler maintenance config")

	badYAML := filepath.Join(t.TempDir(), "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte(":::invalid: [yaml"), 0o600))
	badLoader := &SchedulerMaintenanceLoader{configPath: badYAML}
	cfg, err = badLoader.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "parse scheduler maintenance config")
}

func TestRetentionToleranceLoader_BoundaryErrors(t *testing.T) {
	t.Setenv("ZQK_MAINTENANCE_RETENTION_TOLERANCE_CONFIG", "")

	emptyLoader := NewRetentionToleranceLoader("")
	cfg, err := emptyLoader.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Empty(t, cfg.Kinds)

	dirLoader := &RetentionToleranceLoader{configPath: t.TempDir()}
	cfg, err = dirLoader.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "read retention tolerance config")

	badYAML := filepath.Join(t.TempDir(), "bad_retention.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte("kinds: [broken"), 0o600))
	badLoader := &RetentionToleranceLoader{configPath: badYAML}
	cfg, err = badLoader.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "parse retention tolerance config")
}

func TestProjectLoggingAccessors_BoundariesAndLegacyFallbacks(t *testing.T) {
	assert.Equal(t, "", GetErrorLogOutput(""))
	assert.Equal(t, "", GetLogLevel(""))
	assert.Nil(t, loggingMap(nil))
	assert.Equal(t, "", errorLogOutputFromMap(map[string]any{"error_log_output": "invalid"}))

	root := t.TempDir()
	cfgDir := filepath.Join(root, paths.ConfigDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, 0o750))
	cfgFile := filepath.Join(cfgDir, paths.ZqkConfigFileName)

	// Top-level legacy error_log_output fallback (non-nested)
	require.NoError(t, fileutil.WriteFile(cfgFile, []byte("error_log_output: combined\nlogging:\n  level: warn\n"), 0o600))
	assert.Equal(t, "combined", GetErrorLogOutput(root))
	assert.Equal(t, "warn", GetLogLevel(root))

	// Invalid YAML falls back gracefully to empty strings
	badRoot := t.TempDir()
	badCfgDir := filepath.Join(badRoot, paths.ConfigDir)
	require.NoError(t, fileutil.MkdirAll(badCfgDir, 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badCfgDir, paths.ZqkConfigFileName), []byte(":::bad: [yaml"), 0o600))
	assert.Equal(t, "", GetErrorLogOutput(badRoot))
	assert.Equal(t, "", GetLogLevel(badRoot))
}

func TestRestoreConfigAndCanWipeProject_BoundaryErrors(t *testing.T) {
	// Root is a regular file, not a directory
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileRoot, []byte("x"), 0o600))
	err := RestoreConfig(fileRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a directory")

	// Empty arguments to CanWipeProject
	err = CanWipeProject("", "proj")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")

	err = CanWipeProject(t.TempDir(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")

	// Missing wipe_guard.yaml fails closed
	err = CanWipeProject(t.TempDir(), "proj")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read wipe guard")

	// Config dir blocked by a regular file prevents RestoreConfig
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ConfigDir), []byte("blocker"), 0o600))
	err = RestoreConfig(blockedRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create config dir")

	// LoadForRoot with empty root and malformed YAML returns valid default config
	assert.NotNil(t, LoadForRoot(""))
	malformedRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(malformedRoot, paths.ConfigDir), 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(malformedRoot, paths.ConfigDir, paths.ZqkConfigFileName), []byte("invalid: [yaml"), 0o600))
	assert.NotNil(t, LoadForRoot(malformedRoot))
}
