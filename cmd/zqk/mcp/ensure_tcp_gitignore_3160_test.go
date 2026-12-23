package mcp

import (
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestMCPEnsure_TCPAddressAndGitignoreHygiene provides Three-Fold Proof for GH #3160:
//  1. Static Floor: custom --tcp address propagates to all workspace daemon-bridging IDE configs
//     and never leaves default 127.0.0.1:8443; .gitignore rules cover daemon.token and daemon-*.pid.
//  2. Operational Dynamic Proof: `mcp ensure --tcp <custom>` writes <custom> into IDE configs,
//     preserves global IDE configs, and git check-ignore covers daemon.token and daemon-*.pid.
//  3. Negative Adversarial Boundary: malformed/empty/non-loopback --tcp fails closed without
//     falling back to 127.0.0.1:8443, and pre-existing .gitignore without daemon.token is repaired.
func TestMCPEnsure_TCPAddressAndGitignoreHygiene(t *testing.T) {
	t.Run("static_floor_propagates_custom_tcp_and_gitignore_patterns", verifyMCPEnsureStaticFloor)
	t.Run("operational_dynamic_ensure_writes_custom_tcp_and_git_ignores_secret_and_pid", verifyMCPEnsureOperationalDynamic)
	t.Run("negative_adversarial_invalid_tcp_fails_closed_and_repairs_legacy_gitignore", verifyMCPEnsureNegativeBoundary)
}

func verifyMCPEnsureStaticFloor(t *testing.T) {
	projectRoot := t.TempDir()
	testutil.IsolateHome(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	if err := fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)); err != nil {
		t.Fatalf("create project data dir: %v", err)
	}

	const customAddr = "127.0.0.1:8444"
	logger := logging.GetLoggerFromProfile("system")
	if err := ensureProjectIDEConfigsWithTCP(projectRoot, customAddr, logger); err != nil {
		t.Fatalf("ensureProjectIDEConfigsWithTCP failed: %v", err)
	}

	// Every daemon-bridging workspace IDE config must target customAddr, never default 8443.
	for _, cfgPath := range []string{
		filepath.Join(projectRoot, ".cursor", "mcp.json"),
		filepath.Join(projectRoot, ".ide", "mcp.json"),
	} {
		assertIDEConfigTargetsTCPAddr(t, cfgPath, customAddr)
	}

	// Every other generated workspace IDE config must contain zero 127.0.0.1:8443 references.
	for _, cfgPath := range []string{
		filepath.Join(projectRoot, ".cline", "mcp_settings.json"),
		filepath.Join(projectRoot, ".codeium", "windsurf", "mcp_config.json"),
		filepath.Join(projectRoot, ".roo", "mcp.json"),
		filepath.Join(projectRoot, ".mcp.json"),
	} {
		raw, err := fileutil.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read workspace config %s: %v", cfgPath, err)
		}
		if strings.Contains(string(raw), DefaultMCPDaemonTCP) {
			t.Fatalf("workspace config %s leaked default daemon addr %s:\n%s", cfgPath, DefaultMCPDaemonTCP, string(raw))
		}
	}

	// Verify custom daemon-bridging entries in .cline/.codeium/.roo also rewrite cleanly
	// while preserving unrelated third-party MCP servers.
	verifyExtraWorkspaceAdapterRewrite(t, projectRoot, customAddr, logger)

	// Verify .gitignore hygiene writes required secret/PID ignore entries idempotently.
	if err := ensureMCPGitignoreHygiene(projectRoot); err != nil {
		t.Fatalf("ensureMCPGitignoreHygiene failed: %v", err)
	}
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	firstBytes, err := fileutil.ReadFile(gitignorePath)
	if err != nil {
		t.Fatalf("read generated .gitignore: %v", err)
	}
	content := string(firstBytes)
	for _, want := range []string{".zqk/mcp/daemon.token", ".zqk/mcp/daemon-*.pid", ".zqk/mcp/*.pid"} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected %q in .gitignore, got:\n%s", want, content)
		}
	}
	if err := ensureMCPGitignoreHygiene(projectRoot); err != nil {
		t.Fatalf("repeat ensureMCPGitignoreHygiene failed: %v", err)
	}
	secondBytes, err := fileutil.ReadFile(gitignorePath)
	if err != nil {
		t.Fatalf("reread generated .gitignore: %v", err)
	}
	if string(secondBytes) != content {
		t.Fatalf("ensureMCPGitignoreHygiene is not idempotent:\nbefore:\n%s\nafter:\n%s", content, string(secondBytes))
	}
}

func verifyMCPEnsureOperationalDynamic(t *testing.T) {
	projectRoot := t.TempDir()
	testutil.RegisterMCPDaemonCleanup(t, projectRoot)
	fakeHome := testutil.IsolateHome(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	runGitInTempRepo(t, projectRoot, "init")
	if err := fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)); err != nil {
		t.Fatalf("create project data dir: %v", err)
	}

	// Seed host-global Cursor config to confirm zero global mutation.
	globalCursor := filepath.Join(fakeHome, ".cursor", "mcp.json")
	const globalSentinel = `{"mcpServers":{"other":{"command":"keep-global"}}}`
	if err := fileutil.EnsureDir(filepath.Dir(globalCursor)); err != nil {
		t.Fatalf("create global cursor dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(globalCursor, []byte(globalSentinel)); err != nil {
		t.Fatalf("write global sentinel: %v", err)
	}

	// Bind a real loopback listener on a dynamic custom port (guaranteed != 8443).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dynamic loopback port: %v", err)
	}
	defer func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Errorf("close dummy listener: %v", closeErr)
		}
	}()
	customAddr := ln.Addr().String()
	if customAddr == DefaultMCPDaemonTCP {
		t.Fatalf("expected non-default dynamic addr, got %s", customAddr)
	}

	cmd := NewEnsureCmd()
	cmd.SetArgs([]string{"--tcp", customAddr})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("mcp ensure --tcp %s failed: %v", customAddr, err)
	}

	for _, cfgPath := range []string{
		filepath.Join(projectRoot, ".cursor", "mcp.json"),
		filepath.Join(projectRoot, ".ide", "mcp.json"),
	} {
		assertIDEConfigTargetsTCPAddr(t, cfgPath, customAddr)
	}

	gotGlobal, err := fileutil.ReadFile(globalCursor)
	if err != nil {
		t.Fatalf("read global cursor config: %v", err)
	}
	if string(gotGlobal) != globalSentinel {
		t.Fatalf("mcp ensure mutated host-global config: got %s, want %s", string(gotGlobal), globalSentinel)
	}

	// Confirm git check-ignore ignores daemon.token and daemon-*.pid while leaving config.yaml trackable.
	for _, ignoredPath := range []string{
		".zqk/mcp/daemon.token",
		".zqk/mcp/daemon-8444.pid",
		".zqk/mcp/daemon-8444.supervise.pid",
	} {
		if !gitCheckIgnorePath(t, projectRoot, ignoredPath) {
			t.Errorf("expected git check-ignore to ignore %s", ignoredPath)
		}
	}
	if gitCheckIgnorePath(t, projectRoot, ".zqk/mcp/config.yaml") {
		t.Errorf("expected .zqk/mcp/config.yaml to remain unignored")
	}
}

func verifyMCPEnsureNegativeBoundary(t *testing.T) {
	invalidAddrs := []struct {
		name string
		addr string
	}{
		{name: "empty_explicit", addr: ""},
		{name: "whitespace_explicit", addr: "   "},
		{name: "missing_port_separator", addr: "8444"},
		{name: "missing_host", addr: ":8444"},
		{name: "missing_port", addr: "127.0.0.1:"},
		{name: "port_zero", addr: "127.0.0.1:0"},
		{name: "port_overflow", addr: "127.0.0.1:99999"},
		{name: "port_non_numeric", addr: "127.0.0.1:abc"},
		{name: "wildcard_non_loopback", addr: "0.0.0.0:8444"},
		{name: "lan_non_loopback", addr: "192.168.1.20:8444"},
		{name: "url_scheme_malformed", addr: "http://127.0.0.1:8444"},
	}

	for _, tc := range invalidAddrs {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			testutil.IsolateHome(t)
			t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
			if err := fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProjectDataDir)); err != nil {
				t.Fatalf("create project data dir: %v", err)
			}

			cmd := NewEnsureCmd()
			cmd.SetArgs([]string{"--tcp", tc.addr})
			if err := cmd.Execute(); err == nil {
				t.Fatalf("expected invalid --tcp %q to fail closed, but succeeded", tc.addr)
			}

			// Must never silently fall back to writing IDE configs pointing at default 8443.
			for _, cfgPath := range []string{
				filepath.Join(projectRoot, ".cursor", "mcp.json"),
				filepath.Join(projectRoot, ".ide", "mcp.json"),
			} {
				if fileutil.Exists(cfgPath) {
					t.Fatalf("invalid --tcp %q must not write %s", tc.addr, cfgPath)
				}
			}
		})
	}

	// Legacy .gitignore missing daemon.token must be repaired non-destructively so token is never unignored.
	legacyRoot := t.TempDir()
	runGitInTempRepo(t, legacyRoot, "init")
	legacyGitignore := filepath.Join(legacyRoot, ".gitignore")
	const legacyContent = "# Existing project rules\nnode_modules/\n.zqk/state/\n"
	if err := fileutil.WriteStandardFile(legacyGitignore, []byte(legacyContent)); err != nil {
		t.Fatalf("write legacy .gitignore: %v", err)
	}
	if gitCheckIgnorePath(t, legacyRoot, ".zqk/mcp/daemon.token") {
		t.Fatalf("precondition failed: legacy .gitignore unexpectedly ignored daemon.token")
	}
	if err := ensureMCPGitignoreHygiene(legacyRoot); err != nil {
		t.Fatalf("repair legacy .gitignore: %v", err)
	}
	repairedBytes, err := fileutil.ReadFile(legacyGitignore)
	if err != nil {
		t.Fatalf("read repaired .gitignore: %v", err)
	}
	if !strings.HasPrefix(string(repairedBytes), legacyContent) {
		t.Fatalf("expected legacy .gitignore prefix to be preserved, got:\n%s", string(repairedBytes))
	}
	if !gitCheckIgnorePath(t, legacyRoot, ".zqk/mcp/daemon.token") {
		t.Fatalf("expected repaired .gitignore to ignore .zqk/mcp/daemon.token")
	}
	if !gitCheckIgnorePath(t, legacyRoot, ".zqk/mcp/daemon-8444.pid") {
		t.Fatalf("expected repaired .gitignore to ignore .zqk/mcp/daemon-8444.pid")
	}
}

func assertIDEConfigTargetsTCPAddr(t *testing.T, configPath, wantAddr string) {
	t.Helper()
	raw, err := fileutil.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read IDE config %s: %v", configPath, err)
	}
	if wantAddr != DefaultMCPDaemonTCP && strings.Contains(string(raw), DefaultMCPDaemonTCP) {
		t.Fatalf("IDE config %s still references default %s:\n%s", configPath, DefaultMCPDaemonTCP, string(raw))
	}
	var parsed struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse IDE config %s: %v", configPath, err)
	}
	entry, ok := parsed.MCPServers[brand.ExecutableName()]
	if !ok {
		t.Fatalf("IDE config %s missing server key %q", configPath, brand.ExecutableName())
	}
	found := false
	for i := 0; i < len(entry.Args)-1; i++ {
		if entry.Args[i] == "--tcp" && entry.Args[i+1] == wantAddr {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("IDE config %s args %v do not contain [--tcp %s]", configPath, entry.Args, wantAddr)
	}
}

func verifyExtraWorkspaceAdapterRewrite(t *testing.T, projectRoot, customAddr string, logger logging.Logger) {
	t.Helper()
	clinePath := filepath.Join(projectRoot, ".cline", "mcp_settings.json")
	seed := `{
  "mcpServers": {
    "zqk": {
      "command": "zqk",
      "args": ["mcp", "ide-adapter", "--tcp=127.0.0.1:8443"]
    },
    "third-party": {
      "command": "other-mcp",
      "args": ["--tcp", "127.0.0.1:8443"]
    }
  }
}`
	if err := fileutil.WriteStandardFile(clinePath, []byte(seed)); err != nil {
		t.Fatalf("seed cline config: %v", err)
	}
	if err := syncProjectIDEConfigsTCPAddr(projectRoot, customAddr, logger); err != nil {
		t.Fatalf("syncProjectIDEConfigsTCPAddr failed: %v", err)
	}
	raw, err := fileutil.ReadFile(clinePath)
	if err != nil {
		t.Fatalf("read updated cline config: %v", err)
	}
	var parsed struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse updated cline config: %v", err)
	}
	zqkArgs := parsed.MCPServers[brand.ExecutableName()].Args
	if len(zqkArgs) != 3 || zqkArgs[2] != "--tcp="+customAddr {
		t.Fatalf("expected zqk --tcp= rewritten to %s, got %v", customAddr, zqkArgs)
	}
	thirdPartyArgs := parsed.MCPServers["third-party"].Args
	if len(thirdPartyArgs) != 2 || thirdPartyArgs[1] != DefaultMCPDaemonTCP {
		t.Fatalf("expected third-party server args untouched, got %v", thirdPartyArgs)
	}
}

func runGitInTempRepo(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func gitCheckIgnorePath(t *testing.T, root, target string) bool {
	t.Helper()
	cmd := execwrap.Command("git", "check-ignore", "-q", "--no-index", target)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	err := cmd.Run()
	if err == nil {
		return true
	}
	if code, ok := err.(interface{ ExitCode() int }); ok && code.ExitCode() == 1 {
		return false
	}
	t.Fatalf("git check-ignore %s failed: %v", target, err)
	return false
}
