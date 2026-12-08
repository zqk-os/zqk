package config

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProjectLogging_LegacyAndEmptyRoot(t *testing.T) {
	if got := GetErrorLogOutput(""); got != "" {
		t.Fatalf("GetErrorLogOutput(\"\") = %q, want empty", got)
	}
	if got := GetLogLevel(""); got != "" {
		t.Fatalf("GetLogLevel(\"\") = %q, want empty", got)
	}

	// Legacy config/zqk.yaml with logging map.
	root1 := t.TempDir()
	cfgDir1 := filepath.Join(root1, "config")
	if err := fileutil.MkdirAll(cfgDir1, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir1, "zqk.yaml"), []byte("logging:\n  error_log_output: separate\n  level: debug\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write legacy yaml: %v", err)
	}
	if got := GetErrorLogOutput(root1); got != "separate" {
		t.Fatalf("GetErrorLogOutput(legacy nested) = %q, want separate", got)
	}
	if got := GetLogLevel(root1); got != "debug" {
		t.Fatalf("GetLogLevel(legacy nested) = %q, want debug", got)
	}

	// Legacy config/zqk.yaml with top-level error_log_output and invalid YAML fallback.
	root2 := t.TempDir()
	cfgDir2 := filepath.Join(root2, "config")
	if err := fileutil.MkdirAll(cfgDir2, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir2, "zqk.yaml"), []byte("error_log_output: combined\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write legacy top-level yaml: %v", err)
	}
	if got := GetErrorLogOutput(root2); got != "combined" {
		t.Fatalf("GetErrorLogOutput(legacy top-level) = %q, want combined", got)
	}

	// Invalid YAML returns empty safely.
	root3 := t.TempDir()
	cfgDir3 := filepath.Join(root3, "config")
	if err := fileutil.MkdirAll(cfgDir3, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir3, "zqk.yaml"), []byte(":::invalid:::["), paths.FilePerm644); err != nil {
		t.Fatalf("write invalid yaml: %v", err)
	}
	if got := GetErrorLogOutput(root3); got != "" {
		t.Fatalf("GetErrorLogOutput(invalid) = %q, want empty", got)
	}
	if got := GetLogLevel(root3); got != "" {
		t.Fatalf("GetLogLevel(invalid) = %q, want empty", got)
	}
}

func TestSchedulerMaintenanceLoader_EdgeCases(t *testing.T) {
	// Empty path returns error.
	if _, err := (&SchedulerMaintenanceLoader{}).Load(); err == nil {
		t.Fatal("expected error for empty configPath")
	}

	// Missing file returns not-found error.
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	if _, err := (&SchedulerMaintenanceLoader{configPath: missing}).Load(); err == nil {
		t.Fatal("expected error for missing file")
	}

	// Directory path returns read error.
	if _, err := (&SchedulerMaintenanceLoader{configPath: t.TempDir()}).Load(); err == nil {
		t.Fatal("expected error for directory path")
	}

	// Invalid YAML returns parse error.
	badFile := filepath.Join(t.TempDir(), "bad.yaml")
	if err := fileutil.WriteFile(badFile, []byte("required_jobs: [\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := (&SchedulerMaintenanceLoader{configPath: badFile}).Load(); err == nil {
		t.Fatal("expected parse error for invalid YAML")
	}

	// Valid YAML loads cleanly.
	goodFile := filepath.Join(t.TempDir(), "good.yaml")
	if err := fileutil.WriteFile(goodFile, []byte("jobs_paused_schedule_exempt_job_ids:\n  - JOB-1\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write good yaml: %v", err)
	}
	cfg, err := (&SchedulerMaintenanceLoader{configPath: goodFile}).Load()
	if err != nil || len(cfg.JobsPausedScheduleExemptJobIDs) != 1 || cfg.JobsPausedScheduleExemptJobIDs[0] != "JOB-1" {
		t.Fatalf("Load(good) = (%+v, %v)", cfg, err)
	}
}

func TestRetentionToleranceLoader_EdgeCases(t *testing.T) {
	// Empty path returns default without error or error depending on implementation; verify non-panic.
	dir := t.TempDir()
	badFile := filepath.Join(dir, "bad_ret.yaml")
	if err := fileutil.WriteFile(badFile, []byte("tolerances: [\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad ret: %v", err)
	}
	if _, err := (&RetentionToleranceLoader{configPath: badFile}).Load(); err == nil {
		t.Fatal("expected parse error for invalid retention tolerance YAML")
	}
	if _, err := (&RetentionToleranceLoader{configPath: dir}).Load(); err == nil {
		t.Fatal("expected read error for directory retention tolerance path")
	}
}

func TestLoadForRootAndRestoreConfig_EdgeCases(t *testing.T) {
	// Empty root returns empty ZqkConfig.
	if cfg := LoadForRoot(""); cfg == nil {
		t.Fatal("expected non-nil ZqkConfig for empty root")
	}

	// Root-level zqk.yaml + zqk-{env}.yaml + zqk-local.yaml fallback loading.
	root := t.TempDir()
	t.Setenv("ZQK_ENV", "staging")
	if err := fileutil.WriteFile(filepath.Join(root, "zqk.yaml"), []byte("logging:\n  level: info\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write root zqk.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "zqk-staging.yaml"), []byte("logging:\n  level: warn\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write root zqk-staging.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "zqk-local.yaml"), []byte("logging:\n  level: debug\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write root zqk-local.yaml: %v", err)
	}
	if cfg := LoadForRoot(root); cfg == nil || cfg.Logging.Level == nil || *cfg.Logging.Level != "debug" {
		t.Fatalf("LoadForRoot override chain failed: %+v", cfg)
	}

	// RestoreConfig error paths.
	if err := RestoreConfig(""); err == nil {
		t.Fatal("expected error for empty root")
	}
	if err := RestoreConfig(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Fatal("expected error for missing root")
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(notDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write notDir: %v", err)
	}
	if err := RestoreConfig(notDir); err == nil {
		t.Fatal("expected error for file-as-root")
	}

	// CanWipeProject error paths.
	if err := CanWipeProject("", "proj"); err == nil {
		t.Fatal("expected error for empty root in CanWipeProject")
	}
	if err := CanWipeProject(t.TempDir(), ""); err == nil {
		t.Fatal("expected error for empty projectName in CanWipeProject")
	}
	if err := CanWipeProject(t.TempDir(), "proj"); err == nil {
		t.Fatal("expected error for missing wipe_guard.yaml")
	}

	// RestoreConfig + WipeProject (blocked by default, then allowed with approval block).
	wipeRoot := t.TempDir()
	if err := RestoreConfig(wipeRoot); err != nil {
		t.Fatalf("RestoreConfig: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(wipeRoot, "README.md"), []byte("hi"), paths.FilePerm644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	if err := WipeProject(wipeRoot, "proj"); err == nil {
		t.Fatal("expected WipeProject to be blocked when guarded")
	}
	guardPath := filepath.Join(wipeRoot, paths.ProjectDataDir, "wipe_guard.yaml")
	if err := fileutil.WriteFile(guardPath, []byte("project:\n  name: proj\n  is_unguarded: true\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write unapproved guard: %v", err)
	}
	if err := CanWipeProject(wipeRoot, "proj"); err == nil {
		t.Fatal("expected CanWipeProject to reject unguarded without approval block")
	}
	if err := fileutil.WriteFile(guardPath, []byte("project:\n  name: proj\n  is_unguarded: true\napproval_block:\n  approved_by: operator\n  approved_at: 2026-12-06T00:00:00Z\n  reason: test\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write open guard: %v", err)
	}
	if err := WipeProject(wipeRoot, "proj"); err != nil {
		t.Fatalf("WipeProject(approved) failed: %v", err)
	}
	if fileutil.Exists(filepath.Join(wipeRoot, "README.md")) {
		t.Fatal("expected README.md to be removed by WipeProject")
	}
	if !fileutil.Exists(guardPath) {
		t.Fatal("expected .zqk/wipe_guard.yaml to be preserved")
	}

	// GetMaxJobLogLines fallback on missing config and loadConfig in empty temp cwd.
	if lines := GetMaxJobLogLines(t.TempDir()); lines <= 0 {
		t.Fatalf("expected positive default max job log lines, got %d", lines)
	}
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	if cfg := loadConfig(); cfg == nil {
		t.Fatal("expected non-nil config from loadConfig()")
	}
}
