package system

import (
	"os"
	"path/filepath"
	"testing"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMain(m *testing.M) {
	os.Exit(runWithIsolatedSystemTestEnv(m))
}

func runWithIsolatedSystemTestEnv(m *testing.M) int {
	preserveGoToolchainEnvForSystemTests()

	tmpHome, err := fileutil.MkdirTemp("", "zqk-system-test-home-*")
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

	// Isolate CAS index write queues per project root to prevent contention
	// and livelocks in parallel tests.
	caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()

	// Set ZQK_TEST_ROOT globally to indicate we are running inside tests,
	// which increases the stuck watchdog timeout to 180s and avoids false-positive stuck exits.
	// Find actual project root to avoid resolving paths relative to "true".
	root := ""
	if dir, err := fileutil.Getwd(); err == nil {
		for {
			if _, err := fileutil.Stat(filepath.Join(dir, paths.ProjectDataDir)); err == nil {
				root = dir
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if root == "" {
		root = "true" // fallback
	}
	zqkenv.OSEnvSetter(zqkenv.TestRoot().Name(), root)

	return m.Run()
}

func preserveGoToolchainEnvForSystemTests() {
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
