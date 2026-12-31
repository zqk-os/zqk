package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestUserConfig_IsolatedSaveAndLoadInitNoStarter(t *testing.T) {
	cfgPath := WithIsolatedUserConfigDir(t)

	// Default when absent must be false.
	assert.False(t, UserInitNoStarterEnabled())

	// Save init.no_starter: true into isolated ~/.config/zqk/config.yaml.
	require.NoError(t, SetUserInitNoStarter(true))
	assert.True(t, fileutil.Exists(cfgPath))
	assert.True(t, UserInitNoStarterEnabled())

	// Unrelated keys in config.yaml must be preserved on subsequent updates.
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte("custom_key: keep_me\ninit:\n  no_starter: true\n"), paths.FilePerm600))
	require.NoError(t, SetUserInitNoStarter(false))

	raw, err := fileutil.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "custom_key: keep_me")
	assert.False(t, UserInitNoStarterEnabled())
}

func TestUserConfig_XDGAndLegacyFallback(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv(envXDGConfigHome, filepath.Join(tmpHome, ".config"))
	t.Setenv(envZQKConfigDir, "")

	resolved, err := UserConfigPath()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(tmpHome, ".config", "zqk", "config.yaml"), resolved)

	// Legacy ~/.zqk/config/config.yaml fallback when ~/.config/zqk/config.yaml is absent.
	legacyPath := filepath.Join(tmpHome, paths.ProjectDataDir, paths.ConfigDir, "config.yaml")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(legacyPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(legacyPath, []byte("init:\n  no_starter: true\n"), paths.FilePerm600))
	assert.True(t, UserInitNoStarterEnabled())

	// Primary XDG config overrides legacy fallback when present.
	require.NoError(t, SetUserInitNoStarter(false))
	assert.False(t, UserInitNoStarterEnabled())
}

func TestUserConfig_GuardBlocksHostWriteDuringTest(t *testing.T) {
	realHome, err := os.UserHomeDir()
	require.NoError(t, err)
	hostPath := filepath.Join(realHome, ".config", "zqk", "config.yaml")
	if strings.HasPrefix(resolvePathForTempGuard(hostPath), resolvePathForTempGuard(os.TempDir())) {
		t.Skip("HOME already resolves under os.TempDir()")
	}
	err = GuardHostUserConfigWrite(hostPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to write host user config")
}

func TestUserConfig_BlankHomeAndDotConfigDir(t *testing.T) {
	t.Setenv(envZQKConfigDir, "")
	t.Setenv(envXDGConfigHome, "")
	t.Setenv("HOME", "   ")

	_, err := UserConfigPath()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty user home directory")

	// ZQK_CONFIG_DIR="." cleans to "." and is skipped by userConfigReadPaths.
	t.Setenv(envZQKConfigDir, ".")
	paths := userConfigReadPaths()
	for _, p := range paths {
		assert.NotEqual(t, ".", p)
	}
}
