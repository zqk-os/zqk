package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type syncFailingWriter struct{}

func (syncFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("simulated writer failure")
}

func TestPrintSyncAllTextSummary_AllDriftAndModes(t *testing.T) {
	t.Parallel()

	summary := SyncAllResult{
		DryRun:             true,
		SpecsUpdated:       1,
		SpecsOutdated:      2,
		HooksUpdated:       3,
		HooksOutOfSync:     1,
		JobsUpdated:        1,
		JobsOutdated:       2,
		PoliciesBackfilled: 1,
		PoliciesMissing:    2,
		PromptsBackfilled:  1,
		PromptsMissing:     1,
		SkillsUpdated:      1,
		SkillsOutdated:     1,
		OutdatedJobs:       []string{"SCH-a", "SCH-b"},
		MissingPolicies:    []string{"POL-a", "POL-b"},
		MissingPrompts:     []string{"PMT-a"},
		OutdatedSkills:     []string{"zqk-expert"},
		OK:                 false,
	}

	var dryBuf bytes.Buffer
	dryCmd := &cobra.Command{}
	dryCmd.SetOut(&dryBuf)
	printSyncAllTextSummary(dryCmd, true, summary, true, true, true, true, true, true)

	out := dryBuf.String()
	assert.Contains(t, out, "Unified dry-run summary:")
	assert.Contains(t, out, "specs out of date: 2")
	assert.Contains(t, out, "hooks out of sync: 1")
	assert.Contains(t, out, "built-in scheduler jobs stale: 2 (SCH-a, SCH-b;")
	assert.Contains(t, out, "built-in policies missing: 2 (POL-a, POL-b;")
	assert.Contains(t, out, "built-in prompt templates missing: 1 (PMT-a;")
	assert.Contains(t, out, "built-in skills outdated: 1 (zqk-expert;")

	var liveBuf bytes.Buffer
	liveCmd := &cobra.Command{}
	liveCmd.SetOut(&liveBuf)
	liveSummary := SyncAllResult{OK: true}
	printSyncAllTextSummary(liveCmd, false, liveSummary, false, false, false, false, false, false)
	assert.Contains(t, liveBuf.String(), "Unified sync summary:")
	assert.Contains(t, liveBuf.String(), "ok=true")
}

func TestCollectSyncAllDriftError_AllCombinations(t *testing.T) {
	t.Parallel()

	hooksSentinel := errors.New("hooks sentinel drift")
	summary := SyncAllResult{
		SpecsOutdated:   2,
		HooksOutOfSync:  1,
		JobsOutdated:    3,
		PoliciesMissing: 4,
		PromptsMissing:  1,
		SkillsOutdated:  2,
	}

	// Only hooks out of sync returns hooksErr directly.
	errOnlyHooks := collectSyncAllDriftError(summary, hooksSentinel, false, true, false, false, false, false)
	require.ErrorIs(t, errOnlyHooks, hooksSentinel)

	// Combined drift aggregates all six drift reasons.
	errAll := collectSyncAllDriftError(summary, hooksSentinel, true, true, true, true, true, true)
	require.Error(t, errAll)
	msg := errAll.Error()
	assert.Contains(t, msg, "2 built-in spec file(s) out of date")
	assert.Contains(t, msg, "git hooks out of sync")
	assert.Contains(t, msg, "3 built-in scheduler job(s) stale")
	assert.Contains(t, msg, "4 built-in policy object(s) missing")
	assert.Contains(t, msg, "1 built-in prompt_template object(s) missing")
	assert.Contains(t, msg, "2 built-in skill(s) outdated")

	// Clean run returns nil.
	assert.NoError(t, collectSyncAllDriftError(summary, nil, false, false, false, false, false, false))
}

func TestRunSyncAll_TextModeAndErrorBoundaries(t *testing.T) {
	// 1. FlagBag error when dry-run flag is missing.
	root := newSyncTempRoot(t)
	cmdMissingFlag := newSyncAllCmd()
	cli.SetContext(cmdMissingFlag, cli.ContextForProjectRoot(root))
	cmdMissingFlag.ResetFlags()
	require.Error(t, runSyncAll(cmdMissingFlag, nil))

	// 2. Specs sync failure when .zqk is a regular file blocking dir creation.
	blockedRoot := newSyncTempRoot(t)
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("not-a-dir"), paths.FilePerm600))
	cmdBlockedSpecs := newSyncAllCmd()
	cli.SetContext(cmdBlockedSpecs, cli.ContextForProjectRoot(blockedRoot))
	errSpecs := runSyncAll(cmdBlockedSpecs, nil)
	require.Error(t, errSpecs)
	assert.Contains(t, errSpecs.Error(), "sync built-in specs")

	// 3. Text summary mode + structured output writer failure on a clean workspace,
	//    then block .zqk/skills with a regular file to verify skills sync error wrapping.
	cleanRoot := newSyncTempRoot(t)
	require.NoError(t, bootstrap.ExtractTo(cleanRoot, nil, true))
	_, cleanInstalledHook := setupGitHooksWorkspace(t, cleanRoot)
	require.NotEmpty(t, cleanInstalledHook)

	var textBuf bytes.Buffer
	cmdText := newSyncAllCmd()
	cli.SetContext(cmdText, cli.ContextForProjectRoot(cleanRoot))
	cmdText.SetOut(&textBuf)
	cmdText.SetErr(&textBuf)
	require.NoError(t, runSyncAll(cmdText, nil))
	assert.Contains(t, textBuf.String(), "Unified sync summary:")

	cmdBadWriter := newSyncAllCmd()
	cli.SetContext(cmdBadWriter, cli.ContextForProjectRoot(cleanRoot))
	setTestFormatJSON(t, cmdBadWriter)
	cmdBadWriter.SetOut(syncFailingWriter{})
	errWrite := runSyncAll(cmdBadWriter, nil)
	require.Error(t, errWrite)
	assert.Contains(t, errWrite.Error(), "simulated writer failure")

	skillsDir := filepath.Join(cleanRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	require.NoError(t, fileutil.RemoveAll(skillsDir))
	require.NoError(t, fileutil.WriteFile(skillsDir, []byte("blocker"), paths.FilePerm600))
	cmdBlockedSkills := newSyncAllCmd()
	cli.SetContext(cmdBlockedSkills, cli.ContextForProjectRoot(cleanRoot))
	errSkills := runSyncAll(cmdBlockedSkills, nil)
	require.Error(t, errSkills)
	assert.Contains(t, errSkills.Error(), "sync built-in skills")
}

func TestRunSyncSpecs_ErrorAndStructuredDryRunDrift(t *testing.T) {
	t.Parallel()

	// 1. Flag error when dry-run flag is removed.
	root := newSyncTempRoot(t)
	cmdNoFlag := newSyncSpecsCmd()
	cli.SetContext(cmdNoFlag, cli.ContextForProjectRoot(root))
	cmdNoFlag.ResetFlags()
	require.Error(t, runSyncSpecs(cmdNoFlag, nil))

	// 2. SyncBuiltinSpecs failure when .zqk is a regular file.
	blockedRoot := newSyncTempRoot(t)
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("blocker"), paths.FilePerm600))
	cmdBlocked := newSyncSpecsCmd()
	cli.SetContext(cmdBlocked, cli.ContextForProjectRoot(blockedRoot))
	errBlocked := runSyncSpecs(cmdBlocked, nil)
	require.Error(t, errBlocked)
	assert.Contains(t, errBlocked.Error(), "sync built-in specs")

	// 3. Structured JSON dry-run drift returns out-of-date error after writing payload.
	staleRoot, staleSpecPath := setupStaleSpecWorkspace(t)
	require.NotEmpty(t, staleSpecPath)
	var driftBuf bytes.Buffer
	cmdDrift := newSyncSpecsCmd()
	cli.SetContext(cmdDrift, cli.ContextForProjectRoot(staleRoot))
	setTestFormatJSON(t, cmdDrift)
	cmdDrift.SetOut(&driftBuf)
	require.NoError(t, cmdDrift.Flags().Set(FlagDryRun, "true"))
	errDrift := runSyncSpecs(cmdDrift, nil)
	require.Error(t, errDrift)
	assert.Contains(t, errDrift.Error(), "built-in spec file(s) out of date")
	var decoded bootstrap.SyncSpecsResult
	require.NoError(t, json.Unmarshal(driftBuf.Bytes(), &decoded))
	assert.NotEmpty(t, decoded.Outdated)

	// 4. Structured output writer error propagates cleanly.
	cmdBadOut := newSyncSpecsCmd()
	cli.SetContext(cmdBadOut, cli.ContextForProjectRoot(staleRoot))
	setTestFormatJSON(t, cmdBadOut)
	cmdBadOut.SetOut(syncFailingWriter{})
	require.NoError(t, cmdBadOut.Flags().Set(FlagDryRun, "true"))
	errOut := runSyncSpecs(cmdBadOut, nil)
	require.Error(t, errOut)
	assert.Contains(t, errOut.Error(), "simulated writer failure")
}

func TestResolveSyncProjectRoot_NotFound(t *testing.T) {
	unrootedWorktree := filepath.Join(t.TempDir(), paths.ProjectDataDir, "worktrees", "isolated-no-root")
	t.Setenv(zqkenv.ProjectRoot().Name(), unrootedWorktree)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	cmd := newSyncSpecsCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(""))
	gotRoot, err := resolveSyncProjectRoot(cmd)
	require.Error(t, err, "expected empty root, got %q", gotRoot)
	assert.Contains(t, err.Error(), "project root not found")

	_, _, errRootDry := resolveSyncRootAndDryRun(cmd)
	require.Error(t, errRootDry)
	assert.Contains(t, errRootDry.Error(), "project root not found")

	hooksCmd := newSyncHooksCmd()
	cli.SetContext(hooksCmd, cli.ContextForProjectRoot(""))
	errHooks := runSyncHooks(hooksCmd, nil)
	require.Error(t, errHooks)
	assert.Contains(t, errHooks.Error(), "project root not found")
}

func TestRunSyncHooks_FlagsAndBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	templatePath, installedHook := setupGitHooksWorkspace(t, root)
	require.NotEmpty(t, templatePath)
	require.NotEmpty(t, installedHook)

	// 1. FlagBag error when flags are stripped.
	cmdReset := newSyncHooksCmd()
	cli.SetContext(cmdReset, cli.ContextForProjectRoot(root))
	cmdReset.ResetFlags()
	require.Error(t, runSyncHooks(cmdReset, nil))

	// 2. Explicit relative --source and --target plus --force.
	var forceBuf bytes.Buffer
	cmdForce := newSyncHooksCmd()
	cli.SetContext(cmdForce, cli.ContextForProjectRoot(root))
	cmdForce.SetOut(&forceBuf)
	cmdForce.SetErr(&forceBuf)
	require.NoError(t, cmdForce.Flags().Set(FlagSource, "tools/git-hooks"))
	require.NoError(t, cmdForce.Flags().Set(FlagTarget, ".git/hooks"))
	require.NoError(t, cmdForce.Flags().Set(FlagForce, "true"))
	require.NoError(t, runSyncHooks(cmdForce, nil))
	assert.NotEmpty(t, forceBuf.String())

	// 3. --list, --disable, --enable, and --from-builtin paths.
	for _, tc := range []struct {
		name string
		flag string
		val  string
	}{
		{"list", FlagList, "true"},
		{"disable", FlagDisable, "commit-msg"},
		{"enable", FlagEnable, "commit-msg"},
		{"from_builtin", FlagFromBuiltin, "true"},
	} {
		var buf bytes.Buffer
		cmd := newSyncHooksCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		require.NoError(t, cmd.Flags().Set(tc.flag, tc.val), tc.name)
		if runErr := runSyncHooks(cmd, nil); runErr != nil {
			assert.NotEmpty(t, runErr.Error(), tc.name)
		}
	}

	// 4. Structured writer failure in runSyncHooks.
	cmdBadOut := newSyncHooksCmd()
	cli.SetContext(cmdBadOut, cli.ContextForProjectRoot(root))
	setTestFormatJSON(t, cmdBadOut)
	cmdBadOut.SetOut(syncFailingWriter{})
	errOut := runSyncHooks(cmdBadOut, nil)
	require.Error(t, errOut)
	assert.Contains(t, errOut.Error(), "simulated writer failure")
}

func TestParseSyncHooksOutput_TemplateDriftDeduplication(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"warning: pre-commit template is older than this binary",
		"warning: pre-commit template is missing",
		"warning: pre-commit template differs from built-in template",
	}, "\n")

	res := parseSyncHooksOutput(raw, true, false)
	assert.Equal(t, []string{"pre-commit"}, res.OutOfSync)
	assert.False(t, res.UpToDate)
}

func TestWriteAmbientIssuesSnapshot_WriteAtomicFailureAndStatusWarning(t *testing.T) {
	// 1. Directory at target snapshot file triggers WriteFileAtomic failure.
	root := t.TempDir()
	targetPath := filepath.Join(root, paths.ProjectDataDir, whatsnext.ExternalIssuesLatestRelativePath)
	require.NoError(t, fileutil.MkdirAll(targetPath, paths.DirPerm755))
	_, err := WriteAmbientIssuesSnapshot(root, AmbientIssuesSnapshot{
		OpenCount:  1,
		MeasuredAt: "2026-01-01T00:00:00Z",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write ambient issues snapshot")

	// 2. sync status logs warning to stderr when ambient snapshot write fails.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file-blocker"), paths.FilePerm600))
	t.Setenv(zqkenv.ProjectRoot().Name(), blockedRoot)
	t.Setenv(zqkenv.TestRoot().Name(), blockedRoot)

	var outBuf, errBuf bytes.Buffer
	cmd := newSyncStatusCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(blockedRoot))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(cli.WithStorageProvider(context.Background(), newMockSyncStorage(buildPopulatedSyncBacklogItems(), nil)))

	require.NoError(t, cmd.Execute())
	assert.Contains(t, errBuf.String(), "warning: failed to update ambient issues snapshot")
	assert.Contains(t, outBuf.String(), "Total Synced Work Units:    4")
}
