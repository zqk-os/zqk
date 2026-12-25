package config

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLLMAccessorsAndRootLoadingFallbacks(t *testing.T) {
	orig := globalConfig
	t.Cleanup(func() { globalConfig = orig })

	timeout := "15s"
	secProv := "anthropic"
	secURL := "https://example.invalid"
	secModel := "claude-test"
	cfg := &ZqkConfig{}
	cfg.LLM.Timeout = &timeout
	cfg.LLM.SecondaryProvider = &secProv
	cfg.LLM.SecondaryBaseURL = &secURL
	cfg.LLM.SecondaryChatModel = &secModel
	globalConfig = cfg

	if got := LLMTimeout().Safe(); got != timeout {
		t.Fatalf("LLMTimeout = %q, want %q", got, timeout)
	}
	if got := LLMSecondaryProvider().Safe(); got != secProv {
		t.Fatalf("LLMSecondaryProvider = %q, want %q", got, secProv)
	}
	if got := LLMSecondaryBaseURL().Safe(); got != secURL {
		t.Fatalf("LLMSecondaryBaseURL = %q, want %q", got, secURL)
	}
	if got := LLMSecondaryChatModel().Safe(); got != secModel {
		t.Fatalf("LLMSecondaryChatModel = %q, want %q", got, secModel)
	}

	if emptyCfg := LoadForRoot(""); emptyCfg == nil {
		t.Fatal("LoadForRoot(\"\") returned nil")
	}

	root := filepath.Join(t.TempDir(), "proj")
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ConfigDir), 0o755); err != nil {
		t.Fatal(err)
	}
	yamlBody := "system:\n  profile: lite\nfeatures:\n  zgrep: false\n  refactor: true\n  metrics: false\n  process_graph: true\nlogging:\n  error_log_output: separate\n  level: debug\n"
	if err := fileutil.WriteFile(filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName), []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsLiteProfileForRoot(root) {
		t.Fatal("expected IsLiteProfileForRoot to be true")
	}
	caps := CapabilitiesForRoot(root)
	if caps.Profile != SystemProfileLite || caps.Zgrep || !caps.Refactor || caps.Metrics || !caps.ProcessGraph {
		t.Fatalf("unexpected CapabilitiesForRoot: %+v", caps)
	}
	if GetErrorLogOutput("") != "" || GetLogLevel("") != "" {
		t.Fatal("empty root logging getters should return empty")
	}
	if got := GetErrorLogOutput(root); got != "separate" {
		t.Fatalf("GetErrorLogOutput = %q, want separate", got)
	}
	if got := GetLogLevel(root); got != "debug" {
		t.Fatalf("GetLogLevel = %q, want debug", got)
	}

	var nilCfg *ZqkConfig
	if nilCfg.SystemProfile() != SystemProfileFull {
		t.Fatalf("nil SystemProfile = %q", nilCfg.SystemProfile())
	}
	if nc := nilCfg.Capabilities(); nc.Profile != SystemProfileFull || !nc.ProcessGraph {
		t.Fatalf("nil Capabilities = %+v", nc)
	}
}

func TestProfileLoader_InheritanceErrorsAndMapMerge(t *testing.T) {
	dir := t.TempDir()
	loader := NewProfileLoader(dir)

	writeProf := func(name, body string) {
		t.Helper()
		if err := fileutil.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeProf("base-one.yaml", "kind: profile\ntype: agent\nmetadata:\n  name: base-one\nspec:\n  nested:\n    a: 1\n    keep: true\n  flat: base\n")
	writeProf("child_one.yaml", "kind: profile\ntype: agent\nmetadata:\n  name: child_one\n  extends: base_one\nspec:\n  nested:\n    a: 2\n  extra:\n    x: y\n")
	writeProf("bad-kind.yaml", "kind: other\ntype: agent\n")
	writeProf("bad-yaml.yaml", "kind: [unclosed\n")
	writeProf("mismatch.yaml", "kind: profile\ntype: tool\nmetadata:\n  extends: base-one\n")
	writeProf("cyc-a.yaml", "kind: profile\ntype: agent\nmetadata:\n  extends: cyc-b\n")
	writeProf("cyc-b.yaml", "kind: profile\ntype: agent\nmetadata:\n  extends: cyc-a\n")

	prof, err := loader.LoadProfileWithInheritance("child_one")
	if err != nil {
		t.Fatalf("LoadProfileWithInheritance(child_one): %v", err)
	}
	nested, _ := prof.ResolvedSpec["nested"].(map[string]any)
	if nested["a"] != 2 || nested["keep"] != true || prof.ResolvedSpec["flat"] != "base" {
		t.Fatalf("unexpected merged ResolvedSpec: %+v", prof.ResolvedSpec)
	}

	for _, bad := range []string{"../escape", " leading", "missing", "bad-kind", "bad-yaml", "mismatch", "cyc-a"} {
		if _, err := loader.LoadProfileWithInheritance(bad); err == nil {
			t.Fatalf("LoadProfileWithInheritance(%q) expected error", bad)
		}
	}
	if _, err := loader.loadProfileWithInheritanceRecursive("../bad", map[string]bool{}); err == nil {
		t.Fatal("expected error for unsafe profile name in recursive loader")
	}
	loader.ClearCache()
}

func TestProperty_OrDefaultAndRequiredBoundaries(t *testing.T) {
	t.Setenv("ZQK_SYSTEM_BOOL_FLAG", "true")
	if !(Property[bool]{Name: "System.BoolFlag"}).OrDefault(false) {
		t.Fatal("expected bool true env override")
	}
	t.Setenv("ZQK_SYSTEM_BOOL_FLAG", "0")
	if (Property[bool]{Name: "System.BoolFlag"}).OrDefault(true) {
		t.Fatal("expected bool false env override")
	}
	t.Setenv("ZQK_SYSTEM_INT_VAL", "42")
	if got := (Property[int]{Name: "System.IntVal"}).OrDefault(7); got != 42 {
		t.Fatalf("int OrDefault = %d, want 42", got)
	}
	t.Setenv("ZQK_SYSTEM_FLOAT_VAL", "3.5")
	if got := (Property[float64]{Name: "System.FloatVal"}).OrDefault(1.0); got != 3.5 {
		t.Fatalf("float OrDefault = %v, want 3.5", got)
	}
	t.Setenv("ZQK_SYSTEM_FLOAT_VAL", "NaN")
	if got := (Property[float64]{Name: "System.FloatVal"}).OrDefault(1.5); got != 1.5 {
		t.Fatalf("float NaN fallback = %v, want 1.5", got)
	}
	t.Setenv("ZQK_SHORT_KEY", "alias-hit")
	if got := (Property[string]{Name: "Section.ShortKey"}).OrDefault("def"); got != "alias-hit" {
		t.Fatalf("section-stripped alias = %q, want alias-hit", got)
	}

	t.Setenv("ZQK_REQ_STR", "from-env")
	if got := (Property[string]{Name: "ReqStr"}).Required(); got != "from-env" {
		t.Fatalf("Required env = %q, want from-env", got)
	}
	val := 99
	if got := (Property[int]{Name: "ReqInt", Value: &val}).Required(); got != 99 {
		t.Fatalf("Required ptr = %d, want 99", got)
	}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected Required() to panic when missing")
			}
		}()
		got := (Property[int]{Name: "MissingReq"}).Required()
		t.Fatalf("expected Required() to panic, got %d", got)
	}()
}

func TestRestoreAndWipeProjectBoundaries(t *testing.T) {
	if err := RestoreConfig(""); err == nil {
		t.Fatal("RestoreConfig(\"\") expected error")
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if err := RestoreConfig(missing); err == nil {
		t.Fatal("RestoreConfig(missing) expected error")
	}
	regFile := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreConfig(regFile); err == nil {
		t.Fatal("RestoreConfig(regular file) expected error")
	}

	root := filepath.Join(t.TempDir(), "proj")
	if err := fileutil.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RestoreConfig(root); err != nil {
		t.Fatalf("RestoreConfig: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "ephemeral.txt"), []byte("bye"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fail-closed by default.
	if err := WipeProject(root, "my-project"); !errors.Is(err, ErrWipeNotApproved) {
		t.Fatalf("WipeProject fail-closed err = %v", err)
	}

	guardPath := filepath.Join(root, paths.ProjectDataDir, "wipe_guard.yaml")
	approved := "project:\n  name: my-project\n  is_unguarded: true\napproval_block:\n  approved_by: tester\n  approved_at: 2026-01-01\n  reason: cleanup\n"
	if err := fileutil.WriteFile(guardPath, []byte(approved), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WipeProject(root, "wrong-name"); !errors.Is(err, ErrWipeNotApproved) {
		t.Fatalf("WipeProject wrong name err = %v", err)
	}
	if err := WipeProject(root, "my-project"); err != nil {
		t.Fatalf("WipeProject approved: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(root, "ephemeral.txt")); !fileutil.IsNotExist(err) {
		t.Fatal("expected ephemeral.txt to be wiped")
	}
	if _, err := fileutil.Stat(filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)); err != nil {
		t.Fatalf("expected config/ to be preserved: %v", err)
	}
}

func TestRetentionToleranceAndSchedulerLogsLoaders(t *testing.T) {
	if p, err := ParseToleranceFromMap(nil, "k"); err != nil || len(p.ProtectStatuses) == 0 {
		t.Fatalf("ParseToleranceFromMap(nil) = (%+v, %v)", p, err)
	}
	p, err := ParseToleranceFromMap(map[string]any{
		"archive_after":    "24h",
		"cleanup_after":    "7d",
		"max_count":        float64(15),
		"protect_statuses": []any{"in_progress", "blocked"},
	}, "bli")
	if err != nil || !p.ArchiveEnabled || !p.CleanupEnabled || p.MaxCount != 15 || len(p.ProtectStatuses) != 2 {
		t.Fatalf("ParseToleranceFromMap valid = (%+v, %v)", p, err)
	}
	if _, err := ParseToleranceFromMap(map[string]any{"archive_after": "bad"}, "bli"); err == nil {
		t.Fatal("expected invalid archive_after error")
	}
	if _, err := ParseToleranceFromMap(map[string]any{"cleanup_after": "bad"}, "bli"); err == nil {
		t.Fatal("expected invalid cleanup_after error")
	}

	cfg := RetentionToleranceConfig{
		Default: KindTolerance{ArchiveAfter: "24h", CleanupAfter: "48h", MaxCount: 10},
		Kinds: map[string]KindTolerance{
			"goal": {ArchiveAfter: "72h", CleanupAfter: "96h", MaxCount: 25, ProtectStatuses: []string{"active"}},
			"bad":  {CleanupAfter: "invalid"},
		},
	}
	if got, err := cfg.GetToleranceForKind("goal"); err != nil || got.MaxCount != 25 || got.ProtectStatuses[0] != "active" {
		t.Fatalf("GetToleranceForKind(goal) = (%+v, %v)", got, err)
	}
	if _, err := cfg.GetToleranceForKind("bad"); err == nil {
		t.Fatal("expected GetToleranceForKind(bad) error")
	}

	emptyRetLoader := &RetentionToleranceLoader{}
	if rc, err := emptyRetLoader.Load(); err != nil || rc == nil {
		t.Fatalf("empty RetentionToleranceLoader = (%v, %v)", rc, err)
	}
	badRetPath := filepath.Join(t.TempDir(), "ret.yaml")
	if err := fileutil.WriteFile(badRetPath, []byte("kinds: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&RetentionToleranceLoader{configPath: badRetPath}).Load(); err == nil {
		t.Fatal("expected malformed retention YAML error")
	}

	var nilSched *SchedulerLogsLoader
	if sc, err := nilSched.Load(); err != nil || sc.JobLogs.MaxLines != defaultMaxJobLogLines {
		t.Fatalf("nil SchedulerLogsLoader = (%+v, %v)", sc, err)
	}
	if sc, err := (&SchedulerLogsLoader{}).Load(); err != nil || sc.JobLogs.MaxLines != defaultMaxJobLogLines {
		t.Fatalf("empty SchedulerLogsLoader = (%+v, %v)", sc, err)
	}
	schedRoot := filepath.Join(t.TempDir(), "sched")
	schedCfgPath := filepath.Join(schedRoot, paths.ProcessInternalConfigsDir, "scheduler_logs_config.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(schedCfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(schedCfgPath, []byte("job_logs:\n  max_lines: 123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := GetMaxJobLogLines(schedRoot); got != 123 {
		t.Fatalf("GetMaxJobLogLines = %d, want 123", got)
	}
	if err := fileutil.WriteFile(schedCfgPath, []byte("job_logs: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := GetMaxJobLogLines(schedRoot); got != defaultMaxJobLogLines {
		t.Fatalf("GetMaxJobLogLines(malformed) = %d, want %d", got, defaultMaxJobLogLines)
	}
}

func TestUserConfig_PathsLoadSaveAndGuards(t *testing.T) {
	var nilUser *UserConfig
	if nilUser.EffectiveNoStarter() {
		t.Fatal("nil UserConfig.EffectiveNoStarter should be false")
	}
	trueVal := true
	if !(&UserConfig{NoStarter: &trueVal}).EffectiveNoStarter() {
		t.Fatal("top-level NoStarter=true should yield EffectiveNoStarter()=true")
	}

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv(envXDGConfigHome, "")
	t.Setenv(envZQKConfigDir, "")
	homePath, err := UserConfigPath()
	if err != nil || !strings.HasSuffix(homePath, filepath.Join(".config", userConfigDirName, userConfigFile)) {
		t.Fatalf("UserConfigPath(HOME) = (%q, %v)", homePath, err)
	}

	xdgDir := filepath.Join(tmpHome, "xdg")
	t.Setenv(envXDGConfigHome, xdgDir)
	xdgPath, err := UserConfigPath()
	if err != nil || xdgPath != filepath.Join(xdgDir, userConfigDirName, userConfigFile) {
		t.Fatalf("UserConfigPath(XDG) = (%q, %v)", xdgPath, err)
	}

	if err := SaveUserConfig(nil); err == nil {
		t.Fatal("SaveUserConfig(nil) expected error")
	}

	// Host write guard blocks paths outside os.TempDir() in test processes.
	t.Setenv(envZQKConfigDir, "/etc/zqk-forbidden-test-dir")
	if err := SaveUserConfig(&UserConfig{NoStarter: &trueVal}); err == nil {
		t.Fatal("expected GuardHostUserConfigWrite to block /etc path")
	}

	cfgFile := WithIsolatedUserConfigDir(t)
	if err := fileutil.MkdirAll(filepath.Dir(cfgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cfgFile, []byte("custom_key: preserve\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveUserConfig(&UserConfig{NoStarter: &trueVal}); err != nil {
		t.Fatalf("SaveUserConfig isolated: %v", err)
	}
	if !UserInitNoStarterEnabled() {
		t.Fatal("expected UserInitNoStarterEnabled() to be true")
	}
	raw, err := fileutil.ReadFile(cfgFile)
	if err != nil || !strings.Contains(string(raw), "custom_key: preserve") {
		t.Fatalf("expected SaveUserConfig to preserve custom_key, got %q (%v)", string(raw), err)
	}
	if err := fileutil.WriteFile(cfgFile, []byte("init: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadUserConfig(); err == nil {
		t.Fatal("expected malformed user config error")
	}
	if UserInitNoStarterEnabled() {
		t.Fatal("UserInitNoStarterEnabled should return false on parse error")
	}
}
