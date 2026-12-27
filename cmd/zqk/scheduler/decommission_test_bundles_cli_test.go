package scheduler

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestClearIssuesCmd_LeavesHealthJSONLIntact(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	schedpkg.ReportIssue(proj.Root, "SCH-run-decom-cli", schedpkg.JobTypeRunWrapper, "test_fail")
	healthPath := schedpkg.TestBundlesHealthFilePath(proj.Root)
	healthLine := `{"timestamp":"2026-12-27T10:00:00Z","job_id":"SCH-run-decom-cli","test_outcome":"test_fail","bundle_command_fingerprint":"fp-cli"}` + "\n"
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	require.NoError(t, fileutil.WriteSecureFile(healthPath, []byte(healthLine)))

	out, err := executeSchedulerCmd(t, NewClearIssuesCmd(), nil, proj.Root)
	require.NoError(t, err)
	assert.Contains(t, out, "Scheduler issues cleared successfully")

	payload, err := schedpkg.ReadIssues(proj.Root)
	require.NoError(t, err)
	assert.Empty(t, payload.Issues)
	got, err := fileutil.ReadFile(healthPath)
	require.NoError(t, err)
	assert.Equal(t, healthLine, string(got))
}

func subcommandNames(cmd *cobra.Command) map[string]bool {
	out := map[string]bool{}
	for _, c := range cmd.Commands() {
		out[c.Name()] = true
	}
	return out
}

func TestSchedulerCmd_DecommissionedTestBundleCommandsAbsent(t *testing.T) {
	sched := subcommandNames(NewSchedulerCmd())
	require.True(t, sched["clear-issues"], "scheduler subcommands: %v", sched)
	require.True(t, sched["test-failures"], "studio subcommands must be registered: %v", sched)
	assert.False(t, sched["bundle-progress"])
	assert.False(t, sched["issues-bundle-health"])

	testFailures := subcommandNames(NewTestFailuresCmd())
	require.True(t, testFailures["health"], "test-failures subcommands: %v", testFailures)
	assert.False(t, testFailures["criteria-evidence"])
}
