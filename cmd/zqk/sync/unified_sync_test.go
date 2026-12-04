package sync

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	syncpkg "github.com/zqk-os/zqk/pkg/adapters/sync"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func setTestFormatJSON(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	cmd.Flags().String("format", "", "output format")
	require.NoError(t, cmd.Flags().Set("format", string(cli.FormatJSON)))
}

func setupStaleSpecWorkspace(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, bootstrap.ExtractTo(root, nil, true))

	schedSpecPath := filepath.Join(root, paths.ProcessInternalDir, "objects", "kernel", "scheduler_job.yaml")
	origBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	require.Contains(t, string(origBytes), scheduler.JobTypeCapHeartbeat)

	stale := strings.ReplaceAll(string(origBytes), "        - cap_heartbeat\n", "")
	stale = strings.ReplaceAll(stale, scheduler.JobTypeCapHeartbeat, "")
	require.NoError(t, fileutil.WriteFile(schedSpecPath, []byte(stale), paths.FilePerm600))
	return root, schedSpecPath
}

func setupGitHooksWorkspace(t *testing.T, root string) (string, string) {
	t.Helper()
	templatesDir := filepath.Join(root, "tools", "git-hooks")
	hooksDir := filepath.Join(root, ".git", "hooks")
	require.NoError(t, fileutil.MkdirAll(templatesDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(hooksDir, paths.DirPerm755))

	hookTemplate := filepath.Join(templatesDir, "commit-msg")
	hookScript := "#!/bin/sh\n# managed test hook\nexit 0\n"
	require.NoError(t, fileutil.WriteFile(hookTemplate, []byte(hookScript), paths.FilePerm755))
	return hookTemplate, filepath.Join(hooksDir, "commit-msg")
}

func TestSyncCmd_UnifiedSubcommandsRegistered(t *testing.T) {
	t.Parallel()
	cmd := NewSyncCmd()
	registered := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		registered[sub.Name()] = true
	}
	for _, want := range []string{"all", "specs", "hooks", "github", "linear", "status"} {
		assert.True(t, registered[want], "expected subcommand %q to be registered on zqk sync", want)
	}
}

func TestSyncSpecs_DryRunAndLive(t *testing.T) {
	t.Parallel()

	root, schedSpecPath := setupStaleSpecWorkspace(t)

	// 1. Dry-run detects outdated spec without modifying disk.
	{
		cmd := newSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, out.String(), "scheduler_job.yaml")

		raw, readErr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, readErr)
		assert.NotContains(t, string(raw), scheduler.JobTypeCapHeartbeat, "dry-run must not mutate disk")
	}

	// 2. Live sync updates the stale spec and supports structured JSON output.
	{
		cmd := newSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)

		require.NoError(t, cmd.RunE(cmd, nil))

		var res bootstrap.SyncSpecsResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &res))
		assert.NotEmpty(t, res.Updated)

		raw, readErr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, readErr)
		assert.Contains(t, string(raw), scheduler.JobTypeCapHeartbeat)
	}

	// 3. Subsequent dry-run succeeds cleanly.
	{
		cmd := newSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.NoError(t, cmd.RunE(cmd, nil))
		assert.Contains(t, out.String(), "up to date")
	}
}

func TestSyncHooks_DryRunAndLive(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	_, installedHook := setupGitHooksWorkspace(t, root)

	// 1. Dry-run reports missing hook and fails without installing it.
	{
		cmd := newSyncHooksCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, out.String(), "commit-msg")

		_, statErr := fileutil.Stat(installedHook)
		assert.True(t, fileutil.IsNotExist(statErr), "dry-run must not install hook")
	}

	// 2. Live sync installs hook idempotently and emits JSON summary when requested.
	{
		cmd := newSyncHooksCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)

		require.NoError(t, cmd.RunE(cmd, nil))

		var res SyncHooksResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &res))
		assert.True(t, res.OK)
		assert.Contains(t, res.Updated, "commit-msg")

		info, statErr := fileutil.Stat(installedHook)
		require.NoError(t, statErr)
		assert.NotZero(t, info.Mode().Perm()&0o100, "installed hook must be executable")
	}

	// 3. Subsequent dry-run succeeds cleanly.
	{
		cmd := newSyncHooksCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.NoError(t, cmd.RunE(cmd, nil))
		assert.Contains(t, out.String(), "up to date")
	}
}

func TestSyncAll_DryRunAndLive(t *testing.T) {
	t.Parallel()

	root, _ := setupStaleSpecWorkspace(t)
	_, installedHook := setupGitHooksWorkspace(t, root)

	// 1. Dry-run reports both outdated specs and out-of-sync hooks in one pass.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		err := cmd.RunE(cmd, nil)
		require.Error(t, err)

		var summary SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &summary))
		assert.True(t, summary.DryRun)
		assert.False(t, summary.OK)
		assert.Greater(t, summary.SpecsOutdated, 0)
		assert.Greater(t, summary.HooksOutOfSync, 0)
	}

	// 2. Live `zqk sync all` updates both specs and hooks and reports ok: true.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)

		require.NoError(t, cmd.RunE(cmd, nil))

		var summary SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &summary))
		assert.False(t, summary.DryRun)
		assert.True(t, summary.OK)
		assert.Greater(t, summary.SpecsUpdated, 0)
		assert.Greater(t, summary.HooksUpdated, 0)

		_, statErr := fileutil.Stat(installedHook)
		require.NoError(t, statErr)
	}

	// 3. Subsequent `zqk sync all --dry-run` succeeds with ok: true and 0 updates needed.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.NoError(t, cmd.RunE(cmd, nil))

		var summary SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &summary))
		assert.True(t, summary.DryRun)
		assert.True(t, summary.OK)
		assert.Equal(t, 0, summary.SpecsOutdated)
		assert.Equal(t, 0, summary.HooksOutOfSync)
	}
}

func TestWriteAmbientIssuesSnapshot_RoundTripWithWhatsNext(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Now().UTC()
	items := []*syncpkg.BacklogItemSyncData{
		{
			ID:               "BLI-GH-1442",
			Status:           "planned",
			ExternalSource:   syncpkg.SourceGitHub,
			ExternalID:       "1442",
			ExternalMetadata: map[string]string{"labels": "bug,p0"},
		},
		{
			ID:               "BLI-GH-1449",
			Status:           "in_progress",
			ExternalSource:   syncpkg.SourceGitHub,
			ExternalID:       "#1449",
			ExternalMetadata: map[string]string{"labels": "security,enhancement"},
		},
		{
			ID:               "BLI-GH-1400",
			Status:           "complete",
			ExternalSource:   syncpkg.SourceGitHub,
			ExternalID:       "1400",
			ExternalMetadata: map[string]string{"labels": "bug"},
		},
		{
			ID:     "BLI-LOCAL-001",
			Status: "planned",
		},
	}

	snap := BuildAmbientIssuesSnapshot(items, now)
	assert.Equal(t, 2, snap.OpenCount)
	assert.Equal(t, 1, snap.BugCount)
	assert.Equal(t, 1, snap.SecurityCount)
	assert.Equal(t, 1, snap.EnhancementCount)
	assert.Equal(t, []int{1442, 1449}, snap.TopIssueNumbers)

	writtenPath, err := WriteAmbientIssuesSnapshot(root, snap)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(writtenPath, whatsnext.ExternalIssuesLatestRelativePath))

	loaded := whatsnext.LoadExternalIssuesSnapshot(root)
	require.NotNil(t, loaded)
	assert.True(t, loaded.Available)
	assert.False(t, loaded.CacheStale)
	assert.Equal(t, 2, loaded.OpenCount)
	assert.Equal(t, 1, loaded.BugCount)
	assert.Equal(t, 1, loaded.SecurityCount)
	assert.Equal(t, 1, loaded.EnhancementCount)
	assert.Equal(t, []int{1442, 1449}, loaded.TopIssueNumbers)
}
