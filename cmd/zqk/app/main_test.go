package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/testutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestMain(m *testing.M) {
	os.Exit(runWithIsolatedAppTestEnv(m))
}

func runWithIsolatedAppTestEnv(m *testing.M) int {
	preserveGoToolchainEnvForIsolatedHome()

	tmpHome, err := fileutil.MkdirTemp("", "zqk-app-test-home-*")
	if err == nil {
		defer func() { _ = fileutil.RemoveAll(tmpHome) }()
		_ = os.Setenv("HOME", tmpHome)
		_ = os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
		_ = os.Setenv("APPDATA", filepath.Join(tmpHome, "AppData", "Roaming"))
		_ = os.Setenv("USERPROFILE", tmpHome)
	}

	for _, key := range []string{
		"ZQK_CONFIG_DIR",
		zqkenv.ProjectRoot().Name(),
		"ZQK_PROJECT_ROOT",
		zqkenv.SessionID().Name(),
		"ZQK_SESSION_ID",
		"ZQK_STORAGE_TYPE",
		zqkenv.APIKey().Name(),
		"ZQK_API_KEY",
	} {
		_ = os.Unsetenv(key)
	}
	zqkenv.OSEnvSetter(zqkenv.PrivilegedWriterSocket().Name(), zqkenv.UnreachableTestSocketPath())

	return m.Run()
}

func preserveGoToolchainEnvForIsolatedHome() {
	realHome := os.Getenv("HOME")
	if os.Getenv("GOCACHE") == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
			_ = os.Setenv("GOCACHE", filepath.Join(cacheDir, "go-build"))
		}
	}
	if realHome != "" {
		if os.Getenv("GOPATH") == "" {
			_ = os.Setenv("GOPATH", filepath.Join(realHome, "go"))
		}
		if os.Getenv("GOMODCACHE") == "" {
			_ = os.Setenv("GOMODCACHE", filepath.Join(os.Getenv("GOPATH"), "pkg", "mod"))
		}
	}
}

// isolateAppInternalTestHostEnv gives each package-app test a fresh HOME, XDG_CONFIG_HOME,
// and cleared host ZQK_* overrides so tests never mutate ~/.zqk/credentials or $ZQK_PROJECT_ROOT.
func isolateAppInternalTestHostEnv(t testing.TB) string {
	t.Helper()
	home := testutil.IsolateHome(t)
	t.Setenv("ZQK_CONFIG_DIR", "")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv(zqkenv.SessionID().Name(), "")
	t.Setenv("ZQK_SESSION_ID", "")
	t.Setenv("ZQK_STORAGE_TYPE", "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv("ZQK_API_KEY", "")
	return home
}
