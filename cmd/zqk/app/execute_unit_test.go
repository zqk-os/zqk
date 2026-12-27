package app

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
)

// executeWithArgs runs Execute with args and restores os.Args and the process-wide executable
// name afterwards. Execute brands the process from argv[0]; a leaked "zgrep" name re-keys every
// later zqkenv lookup (ZGREP_TEST_ROOT, ZGREP_PROJECT_ROOT) for the rest of the package run.
func executeWithArgs(t *testing.T, args ...string) {
	t.Helper()
	origArgs := os.Args
	origExecName := brand.ExecutableName()
	t.Cleanup(func() {
		os.Args = origArgs
		brand.SetExecutableName(origExecName)
	})
	os.Args = args
	Execute()
}

func TestExecute_Version(t *testing.T) {
	executeWithArgs(t, "zqk", "version")
}

func TestExecute_Help(t *testing.T) {
	executeWithArgs(t, "zqk", "--help")
}

func TestExecute_ZgrepPrefix(t *testing.T) {
	origPrefix := brand.EnvPrefix()
	t.Run("zgrep", func(t *testing.T) {
		executeWithArgs(t, "zgrep", "--help")
		require.Equal(t, "ZGREP", brand.EnvPrefix())
	})
	require.Equal(t, origPrefix, brand.EnvPrefix(), "zgrep branding must not leak past the test")
}
