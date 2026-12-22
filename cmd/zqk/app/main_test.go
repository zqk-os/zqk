package app

import (
	"os"
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/testutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestMain(m *testing.M) {
	os.Exit(runWithIsolatedAppTestEnv(m))
}

func runWithIsolatedAppTestEnv(m *testing.M) int {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if err := preserveGoToolchainEnvForIsolatedHome(); err != nil {
		logging.Fluent(logger).Error("failed to preserve Go toolchain env for app tests", err).Log()
		return 1
	}

	tmpHome, err := fileutil.MkdirTemp("", "zqk-app-test-home-*")
	if err != nil {
		logging.Fluent(logger).Error("failed to create isolated app test home", err).Log()
		return 1
	}
	defer func() {
		if rmErr := fileutil.RemoveAll(tmpHome); rmErr != nil {
			logging.Fluent(logger).Warn("failed to remove isolated app test home").WithError(rmErr).Log()
		}
	}()

	for _, kv := range [][2]string{
		{"HOME", tmpHome},
		{"XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config")},
		{"APPDATA", filepath.Join(tmpHome, "AppData", "Roaming")},
		{"USERPROFILE", tmpHome},
		{zqkenv.PrivilegedWriterSocket().Name(), zqkenv.UnreachableTestSocketPath()},
	} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			logging.Fluent(logger).Error("failed to set isolated app test env", err).String("key", kv[0]).Log()
			return 1
		}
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
		if err := os.Unsetenv(key); err != nil {
			logging.Fluent(logger).Error("failed to unset isolated app test env", err).String("key", key).Log()
			return 1
		}
	}

	EnsureAppBootstrapped()
	return m.Run()
}

func preserveGoToolchainEnvForIsolatedHome() error {
	realHome := os.Getenv("HOME")
	if os.Getenv("GOCACHE") == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
			if setErr := os.Setenv("GOCACHE", filepath.Join(cacheDir, "go-build")); setErr != nil {
				return setErr
			}
		}
	}
	if realHome == "" {
		return nil
	}
	if os.Getenv("GOPATH") == "" {
		if err := os.Setenv("GOPATH", filepath.Join(realHome, "go")); err != nil {
			return err
		}
	}
	if os.Getenv("GOMODCACHE") == "" {
		if err := os.Setenv("GOMODCACHE", filepath.Join(os.Getenv("GOPATH"), "pkg", "mod")); err != nil {
			return err
		}
	}
	return nil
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
