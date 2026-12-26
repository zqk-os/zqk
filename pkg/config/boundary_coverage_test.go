package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSystemProfileExplicitFullFallback(t *testing.T) {
	t.Parallel()
	full := "full"
	custom := "enterprise"
	cfgFull := &ZqkConfig{}
	cfgFull.System.Profile = &full
	if got := cfgFull.SystemProfile(); got != SystemProfileFull {
		t.Fatalf("SystemProfile(full) = %q, want %q", got, SystemProfileFull)
	}
	cfgCustom := &ZqkConfig{}
	cfgCustom.System.Profile = &custom
	if got := cfgCustom.SystemProfile(); got != SystemProfileFull {
		t.Fatalf("SystemProfile(custom) = %q, want %q", got, SystemProfileFull)
	}
}

func TestLegacyProjectLoggingFallbacks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfgDir := filepath.Join(root, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	baseYAML := "logging:\n  error_log_output: separate\n  level: debug\n"
	localYAML := "logging:\n  error_log_output: unsupported\n  level: \"\"\n"
	if err := fileutil.WriteFile(filepath.Join(cfgDir, paths.ZqkConfigFileName), []byte(baseYAML), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir, paths.ZqkLocalConfigFileName), []byte(localYAML), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	if got := GetErrorLogOutput(root); got != "separate" {
		t.Fatalf("GetErrorLogOutput fallback = %q, want separate", got)
	}
	if got := GetLogLevel(root); got != "debug" {
		t.Fatalf("GetLogLevel fallback = %q, want debug", got)
	}
}

func TestRestoreConfigBoundaryFailures(t *testing.T) {
	t.Parallel()

	t.Run("non-dir parent triggers stat error", func(t *testing.T) {
		tmp := t.TempDir()
		blocker := filepath.Join(tmp, "file-blocker")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		err := RestoreConfig(filepath.Join(blocker, "child"))
		if err == nil || !strings.Contains(err.Error(), "cannot stat project root") {
			t.Fatalf("expected stat error, got: %v", err)
		}
	})

	t.Run("data dir blocked by file", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("x"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		err := RestoreConfig(root)
		if err == nil || !strings.Contains(err.Error(), "create data dir") {
			t.Fatalf("expected create data dir error, got: %v", err)
		}
	})

	t.Run("config file path is directory", func(t *testing.T) {
		root := t.TempDir()
		cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
		if err := fileutil.MkdirAll(cfgPath, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		err := RestoreConfig(root)
		if err == nil || !strings.Contains(err.Error(), "write config") {
			t.Fatalf("expected write config error, got: %v", err)
		}
	})

	t.Run("wipe guard path is directory", func(t *testing.T) {
		root := t.TempDir()
		guardPath := filepath.Join(root, paths.ProjectDataDir, "wipe_guard.yaml")
		if err := fileutil.MkdirAll(guardPath, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		err := RestoreConfig(root)
		if err == nil || !strings.Contains(err.Error(), "write wipe_guard") {
			t.Fatalf("expected write wipe_guard error, got: %v", err)
		}
	})
}

func TestRetentionAndSchedulerLogsBoundaries(t *testing.T) {
	t.Parallel()

	cfg := &RetentionToleranceConfig{
		Default: KindTolerance{ArchiveAfter: "not-a-duration"},
	}
	if _, err := cfg.GetToleranceForKind("goal"); err == nil {
		t.Fatal("expected invalid archive_after error")
	}

	missingPath := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	retLoader := &RetentionToleranceLoader{configPath: missingPath}
	retCfg, err := retLoader.Load()
	if err != nil || retCfg == nil {
		t.Fatalf("expected default retention config for missing file, got cfg=%v err=%v", retCfg, err)
	}

	if got := mapString(nil, "archive_after"); got != "" {
		t.Fatalf("mapString(nil) = %q, want empty", got)
	}

	dirAsConfig := t.TempDir()
	logLoaderDir := &SchedulerLogsLoader{configPath: dirAsConfig}
	if _, err := logLoaderDir.Load(); err == nil {
		t.Fatal("expected read error when scheduler logs config path is a directory")
	}

	zeroFile := filepath.Join(t.TempDir(), "scheduler_logs.yaml")
	if err := fileutil.WriteFile(zeroFile, []byte("job_logs:\n  max_lines: 0\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	logLoaderZero := &SchedulerLogsLoader{configPath: zeroFile}
	loadedLogs, err := logLoaderZero.Load()
	if err != nil {
		t.Fatalf("unexpected error loading zero max_lines: %v", err)
	}
	if loadedLogs.JobLogs.MaxLines != defaultMaxJobLogLines {
		t.Fatalf("MaxLines = %d, want %d", loadedLogs.JobLogs.MaxLines, defaultMaxJobLogLines)
	}
}

func isolateUserConfigToTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(envZQKConfigDir, dir)
	t.Setenv(envXDGConfigHome, "")
	t.Setenv("HOME", dir)
	return dir
}

func TestUserConfigMissingHomeAndReadErrors(t *testing.T) {
	t.Run("missing home and config env vars", func(t *testing.T) {
		t.Setenv(envZQKConfigDir, "")
		t.Setenv(envXDGConfigHome, "")
		t.Setenv("HOME", "")
		if _, err := UserConfigPath(); err == nil {
			t.Fatal("expected error from UserConfigPath with empty HOME")
		}
		if err := SaveUserConfig(&UserConfig{}); err == nil {
			t.Fatal("expected SaveUserConfig error with empty HOME")
		}
	})

	t.Run("load returns error when config path is directory", func(t *testing.T) {
		dir := isolateUserConfigToTempDir(t)
		if err := fileutil.MkdirAll(filepath.Join(dir, userConfigFile), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadUserConfig(); err == nil {
			t.Fatal("expected LoadUserConfig error when config.yaml is a directory")
		}
	})

	t.Run("load whitespace-only config returns empty struct", func(t *testing.T) {
		dir := isolateUserConfigToTempDir(t)
		if err := fileutil.WriteFile(filepath.Join(dir, userConfigFile), []byte("   \n\t\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadUserConfig()
		if err != nil || cfg == nil {
			t.Fatalf("LoadUserConfig whitespace = (%v, %v), want empty non-nil cfg", cfg, err)
		}
	})
}

func TestSaveUserConfigBoundaryPaths(t *testing.T) {
	t.Run("mkdir fails when ZQK_CONFIG_DIR is a regular file", func(t *testing.T) {
		tmp := t.TempDir()
		blocker := filepath.Join(tmp, "not-a-dir")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(envZQKConfigDir, blocker)
		t.Setenv(envXDGConfigHome, "")
		t.Setenv("HOME", tmp)
		if err := SaveUserConfig(&UserConfig{}); err == nil {
			t.Fatal("expected SaveUserConfig error when config dir is a file")
		}
	})

	t.Run("existing malformed yaml returns parse error", func(t *testing.T) {
		target := WithIsolatedUserConfigDir(t)
		if err := fileutil.MkdirAll(filepath.Dir(target), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(target, []byte(":::[broken"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := SaveUserConfig(&UserConfig{}); err == nil {
			t.Fatal("expected SaveUserConfig error on malformed existing yaml")
		}
	})

	t.Run("existing null yaml initializes map cleanly", func(t *testing.T) {
		target := WithIsolatedUserConfigDir(t)
		if err := fileutil.MkdirAll(filepath.Dir(target), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(target, []byte("null\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		enabled := true
		if err := SaveUserConfig(&UserConfig{Init: UserInitConfig{NoStarter: &enabled}}); err != nil {
			t.Fatalf("SaveUserConfig on null yaml failed: %v", err)
		}
		loaded, err := LoadUserConfig()
		if err != nil || !loaded.EffectiveNoStarter() {
			t.Fatalf("expected EffectiveNoStarter=true after save, got cfg=%+v err=%v", loaded, err)
		}
	})
}
