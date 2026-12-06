package config

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestConfigCoverage_ProjectLoggingHelpers(t *testing.T) {
	if got := GetErrorLogOutput(""); got != "" {
		t.Fatalf("GetErrorLogOutput(\"\") = %q, want empty", got)
	}
	if got := GetLogLevel(""); got != "" {
		t.Fatalf("GetLogLevel(\"\") = %q, want empty", got)
	}
	if got := loggingMap(nil); got != nil {
		t.Fatalf("loggingMap(nil) = %v, want nil", got)
	}
	if got := errorLogOutputFromMap(map[string]any{"error_log_output": "invalid"}); got != "" {
		t.Fatalf("errorLogOutputFromMap(invalid) = %q, want empty", got)
	}

	// Missing config directory
	emptyRoot := t.TempDir()
	if got := GetErrorLogOutput(emptyRoot); got != "" {
		t.Fatalf("GetErrorLogOutput(emptyRoot) = %q, want empty", got)
	}
	if got := GetLogLevel(emptyRoot); got != "" {
		t.Fatalf("GetLogLevel(emptyRoot) = %q, want empty", got)
	}

	// Malformed YAML config
	badRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(badRoot, paths.ConfigDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(badRoot, paths.ConfigDir, paths.ZqkConfigFileName), []byte(":::bad_yaml::: ["), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := GetErrorLogOutput(badRoot); got != "" {
		t.Fatalf("GetErrorLogOutput(badRoot) = %q, want empty", got)
	}
	if got := GetLogLevel(badRoot); got != "" {
		t.Fatalf("GetLogLevel(badRoot) = %q, want empty", got)
	}

	// Legacy top-level error_log_output
	legacyRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(legacyRoot, paths.ConfigDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(legacyRoot, paths.ConfigDir, paths.ZqkConfigFileName), []byte("error_log_output: combined\nlogging:\n  level: debug\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := GetErrorLogOutput(legacyRoot); got != "combined" {
		t.Fatalf("GetErrorLogOutput(legacyRoot) = %q, want combined", got)
	}
	if got := GetLogLevel(legacyRoot); got != "debug" {
		t.Fatalf("GetLogLevel(legacyRoot) = %q, want debug", got)
	}
}

func TestConfigCoverage_RetentionToleranceAndMaintenanceLoaders(t *testing.T) {
	// RetentionToleranceLoader: empty path, missing file, dir error, bad YAML
	emptyRT := &RetentionToleranceLoader{configPath: ""}
	if cfg, err := emptyRT.Load(); err != nil || cfg == nil {
		t.Fatalf("empty RetentionToleranceLoader.Load() = (%v, %v)", cfg, err)
	}
	missingRT := &RetentionToleranceLoader{configPath: filepath.Join(t.TempDir(), "missing.yaml")}
	if cfg, err := missingRT.Load(); err != nil || cfg == nil {
		t.Fatalf("missing RetentionToleranceLoader.Load() = (%v, %v)", cfg, err)
	}
	dirRT := &RetentionToleranceLoader{configPath: t.TempDir()}
	if _, err := dirRT.Load(); err == nil {
		t.Fatal("dir RetentionToleranceLoader.Load() expected error")
	}
	badRTFile := filepath.Join(t.TempDir(), "bad.yaml")
	if err := fileutil.WriteFile(badRTFile, []byte("kinds: [broken"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := (&RetentionToleranceLoader{configPath: badRTFile}).Load(); err == nil {
		t.Fatal("bad YAML RetentionToleranceLoader.Load() expected error")
	}

	// ParseToleranceFromMap edge cases
	if parsed, err := ParseToleranceFromMap(nil, "backlog_item"); err != nil || len(parsed.ProtectStatuses) == 0 {
		t.Fatalf("ParseToleranceFromMap(nil) = (%+v, %v)", parsed, err)
	}
	if _, err := ParseToleranceFromMap(map[string]any{"archive_after": "not-a-dur"}, "backlog_item"); err == nil {
		t.Fatal("expected archive_after parse error")
	}
	if _, err := ParseToleranceFromMap(map[string]any{"cleanup_after": "not-a-dur"}, "backlog_item"); err == nil {
		t.Fatal("expected cleanup_after parse error")
	}
	parsed, err := ParseToleranceFromMap(map[string]any{
		"archive_after":    "30d",
		"cleanup_after":    "90d",
		"max_count":        float64(250),
		"protect_statuses": []any{"in_progress", "blocked"},
	}, "backlog_item")
	if err != nil || parsed.MaxCount != 250 || len(parsed.ProtectStatuses) != 2 {
		t.Fatalf("ParseToleranceFromMap(valid) = (%+v, %v)", parsed, err)
	}

	// SchedulerMaintenanceLoader: empty path, missing file, dir error, bad YAML
	if _, err := (&SchedulerMaintenanceLoader{configPath: ""}).Load(); err == nil {
		t.Fatal("empty SchedulerMaintenanceLoader.Load() expected error")
	}
	if _, err := (&SchedulerMaintenanceLoader{configPath: filepath.Join(t.TempDir(), "missing.yaml")}).Load(); err == nil {
		t.Fatal("missing SchedulerMaintenanceLoader.Load() expected error")
	}
	if _, err := (&SchedulerMaintenanceLoader{configPath: t.TempDir()}).Load(); err == nil {
		t.Fatal("dir SchedulerMaintenanceLoader.Load() expected error")
	}
	badMaintFile := filepath.Join(t.TempDir(), "bad_maint.yaml")
	if err := fileutil.WriteFile(badMaintFile, []byte("required_jobs: [broken"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := (&SchedulerMaintenanceLoader{configPath: badMaintFile}).Load(); err == nil {
		t.Fatal("bad YAML SchedulerMaintenanceLoader.Load() expected error")
	}

	// SchedulerLogsLoader: empty path, dir error, bad YAML, GetMaxJobLogLines fallback
	if cfg, err := (&SchedulerLogsLoader{configPath: ""}).Load(); err != nil || cfg.JobLogs.MaxLines != defaultMaxJobLogLines {
		t.Fatalf("empty SchedulerLogsLoader.Load() = (%+v, %v)", cfg, err)
	}
	if _, err := (&SchedulerLogsLoader{configPath: t.TempDir()}).Load(); err == nil {
		t.Fatal("dir SchedulerLogsLoader.Load() expected error")
	}
	badLogsFile := filepath.Join(t.TempDir(), "bad_logs.yaml")
	if err := fileutil.WriteFile(badLogsFile, []byte("job_logs: [broken"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := (&SchedulerLogsLoader{configPath: badLogsFile}).Load(); err == nil {
		t.Fatal("bad YAML SchedulerLogsLoader.Load() expected error")
	}
	if got := GetMaxJobLogLines(t.TempDir()); got != defaultMaxJobLogLines {
		t.Fatalf("GetMaxJobLogLines(empty dir) = %d, want %d", got, defaultMaxJobLogLines)
	}
}

func TestConfigCoverage_RestoreAndWipeProjectEdgeCases(t *testing.T) {
	if err := RestoreConfig(""); err == nil {
		t.Fatal("RestoreConfig(\"\") expected error")
	}
	if err := RestoreConfig(filepath.Join(t.TempDir(), "nonexistent")); err == nil {
		t.Fatal("RestoreConfig(nonexistent) expected error")
	}
	notADir := filepath.Join(t.TempDir(), "file.txt")
	if err := fileutil.WriteFile(notADir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := RestoreConfig(notADir); err == nil {
		t.Fatal("RestoreConfig(file) expected error")
	}
	if err := CanWipeProject("", "proj"); err == nil {
		t.Fatal("CanWipeProject empty root expected error")
	}
	if err := CanWipeProject(t.TempDir(), "proj"); err == nil {
		t.Fatal("CanWipeProject missing guard expected error")
	}

	root := t.TempDir()
	if err := RestoreConfig(root); err != nil {
		t.Fatalf("RestoreConfig(root): %v", err)
	}
	// Default fail-closed denies wipe
	if err := WipeProject(root, "my-project"); err == nil {
		t.Fatal("WipeProject should fail closed by default")
	}
}
