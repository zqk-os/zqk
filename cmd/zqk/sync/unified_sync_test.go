package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	systemcmd "github.com/zqk-os/zqk/cmd/zqk/system"
	syncpkg "github.com/zqk-os/zqk/pkg/adapters/sync"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func newSyncTempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, root, nil)
	return root
}

func setTestFormatJSON(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	if cmd.Flags().Lookup("format") == nil {
		cmd.Flags().String("format", "", "output format")
	}
	require.NoError(t, cmd.Flags().Set("format", string(cli.FormatJSON)))
}

func setupStaleSpecWorkspace(t *testing.T) (string, string) {
	t.Helper()
	root := newSyncTempRoot(t)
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
	// Not parallel: newSyncAllCmd mutates process-wide path alias cache and storage singletons.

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

func TestSyncAll_UpgradeBackfillsStaleJobsAndMissingPolicies(t *testing.T) {
	// Not parallel: mutates process-wide path alias cache and CAS sync handlers.

	root := newSyncTempRoot(t)
	require.NoError(t, bootstrap.ExtractTo(root, nil, true))
	_, _ = setupGitHooksWorkspace(t, root)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755))

	// Simulate an upgraded workspace with:
	// 1. Old SCH-autofix-run missing --auto-remedy --ignore-warnings
	// 2. Old SCH-improvement-report carrying deprecated --emit-events
	// 3. User-customized SCH-objcount-report that must be preserved untouched
	// 4. Existing user-modified policy POL-AGENT-TPM-GROOM-AHEAD-001 that must be preserved untouched
	// 5. Missing POL-AGENT-CAP-PRODUCT-ALIGNMENT-001, POL-AGENT-TPM-TRACE-PIPELINE-001, POL-WORKFLOW-003, and prompt templates
	now := time.Now().UTC().Format(time.RFC3339)
	sysCtx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	storage.BuildPathAliasCacheForProject(root)

	staleAutofixArgs := []string{
		"-c",
		"set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check all --auto-fix --auto-fix-scheduler --skip-if-locked --timeout 540s",
	}
	staleImprovementArgs := []string{
		"-c",
		"set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system improvement-report --emit-events",
	}
	customUserArgs := []string{"-c", "/usr/local/bin/my-custom-objcount.sh --notify"}
	customPolicyBody := "USER CUSTOMIZED POLICY BODY — DO NOT OVERWRITE"

	func() {
		factory, err := storage.NewStorageFactory(sysCtx, root)
		require.NoError(t, err)
		sp := factory.GetStorage()
		require.NotNil(t, sp)
		defer func() {
			require.NoError(t, sp.Shutdown(context.Background()))
			storage.FlushPendingReverseReferenceIndexPersist()
			storage.FlushPendingHighVolumeEventCachePersist()
		}()

		createJob := func(id, title, cmd string, args []string) {
			t.Helper()
			syncCtx := storage.WithSyncCreateForSchedulerJob(sysCtx)
			require.NoError(t, sp.Create(syncCtx, secCtx, map[string]any{
				objects.FieldKeyKind:               objects.KindSchedulerJob,
				objects.FieldKeyID:                 id,
				objects.FieldKeyTitle:              title,
				objects.FieldKeyJobType:            "run_wrapper",
				"trigger_type":                     "timer",
				objects.FieldKeyScheduleExpression: "0 */5 * * * *",
				objects.FieldKeyCategory:           "maintenance",
				"execution_mode":                   "reusable",
				objects.FieldKeyMaxRuntimeSeconds:  600,
				"enabled":                          true,
				objects.FieldKeyStatus:             objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
				objects.FieldKeyCommand:            cmd,
				objects.FieldKeyCommandArgs:        args,
				objects.FieldKeyCreatedAt:          now,
				objects.FieldKeyUpdatedAt:          now,
				objects.FieldKeyCreatedBy:          pkgctx.SystemAccountID,
				objects.FieldKeyUpdatedBy:          pkgctx.SystemAccountID,
			}))
		}

		createJob("SCH-autofix-run", "Auto-fix run (stale)", "/bin/sh", staleAutofixArgs)
		createJob("SCH-improvement-report", "Improvement Report (stale)", "/bin/sh", staleImprovementArgs)
		createJob("SCH-objcount-report", "Custom Objcount", "/bin/sh", customUserArgs)

		require.NoError(t, sp.Create(sysCtx, secCtx, map[string]any{
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyID:            interactionpolicy.PolicyTPMGroomAhead,
			objects.FieldKeyTitle:         "TPM Anticipatory Groom-Ahead and Zero No-Op Grooming",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "agent_guidance",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          customPolicyBody,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyCreatedAt:     now,
			objects.FieldKeyUpdatedAt:     now,
			objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
			objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		}))
	}()

	// 1. Dry-run reports stale jobs + missing policies/prompts without mutating storage.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		runErr := cmd.RunE(cmd, nil)
		require.Error(t, runErr)

		var summary SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &summary))
		assert.True(t, summary.DryRun)
		assert.False(t, summary.OK)
		assert.Equal(t, 2, summary.JobsOutdated)
		assert.ElementsMatch(t, []string{"SCH-autofix-run", "SCH-improvement-report"}, summary.OutdatedJobs)
		assert.Contains(t, summary.MissingPolicies, interactionpolicy.PolicyCAPProductAlignment)
		assert.Contains(t, summary.MissingPolicies, interactionpolicy.PolicyTPMTracePipeline)
		assert.Contains(t, summary.MissingPolicies, "POL-WORKFLOW-003")
		assert.NotContains(t, summary.MissingPolicies, interactionpolicy.PolicyTPMGroomAhead)
		assert.Contains(t, summary.MissingPrompts, agentprompt.CapStagePreambleTemplateID)
	}

	// 2. Live `zqk sync all` refreshes stale built-in jobs, backfills missing policies/prompts,
	//    and preserves user-customized jobs and user-modified policies untouched.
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
		assert.Equal(t, 2, summary.JobsUpdated)
		assert.ElementsMatch(t, []string{"SCH-autofix-run", "SCH-improvement-report"}, summary.UpdatedJobs)
		assert.Contains(t, summary.BackfilledPolicies, interactionpolicy.PolicyCAPProductAlignment)
		assert.Contains(t, summary.BackfilledPolicies, interactionpolicy.PolicyTPMTracePipeline)
		assert.Contains(t, summary.BackfilledPolicies, "POL-WORKFLOW-003")
		assert.Contains(t, summary.BackfilledPrompts, agentprompt.CapStagePreambleTemplateID)
	}

	// Verify persisted storage state after live sync (scoped so vsp shuts down before subsequent sync dry-run).
	func() {
		verifyFactory, ferr := storage.NewStorageFactory(sysCtx, root)
		require.NoError(t, ferr)
		vsp := verifyFactory.GetStorage()
		defer func() { _ = vsp.Shutdown(context.Background()) }()

		autofixObj, rerr := vsp.Read(sysCtx, secCtx, "SCH-autofix-run")
		require.NoError(t, rerr)
		autofixArgs := strings.Join(testStringSlice(autofixObj[objects.FieldKeyCommandArgs]), " ")
		assert.Contains(t, autofixArgs, "--auto-remedy")
		assert.Contains(t, autofixArgs, "--ignore-warnings")

		impObj, rerr := vsp.Read(sysCtx, secCtx, "SCH-improvement-report")
		require.NoError(t, rerr)
		impArgs := strings.Join(testStringSlice(impObj[objects.FieldKeyCommandArgs]), " ")
		assert.NotContains(t, impArgs, "--emit-events")

		customObj, rerr := vsp.Read(sysCtx, secCtx, "SCH-objcount-report")
		require.NoError(t, rerr)
		assert.Equal(t, customUserArgs, testStringSlice(customObj[objects.FieldKeyCommandArgs]), "user-customized scheduler job must be preserved untouched")

		customPol, rerr := vsp.Read(sysCtx, secCtx, interactionpolicy.PolicyTPMGroomAhead)
		require.NoError(t, rerr)
		assert.Equal(t, customPolicyBody, objects.GetString(customPol, objects.FieldKeyBody), "user-modified policy must not be overwritten")

		capPol, rerr := vsp.Read(sysCtx, secCtx, interactionpolicy.PolicyCAPProductAlignment)
		require.NoError(t, rerr)
		require.NotNil(t, capPol)
	}()

	// 3. Subsequent `zqk sync all --dry-run` is clean (ok: true, 0 outdated/missing).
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
		assert.Equal(t, 0, summary.JobsOutdated)
		assert.Equal(t, 0, summary.PoliciesMissing)
		assert.Equal(t, 0, summary.PromptsMissing)
	}
}

func testStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func TestAgentOnboard_UpgradeAutoSyncsBuiltinsAndClearsSyncAllDryRun(t *testing.T) {
	// Not parallel: mutates process-wide path alias cache and CAS sync handlers.

	// Start from an older-release project state:
	// - outdated built-in spec (scheduler_job.yaml missing cap_heartbeat)
	// - initialized .zqk/process missing newer built-in policies and prompt templates
	// - stale built-in scheduler job (SCH-autofix-run)
	// - user-customized policy (POL-AGENT-TPM-GROOM-AHEAD-001) and custom scheduler job (SCH-objcount-report)
	root, schedSpecPath := setupStaleSpecWorkspace(t)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755))

	now := time.Now().UTC().Format(time.RFC3339)
	sysCtx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	storage.BuildPathAliasCacheForProject(root)
	customUserArgs := []string{"-c", "/usr/local/bin/my-custom-objcount.sh --notify"}
	customPolicyBody := "USER CUSTOMIZED POLICY BODY — MUST SURVIVE ONBOARD"

	func() {
		factory, err := storage.NewStorageFactory(sysCtx, root)
		require.NoError(t, err)
		sp := factory.GetStorage()
		require.NotNil(t, sp)
		defer func() {
			require.NoError(t, sp.Shutdown(context.Background()))
			storage.FlushPendingReverseReferenceIndexPersist()
			storage.FlushPendingHighVolumeEventCachePersist()
		}()

		createJob := func(id, title string, args []string) {
			t.Helper()
			syncCtx := storage.WithSyncCreateForSchedulerJob(sysCtx)
			require.NoError(t, sp.Create(syncCtx, secCtx, map[string]any{
				objects.FieldKeyKind:               objects.KindSchedulerJob,
				objects.FieldKeyID:                 id,
				objects.FieldKeyTitle:              title,
				objects.FieldKeyJobType:            "run_wrapper",
				"trigger_type":                     "timer",
				objects.FieldKeyScheduleExpression: "0 */5 * * * *",
				objects.FieldKeyCategory:           "maintenance",
				"execution_mode":                   "reusable",
				objects.FieldKeyMaxRuntimeSeconds:  600,
				"enabled":                          true,
				objects.FieldKeyStatus:             objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
				objects.FieldKeyCommand:            "/bin/sh",
				objects.FieldKeyCommandArgs:        args,
				objects.FieldKeyCreatedAt:          now,
				objects.FieldKeyUpdatedAt:          now,
				objects.FieldKeyCreatedBy:          pkgctx.SystemAccountID,
				objects.FieldKeyUpdatedBy:          pkgctx.SystemAccountID,
			}))
		}

		staleAutofixArgs := []string{
			"-c",
			"set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check all --auto-fix --auto-fix-scheduler --skip-if-locked --timeout 540s",
		}
		createJob("SCH-autofix-run", "Auto-fix run (stale)", staleAutofixArgs)
		createJob("SCH-objcount-report", "Custom Objcount", customUserArgs)

		require.NoError(t, sp.Create(sysCtx, secCtx, map[string]any{
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyID:            interactionpolicy.PolicyTPMGroomAhead,
			objects.FieldKeyTitle:         "TPM Anticipatory Groom-Ahead and Zero No-Op Grooming",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "agent_guidance",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          customPolicyBody,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyCreatedAt:     now,
			objects.FieldKeyUpdatedAt:     now,
			objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
			objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		}))
	}()

	// 1. Precondition: `zqk sync all --dry-run` fails and reports missing policies, prompts, outdated spec, and stale job.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.Error(t, cmd.RunE(cmd, nil))

		var pre SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &pre))
		assert.False(t, pre.OK)
		assert.Greater(t, pre.SpecsOutdated, 0)
		assert.Greater(t, pre.PoliciesMissing, 0)
		assert.Greater(t, pre.PromptsMissing, 0)
		assert.Equal(t, 1, pre.JobsOutdated)
	}

	// 2. Run `zqk system agent-onboard --headless --skip-seat --format json` on the upgraded project.
	{
		outPath := filepath.Join(root, "onboard1.json")
		onboardCmd := systemcmd.NewAgentOnboardCmd()
		cli.SetContext(onboardCmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, onboardCmd)
		require.NoError(t, onboardCmd.Flags().Set("output", outPath))
		require.NoError(t, onboardCmd.Flags().Set("apply", "true"))
		require.NoError(t, onboardCmd.Flags().Set("headless", "true"))
		require.NoError(t, onboardCmd.Flags().Set("skip-seat", "true"))

		require.NoError(t, onboardCmd.RunE(onboardCmd, nil))

		rawOut, rerr := fileutil.ReadFile(outPath)
		require.NoError(t, rerr)
		var onboardRes agentonboard.Result
		require.NoError(t, json.Unmarshal(rawOut, &onboardRes))
		assert.Equal(t, agentonboard.ResultSuccess, onboardRes.Status)
		require.NotNil(t, onboardRes.SpecsSync)
		assert.NotEmpty(t, onboardRes.SpecsSync.Updated)
		require.NotNil(t, onboardRes.BuiltinsSync)
		assert.Contains(t, onboardRes.BuiltinsSync.PoliciesBackfilled, interactionpolicy.PolicyCAPProductAlignment)
		assert.Contains(t, onboardRes.BuiltinsSync.PoliciesBackfilled, interactionpolicy.PolicyTPMTracePipeline)
		assert.Contains(t, onboardRes.BuiltinsSync.PromptsBackfilled, agentprompt.CapStagePreambleTemplateID)
		assert.Contains(t, onboardRes.BuiltinsSync.JobsUpdated, "SCH-autofix-run")
	}

	// 3. Subsequent `zqk sync all --dry-run` exits 0 with nothing missing or out of date.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.NoError(t, cmd.RunE(cmd, nil))

		var post SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &post))
		assert.True(t, post.DryRun)
		assert.True(t, post.OK)
		assert.Equal(t, 0, post.SpecsOutdated)
		assert.Equal(t, 0, post.PoliciesMissing)
		assert.Equal(t, 0, post.PromptsMissing)
		assert.Equal(t, 0, post.JobsOutdated)
	}

	// 4. Verify cited policies resolve as active, spec is refreshed, and user objects are preserved.
	func() {
		rawSpec, rerr := fileutil.ReadFile(schedSpecPath)
		require.NoError(t, rerr)
		assert.Contains(t, string(rawSpec), scheduler.JobTypeCapHeartbeat)

		verifyFactory, ferr := storage.NewStorageFactory(sysCtx, root)
		require.NoError(t, ferr)
		vsp := verifyFactory.GetStorage()
		defer func() { _ = vsp.Shutdown(context.Background()) }()

		for _, polID := range []string{
			interactionpolicy.PolicyCAPProductAlignment,
			interactionpolicy.PolicyTPMTracePipeline,
		} {
			pol, rerr := vsp.Read(sysCtx, secCtx, polID)
			require.NoError(t, rerr, "expected %s to resolve after agent-onboard", polID)
			assert.Equal(t, objects.ObjectStatusActive, objects.GetString(pol, objects.FieldKeyStatus), "expected %s to be active", polID)
		}

		customPol, rerr := vsp.Read(sysCtx, secCtx, interactionpolicy.PolicyTPMGroomAhead)
		require.NoError(t, rerr)
		assert.Equal(t, customPolicyBody, objects.GetString(customPol, objects.FieldKeyBody), "user-customized policy must not be overwritten")

		customJob, rerr := vsp.Read(sysCtx, secCtx, "SCH-objcount-report")
		require.NoError(t, rerr)
		assert.Equal(t, customUserArgs, testStringSlice(customJob[objects.FieldKeyCommandArgs]), "user-customized scheduler job must not be overwritten")
	}()

	// 5. Idempotency: second `agent-onboard` backfills 0 additional items.
	{
		outPath := filepath.Join(root, "onboard2.json")
		onboardCmd := systemcmd.NewAgentOnboardCmd()
		cli.SetContext(onboardCmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, onboardCmd)
		require.NoError(t, onboardCmd.Flags().Set("output", outPath))
		require.NoError(t, onboardCmd.Flags().Set("apply", "true"))
		require.NoError(t, onboardCmd.Flags().Set("headless", "true"))
		require.NoError(t, onboardCmd.Flags().Set("skip-seat", "true"))

		require.NoError(t, onboardCmd.RunE(onboardCmd, nil))

		rawOut, rerr := fileutil.ReadFile(outPath)
		require.NoError(t, rerr)
		var secondRes agentonboard.Result
		require.NoError(t, json.Unmarshal(rawOut, &secondRes))
		assert.Equal(t, agentonboard.ResultSuccess, secondRes.Status)
		require.NotNil(t, secondRes.BuiltinsSync)
		assert.Empty(t, secondRes.BuiltinsSync.PoliciesBackfilled)
		assert.Empty(t, secondRes.BuiltinsSync.PromptsBackfilled)
		assert.Empty(t, secondRes.BuiltinsSync.JobsUpdated)
	}
}

func TestSyncAll_RefreshesLegacyUnsealedZQKExpertAndVerifies(t *testing.T) {
	root := newSyncTempRoot(t)
	require.NoError(t, bootstrap.ExtractTo(root, nil, true))

	// Simulate upgraded v0.9.3 workspace with legacy unsealed zqk-expert/SKILL.md (no seal_hash frontmatter).
	expertPath := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert", "SKILL.md")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(expertPath)))
	legacyUnsealed := "---\nname: zqk-expert\ndescription: Legacy v0.9.3 zqk-expert\n---\n\n# ZQK Expert\n\nLegacy unsealed content.\n"
	require.NoError(t, fileutil.WriteFile(expertPath, []byte(legacyUnsealed), paths.FilePerm644))
	require.False(t, pkgskill.VerifySeal(legacyUnsealed).Valid)

	// 1. Dry-run detects outdated zqk-expert skill.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.Error(t, cmd.RunE(cmd, nil))

		var pre SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &pre))
		assert.False(t, pre.OK)
		assert.GreaterOrEqual(t, pre.SkillsOutdated, 1)
		assert.Contains(t, pre.OutdatedSkills, "zqk-expert")
	}

	// 2. Live `zqk sync all` refreshes zqk-expert and reports skills_updated >= 1.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)

		require.NoError(t, cmd.RunE(cmd, nil))

		var live SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &live))
		assert.True(t, live.OK)
		assert.GreaterOrEqual(t, live.SkillsUpdated, 1)
		assert.Contains(t, live.UpdatedSkills, "zqk-expert")
	}

	// 3. Verify zqk-expert now passes VerifySeal with version 1.2.0 and issuer system:cli.
	raw, err := fileutil.ReadFile(expertPath)
	require.NoError(t, err)
	vres := pkgskill.VerifySeal(string(raw))
	require.True(t, vres.Valid, "expected refreshed zqk-expert to pass VerifySeal: %s", vres.Error)
	assert.Equal(t, "1.2.0", vres.Version)
	assert.Equal(t, "system:cli", vres.Issuer)

	// 4. Subsequent dry-run exits 0 with zero outdated skills.
	{
		cmd := newSyncAllCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		setTestFormatJSON(t, cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Flags().Set(FlagDryRun, "true"))

		require.NoError(t, cmd.RunE(cmd, nil))

		var post SyncAllResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &post))
		assert.True(t, post.OK)
		assert.Equal(t, 0, post.SkillsOutdated)
	}
}
