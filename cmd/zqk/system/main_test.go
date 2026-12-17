package system

import (
	"os"
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestMain(m *testing.M) {
	os.Exit(runWithIsolatedSystemTestEnv(m))
}

func runWithIsolatedSystemTestEnv(m *testing.M) int {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if err := preserveGoToolchainEnvForSystemTests(); err != nil {
		logging.Fluent(logger).Error("failed to preserve Go toolchain env for system tests", err).Log()
		return 1
	}

	tmpHome, err := fileutil.MkdirTemp("", "zqk-system-test-home-*")
	if err != nil {
		logging.Fluent(logger).Error("failed to create isolated system test home", err).Log()
		return 1
	}
	defer func() {
		if rmErr := fileutil.RemoveAll(tmpHome); rmErr != nil {
			logging.Fluent(logger).Warn("failed to remove isolated system test home").WithError(rmErr).Log()
		}
	}()

	// Isolate CAS index write queues per project root to prevent contention
	// and livelocks in parallel tests.
	caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()

	// Set ZQK_TEST_ROOT globally to indicate we are running inside tests,
	// which increases the stuck watchdog timeout to 180s and avoids false-positive stuck exits.
	// Find actual project root to avoid resolving paths relative to "true".
	root := resolveSystemTestRoot()

	for _, kv := range [][2]string{
		{"HOME", tmpHome},
		{"XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config")},
		{"APPDATA", filepath.Join(tmpHome, "AppData", "Roaming")},
		{"USERPROFILE", tmpHome},
		{zqkenv.PrivilegedWriterSocket().Name(), zqkenv.UnreachableTestSocketPath()},
		{zqkenv.TestRoot().Name(), root},
	} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			logging.Fluent(logger).Error("failed to set isolated system test env", err).String("key", kv[0]).Log()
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
			logging.Fluent(logger).Error("failed to unset isolated system test env", err).String("key", key).Log()
			return 1
		}
	}

	return m.Run()
}

func resolveSystemTestRoot() string {
	dir, err := fileutil.Getwd()
	if err != nil {
		return "true"
	}
	for {
		if _, statErr := fileutil.Stat(filepath.Join(dir, paths.ProjectDataDir)); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "true"
		}
		dir = parent
	}
}

func preserveGoToolchainEnvForSystemTests() error {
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

func TestTestMainFiles_ASTAuditorClean(t *testing.T) {
	t.Parallel()
	assertDoctorFilesASTAuditorClean(t, "main_test.go", filepath.Join("..", "app", "main_test.go"))
}
