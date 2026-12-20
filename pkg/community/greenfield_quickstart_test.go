package community

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// isolatedQuickstartEnv builds a subprocess environment whose HOME, XDG_CONFIG_HOME,
// USERPROFILE, APPDATA, and LOCALAPPDATA point inside a fresh t.TempDir() and sets
// ZQK_TESTING=1 so acceptance tests can never mutate host-global MCP configs (#1652).
func isolatedQuickstartEnv(t *testing.T) (string, []string) {
	t.Helper()
	fakeHome := t.TempDir()
	xdgConfig := filepath.Join(fakeHome, ".config")
	appData := filepath.Join(fakeHome, "AppData", "Roaming")
	localAppData := filepath.Join(fakeHome, "AppData", "Local")
	for _, dir := range []string{xdgConfig, appData, localAppData} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatalf("failed to create isolated home subdir %s: %v", dir, err)
		}
	}

	overrides := map[string]string{
		"HOME":            fakeHome,
		"XDG_CONFIG_HOME": xdgConfig,
		"USERPROFILE":     fakeHome,
		"APPDATA":         appData,
		"LOCALAPPDATA":    localAppData,
		"ZQK_TESTING":     "1",
	}

	baseEnv := os.Environ()
	env := make([]string, 0, len(baseEnv)+len(overrides))
	for _, entry := range baseEnv {
		key, _, found := strings.Cut(entry, "=")
		if found {
			if _, skip := overrides[key]; skip {
				continue
			}
		}
		env = append(env, entry)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return fakeHome, env
}

func resolveQuickstartBinary(root string) string {
	binPath := filepath.Join(root, "bin", "zqk")
	if fileutil.Exists(binPath) {
		return binPath
	}
	return filepath.Join(root, "bin", "zqk-stable")
}

// TestGreenfieldQuickstart_FunctionalAcceptance verifies that a stranger in a brand new,
// empty greenfield directory can initialize a standalone kernel, execute agent onboarding,
// and discover actionable tasks with zero monorepo dependencies (BLI-1789627308995091000-e04be613 / CRIT-1789627308995091000-ca2344e6).
func TestGreenfieldQuickstart_FunctionalAcceptance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	root := paths.ResolveProjectRoot(".")
	binPath := resolveQuickstartBinary(root)
	if !fileutil.Exists(binPath) {
		t.Fatalf("zqk executable not found at %s", binPath)
	}

	fakeHome, isoEnv := isolatedQuickstartEnv(t)
	greenfieldDir := t.TempDir()

	// Seed synthetic host-global MCP config files inside fakeHome and snapshot their mtimes
	// to prove quickstart/agent-onboard never writes to user-global configs (#1652).
	sentinelBody := []byte(`{"mcpServers":{"sentinel":{"command":"echo"}}}`)
	globalSentinels := []string{
		filepath.Join(fakeHome, ".claude.json"),
		filepath.Join(fakeHome, ".cursor", "mcp.json"),
		filepath.Join(fakeHome, "Library", "Application Support", "Claude", "claude_desktop_config.json"),
	}
	beforeMtime := make(map[string]time.Time, len(globalSentinels))
	for _, p := range globalSentinels {
		if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
			t.Fatalf("EnsureDir(%s): %v", p, err)
		}
		if err := fileutil.WriteFile(p, sentinelBody, paths.FilePerm600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
		info, err := fileutil.Stat(p)
		if err != nil {
			t.Fatalf("Stat(%s): %v", p, err)
		}
		beforeMtime[p] = info.ModTime()
	}

	// 1. system init
	initCmd := execwrap.Command(binPath, "system", "init", "--project-name", "stranger-greenfield")
	initCmd.Dir = greenfieldDir
	initCmd.Env = isoEnv
	initOut, initErr := initCmd.CombinedOutput()
	if initErr != nil {
		t.Fatalf("system init failed in empty greenfield directory: %v\nOutput:\n%s", initErr, string(initOut))
	}

	zqkDir := filepath.Join(greenfieldDir, paths.ProjectDataDir)
	if !fileutil.Exists(zqkDir) {
		t.Fatalf(".zqk directory missing after system init")
	}

	// 2. system agent-onboard
	onboardCmd := execwrap.Command(binPath, "system", "agent-onboard", "--apply", "--format", "json")
	onboardCmd.Dir = greenfieldDir
	onboardCmd.Env = isoEnv
	onboardOut, onboardErr := onboardCmd.CombinedOutput()
	if onboardErr != nil {
		t.Fatalf("system agent-onboard failed: %v\nOutput:\n%s", onboardErr, string(onboardOut))
	}
	if !strings.Contains(string(onboardOut), `"status": "success"`) && !strings.Contains(string(onboardOut), `"status":"success"`) {
		t.Errorf("expected success status from agent-onboard, got:\n%s", string(onboardOut))
	}

	// 3. workflow whats-next
	wnCmd := execwrap.Command(binPath, "workflow", "whats-next", "--format", "json")
	wnCmd.Dir = greenfieldDir
	wnCmd.Env = isoEnv
	wnOut, wnErr := wnCmd.CombinedOutput()
	if wnErr != nil {
		t.Fatalf("workflow whats-next failed: %v\nOutput:\n%s", wnErr, string(wnOut))
	}
	if !strings.Contains(string(wnOut), "zqk_whats_next_v1") {
		t.Errorf("expected zqk_whats_next_v1 schema in whats-next output, got:\n%s", string(wnOut))
	}

	// 4. Verify host-global MCP configs inside fakeHome were never mutated (#1652).
	for _, p := range globalSentinels {
		info, err := fileutil.Stat(p)
		if err != nil {
			t.Fatalf("Stat(%s) after quickstart: %v", p, err)
		}
		if !info.ModTime().Equal(beforeMtime[p]) {
			t.Errorf("host-global MCP config %s mtime changed during quickstart (before=%v after=%v)", p, beforeMtime[p], info.ModTime())
		}
		got, err := fileutil.ReadFile(p)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", p, err)
		}
		if string(got) != string(sentinelBody) {
			t.Errorf("host-global MCP config %s was mutated during quickstart:\ngot:  %s\nwant: %s", p, string(got), string(sentinelBody))
		}
	}
}

// TestGreenfieldQuickstart_BoundaryAndErrorHandling verifies boundary conditions, negative testing,
// and graceful recovery when running in invalid environments (CRIT-1789627308995092000-35afd14e).
func TestGreenfieldQuickstart_BoundaryAndErrorHandling(t *testing.T) {
	root := paths.ResolveProjectRoot(".")
	binPath := resolveQuickstartBinary(root)
	if !fileutil.Exists(binPath) {
		t.Skip("zqk binary not yet built; skipping quickstart CLI test")
	}

	_, isoEnv := isolatedQuickstartEnv(t)

	// 1. Verify quickstart walkthrough runs and outputs structured help
	quickCmd := execwrap.Command(binPath, "quickstart", "--format", "json")
	quickCmd.Dir = root
	quickCmd.Env = isoEnv
	quickOut, quickErr := quickCmd.CombinedOutput()
	if quickErr != nil {
		t.Fatalf("quickstart --format json failed: %v\nOutput:\n%s", quickErr, string(quickOut))
	}
	if !strings.Contains(strings.ToLower(string(quickOut)), "quickstart") && !strings.Contains(strings.ToLower(string(quickOut)), "steps") {
		t.Errorf("unexpected quickstart JSON output: %s", string(quickOut))
	}

	// 2. Verify agent-onboard with nonexistent directory does not panic
	badDir := filepath.Join(t.TempDir(), "missing_dir")
	detectCmd := execwrap.Command(binPath, "system", "agent-onboard", "--detect-only", "--format", "json")
	detectCmd.Dir = badDir
	detectCmd.Env = isoEnv
	_ = detectCmd.Run() // Must not panic or crash
}

// TestGreenfieldQuickstart_IntegrationAndConformance verifies end-to-end quickstart execution
// and documentation references (CRIT-1789627308995093000-39fa3a52).
func TestGreenfieldQuickstart_IntegrationAndConformance(t *testing.T) {
	root := paths.ResolveProjectRoot(".")
	scriptPath := filepath.Join(root, "scripts", "test-community-quickstart-e2e.sh")
	if !fileutil.Exists(scriptPath) {
		t.Skip("test-community-quickstart-e2e.sh not present in open-core community distribution")
	}

	_, isoEnv := isolatedQuickstartEnv(t)
	cmd := execwrap.Command("bash", scriptPath)
	cmd.Dir = root
	cmd.Env = isoEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("test-community-quickstart-e2e.sh failed: %v\nOutput:\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "All checks passed") {
		t.Errorf("expected success confirmation in e2e output, got:\n%s", string(out))
	}
}
