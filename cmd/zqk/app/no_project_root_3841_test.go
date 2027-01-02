package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCLI_NoProjectRoot_RefusesAndCreatesNoZqkArtifacts_3841(t *testing.T) {
	home := isolateAppTestHostEnv(t)

	cases := []struct {
		name string
		args []string
	}{
		{name: "agent_boot", args: []string{"agent", "boot"}},
		{name: "go", args: []string{"go"}},
		{name: "agent_prepare_context", args: []string{"agent", "prepare-context", "--persona-ref", "PER-DEFAULT-AGENT", "--description", "x"}},
		{name: "object_list", args: []string{"object", "list"}},
		{name: "system_check", args: []string{"system", "check"}},
		{name: "workflow_whats_next", args: []string{"workflow", "whats-next"}},
		{name: "mcp_serve", args: []string{"mcp", "serve"}},
	}

	for _, envMode := range []string{"unset", "explicit_non_project"} {
		for _, tc := range cases {
			t.Run(tc.name+"/"+envMode, func(t *testing.T) {
				parent := t.TempDir()
				child := filepath.Join(parent, "one")
				require.NoError(t, fileutil.MkdirAll(filepath.Join(child, paths.ProjectDataDir), 0o755))

				cmdArgs := append([]string{"-test.run=^TestMetricsFlushHelperProcess$", "--"}, tc.args...)
				cmd := testkit.ManagedCommand(t, context.Background(), os.Args[0], cmdArgs...)
				cmd.Dir = parent

				projectRootEnv := ""
				if envMode == "explicit_non_project" {
					projectRootEnv = parent
				}
				cmd.Env = zqkenv.SubprocessEnvironWithTestRootAndExtras(
					"",
					metricsFlushHelperEnv+"=1",
					"HOME="+home,
					"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
					"ZQK_CONFIG_DIR=",
					"ZQK_TEST_ROOT=",
					"ZQK_PROJECT_ROOT="+projectRootEnv,
					"ZQK_SESSION_ID=",
					"ZQK_STORAGE_TYPE=",
					"ZQK_API_KEY=",
				)

				out, err := cmd.CombinedOutput()
				require.Error(t, err, "expected non-zero exit for %v (%s), output:\n%s", tc.args, envMode, string(out))
				assert.False(t, fileutil.Exists(filepath.Join(parent, paths.ProjectDataDir)),
					"%v (%s) must not create .zqk (or metrics/wal/state/process) in non-project dir; output:\n%s",
					tc.args, envMode, string(out))
				assert.True(t, fileutil.Exists(filepath.Join(child, paths.ProjectDataDir)),
					"child project .zqk must remain intact")
			})
		}
	}
}
