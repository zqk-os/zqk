package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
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

// isNonNativeMCPServersSchema reports whether the target config uses a non-JSON or
// non-mcpServers schema (e.g. Aider YAML, Continue YAML, Zed context_servers) that
// must never be written with generic JSON {"mcpServers": {...}} (#2700).
func isNonNativeMCPServersSchema(ideName, configPath string) bool {
	lowerName := strings.ToLower(strings.TrimSpace(ideName))
	normPath := strings.ToLower(filepath.ToSlash(strings.TrimSpace(configPath)))
	if strings.HasSuffix(normPath, ".yml") || strings.HasSuffix(normPath, ".yaml") {
		return true
	}
	if strings.HasPrefix(lowerName, "aider") || strings.HasPrefix(lowerName, "continue") || strings.HasPrefix(lowerName, "zed") {
		return true
	}
	return normPath == ".zed/settings.json" ||
		strings.HasSuffix(normPath, "/.zed/settings.json") ||
		normPath == "zed/settings.json" ||
		strings.HasSuffix(normPath, "/zed/settings.json")
}

func isWorkspaceConfig(ideName, projectRoot, configPath string) bool {
	return ide.IsWorkspaceConfig(ideName, projectRoot, configPath)
}

// isIDEStdioAdapterConfig is true for Cursor/IDE mcp.json that must spawn
// ide-adapter (stdio → daemon TCP), not fat mcp serve.
func isIDEStdioAdapterConfig(ideName, configPath string) bool {
	return ide.IsIDEStdioAdapterConfig(ideName, configPath)
}

// InstallTarget describes a single host MCP config target processed by an install pass.
type InstallTarget struct {
	IDE    string `json:"ide"`
	Path   string `json:"path"`
	Action string `json:"action"` // "written" | "would_write" | "skipped" | "failed"
	Detail string `json:"detail,omitempty"`
}

// InstallResult summarizes all targets processed during an MCP install pass.
type InstallResult struct {
	Targets []InstallTarget `json:"targets,omitempty"`
}

// WrittenTargets returns all targets that were written (or would be written in dry-run mode).
func (r *InstallResult) WrittenTargets() []InstallTarget {
	if r == nil {
		return nil
	}
	var out []InstallTarget
	for _, t := range r.Targets {
		if t.Action == "written" || t.Action == "would_write" {
			out = append(out, t)
		}
	}
	return out
}

// FailedTargets returns all targets that failed to install.
func (r *InstallResult) FailedTargets() []InstallTarget {
	if r == nil {
		return nil
	}
	var out []InstallTarget
	for _, t := range r.Targets {
		if t.Action == "failed" {
			out = append(out, t)
		}
	}
	return out
}

// AutoInstall registers the ZQK MCP server with supported IDEs and Agents (project and global configs).
func AutoInstall(projectRoot string, logger logging.Logger) error {
	_, err := AutoInstallWithOptions(projectRoot, true, false, logger)
	return err
}

// AutoInstallProjectOnly registers the ZQK MCP server only in project-scoped workspace
// configuration files inside projectRoot, never modifying user-global host configs.
func AutoInstallProjectOnly(projectRoot string, logger logging.Logger) error {
	_, err := AutoInstallWithOptions(projectRoot, false, false, logger)
	return err
}

// AutoInstallProjectOnlyForVendors registers the ZQK MCP server only in project-scoped
// workspace configuration files matching the detected vendor IDs (e.g. "claude_code",
// "ide", "cline", "roo_code", "zed", "continue", "aider", "windsurf"). When vendorIDs
// has no matching MCP adapters (e.g. zero hosts detected), it returns nil without
// planting vendor-specific directories or config files (#1307, #2700).
func AutoInstallProjectOnlyForVendors(projectRoot string, vendorIDs []string, logger logging.Logger) error {
	_, err := InstallProjectForVendors(projectRoot, vendorIDs, false, logger)
	return err
}

// InstallProjectForVendors registers (or previews with dryRun) the ZQK MCP server only in
// project-scoped workspace configuration files matching vendorIDs, skipping foreign non-JSON
// config formats (#2700).
func InstallProjectForVendors(projectRoot string, vendorIDs []string, dryRun bool, logger logging.Logger) (*InstallResult, error) {
	res := &InstallResult{}
	allowedAdapters := mapVendorIDsToAdapterVendors(vendorIDs)
	if len(allowedAdapters) == 0 {
		return res, nil
	}

	execPath, err := fileutil.Executable()
	if err != nil {
		return res, fmt.Errorf("failed to get executable path: %w", err)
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
		if isNonNativeMCPServersSchema(label, configPath) {
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    label,
				Path:   configPath,
				Action: "skipped",
				Detail: "non-native config format",
			})
			continue
		}
		if dryRun {
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    label,
				Path:   configPath,
				Action: "would_write",
			})
			successCount++
			continue
		}
		if err := InstallToIDE(label, configPath, execPath, projectRoot, logger); err != nil {
			logging.Fluent(logger).Warn("Failed to install MCP server").IDE(label).WithError(err).Log()
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    label,
				Path:   configPath,
				Action: "failed",
				Detail: err.Error(),
			})
		} else {
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    label,
				Path:   configPath,
				Action: "written",
			})
			successCount++
		}
	}

	if successCount > 0 && !dryRun {
		logging.Fluent(logger).Info("Successfully installed ZQK MCP server").Int("ides_configured", successCount).Log()
	}
	return res, nil
}

func mapVendorIDsToAdapterVendors(vendorIDs []string) map[string]struct{} {
	allowed := make(map[string]struct{})
	for _, raw := range vendorIDs {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "claude_code", "claude", "anthropic":
			allowed["anthropic"] = struct{}{}
		case "ide":
			allowed["generic"] = struct{}{}
			allowed["cursor"] = struct{}{}
		case "cursor":
			allowed["cursor"] = struct{}{}
		case "cline":
			allowed["cline"] = struct{}{}
		case "roo_code", "roo":
			allowed["roo_code"] = struct{}{}
		case "zed":
			allowed["zed"] = struct{}{}
		case "continue":
			allowed["continue"] = struct{}{}
		case "aider":
			allowed["aider"] = struct{}{}
		case "windsurf", "codeium":
			allowed["codeium"] = struct{}{}
		case "gemini", "gemini-cli", "agent", "antigravity", "antigravity-cli", "antigravity_cli", "antigravity-ide", "agy", "agy-cli":
			allowed["google"] = struct{}{}
		}
	}
	return allowed
}

// AutoInstallWithOptions installs (or previews with dryRun) ZQK MCP server configs across
// all supported native-JSON hosts, optionally including user-global configs (#2700).
func AutoInstallWithOptions(projectRoot string, includeGlobal, dryRun bool, logger logging.Logger) (*InstallResult, error) {
	res := &InstallResult{}
	execPath, err := fileutil.Executable()
	if err != nil {
		return res, fmt.Errorf("failed to get executable path: %w", err)
	}

	homeDir := ""
	if includeGlobal {
		homeDir, err = fileutil.UserHomeDir()
		if err != nil {
			return res, fmt.Errorf("failed to get user home directory: %w", err)
		}
		if isMCPTestProcess() {
			homeDir = ""
		}
	}

	configs := findMCPConfigs(homeDir, projectRoot)
	ideNames := make([]string, 0, len(configs))
	for ideName := range configs {
		ideNames = append(ideNames, ideName)
	}
	sort.Strings(ideNames)

	successCount := 0
	for _, ideName := range ideNames {
		configPath := configs[ideName]
		if ide.IsForeignWorkspaceConfig(homeDir, projectRoot, configPath) {
			logging.Fluent(logger).Warn("Skipped foreign project workspace MCP config").
				IDE(ideName).
				Path(configPath).
				Log()
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    ideName,
				Path:   configPath,
				Action: "skipped",
				Detail: "foreign project workspace",
			})
			continue
		}
		if isNonNativeMCPServersSchema(ideName, configPath) {
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    ideName,
				Path:   configPath,
				Action: "skipped",
				Detail: "non-native config format",
			})
			continue
		}
		if dryRun {
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    ideName,
				Path:   configPath,
				Action: "would_write",
			})
			successCount++
			continue
		}
		if err := InstallToIDE(ideName, configPath, execPath, projectRoot, logger); err != nil {
			logging.Fluent(logger).Warn("Failed to install MCP server").IDE(ideName).WithError(err).Log()
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    ideName,
				Path:   configPath,
				Action: "failed",
				Detail: err.Error(),
			})
		} else {
			res.Targets = append(res.Targets, InstallTarget{
				IDE:    ideName,
				Path:   configPath,
				Action: "written",
			})
			successCount++
		}
	}

	if successCount == 0 {
		return res, fmt.Errorf("no supported IDE configurations found or updated")
	}

	if !dryRun {
		logging.Fluent(logger).Info("Successfully installed ZQK MCP server").Int("ides_configured", successCount).Log()
	}
	return res, nil
}

// findMCPConfigs dynamically searches common directories for known MCP config files
func findMCPConfigs(homeDir, projectRoot string) map[string]string {
	return ide.FindConfigs(homeDir, projectRoot)
}

// InstallToIDE registers the ZQK MCP server in the specific IDE configuration file.
func InstallToIDE(ideName, configPath, execPath, projectRoot string, logger logging.Logger) error {
	if projectRoot == "" {
		projectRoot = paths.ResolveProjectRoot(".")
	}

	if err := GuardHostGlobalConfigWrite(projectRoot, configPath); err != nil {
		return err
	}

	// Never write generic JSON mcpServers into non-native host formats
	// (e.g. Aider .aider.conf.yml, Continue .continue/config.yaml, Zed settings.json) (#2700).
	if isNonNativeMCPServersSchema(ideName, configPath) {
		logging.Fluent(logger).Debug("Skipped non-native MCP config format").
			IDE(ideName).
			Path(configPath).
			Log()
		return nil
	}

	dir := filepath.Dir(configPath)
	if isIDEStdioAdapterConfig(ideName, configPath) || isWorkspaceConfig(ideName, projectRoot, configPath) {
		if err := fileutil.EnsureDir(dir); err != nil {
			return fmt.Errorf("failed to create workspace config directory: %w", err)
		}
	} else if !fileutil.Exists(dir) {
		return fmt.Errorf("config directory does not exist: %s", dir)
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
	if rawServers, ok := rawConfig["mcpServers"].(map[string]any); ok && rawServers != nil {
		rawServers[serverName] = entry
		rawConfig["mcpServers"] = rawServers
	} else {
		rawConfig["mcpServers"] = config.MCPServers
	}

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
		logging.LogSwallowedError(err)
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
	serverName, command, args, env, cwd := resolveMCPServerCommandAndEnv(ideName, configPath, execPath, projectRoot, logger)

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

func resolveMCPServerCommandAndEnv(ideName, configPath, execPath, projectRoot string, logger logging.Logger) (serverName, command string, args []string, env map[string]string, cwd string) {
	exeName := brand.ExecutableName()
	serverName = exeName

	if IsPortableProjectMCPJSON(configPath) {
		command, args = portableMCPServeCommand(exeName)
		env = map[string]string{
			zqkenv.Managed().Name(): "1",
		}
		return serverName, command, args, env, ""
	}

	if projectRoot == "" {
		env = map[string]string{
			zqkenv.Managed().Name(): "1",
		}
		return serverName, filepath.Base(execPath), []string{"mcp", "serve"}, env, ""
	}

	mcpEnv := map[string]string{
		zqkenv.ProjectRoot().Name():   projectRoot,
		zqkenv.MCPConfigPath().Name(): paths.MCPConfigPath(projectRoot),
		zqkenv.Managed().Name():       "1",
	}
	if isIDEStdioAdapterConfig(ideName, configPath) {
		target := ""
		for _, candidate := range paths.StableBinaryCandidates(projectRoot) {
			if paths.IsHostCompatibleBinary(candidate) {
				target = candidate
				break
			}
		}
		if target == "" {
			target = paths.RepoBinPath(projectRoot)
		}
		if !paths.IsHostCompatibleBinary(target) {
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
		return serverName, command, []string{"mcp", "ide-adapter", "--tcp", DefaultDaemonTCP}, mcpEnv, projectRoot
	}

	if !strings.Contains(ideName, "Workspace") && ideName != "Claude Code" {
		serverName = exeName + "-" + filepath.Base(projectRoot)
	}
	if !isWorkspaceConfig(ideName, projectRoot, configPath) {
		if tok := resolveInstallStdioToken(projectRoot, configPath, logger); tok != emptyValue {
			mcpEnv[zqkenv.MCPStdioToken().Name()] = tok
		}
	}
	return serverName, resolveMCPServerCommand(execPath, projectRoot), []string{"mcp", "serve"}, mcpEnv, projectRoot
}

func resolveInstallStdioToken(projectRoot, configPath string, logger logging.Logger) string {
	if existing := ReadStdioToken(projectRoot); existing != emptyValue {
		return existing
	}
	if !fileutil.Exists(paths.ProjectDataDirPath(projectRoot)) {
		return ""
	}
	// Under go test, never write .zqk/mcp/stdio.token into a real repository checkout
	// when a test exercises empty-projectRoot fallback (allow only os.TempDir() roots).
	if err := GuardHostGlobalConfigWrite("", paths.MCPConfigPath(projectRoot)); err != nil {
		return ""
	}
	tok, err := EnsureStdioToken(projectRoot)
	if err != nil {
		logging.Fluent(logger).Warn("MCP stdio.token unavailable; host config will rely on client allowlist").
			WithError(err).
			Path(configPath).
			Log()
		return ""
	}
	return tok
}

// portableMCPServeCommand returns a worktree- and clone-portable stdio launcher
// for git-tracked project `.mcp.json` files (#1509, #3151):
//  1. Resolves ROOT from CLAUDE_PROJECT_DIR (falling back to PWD) so the server
//     always targets the active worktree or clone rather than the origin repo.
//  2. Prefers $ROOT/bin/<exe> if executable and runnable on the current host
//     (`--version >/dev/null 2>&1 </dev/null`), skipping foreign-OS binaries
//     (e.g. a macOS host checkout bind-mounted into a Linux container).
//  3. In git worktrees where bin/<exe> is gitignored or unrunnable, falls back
//     to the main checkout's bin/<exe> via `git -C "$ROOT" rev-parse --git-common-dir`,
//     likewise gated by a `--version` executability probe.
//  4. Falls back to `<exe>` on PATH (e.g. a fresh git clone or container-native install).
//  5. Exports <BRAND>_PROJECT_ROOT="$ROOT" and unsets <BRAND>_MCP_CONFIG_PATH
//     before exec'ing `"$BIN" mcp serve`.
func portableMCPServeCommand(exeName string) (string, []string) {
	projectRootEnv := zqkenv.ProjectRoot().Name()
	mcpConfigEnv := zqkenv.MCPConfigPath().Name()
	script := fmt.Sprintf(
		`ROOT="$CLAUDE_PROJECT_DIR"; if [ -z "$ROOT" ]; then ROOT="$PWD"; fi; `+
			`BIN=""; `+
			`if [ -x "$ROOT/bin/%s" ] && "$ROOT/bin/%s" --version >/dev/null 2>&1 </dev/null; then `+
			`BIN="$ROOT/bin/%s"; `+
			`else `+
			`_GDIR=$(git -C "$ROOT" rev-parse --git-common-dir 2>/dev/null); `+
			`if [ -n "$_GDIR" ]; then `+
			`_MAIN=$(cd "$ROOT" && cd "$_GDIR/.." 2>/dev/null && pwd); `+
			`if [ -n "$_MAIN" ] && [ -x "$_MAIN/bin/%s" ] && "$_MAIN/bin/%s" --version >/dev/null 2>&1 </dev/null; then `+
			`BIN="$_MAIN/bin/%s"; `+
			`fi; `+
			`fi; `+
			`fi; `+
			`if [ -z "$BIN" ]; then BIN="%s"; fi; `+
			`export %s="$ROOT"; unset %s; exec "$BIN" mcp serve`,
		exeName, exeName, exeName, exeName, exeName, exeName, exeName, projectRootEnv, mcpConfigEnv,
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
