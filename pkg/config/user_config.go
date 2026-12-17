package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	strutil "github.com/zqk-os/zqk/pkg/stringutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	envZQKConfigDir   = "ZQK_CONFIG_DIR"
	envXDGConfigHome  = "XDG_CONFIG_HOME"
	envZQKTesting     = "ZQK_TESTING"
	userConfigDirName = "zqk"
	userConfigFile    = "config.yaml"
)

// UserInitConfig stores persistent user-level preferences for project initialization.
type UserInitConfig struct {
	NoStarter *bool `yaml:"no_starter,omitempty" json:"no_starter,omitempty"`
}

// UserConfig represents user-level configuration persisted in ~/.config/zqk/config.yaml.
type UserConfig struct {
	Init      UserInitConfig `yaml:"init,omitempty" json:"init,omitempty"`
	NoStarter *bool          `yaml:"no_starter,omitempty" json:"no_starter,omitempty"`
}

// EffectiveNoStarter reports whether user-level preferences opt out of starter spine seeding.
func (u *UserConfig) EffectiveNoStarter() bool {
	if u == nil {
		return false
	}
	if u.Init.NoStarter != nil {
		return *u.Init.NoStarter
	}
	if u.NoStarter != nil {
		return *u.NoStarter
	}
	return false
}

// UserConfigPath returns the primary user-level config file path:
// $ZQK_CONFIG_DIR/config.yaml, else $XDG_CONFIG_HOME/zqk/config.yaml,
// else ~/.config/zqk/config.yaml.
func UserConfigPath() (string, error) {
	if cfgDir := strings.TrimSpace(os.Getenv(envZQKConfigDir)); cfgDir != "" {
		return filepath.Join(cfgDir, userConfigFile), nil
	}
	if xdg := strings.TrimSpace(os.Getenv(envXDGConfigHome)); xdg != "" {
		return filepath.Join(xdg, userConfigDirName, userConfigFile), nil
	}
	homeDir, err := fileutil.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home directory: %w", err)
	}
	if err := strutil.ErrorOnBlank(homeDir, "empty user home directory"); err != nil {
		return "", err
	}
	return filepath.Join(homeDir, ".config", userConfigDirName, userConfigFile), nil
}

// userConfigReadPaths returns candidate user config paths in precedence order.
func userConfigReadPaths() []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(p string) {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	if primary, err := UserConfigPath(); err == nil {
		add(primary)
	}
	if homeDir, err := fileutil.UserHomeDir(); err == nil && strings.TrimSpace(homeDir) != "" {
		add(filepath.Join(homeDir, ".config", userConfigDirName, userConfigFile))
		add(filepath.Join(homeDir, paths.ProjectDataDir, paths.ConfigDir, userConfigFile))
	}
	return out
}

// LoadUserConfig loads the user-level configuration from the highest-precedence existing file.
// Returns an empty UserConfig and nil error if no user config file exists.
func LoadUserConfig() (*UserConfig, error) {
	for _, p := range userConfigReadPaths() {
		data, err := fileutil.ReadFile(p)
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read user config %s: %w", p, err)
		}
		cfg := &UserConfig{}
		if len(strings.TrimSpace(string(data))) == 0 {
			return cfg, nil
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse user config %s: %w", p, err)
		}
		return cfg, nil
	}
	return &UserConfig{}, nil
}

// UserInitNoStarterEnabled reports whether the user-level config opts out of starter spine seeding.
func UserInitNoStarterEnabled() bool {
	cfg, err := LoadUserConfig()
	if err != nil || cfg == nil {
		return false
	}
	return cfg.EffectiveNoStarter()
}

// SaveUserConfig persists user-level preferences to UserConfigPath(), preserving unrelated YAML keys.
// Under go test / ZQK_TESTING=1, writes outside os.TempDir() are refused to prevent host ~/.config pollution.
func SaveUserConfig(cfg *UserConfig) error {
	if cfg == nil {
		return fmt.Errorf("user config cannot be nil")
	}
	targetPath, err := UserConfigPath()
	if err != nil {
		return err
	}
	if err := GuardHostUserConfigWrite(targetPath); err != nil {
		return err
	}
	if err := fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm755); err != nil {
		return fmt.Errorf("create user config dir %s: %w", filepath.Dir(targetPath), err)
	}

	raw := make(map[string]any)
	if existing, readErr := fileutil.ReadFile(targetPath); readErr == nil && len(strings.TrimSpace(string(existing))) > 0 {
		if err := yaml.Unmarshal(existing, &raw); err != nil {
			return fmt.Errorf("parse existing user config %s: %w", targetPath, err)
		}
	}
	if raw == nil {
		raw = make(map[string]any)
	}

	if cfg.Init.NoStarter != nil {
		initSection, _ := raw["init"].(map[string]any)
		if initSection == nil {
			initSection = make(map[string]any)
		}
		initSection["no_starter"] = *cfg.Init.NoStarter
		raw["init"] = initSection
	}
	if cfg.NoStarter != nil {
		raw["no_starter"] = *cfg.NoStarter
	}

	encoded, err := yaml.Marshal(raw)
	if err != nil {
		return fmt.Errorf("marshal user config %s: %w", targetPath, err)
	}
	return fileutil.WriteFileAtomic(targetPath, encoded, paths.FilePerm600)
}

// SetUserInitNoStarter updates init.no_starter in the user-level config file.
func SetUserInitNoStarter(enabled bool) error {
	return SaveUserConfig(&UserConfig{
		Init: UserInitConfig{
			NoStarter: &enabled,
		},
	})
}

// WithIsolatedUserConfigDir isolates HOME, XDG_CONFIG_HOME, and ZQK_CONFIG_DIR
// to a fresh per-test temporary directory so tests never read or mutate host ~/.config/zqk.
func WithIsolatedUserConfigDir(t testing.TB) string {
	t.Helper()
	tmpHome := t.TempDir()
	cfgDir := filepath.Join(tmpHome, ".config", userConfigDirName)
	t.Setenv("HOME", tmpHome)
	t.Setenv(envXDGConfigHome, filepath.Join(tmpHome, ".config"))
	t.Setenv(envZQKConfigDir, cfgDir)
	return filepath.Join(cfgDir, userConfigFile)
}

func isUserConfigTestProcess() bool {
	if testing.Testing() || zqkenv.IsInTest() || strings.TrimSpace(zqkenv.TestRoot().Get()) != "" {
		return true
	}
	if strings.TrimSpace(os.Getenv(envZQKTesting)) == "1" {
		return true
	}
	if len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test") {
		return true
	}
	return false
}

// GuardHostUserConfigWrite refuses to write user-level config outside os.TempDir() during tests.
func GuardHostUserConfigWrite(targetPath string) error {
	if !isUserConfigTestProcess() {
		return nil
	}
	resolvedTarget := resolvePathForTempGuard(targetPath)
	resolvedTemp := resolvePathForTempGuard(os.TempDir())
	if resolvedTarget != "" && resolvedTemp != "" && fileutil.IsPathWithinDir(resolvedTarget, resolvedTemp) {
		return nil
	}
	return fmt.Errorf(
		"refusing to write host user config %q under go test: isolate HOME / XDG_CONFIG_HOME / ZQK_CONFIG_DIR inside os.TempDir()",
		targetPath,
	)
}

func resolvePathForTempGuard(p string) string {
	cleaned := filepath.Clean(strings.TrimSpace(p))
	if cleaned == "" || cleaned == "." {
		return ""
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return cleaned
	}
	if resolvedParent := resolvePathForTempGuard(parent); resolvedParent != "" {
		return filepath.Join(resolvedParent, filepath.Base(cleaned))
	}
	return cleaned
}
