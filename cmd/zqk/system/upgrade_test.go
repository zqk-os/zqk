package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	systempkg "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupLegacyUpgradeProject(t *testing.T) (string, string) {
	t.Helper()

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "system_upgrade_test",
		SeedSchemaPlane: true,
	})
	root := proj.Root
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".git", "hooks"), paths.DirPerm755))

	// 1. Downgrade scheduler_job.yaml spec to simulate an older release.
	schedSpecPath := downgradeSchedulerJobSpecToV093(t, root)

	// 2. Seed a stale SCH-autofix-run scheduler_job (missing --auto-remedy --ignore-warnings).
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	now := time.Now().UTC().Format(time.RFC3339)
	staleJob := map[string]any{
		objects.FieldKeyID:            "SCH-autofix-run",
		objects.FieldKeyKind:          objects.KindSchedulerJob,
		objects.FieldKeyTitle:         "Auto-fix run (every 5 min)",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedAt:     now,
		objects.FieldKeyUpdatedAt:     now,
		objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyJobType:       "run_wrapper",
		"trigger_type":                "timer",
		"schedule_expression":         "0 */5 * * * *",
		"category":                    "maintenance",
		"execution_mode":              "reusable",
		"enabled":                     true,
		objects.FieldKeyCommand:       "/bin/sh",
		objects.FieldKeyCommandArgs: []string{
			"-c",
			"set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check all --auto-fix --auto-fix-scheduler",
		},
	}
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, staleJob))

	// 3. Seed a legacy pre-commit hook template so git-hook sync also has pending work.
	toolsDir := filepath.Join(root, "tools", "git-hooks")
	require.NoError(t, fileutil.MkdirAll(toolsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(toolsDir, preCommitHookName), []byte(legacyV092PreCommitHook), paths.DirPerm755))

	return root, schedSpecPath
}

func runUpgradeCmdForTest(t *testing.T, root string, flags map[string]string) (string, error) {
	t.Helper()
	cmd := NewUpgradeCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	baseCtx := cmd.Context()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(baseCtx, &out))
	for k, v := range flags {
		require.NoError(t, cmd.Flags().Set(k, v))
	}
	err := cmd.RunE(cmd, nil)
	return out.String(), err
}

func TestSystemUpgrade_DryRunLiveAndIdempotentCycle(t *testing.T) {
	root, schedSpecPath := setupLegacyUpgradeProject(t)

	// 1. --dry-run on older-release state reports pending items in JSON and exits non-zero without mutating disk.
	{
		rawOut, err := runUpgradeCmdForTest(t, root, map[string]string{
			upgradeFlagDryRun:    "true",
			upgradeFlagNoRecycle: "true",
			upgradeFlagNoOnboard: "true",
			"format":             "json",
		})
		require.Error(t, err, "--dry-run must return non-zero when upgrade actions are pending")

		var res SystemUpgradeResult
		require.NoError(t, json.Unmarshal([]byte(rawOut), &res), "JSON output must unmarshal cleanly: %s", rawOut)
		assert.True(t, res.DryRun)
		assert.False(t, res.UpToDate)
		assert.Greater(t, res.PendingCount, 0)
		require.NotNil(t, res.Specs)
		assert.Contains(t, res.Specs.Outdated, filepath.ToSlash(filepath.Join(paths.ProcessInternalDir, "objects", "kernel", schedulerJobSpecFile)))
		require.NotNil(t, res.SchedulerJobs)
		assert.Contains(t, res.SchedulerJobs.Outdated, "SCH-autofix-run")
		require.NotNil(t, res.SeededObjects)
		assert.NotEmpty(t, res.SeededObjects.PoliciesMissing)
		assert.NotEmpty(t, res.SeededObjects.PromptsMissing)
		require.NotNil(t, res.GitHooks)
		assert.True(t, res.GitHooks.Present)
		assert.Contains(t, res.GitHooks.OutOfSync, preCommitHookName)
		require.NotNil(t, res.AgentOnboard)
		assert.True(t, res.AgentOnboard.Skipped)
		require.NotNil(t, res.Daemons)
		assert.True(t, res.Daemons.Skipped)

		// Verify --dry-run did not mutate the stale spec on disk.
		rawSpec, readErr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, readErr)
		assert.NotContains(t, string(rawSpec), scheduler.JobTypeCapHeartbeat, "dry-run must not mutate disk")
	}

	// 2. Live upgrade (--no-recycle --no-onboard) brings specs, jobs, policies, prompts, and git hooks up to date.
	{
		rawOut, err := runUpgradeCmdForTest(t, root, map[string]string{
			upgradeFlagNoRecycle: "true",
			upgradeFlagNoOnboard: "true",
			"format":             "json",
		})
		require.NoError(t, err, "live upgrade must succeed; output:\n%s", rawOut)

		var res SystemUpgradeResult
		require.NoError(t, json.Unmarshal([]byte(rawOut), &res))
		assert.False(t, res.DryRun)
		assert.True(t, res.UpToDate)
		assert.Equal(t, 0, res.PendingCount)
		require.NotNil(t, res.Specs)
		assert.NotEmpty(t, res.Specs.Updated)
		require.NotNil(t, res.SchedulerJobs)
		assert.Contains(t, res.SchedulerJobs.Updated, "SCH-autofix-run")
		require.NotNil(t, res.SeededObjects)
		assert.NotEmpty(t, res.SeededObjects.PoliciesBackfilled)
		assert.NotEmpty(t, res.SeededObjects.PromptsBackfilled)
		require.NotNil(t, res.GitHooks)
		assert.Contains(t, res.GitHooks.Updated, preCommitHookName)
		require.NotNil(t, res.MCP)
		assert.NotEmpty(t, res.MCP.MCPReconnectNote, "MCP reconnect note should be emitted when specs were upgraded")

		// Verify spec on disk was refreshed.
		rawSpec, readErr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, readErr)
		assert.Contains(t, string(rawSpec), scheduler.JobTypeCapHeartbeat)

		// Verify pre-commit hook was installed and is executable.
		hookInfo, statErr := fileutil.Stat(filepath.Join(root, ".git", "hooks", preCommitHookName))
		require.NoError(t, statErr)
		assert.NotZero(t, hookInfo.Mode().Perm()&ownerExecuteBit)
	}

	// 3. Subsequent --dry-run reports up_to_date: true and exits 0.
	{
		rawOut, err := runUpgradeCmdForTest(t, root, map[string]string{
			upgradeFlagDryRun:    "true",
			upgradeFlagNoRecycle: "true",
			upgradeFlagNoOnboard: "true",
			"format":             "json",
		})
		require.NoError(t, err, "subsequent --dry-run must exit 0; output:\n%s", rawOut)

		var res SystemUpgradeResult
		require.NoError(t, json.Unmarshal([]byte(rawOut), &res))
		assert.True(t, res.UpToDate)
		assert.Equal(t, 0, res.PendingCount)
		assert.Empty(t, res.PendingActions)
	}
}

func TestSystemUpgrade_WithOnboardAndOutputFormats(t *testing.T) {
	root, _ := setupLegacyUpgradeProject(t)

	// Run live upgrade WITH agent-onboard enabled (--no-recycle only).
	humanOut, err := runUpgradeCmdForTest(t, root, map[string]string{
		upgradeFlagNoRecycle: "true",
	})
	require.NoError(t, err, "upgrade with onboard must succeed; output:\n%s", humanOut)
	assert.Contains(t, humanOut, "System Upgrade Summary")
	assert.Contains(t, humanOut, "Specs:")
	assert.Contains(t, humanOut, "Scheduler jobs:")
	assert.Contains(t, humanOut, "Seeded objects:")
	assert.Contains(t, humanOut, "Agent onboard:")
	assert.Contains(t, humanOut, "Workspace is up to date.")

	// Verify YAML output format on subsequent --dry-run.
	yamlOut, err := runUpgradeCmdForTest(t, root, map[string]string{
		upgradeFlagDryRun:    "true",
		upgradeFlagNoRecycle: "true",
		upgradeFlagNoOnboard: "true",
		"format":             "yaml",
	})
	require.NoError(t, err, "YAML --dry-run must exit 0; output:\n%s", yamlOut)
	var parsed SystemUpgradeResult
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &parsed), "YAML output must unmarshal cleanly")
	assert.True(t, parsed.UpToDate)
	assert.Equal(t, 0, parsed.PendingCount)
}

func TestSystemUpgrade_UninitializedDirectoryFailsClosed(t *testing.T) {
	t.Parallel()

	uninitDir := t.TempDir()
	_, err := runUpgradeCmdForTest(t, uninitDir, map[string]string{
		upgradeFlagDryRun:    "true",
		upgradeFlagNoRecycle: "true",
		upgradeFlagNoOnboard: "true",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an initialized project")
}

func TestSystemUpgrade_RegisteredAndVisibleOnSystemCmd(t *testing.T) {
	t.Parallel()

	sysCmd := NewSystemCmd()
	var found bool
	for _, sub := range sysCmd.Commands() {
		if sub.Name() == "upgrade" {
			found = true
			assert.False(t, sub.Hidden, "system upgrade must be visible in default system help")
			break
		}
	}
	assert.True(t, found, "upgrade subcommand must be registered on system command")
}

func TestSystemUpgrade_SelfTestDryRunRecordsPendingAction(t *testing.T) {
	root, _ := setupLegacyUpgradeProject(t)

	// Bring workspace up to date first without --self-test.
	_, err := runUpgradeCmdForTest(t, root, map[string]string{
		upgradeFlagNoRecycle: "true",
		upgradeFlagNoOnboard: "true",
	})
	require.NoError(t, err)

	// Run --dry-run --self-test: should record the pending self-test action without executing it.
	rawOut, err := runUpgradeCmdForTest(t, root, map[string]string{
		upgradeFlagDryRun:    "true",
		upgradeFlagNoRecycle: "true",
		upgradeFlagNoOnboard: "true",
		upgradeFlagSelfTest:  "true",
		"format":             "json",
	})
	require.Error(t, err, "--dry-run --self-test must exit non-zero due to pending self-test action")

	var res SystemUpgradeResult
	require.NoError(t, json.Unmarshal([]byte(rawOut), &res), "JSON output must unmarshal cleanly: %s", rawOut)
	assert.True(t, res.DryRun)
	assert.False(t, res.UpToDate)
	assert.Equal(t, 1, res.PendingCount)
	assert.Contains(t, res.PendingActions, "run offline post-upgrade self-test")
	assert.Nil(t, res.SelfTest, "--dry-run must not execute self-test")
}

func TestSystemUpgrade_SelfTestSummaryRendering(t *testing.T) {
	t.Parallel()

	passOut := formatSystemUpgradeSummary(&SystemUpgradeResult{
		UpToDate: true,
		SelfTest: &systempkg.SelfTestReport{
			Passed:       true,
			Total:        4,
			PassedCount:  3,
			FailedCount:  0,
			SkippedCount: 1,
		},
	})
	assert.Contains(t, passOut, "Self-Test:")
	assert.Contains(t, passOut, "PASS (3/4 passed, 0 failed, 1 skipped)")

	failOut := formatSystemUpgradeSummary(&SystemUpgradeResult{
		UpToDate: true,
		SelfTest: &systempkg.SelfTestReport{
			Passed:       false,
			Total:        4,
			PassedCount:  2,
			FailedCount:  1,
			SkippedCount: 1,
		},
	})
	assert.Contains(t, failOut, "Self-Test:")
	assert.Contains(t, failOut, "FAIL (2/4 passed, 1 failed, 1 skipped)")
}

func TestSystemUpgrade_SelfTestLiveFailureRendersBeforeError(t *testing.T) {
	root, _ := setupLegacyUpgradeProject(t)

	// Without .mcp.json in the temp workspace, the mcp_config self-test check fails.
	humanOut, err := runUpgradeCmdForTest(t, root, map[string]string{
		upgradeFlagNoRecycle: "true",
		upgradeFlagNoOnboard: "true",
		upgradeFlagSelfTest:  "true",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "post-upgrade self-test failed")
	assert.Contains(t, humanOut, "System Upgrade Summary")
	assert.Contains(t, humanOut, "Self-Test:")
	assert.Contains(t, humanOut, "FAIL")
}
