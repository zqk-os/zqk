package testkit

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupFakeDockerForGraphCleanup(t *testing.T, stopExitCode int) string {
	t.Helper()
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "docker.log")
	dockerPath := filepath.Join(binDir, "docker")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$1" >> %q
case "$1" in
  info) exit 0 ;;
  ps) printf 'zqk-test-memgraph\n'; exit 0 ;;
  stop) exit %d ;;
  *) exit 0 ;;
esac
`, logPath, stopExitCode)
	require.NoError(t, fileutil.WriteFile(dockerPath, []byte(script), paths.FilePerm755))
	t.Setenv("PATH", binDir)
	return logPath
}

func TestPlan372Group12_PrepareGraphConnectionCleanup(t *testing.T) {
	cases := []struct {
		name         string
		stopExitCode int
	}{
		{name: "cleanup_succeeds", stopExitCode: 0},
		{name: "cleanup_logs_error_on_stop_failure", stopExitCode: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ZQK_GRAPH_ENABLED", "true")
			logPath := setupFakeDockerForGraphCleanup(t, tc.stopExitCode)

			var subFailed bool
			var subSkipped bool
			t.Run("invoke", func(subT *testing.T) {
				subT.Cleanup(func() {
					subFailed = subT.Failed()
					subSkipped = subT.Skipped()
				})
				pool := PrepareGraphConnectionForTest(subT)
				require.NotNil(subT, pool)
				require.NoError(subT, pool.Close())
			})

			assert.False(t, subFailed, "PrepareGraphConnectionForTest should not fail")
			assert.False(t, subSkipped, "PrepareGraphConnectionForTest should not skip")

			logBytes, err := fileutil.ReadFile(logPath)
			require.NoError(t, err)
			assert.Contains(t, strings.Split(strings.TrimSpace(string(logBytes)), "\n"), "stop")
		})
	}
}
