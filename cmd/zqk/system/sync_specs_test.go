package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func downgradeSchedulerJobSpecToV093(t *testing.T, projectRoot string) string {
	t.Helper()
	schedSpecPath := filepath.Join(projectRoot, paths.ProcessInternalDir, "objects", "kernel", schedulerJobSpecFile)
	origBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	require.Contains(t, string(origBytes), scheduler.JobTypeCapHeartbeat)

	stale := strings.ReplaceAll(string(origBytes), "        - cap_heartbeat\n", "")
	stale = strings.ReplaceAll(stale, scheduler.JobTypeCapHeartbeat, "")
	require.NotContains(t, stale, scheduler.JobTypeCapHeartbeat)
	require.NoError(t, fileutil.WriteFile(schedSpecPath, []byte(stale), paths.FilePerm600))
	return schedSpecPath
}

func TestSyncSpecsCommand_DryRunAndLiveSync(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, bootstrap.ExtractTo(root, nil, true))
	schedSpecPath := downgradeSchedulerJobSpecToV093(t, root)

	// 1. --dry-run reports outdated specs and returns error without modifying disk.
	{
		cmd := NewSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(syncSpecsFlagDryRun, "true"))

		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, out.String(), "scheduler_job.yaml")
		assert.Contains(t, out.String(), "zqk system sync-specs")

		raw, readErr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, readErr)
		assert.NotContains(t, string(raw), scheduler.JobTypeCapHeartbeat, "dry-run must not modify disk")
	}

	// 2. Live sync updates the stale spec on disk.
	{
		cmd := NewSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)

		require.NoError(t, cmd.RunE(cmd, nil))
		assert.Contains(t, out.String(), "Synced")
		assert.Contains(t, out.String(), "scheduler_job.yaml")

		raw, readErr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, readErr)
		assert.Contains(t, string(raw), scheduler.JobTypeCapHeartbeat)
	}

	// 3. Subsequent --dry-run succeeds with 0 outdated files.
	{
		cmd := NewSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(syncSpecsFlagDryRun, "true"))

		require.NoError(t, cmd.RunE(cmd, nil))
		assert.Contains(t, out.String(), "up to date")
	}
}

func TestCheckSpecsFreshness_StaleAndFresh(t *testing.T) {
	t.Parallel()

	t.Run("missing scheduler_job.yaml emits no warning", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		assert.Empty(t, checkBuiltinSpecsFreshness(root))
	})

	t.Run("stale scheduler_job.yaml emits Tier-2 warning recommending sync-specs", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, bootstrap.ExtractTo(root, nil, true))
		downgradeSchedulerJobSpecToV093(t, root)

		results := appendBuiltinSpecsFreshnessResults(nil, root, nil)
		require.Len(t, results, 1)
		assert.Equal(t, staleSpecsObjID, results[0].ObjectID)
		require.Len(t, results[0].Issues, 1)
		issue := results[0].Issues[0]
		assert.Equal(t, 2, issue.Tier)
		assert.Equal(t, categorySpecFreshness, issue.Category)
		assert.Contains(t, issue.Message, scheduler.JobTypeCapHeartbeat)
		assert.Contains(t, issue.Message, "zqk system sync-specs")
		assert.Equal(t, paths.CLIInvocation("system sync-specs"), issue.FixCommand)
	})

	t.Run("fresh scheduler_job.yaml emits no warning", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, bootstrap.ExtractTo(root, nil, true))
		assert.Empty(t, appendBuiltinSpecsFreshnessResults(nil, root, nil))
	})
}
