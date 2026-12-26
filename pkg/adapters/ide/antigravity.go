package ide

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// AntigravityAdapter implements Adapter for Google Antigravity / Gemini.
type AntigravityAdapter struct{}

func init() {
	Register(&AntigravityAdapter{})
}

func (a *AntigravityAdapter) Name() string   { return "Antigravity" }
func (a *AntigravityAdapter) Vendor() string { return "google" }

func (a *AntigravityAdapter) WorkspaceConfig(projectRoot string) (string, string) {
	return "", ""
}

func (a *AntigravityAdapter) GlobalConfigs(homeDir string) map[string]string {
	if homeDir == "" {
		return nil
	}
	out := make(map[string]string)
	cliCfg := filepath.Join(homeDir, ".gemini", "config", "mcp_config.json")
	if fileutil.Exists(cliCfg) || fileutil.Exists(filepath.Dir(cliCfg)) {
		out["Gemini (Global)"] = cliCfg
	}
	agyCfg := filepath.Join(homeDir, ".gemini", "antigravity", "mcp_config.json")
	if fileutil.Exists(agyCfg) {
		out["Antigravity (Global)"] = agyCfg
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *AntigravityAdapter) SearchDirs(homeDir, goos, appData string) []string {
	if homeDir == "" {
		return nil
	}
	return []string{
		filepath.Join(homeDir, ".gemini"),
	}
}

func (a *AntigravityAdapter) KnownFiles() map[string]string {
	return map[string]string{
		"mcp_config.json": "Global Daemon (AGY/Windsurf)",
	}
}

func (a *AntigravityAdapter) IsForeign(ideName, configPath string) bool {
	p := strings.ToLower(filepath.ToSlash(strings.TrimSpace(configPath)))
	if strings.HasPrefix(p, ".gemini/") || strings.Contains(p, "/.gemini/") {
		return true
	}
	return strings.Contains(ideName, "AGY")
}

func (a *AntigravityAdapter) IsStdioAdapter(ideName, configPath string) bool {
	return false
}
