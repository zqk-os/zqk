package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestConfigLoaders_SchedulerMaintenanceAndRetentionEdgePaths(t *testing.T) {
	t.Setenv("ZQK_SCHEDULER_MAINTENANCE_CONFIG", "")
	t.Setenv("ZQK_MAINTENANCE_RETENTION_TOLERANCE_CONFIG", "")

	// Empty path on SchedulerMaintenanceLoader -> error.
	if _, err := NewSchedulerMaintenanceLoader("").Load(); err == nil {
		t.Error("expected error when scheduler maintenance config path is empty")
	}

	// Missing file on SchedulerMaintenanceLoader -> not-found error.
	tmpDir := t.TempDir()
	if _, err := NewSchedulerMaintenanceLoader(tmpDir).Load(); err == nil {
		t.Error("expected error when scheduler maintenance config file does not exist")
	}

	// Directory at config path -> non-IsNotExist read error.
	dirCfg := filepath.Join(tmpDir, "maint-dir")
	if err := fileutil.EnsureDir(dirCfg); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if _, err := (&SchedulerMaintenanceLoader{configPath: dirCfg}).Load(); err == nil {
		t.Error("expected read error when scheduler maintenance config path is a directory")
	}

	// Invalid YAML -> parse error.
	badMaint := filepath.Join(tmpDir, "bad-maint.yaml")
	if err := fileutil.WriteStandardFile(badMaint, []byte(":::invalid: [yaml\n")); err != nil {
		t.Fatalf("WriteStandardFile badMaint: %v", err)
	}
	if _, err := (&SchedulerMaintenanceLoader{configPath: badMaint}).Load(); err == nil {
		t.Error("expected parse error for invalid scheduler maintenance YAML")
	}

	// RetentionToleranceLoader: empty path and missing file both return default empty config.
	if cfg, err := NewRetentionToleranceLoader("").Load(); err != nil || cfg == nil {
		t.Errorf("expected empty default config for empty retention path, got cfg=%v err=%v", cfg, err)
	}
	if cfg, err := NewRetentionToleranceLoader(tmpDir).Load(); err != nil || cfg == nil {
		t.Errorf("expected empty default config for missing retention file, got cfg=%v err=%v", cfg, err)
	}

	// Directory at retention config path -> read error.
	retDir := filepath.Join(tmpDir, "ret-dir")
	if err := fileutil.EnsureDir(retDir); err != nil {
		t.Fatalf("EnsureDir retDir: %v", err)
	}
	if _, err := (&RetentionToleranceLoader{configPath: retDir}).Load(); err == nil {
		t.Error("expected read error when retention tolerance config path is a directory")
	}

	// Invalid YAML on retention tolerance -> parse error.
	badRet := filepath.Join(tmpDir, "bad-ret.yaml")
	if err := fileutil.WriteStandardFile(badRet, []byte(":::invalid: [yaml\n")); err != nil {
		t.Fatalf("WriteStandardFile badRet: %v", err)
	}
	if _, err := (&RetentionToleranceLoader{configPath: badRet}).Load(); err == nil {
		t.Error("expected parse error for invalid retention tolerance YAML")
	}

	// ParseToleranceFromMap edge cases: float64 max_count, invalid archive_after, invalid cleanup_after.
	parsed, err := ParseToleranceFromMap(map[string]any{
		"max_count": float64(42),
	}, "backlog_item")
	if err != nil || parsed.MaxCount != 42 {
		t.Errorf("expected MaxCount=42 from float64, got %+v err=%v", parsed, err)
	}
	if _, err := ParseToleranceFromMap(map[string]any{
		"archive_after": "not-a-duration",
	}, "backlog_item"); err == nil {
		t.Error("expected error for invalid archive_after duration")
	}
	if _, err := ParseToleranceFromMap(map[string]any{
		"cleanup_after": "not-a-duration",
	}, "backlog_item"); err == nil {
		t.Error("expected error for invalid cleanup_after duration")
	}
}

func TestConfigRestoredProject_EdgeErrorsAndWipePreservation(t *testing.T) {
	tmpDir := t.TempDir()

	// Root is a regular file (not a directory).
	regRoot := filepath.Join(tmpDir, "not-a-dir")
	if err := fileutil.WriteStandardFile(regRoot, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile regRoot: %v", err)
	}
	if err := RestoreConfig(regRoot); err == nil {
		t.Error("expected RestoreConfig error when root is a regular file")
	}

	// Blocked config dir (regular file named "config").
	blockedCfgRoot := filepath.Join(tmpDir, "blocked-config")
	if err := fileutil.EnsureDir(blockedCfgRoot); err != nil {
		t.Fatalf("EnsureDir blockedCfgRoot: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(blockedCfgRoot, paths.ConfigDir), []byte("file")); err != nil {
		t.Fatalf("WriteStandardFile blocked config: %v", err)
	}
	if err := RestoreConfig(blockedCfgRoot); err == nil {
		t.Error("expected RestoreConfig error when config dir is blocked by a file")
	}

	// Blocked .zqk dir (regular file named ".zqk").
	blockedDataRoot := filepath.Join(tmpDir, "blocked-data")
	if err := fileutil.EnsureDir(blockedDataRoot); err != nil {
		t.Fatalf("EnsureDir blockedDataRoot: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(blockedDataRoot, paths.ProjectDataDir), []byte("file")); err != nil {
		t.Fatalf("WriteStandardFile blocked data dir: %v", err)
	}
	if err := RestoreConfig(blockedDataRoot); err == nil {
		t.Error("expected RestoreConfig error when project data dir is blocked by a file")
	}

	// CanWipeProject: is_unguarded: true without approval block -> ErrWipeNotApproved.
	wipeRoot := filepath.Join(tmpDir, "wipe-project")
	if err := fileutil.EnsureDir(wipeRoot); err != nil {
		t.Fatalf("EnsureDir wipeRoot: %v", err)
	}
	if err := RestoreConfig(wipeRoot); err != nil {
		t.Fatalf("RestoreConfig wipeRoot: %v", err)
	}
	guardPath := filepath.Join(wipeRoot, paths.ProjectDataDir, "wipe_guard.yaml")
	if err := fileutil.WriteSecureFile(guardPath, []byte("project:\n  name: demo\n  is_unguarded: true\n")); err != nil {
		t.Fatalf("WriteSecureFile unguarded without approval: %v", err)
	}
	if err := CanWipeProject(wipeRoot, "demo"); !errors.Is(err, ErrWipeNotApproved) {
		t.Errorf("expected ErrWipeNotApproved when approval block missing, got %v", err)
	}

	// Approved unguarded wipe removes sibling files while preserving config/ and .zqk/.
	approvedGuard := "project:\n  name: demo\n  is_unguarded: true\napproval_block:\n  approved_by: op\n  approved_at: 2026-01-01\n  reason: test\n"
	if err := fileutil.WriteSecureFile(guardPath, []byte(approvedGuard)); err != nil {
		t.Fatalf("WriteSecureFile approvedGuard: %v", err)
	}
	ephemeral := filepath.Join(wipeRoot, "scratch.txt")
	if err := fileutil.WriteStandardFile(ephemeral, []byte("delete me")); err != nil {
		t.Fatalf("WriteStandardFile ephemeral: %v", err)
	}
	if err := WipeProject(wipeRoot, "demo"); err != nil {
		t.Fatalf("WipeProject approved: %v", err)
	}
	if fileutil.Exists(ephemeral) {
		t.Error("expected ephemeral file to be removed by WipeProject")
	}
	if !fileutil.Exists(guardPath) {
		t.Error("expected wipe_guard.yaml under .zqk/ to survive WipeProject")
	}
}

func TestConfigProject_LegacyLoggingAndHelpers(t *testing.T) {
	if got := GetErrorLogOutput(""); got != "" {
		t.Errorf("expected empty error log output for empty root, got %q", got)
	}
	if got := GetLogLevel(""); got != "" {
		t.Errorf("expected empty log level for empty root, got %q", got)
	}
	if got := loggingMap(nil); got != nil {
		t.Errorf("expected nil loggingMap(nil), got %v", got)
	}
	if got := errorLogOutputFromMap(map[string]any{"error_log_output": "invalid"}); got != "" {
		t.Errorf("expected empty string for invalid error_log_output, got %q", got)
	}

	// Legacy YAML with top-level error_log_output and nested logging.level.
	root := t.TempDir()
	cfgDir := filepath.Join(root, paths.ConfigDir)
	if err := fileutil.EnsureDir(cfgDir); err != nil {
		t.Fatalf("EnsureDir cfgDir: %v", err)
	}
	legacyPath := filepath.Join(cfgDir, paths.ZqkConfigFileName)
	if err := fileutil.WriteStandardFile(legacyPath, []byte("error_log_output: combined\nlogging:\n  level: debug\n")); err != nil {
		t.Fatalf("WriteStandardFile legacyPath: %v", err)
	}
	if got := GetErrorLogOutput(root); got != "combined" {
		t.Errorf("expected combined from legacy top-level key, got %q", got)
	}
	if got := GetLogLevel(root); got != "debug" {
		t.Errorf("expected debug from legacy logging.level, got %q", got)
	}

	// Corrupt YAML in legacy path falls through cleanly without error.
	badRoot := t.TempDir()
	badCfgDir := filepath.Join(badRoot, paths.ConfigDir)
	if err := fileutil.EnsureDir(badCfgDir); err != nil {
		t.Fatalf("EnsureDir badCfgDir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(badCfgDir, paths.ZqkConfigFileName), []byte(":::bad: [yaml\n")); err != nil {
		t.Fatalf("WriteStandardFile bad legacy: %v", err)
	}
	if got := GetErrorLogOutput(badRoot); got != "" {
		t.Errorf("expected empty error log output for corrupt YAML, got %q", got)
	}
	if got := GetLogLevel(badRoot); got != "" {
		t.Errorf("expected empty log level for corrupt YAML, got %q", got)
	}
}
