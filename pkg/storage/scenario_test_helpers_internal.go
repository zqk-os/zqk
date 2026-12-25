//go:build !production
// +build !production

package storage

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// runIsolatedCLICommand creates an *exec.Cmd configured with the scenario root's subprocess environment.
func RunIsolatedCLICommand(binaryPath string, args []string, scenarioDir string) *exec.Cmd {
	cmd := exec.Command(binaryPath, args...) //nolint:gosec // G204: scenario test helper executing built CLI binary with controlled arguments
	cmd.Dir = scenarioDir
	cmd.Env = zqkenv.SubprocessEnvironWithTestRoot(scenarioDir)
	return cmd
}

// copyScenarioTreeForTest copies a directory tree from src to dst (same behavior as pkg/testing.CopyDir).
func copyScenarioTreeForTest(src, dst string) error {
	return safepath.CopyDir(src, dst)
}

// scenarioTestEnv mirrors pkg/testing.ScenarioTestEnvironment for isolated test-scenarios copies.
type scenarioTestEnv struct {
	ScenarioName string
	SourceDir    string
	TestRoot     string
	ScenarioRoot string
}

// setupScenarioTestEnvironmentForTest copies test-scenarios/<name> from the module root into t.TempDir()
// and sets ZQK_TEST_ROOT to the isolated scenario root via [testing.T.Setenv].
func SetupScenarioTestEnvironmentForTest(t *testing.T, scenarioName string) *scenarioTestEnv {
	t.Helper()
	modRoot := moduleRootFromGoEnv(t)
	sourceDir := filepath.Join(modRoot, "test-scenarios", scenarioName)
	fi, err := fileutil.Stat(sourceDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			t.Skipf("scenario directory does not exist: %s", sourceDir)
		}
		t.Fatalf("stat scenario: %v", err)
	}
	if !fi.IsDir() {
		t.Fatalf("scenario path is not a directory: %s", sourceDir)
	}
	testRoot := t.TempDir()
	scenarioRoot := filepath.Join(testRoot, scenarioName)
	if err := copyScenarioTreeForTest(sourceDir, scenarioRoot); err != nil {
		t.Fatalf("copy scenario: %v", err)
	}
	t.Setenv(zqkenv.TestRoot().Name(), scenarioRoot)
	// Strip .zqk / process layout under the scenario root before t.TempDir cleanup (BLI-177483); same
	// pipeline stage as storage TempProjectTeardown when no FileObjectStorage is opened (e.g. CLI-only tests).
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(scenarioRoot); err != nil {
			t.Logf("scenario isolated root strip: %v", err)
		}
	})
	return &scenarioTestEnv{
		ScenarioName: scenarioName,
		SourceDir:    sourceDir,
		TestRoot:     testRoot,
		ScenarioRoot: scenarioRoot,
	}
}

// MustBootstrapScenarioRootForCLIForTest mirrors pkg/testing.MustBootstrapScenarioRootForCLI.
func MustBootstrapScenarioRootForCLIForTest(t *testing.T, scenarioRoot string) {
	t.Helper()
	mod := moduleRootFromGoEnv(t)
	bootstrapTestRootFromProjectRoot(t, scenarioRoot, mod)
}
