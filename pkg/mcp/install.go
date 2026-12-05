package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/adapters/cursor"
	"github.com/zqk-os/zqk/pkg/adapters/ide"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type mcpConfig struct {
	MCPServers map[string]mcpServerConfig `json:"mcpServers"`
}

type mcpServerConfig struct {
	// Type is required by Cursor 2026 Customize / Tools & MCP (stdio | sse | http).
	// missing type → probe without spawn.
	Type     string            `json:"type,omitempty"`
	Command  string            `json:"command"`
	Args     []string          `json:"args"`
	Env      map[string]string `json:"env,omitempty"`
	EnvFile  string            `json:"envFile,omitempty"`
	Cwd      string            `json:"cwd,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
}

const mcpTransportStdio = "stdio"

func isForeignMCPConfig(ideName, configPath string) bool {
	return ide.IsForeignConfig(ideName, configPath)
}

func isWorkspaceConfig(ideName, projectRoot, configPath string) bool {
	return ide.IsWorkspaceConfig(ideName, projectRoot, configPath)
}

// isIDEStdioAdapterConfig is true for Cursor/IDE mcp.json that must spawn
// ide-adapter (stdio → daemon TCP), not fat mcp serve.
func isIDEStdioAdapterConfig(ideName, configPath string) bool {
	return ide.IsIDEStdioAdapterConfig(ideName, configPath)
}

// AutoInstall registers the ZQK MCP server with supported IDEs and Agents (project and global configs).
func AutoInstall(projectRoot string, logger logging.Logger) error {
	return autoInstallScoped(projectRoot, true, logger)
}

// AutoInstallProjectOnly registers the ZQK MCP server only in project-scoped workspace
// configuration files inside projectRoot, never modifying user-global host configs.
func AutoInstallProjectOnly(projectRoot string, logger logging.Logger) error {
	return autoInstallScoped(projectRoot, false, logger)
}

// AutoInstallProjectOnlyForVendors registers the ZQK MCP server only in project-scoped
// workspace configuration files matching the detected vendor IDs (e.g. "claude_code",
// "ide", "cline", "roo_code", "zed", "continue", "aider", "windsurf"). When vendorIDs
// has no matching MCP adapters (e.g. zero hosts detected), it returns nil without
// planting vendor-specific directories or config files (#1307).
func AutoInstallProjectOnlyForVendors(projectRoot string, vendorIDs []string, logger logging.Logger) error {
	allowedAdapters := mapVendorIDsToAdapterVendors(vendorIDs)
	if len(allowedAdapters) == 0 {
		return nil
	}

	execPath, err := fileutil.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	successCount := 0
	for _, a := range ide.All() {
		if _, ok := allowedAdapters[strings.ToLower(strings.TrimSpace(a.Vendor()))]; !ok {
			continue
		}
		label, configPath := a.WorkspaceConfig(projectRoot)
		if label == "" || configPath == "" {
			continue
		}
		if err := InstallToIDE(label, configPath, execPath, projectRoot, logger); err != nil {
			logging.Fluent(logger).Warn("Failed to install MCP server").IDE(label).WithError(err).Log()
		} else {
			successCount++
		}
	}

	if successCount > 0 {
		logging.Fluent(logger).Info("Successfully installed ZQK MCP server").Int("ides_configured", successCount).Log()
	}
	return nil
}

func mapVendorIDsToAdapterVendors(vendorIDs []string) map[string]struct{} {
	allowed := make(map[string]struct{})
	for _, raw := range vendorIDs {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "claude_code":
			allowed["anthropic"] = struct{}{}
		case "ide", "cursor":
			allowed["generic"] = struct{}{}
			allowed["cursor"] = struct{}{}
		case "cline":
			allowed["cline"] = struct{}{}
		case "roo_code":
			allowed["roo_code"] = struct{}{}
		case "zed":
			allowed["zed"] = struct{}{}
		case "continue":
			allowed["continue"] = struct{}{}
		case "aider":
			allowed["aider"] = struct{}{}
		case "windsurf":
			allowed["codeium"] = struct{}{}
		case "gemini", "agent":
			allowed["google"] = struct{}{}
		}
	}
	return allowed
}

func autoInstallScoped(projectRoot string, includeGlobal bool, logger logging.Logger) error {
	execPath, err := fileutil.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	homeDir := ""
	if includeGlobal {
		homeDir, err = fileutil.UserHomeDir()
		if err != nil {
			return fmt.Errorf("failed to get user home directory: %w", err)
		}
		if zqkenv.IsInTest() || zqkenv.TestRoot().Get() != "" {
			homeDir = ""
		}
	}

	configs := findMCPConfigs(homeDir, projectRoot)

	successCount := 0

	for ideName, configPath := range configs {
		if ide.IsForeignWorkspaceConfig(homeDir, projectRoot, configPath) {
			logging.Fluent(logger).Warn("Skipped foreign project workspace MCP config").
				IDE(ideName).
				Path(configPath).
				Log()
			continue
		}
		if err := InstallToIDE(ideName, configPath, execPath, projectRoot, logger); err != nil {
			logging.Fluent(logger).Warn("Failed to install MCP server").IDE(ideName).WithError(err).Log()
		} else {
			successCount++
		}
	}

	if successCount == 0 {
		return fmt.Errorf("no supported IDE configurations found or updated")
	}

	logging.Fluent(logger).Info("Successfully installed ZQK MCP server").Int("ides_configured", successCount).Log()
	return nil
}

// findMCPConfigs dynamically searches common directories for known MCP config files
func findMCPConfigs(homeDir, projectRoot string) map[string]string {
	return ide.FindConfigs(homeDir, projectRoot)
}

// InstallToIDE registers the ZQK MCP server in the specific IDE configuration file.
func InstallToIDE(ideName, configPath, execPath, projectRoot string, logger logging.Logger) error {
	dir := filepath.Dir(configPath)
	if isIDEStdioAdapterConfig(ideName, configPath) || isWorkspaceConfig(ideName, projectRoot, configPath) {
		if err := fileutil.EnsureDir(dir); err != nil {
			return fmt.Errorf("failed to create workspace config directory: %w", err)
		}
	} else if !fileutil.Exists(dir) {
		return fmt.Errorf("config directory does not exist: %s", dir)
	}

	if projectRoot == "" {
		projectRoot = paths.ResolveProjectRoot(".")
	}

	rawConfig, config, err := readExistingMCPConfig(ideName, configPath)
	if err != nil {
		return err
	}
	if rawConfig == nil {
		return nil
	}

	serverName, entry := buildMCPServerConfig(ideName, configPath, execPath, projectRoot, config.MCPServers, logger)

	// Fail-closed: prevent clobbering an existing seated host-global MCP pin
	// without human opt-in or a recent intentional node_hop.
	if err := cursor.RefuseGlobalMCPPinRewrite(projectRoot, configPath); err != nil {
		logging.Fluent(logger).Warn("skipped global mcp.json rewrite (node sovereignty)").
			IDE(ideName).
			Path(configPath).
			WithError(err).
			Log()
		return err
	}

	// Never overwrite an existing server entry that already pins a different project root (#1339).
	if prev, exists := config.MCPServers[serverName]; exists {
		if prevPin := extractServerConfigProjectPin(prev); prevPin != "" && !sameProjectRootPath(prevPin, projectRoot) {
			allowGlobalOptIn := zqkenv.AllowGlobalMCPPinRewrite().Get() == "1" && nodesovereignty.IsGlobalMCPConfig(projectRoot, configPath)
			if !allowGlobalOptIn {
				logging.Fluent(logger).Warn("Skipped MCP server install: existing entry already pins a different project root").
					IDE(ideName).
					Path(configPath).
					String("existing_pin", prevPin).
					String("project_root", projectRoot).
					Log()
				return nil
			}
		}
	}

	config.MCPServers[serverName] = entry
	rawConfig["mcpServers"] = config.MCPServers

	// Write back without HTML-escaping shell operators (&&, >) in portable .mcp.json.
	data, err := json.MarshalIndent(rawConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	data = bytes.ReplaceAll(data, []byte(`\u0026`), []byte("&"))
	data = bytes.ReplaceAll(data, []byte(`\u003e`), []byte(">"))
	data = bytes.ReplaceAll(data, []byte(`\u003c`), []byte("<"))

	if err := fileutil.WriteStandardFile(configPath, data); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}

	logging.Fluent(logger).Info("Configured MCP server").IDE(ideName).Path(configPath).Log()
	return nil
}

func readExistingMCPConfig(ideName, configPath string) (map[string]any, mcpConfig, error) {
	rawConfig := make(map[string]any)
	var config mcpConfig

	data, err := fileutil.ReadFile(configPath)
	if err != nil {
		config.MCPServers = make(map[string]mcpServerConfig)
		return rawConfig, config, nil
	}

	if err := json.Unmarshal(data, &rawConfig); err != nil {
		if isForeignMCPConfig(ideName, configPath) || len(bytes.TrimSpace(data)) == 0 {
			return nil, config, nil
		}
		return nil, config, fmt.Errorf("failed to parse existing config: %w", err)
	}

	if err := json.Unmarshal(data, &config); err != nil {
		// Tolerated schema variance: typed unmarshal is auxiliary to rawConfig
		config.MCPServers = make(map[string]mcpServerConfig)
	}

	if rawConfig == nil {
		rawConfig = make(map[string]any)
	}
	if config.MCPServers == nil {
		config.MCPServers = make(map[string]mcpServerConfig)
	}
	return rawConfig, config, nil
}

func buildMCPServerConfig(ideName, configPath, execPath, projectRoot string, existingServers map[string]mcpServerConfig, logger logging.Logger) (string, mcpServerConfig) {
	exeName := brand.ExecutableName()
	serverName := exeName
	var env map[string]string
	var cwd string
	var command string
	var args []string

	if isPortableProjectMCPJSON(configPath) {
		serverName = exeName
		command, args = portableMCPServeCommand(exeName)
		env = map[string]string{
			zqkenv.Managed().Name(): "1",
		}
		cwd = ""
	} else if projectRoot != "" {
		mcpEnv := map[string]string{
			zqkenv.ProjectRoot().Name():   projectRoot,
			zqkenv.MCPConfigPath().Name(): paths.MCPConfigPath(projectRoot),
			zqkenv.Managed().Name():       "1",
		}
		if isIDEStdioAdapterConfig(ideName, configPath) {
			serverName = exeName
			target := ""
			for _, candidate := range paths.StableBinaryCandidates(projectRoot) {
				if fileutil.IsRegularFile(candidate) {
					target = candidate
					break
				}
			}
			if target == "" {
				target = paths.RepoBinPath(projectRoot)
			}
			if !fileutil.IsRegularFile(target) {
				target = execPath
			}
			roleBin := filepath.Join(projectRoot, "bin", MCPRoleProcessName(MCPRoleIDEAdapter))
			if _, linkErr := EnsureMCPRoleSymlink(projectRoot, MCPRoleIDEAdapter, target); linkErr != nil {
				logging.Fluent(logger).Warn("MCP ide-adapter role symlink unavailable; using target bin in mcp.json").
					WithError(linkErr).
					Path(target).
					Log()
				command = target
			} else {
				command = roleBin
			}
			cwd = projectRoot
			env = mcpEnv
			args = []string{"mcp", "ide-adapter", "--tcp", DefaultDaemonTCP}
		} else {
			if strings.Contains(ideName, "Workspace") || ideName == "Claude Code" {
				serverName = exeName
			} else {
				serverName = exeName + "-" + filepath.Base(projectRoot)
			}
			cwd = projectRoot
			command = resolveMCPServerCommand(execPath, projectRoot)
			args = []string{"mcp", "serve"}
			env = mcpEnv
		}
	} else {
		command = filepath.Base(execPath)
		args = []string{"mcp", "serve"}
		env = map[string]string{
			zqkenv.Managed().Name(): "1",
		}
	}

	entry := mcpServerConfig{
		Command: command,
		Args:    args,
		Env:     env,
		Cwd:     cwd,
	}
	if prev, ok := existingServers[serverName]; ok && prev.EnvFile != "" {
		entry.EnvFile = prev.EnvFile
	}
	if isIDEStdioAdapterConfig(ideName, configPath) {
		entry.Type = mcpTransportStdio
		if projectRoot != "" {
			entry.EnvFile = filepath.Join(projectRoot, paths.ProjectDataDir, paths.MCPDir, "cursor-stdio.env")
		}
	} else if filepath.Base(configPath) == ".mcp.json" || strings.Contains(ideName, "Claude Code") {
		// Claude Code project .mcp.json expects type: "stdio" and does not use cwd.
		entry.Type = mcpTransportStdio
		entry.Cwd = ""
	}
	return serverName, entry
}

// isPortableProjectMCPJSON reports whether configPath is the git-tracked project
// `.mcp.json` file (used by Claude Code and compatible clients) that must remain
// portable across git worktrees and clones without baking origin absolute paths (#1509).
func isPortableProjectMCPJSON(configPath string) bool {
	return filepath.Base(strings.TrimSpace(configPath)) == ".mcp.json"
}

// portableMCPServeCommand returns a worktree- and clone-portable stdio launcher
// for git-tracked project `.mcp.json` files (#1509):
//  1. Resolves ROOT from CLAUDE_PROJECT_DIR (falling back to PWD) so the server
//     always targets the active worktree or clone rather than the origin repo.
//  2. Prefers $ROOT/bin/<exe> if present and executable.
//  3. In git worktrees where bin/<exe> is gitignored, falls back to the main
//     checkout's bin/<exe> via `git -C "$ROOT" rev-parse --git-common-dir`.
//  4. Falls back to `<exe>` on PATH (e.g. a fresh git clone).
//  5. Exports <BRAND>_PROJECT_ROOT="$ROOT" and unsets <BRAND>_MCP_CONFIG_PATH
//     before exec'ing `"$BIN" mcp serve`.
func portableMCPServeCommand(exeName string) (string, []string) {
	projectRootEnv := zqkenv.ProjectRoot().Name()
	mcpConfigEnv := zqkenv.MCPConfigPath().Name()
	script := fmt.Sprintf(
		`ROOT="$CLAUDE_PROJECT_DIR"; if [ -z "$ROOT" ]; then ROOT="$PWD"; fi; `+
			`BIN="$ROOT/bin/%s"; `+
			`if [ ! -x "$BIN" ]; then `+
			`_GDIR=$(git -C "$ROOT" rev-parse --git-common-dir 2>/dev/null); `+
			`if [ -n "$_GDIR" ]; then `+
			`_MAIN=$(cd "$ROOT" && cd "$_GDIR/.." 2>/dev/null && pwd); `+
			`if [ -n "$_MAIN" ] && [ -x "$_MAIN/bin/%s" ]; then BIN="$_MAIN/bin/%s"; fi; `+
			`fi; `+
			`fi; `+
			`if [ ! -x "$BIN" ]; then BIN="%s"; fi; `+
			`export %s="$ROOT"; unset %s; exec "$BIN" mcp serve`,
		exeName, exeName, exeName, exeName, projectRootEnv, mcpConfigEnv,
	)
	return "sh", []string{"-c", script}
}

// resolveMCPServerCommand preserves project-local executable isolation (GH-1216):
// when execPath resides inside projectRoot or does not match the first matching
// binary on $PATH, return the resolved absolute executable path instead of a bare
// basename that could leak to a different host binary.
func resolveMCPServerCommand(execPath, projectRoot string) string {
	base := filepath.Base(execPath)
	if strings.TrimSpace(execPath) == "" || strings.TrimSpace(projectRoot) == "" {
		return base
	}
	absExec, errExec := filepath.Abs(execPath)
	absRoot, errRoot := filepath.Abs(projectRoot)
	if errExec != nil || errRoot != nil {
		return base
	}
	if resolved, err := filepath.EvalSymlinks(absExec); err == nil {
		absExec = resolved
	}
	if resolvedRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolvedRoot
	}
	if rel, err := filepath.Rel(absRoot, absExec); err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
		return absExec
	}
	if pathBin, err := exec.LookPath(base); err == nil {
		if resolvedPath, err := filepath.EvalSymlinks(pathBin); err == nil {
			pathBin = resolvedPath
		}
		if absPathBin, err := filepath.Abs(pathBin); err == nil && absPathBin == absExec {
			return base
		}
	}
	return absExec
}

// extractServerConfigProjectPin returns the pinned project root from an existing
// MCP server entry (preferring env.ZQK_PROJECT_ROOT, falling back to cwd).
func extractServerConfigProjectPin(entry mcpServerConfig) string {
	projectRootKey := zqkenv.ProjectRoot().Name()
	for k, v := range entry.Env {
		if strings.EqualFold(k, projectRootKey) || strings.EqualFold(k, "ZQK_PROJECT_ROOT") {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	if cwd := strings.TrimSpace(entry.Cwd); cwd != "" {
		return cwd
	}
	return ""
}

// sameProjectRootPath reports whether two project root paths refer to the same directory.
func sameProjectRootPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return a == b
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if resA, err := filepath.EvalSymlinks(absA); err == nil {
		absA = resA
	}
	if resB, err := filepath.EvalSymlinks(absB); err == nil {
		absB = resB
	}
	return filepath.Clean(absA) == filepath.Clean(absB)
}
