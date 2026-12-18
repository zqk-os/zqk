package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInitLite_ZeroBloatFootprintAndQuickstart(t *testing.T) {
	isolateSystemTestHostEnv(t)
	root := t.TempDir()
	// Seed a tiny source file so trigram index build exercises indexing.
	srcFile := filepath.Join(root, "app.ts")
	if err := fileutil.WriteFile(srcFile, []byte("export class PilotEngine { run() {} }\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing sample source file: %v", err)
	}

	t.Setenv(zqkenv.TestRoot().Name(), root)
	zqkenv.ApplyIsolatedStorageEnv(t.Setenv)
	cmd := NewInitCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--lite"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk init --lite failed: %v", err)
	}

	// Verify minimal .zqk/{cache,logs,state,metrics} directories exist.
	for _, rel := range []string{
		filepath.Join(paths.ProjectDataDir, paths.CacheDir),
		filepath.Join(paths.ProjectDataDir, paths.LogsDir),
		filepath.Join(paths.ProjectDataDir, paths.StateDir),
		filepath.Join(paths.ProjectDataDir, paths.MetricsDir),
	} {
		full := filepath.Join(root, rel)
		if !fileutil.Exists(full) {
			t.Errorf("expected lite directory %s to exist", full)
		}
	}

	// Verify lite profile config/zqk.yaml is written and resolves zgrep/refactor/metrics without process graph.
	cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	if !fileutil.Exists(cfgPath) {
		t.Fatalf("expected lite config %s to exist", cfgPath)
	}
	if !config.IsLiteProfileForRoot(root) {
		t.Errorf("expected config.IsLiteProfileForRoot(%q) to be true", root)
	}
	caps := config.CapabilitiesForRoot(root)
	if caps.Profile != config.SystemProfileLite || !caps.Zgrep || !caps.Refactor || !caps.Metrics || caps.ProcessGraph {
		t.Errorf("unexpected lite capabilities: %+v", caps)
	}

	// Verify zero-bloat guarantee: .zqk/process MUST NOT be seeded.
	processDir := filepath.Join(root, paths.ProcessDir)
	if fileutil.Exists(processDir) {
		t.Errorf("expected zero-bloat lite init NOT to create %s", processDir)
	}

	// Verify quickstart output mentions ROI scorecard and expand-to-kernel bridge.
	out := buf.String()
	if !strings.Contains(out, "Initialized ZQK Lite (zgrep-first) workspace") {
		t.Errorf("expected lite init output to contain header, got:\n%s", out)
	}
	for _, want := range []string{
		"Initialized ZQK Lite (zgrep-first) workspace",
		"Wrote lite profile config",
		"zqk grep --ast --kind struct",
		"zqk grep --roi",
		"zqk init --merge",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected lite init output to contain %q, got:\n%s", want, out)
		}
	}

	// Non-destructive re-run preserves existing config/zqk.yaml without --force.
	customCfg := []byte("system:\n  profile: \"lite\"\nfeatures:\n  refactor: false\n")
	if err := fileutil.WriteFile(cfgPath, customCfg, paths.FilePerm644); err != nil {
		t.Fatalf("failed writing custom config: %v", err)
	}
	cmdKeep := NewInitCmd()
	var bufKeep bytes.Buffer
	cmdKeep.SetOut(&bufKeep)
	cmdKeep.SetErr(&bufKeep)
	cmdKeep.SetArgs([]string{"--lite"})
	if err := cmdKeep.Execute(); err != nil {
		t.Fatalf("second zqk init --lite failed: %v", err)
	}
	gotKeep, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed reading config after second lite init: %v", err)
	}
	if string(gotKeep) != string(customCfg) {
		t.Errorf("expected existing config/zqk.yaml to be preserved without --force, got:\n%s", string(gotKeep))
	}
	if !strings.Contains(bufKeep.String(), "Kept existing config") {
		t.Errorf("expected kept-existing config message, got:\n%s", bufKeep.String())
	}

	// With --force, config/zqk.yaml is restored to default lite profile.
	cmdForce := NewInitCmd()
	var bufForce bytes.Buffer
	cmdForce.SetOut(&bufForce)
	cmdForce.SetErr(&bufForce)
	cmdForce.SetArgs([]string{"--lite", "--force"})
	if err := cmdForce.Execute(); err != nil {
		t.Fatalf("forced zqk init --lite failed: %v", err)
	}
	if !config.CapabilitiesForRoot(root).Refactor {
		t.Errorf("expected --force to restore default lite refactor=true capability")
	}
}

func TestInitLite_WithMCPFlag(t *testing.T) {
	isolateSystemTestHostEnv(t)
	root := t.TempDir()
	srcFile := filepath.Join(root, "service.py")
	if err := fileutil.WriteFile(srcFile, []byte("class BillingService:\n    def charge(self): pass\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing sample python file: %v", err)
	}

	t.Setenv(zqkenv.TestRoot().Name(), root)
	zqkenv.ApplyIsolatedStorageEnv(t.Setenv)
	cmd := NewInitCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--lite", "--with-mcp"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk init --lite --with-mcp failed: %v", err)
	}
	if fileutil.Exists(filepath.Join(root, paths.ProcessDir)) {
		t.Errorf("expected --lite --with-mcp NOT to seed %s", paths.ProcessDir)
	}
	if !strings.Contains(buf.String(), "Multi-host MCP server configuration wired") {
		t.Errorf("expected MCP wiring confirmation in output, got:\n%s", buf.String())
	}
}

func TestInitLite_WithHooksFlag(t *testing.T) {
	isolateSystemTestHostEnv(t)
	root := t.TempDir()
	srcFile := filepath.Join(root, "worker.rs")
	if err := fileutil.WriteFile(srcFile, []byte("pub struct Worker;\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing sample rust file: %v", err)
	}

	t.Setenv(zqkenv.TestRoot().Name(), root)
	zqkenv.ApplyIsolatedStorageEnv(t.Setenv)
	cmd := NewInitCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--lite", "--with-hooks"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk init --lite --with-hooks failed: %v", err)
	}
	if fileutil.Exists(filepath.Join(root, paths.ProcessDir)) {
		t.Errorf("expected --lite --with-hooks NOT to seed %s", paths.ProcessDir)
	}

	hooksPath := filepath.Join(root, ".agents", "hooks.json")
	data, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", hooksPath, err)
	}
	for _, want := range []string{"zgrep-compliance-enforcer", "run_command", "agent hook pre-command"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("expected hooks.json to contain %q, got:\n%s", want, string(data))
		}
	}

	// Non-destructive default: custom hook content is preserved without --force.
	custom := []byte(`{"custom": true}`)
	if err := fileutil.WriteFile(hooksPath, custom, paths.FilePerm644); err != nil {
		t.Fatalf("failed writing custom hooks.json: %v", err)
	}
	cmd2 := NewInitCmd()
	var buf2 bytes.Buffer
	cmd2.SetOut(&buf2)
	cmd2.SetErr(&buf2)
	cmd2.SetArgs([]string{"--lite", "--with-hooks"})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("second zqk init --lite --with-hooks failed: %v", err)
	}
	got, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("failed reading hooks.json: %v", err)
	}
	if string(got) != string(custom) {
		t.Errorf("expected existing hooks.json to be preserved without --force, got:\n%s", string(got))
	}
	if !strings.Contains(buf2.String(), "Kept existing hook file") {
		t.Errorf("expected kept-existing message, got:\n%s", buf2.String())
	}

	// With --force, hooks.json is overwritten cleanly.
	cmd3 := NewInitCmd()
	var buf3 bytes.Buffer
	cmd3.SetOut(&buf3)
	cmd3.SetErr(&buf3)
	cmd3.SetArgs([]string{"--lite", "--with-hooks", "--force"})
	if err := cmd3.Execute(); err != nil {
		t.Fatalf("forced zqk init --lite --with-hooks failed: %v", err)
	}
	got3, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("failed reading hooks.json after --force: %v", err)
	}
	if !strings.Contains(string(got3), "zgrep-compliance-enforcer") {
		t.Errorf("expected --force to restore zgrep-compliance-enforcer hook, got:\n%s", string(got3))
	}
}

func TestInitLite_ExpandWithMergeNonDestructive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full kernel expansion test in short mode")
	}
	isolateSystemTestHostEnv(t)

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: true,
		SkipFileStorage:          true,
	})
	root := proj.Root
	registerInitTestCleanup(t, root)

	// Step 1: Initialize lite workspace with compliance hooks.
	srcFile := filepath.Join(root, "app.go")
	if err := fileutil.WriteFile(srcFile, []byte("package main\nfunc main() {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing sample source file: %v", err)
	}

	liteCmd := NewInitCmd()
	var liteBuf bytes.Buffer
	liteCmd.SetOut(&liteBuf)
	liteCmd.SetErr(&liteBuf)
	liteCmd.SetArgs([]string{"--lite", "--with-hooks"})
	if err := liteCmd.Execute(); err != nil {
		t.Fatalf("zqk init --lite --with-hooks failed: %v\noutput:\n%s", err, liteBuf.String())
	}

	// Capture lite-created artifacts and verify .zqk/process does not exist yet.
	if fileutil.Exists(datacell.ProcessPrimaryDir(root)) {
		t.Fatalf("expected lite init not to create %s", paths.ProcessDir)
	}
	hooksPath := filepath.Join(root, ".agents", "hooks.json")
	agentsMDPath := filepath.Join(root, ".agents", "AGENTS.md")
	hooksBefore, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("expected lite hooks file %s to exist: %v", hooksPath, err)
	}
	if !strings.Contains(string(hooksBefore), "zgrep-compliance-enforcer") {
		t.Fatalf("expected lite hooks.json to contain zgrep-compliance-enforcer, got:\n%s", string(hooksBefore))
	}
	agentsBefore, err := fileutil.ReadFile(agentsMDPath)
	if err != nil {
		t.Fatalf("expected lite AGENTS.md %s to exist: %v", agentsMDPath, err)
	}

	// Step 2: Expand to full Knowledge Kernel via `zqk init --merge`.
	mergeCmd := NewInitCmd()
	var mergeBuf bytes.Buffer
	mergeCmd.SetOut(&mergeBuf)
	mergeCmd.SetErr(&mergeBuf)
	mergeCmd.SetArgs([]string{"--merge"})
	if err := mergeCmd.Execute(); err != nil {
		t.Fatalf("zqk init --merge after --lite failed: %v\noutput:\n%s", err, mergeBuf.String())
	}

	// Verify lite-created artifacts were preserved non-destructively.
	// Note: .agents/hooks.json is JSON-merged during full init to add kernel hooks while
	// preserving existing lite compliance hook entries.
	hooksAfter, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("failed reading hooks.json after --merge: %v", err)
	}
	for _, want := range []string{"zgrep-compliance-enforcer", "agent hook pre-command"} {
		if !strings.Contains(string(hooksAfter), want) {
			t.Errorf("expected lite hook entry %q to be preserved in .agents/hooks.json after --merge, got:\n%s", want, string(hooksAfter))
		}
	}
	agentsAfter, err := fileutil.ReadFile(agentsMDPath)
	if err != nil {
		t.Fatalf("failed reading AGENTS.md after --merge: %v", err)
	}
	if string(agentsAfter) != string(agentsBefore) {
		t.Errorf("expected .agents/AGENTS.md to be preserved across --merge")
	}

	// Verify full Knowledge Kernel directories, config, and bootstrap specs exist.
	projectDataDir := filepath.Join(root, paths.ProjectDataDir)
	for _, dir := range []string{
		datacell.ProcessPrimaryDir(root),
		filepath.Join(root, paths.ProcessBacklogDir),
		filepath.Join(root, paths.ProcessPoliciesDir),
		filepath.Join(projectDataDir, paths.CacheDir),
		filepath.Join(projectDataDir, paths.StateDir),
		filepath.Join(projectDataDir, paths.LogsDir),
		filepath.Join(projectDataDir, paths.LogsDir, paths.LogsReportsSubdir),
		filepath.Join(projectDataDir, paths.MetricsDir),
		filepath.Join(projectDataDir, paths.SchedulerDir),
		filepath.Join(projectDataDir, paths.WalDir),
	} {
		if !fileutil.Exists(dir) {
			t.Errorf("expected expanded directory %s to exist", dir)
		}
	}
	for _, cfg := range []string{
		filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName),
		filepath.Join(root, paths.ConfigDir, paths.ZqkLocalConfigFileName),
		filepath.Join(projectDataDir, paths.MCPDir, paths.MCPConfigFile),
	} {
		if !fileutil.Exists(cfg) {
			t.Errorf("expected expanded config file %s to exist", cfg)
		}
	}
	requireBootstrapPresent(t, root)

	// Verify config/zqk.yaml was upgraded from lite profile to full kernel profile.
	if config.IsLiteProfileForRoot(root) {
		t.Errorf("expected config.IsLiteProfileForRoot(%q) to be false after --merge", root)
	}
	if !config.CapabilitiesForRoot(root).ProcessGraph {
		t.Errorf("expected ProcessGraph capability to be enabled after --merge")
	}
}
