package mcp

import (
	"bytes"
	"encoding/json"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/adapters/ide"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var mcpRuntimeGitignorePatterns = []string{
	paths.ProjectDataDir + "/mcp/daemon.token",
	paths.ProjectDataDir + "/mcp/stdio.token",
	paths.ProjectDataDir + "/mcp/daemon-*.pid",
	paths.ProjectDataDir + "/mcp/*.pid",
}

// validateMCPTCPAddr validates a daemon TCP address fail-closed.
// When explicit is true (the caller passed --tcp), an empty or malformed value
// fails closed rather than silently falling back to DefaultMCPDaemonTCP.
func validateMCPTCPAddr(raw string, explicit bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if explicit {
			return "", errfmt.Errorf("invalid --tcp address: must be a non-empty loopback host:port (e.g. %s)", DefaultMCPDaemonTCP)
		}
		trimmed = DefaultMCPDaemonTCP
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", errfmt.Errorf("invalid --tcp address %q: %w (expected host:port, e.g. %s)", raw, err, DefaultMCPDaemonTCP)
	}
	if strings.TrimSpace(strings.Trim(host, "[]")) == "" {
		return "", errfmt.Errorf("invalid --tcp address %q: host is required (expected host:port, e.g. %s)", raw, DefaultMCPDaemonTCP)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return "", errfmt.Errorf("invalid --tcp address %q: port must be between 1 and 65535", raw)
	}
	if !mcppkg.IsLoopbackAddr(trimmed) {
		return "", errfmt.Errorf("invalid --tcp address %q: plain TCP daemon must bind to a loopback host:port (e.g. %s)", raw, DefaultMCPDaemonTCP)
	}
	return trimmed, nil
}

// ensureProjectIDEConfigsWithTCP refreshes project-local IDE MCP configs and
// propagates tcpAddr into every daemon-bridging IDE config entry so custom --tcp
// projects never silently target DefaultMCPDaemonTCP (127.0.0.1:8443).
func ensureProjectIDEConfigsWithTCP(projectRoot, tcpAddr string, logger logging.Logger) error {
	validatedAddr, err := validateMCPTCPAddr(tcpAddr, true)
	if err != nil {
		return err
	}
	if strings.TrimSpace(projectRoot) == "" {
		return errfmt.Errorf("project root is required to write IDE MCP configs")
	}
	if instErr := mcppkg.AutoInstallProjectOnly(projectRoot, logger); instErr != nil {
		logging.Fluent(logger).Warn("mcp.json AutoInstallProjectOnly incomplete").
			WithError(instErr).
			Log()
	}
	return syncProjectIDEConfigsTCPAddr(projectRoot, validatedAddr, logger)
}

// syncProjectIDEConfigsTCPAddr rewrites project-local JSON IDE MCP configs so
// ZQK daemon-adapter entries carry the resolved tcpAddr instead of the default.
func syncProjectIDEConfigsTCPAddr(projectRoot, tcpAddr string, logger logging.Logger) error {
	configs := ide.FindConfigs("", projectRoot)
	ideNames := make([]string, 0, len(configs))
	for name := range configs {
		ideNames = append(ideNames, name)
	}
	sort.Strings(ideNames)

	for _, ideName := range ideNames {
		configPath := configs[ideName]
		if !ide.IsWorkspaceConfig(ideName, projectRoot, configPath) {
			continue
		}
		if !isNativeJSONMCPConfigPath(configPath) || !fileutil.Exists(configPath) {
			continue
		}
		updated, err := rewriteIDEConfigTCPAddr(configPath, tcpAddr)
		if err != nil {
			return err
		}
		if updated {
			logging.Fluent(logger).Info("Synchronized IDE MCP config TCP address").
				IDE(ideName).
				Path(configPath).
				String("addr", tcpAddr).
				Log()
		}
	}
	return nil
}

func isNativeJSONMCPConfigPath(configPath string) bool {
	norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(configPath)))
	if !strings.HasSuffix(norm, ".json") {
		return false
	}
	return norm != ".zed/settings.json" &&
		!strings.HasSuffix(norm, "/.zed/settings.json") &&
		norm != "zed/settings.json" &&
		!strings.HasSuffix(norm, "/zed/settings.json")
}

func rewriteIDEConfigTCPAddr(configPath, tcpAddr string) (bool, error) {
	data, err := fileutil.ReadFile(configPath)
	if err != nil {
		return false, errfmt.Newf("read IDE MCP config %s", configPath).Wrap(err)
	}
	rawConfig := make(map[string]any)
	if err := json.Unmarshal(data, &rawConfig); err != nil {
		return false, errfmt.Newf("parse IDE MCP config %s", configPath).Wrap(err)
	}
	serversRaw, ok := rawConfig["mcpServers"].(map[string]any)
	if !ok {
		return false, nil
	}

	exeName := brand.ExecutableName()
	changed := false
	for serverKey, entryVal := range serversRaw {
		if serverKey != exeName && !strings.HasPrefix(serverKey, exeName+"-") {
			continue
		}
		entryMap, ok := entryVal.(map[string]any)
		if !ok {
			continue
		}
		argsRaw, ok := entryMap["args"].([]any)
		if !ok {
			continue
		}
		updatedArgs, entryChanged := rewriteTCPArgs(argsRaw, tcpAddr)
		if entryChanged {
			entryMap["args"] = updatedArgs
			serversRaw[serverKey] = entryMap
			changed = true
		}
	}
	if !changed {
		return false, nil
	}

	rawConfig["mcpServers"] = serversRaw
	out, err := json.MarshalIndent(rawConfig, "", "  ")
	if err != nil {
		return false, errfmt.Newf("marshal IDE MCP config %s", configPath).Wrap(err)
	}
	out = bytes.ReplaceAll(out, []byte(`\u0026`), []byte("&"))
	out = bytes.ReplaceAll(out, []byte(`\u003e`), []byte(">"))
	out = bytes.ReplaceAll(out, []byte(`\u003c`), []byte("<"))
	if err := fileutil.WriteStandardFile(configPath, out); err != nil {
		return false, errfmt.Newf("write IDE MCP config %s", configPath).Wrap(err)
	}
	return true, nil
}

func rewriteTCPArgs(argsRaw []any, tcpAddr string) ([]any, bool) {
	out := make([]any, len(argsRaw))
	copy(out, argsRaw)

	changed := false
	foundTCP := false
	usesDaemonBridge := false

	for i := 0; i < len(out); i++ {
		arg, ok := out[i].(string)
		if !ok {
			continue
		}
		switch arg {
		case "ide-adapter", "cursor-adapter", "proxy":
			usesDaemonBridge = true
		case "--tcp":
			foundTCP = true
			if i+1 < len(out) {
				cur, ok := out[i+1].(string)
				if !ok || cur != tcpAddr {
					out[i+1] = tcpAddr
					changed = true
				}
				i++
			} else {
				out = append(out, tcpAddr)
				changed = true
			}
		default:
			if strings.HasPrefix(arg, "--tcp=") {
				foundTCP = true
				want := "--tcp=" + tcpAddr
				if arg != want {
					out[i] = want
					changed = true
				}
			}
		}
	}

	if usesDaemonBridge && !foundTCP {
		out = append(out, "--tcp", tcpAddr)
		changed = true
	}
	return out, changed
}

// ensureMCPGitignoreHygiene ensures projectRoot/.gitignore ignores MCP daemon
// runtime secrets (.zqk/mcp/daemon.token) and PID files (.zqk/mcp/daemon-*.pid).
func ensureMCPGitignoreHygiene(projectRoot string) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	contentBytes, err := fileutil.ReadFile(gitignorePath)
	if err != nil && !fileutil.IsNotExist(err) {
		return errfmt.Newf("read .gitignore %s", gitignorePath).Wrap(err)
	}

	content := string(contentBytes)
	existing := make(map[string]bool)
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			existing[trimmed] = true
			existing[strings.TrimPrefix(trimmed, "/")] = true
		}
	}

	var missing []string
	for _, pat := range mcpRuntimeGitignorePatterns {
		cleanPat := strings.TrimPrefix(pat, "/")
		if !existing[pat] && !existing[cleanPat] && !existing["/"+cleanPat] {
			missing = append(missing, pat)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	var b strings.Builder
	b.WriteString(content)
	if content != "" {
		if !strings.HasSuffix(content, "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("# ZQK MCP Daemon Runtime Secrets & PIDs\n")
	for _, pat := range missing {
		b.WriteString(pat)
		b.WriteByte('\n')
	}
	if err := fileutil.WriteStandardFile(gitignorePath, []byte(b.String())); err != nil {
		return errfmt.Newf("write .gitignore %s", gitignorePath).Wrap(err)
	}
	return nil
}
