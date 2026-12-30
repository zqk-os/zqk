package system

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	"github.com/zqk-os/zqk/pkg/tde"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPlan361G05_CheckSnapshot_SaveAndLoad(t *testing.T) {
	tmpRoot := t.TempDir()
	snapBlocker := filepath.Join(tmpRoot, "snap-blocker")
	require.NoError(t, fileutil.WriteFile(snapBlocker, []byte("x"), paths.FilePerm644))
	logger := logging.GetLoggerFromProfile("system")

	results := []CheckResult{
		{
			ObjectID:   "BLI-001",
			ObjectKind: "backlog_item",
			FilePath:   filepath.Join(tmpRoot, "BLI-001.yaml"),
			Issues: []systemcheck.Issue{
				{Tier: 2, Category: "integrity", Message: "test warning"},
			},
		},
	}
	err := SaveCheckSnapshot(results, snapBlocker, tmpRoot, "zqk system check", logger)
	require.NoError(t, err)

	// Write a deterministic snapshot file to verify LoadCheckSnapshot without sleeping.
	snapFile := filepath.Join(tmpRoot, "deterministic-snapshot.json")
	snap := systemcheck.CheckSnapshot{
		Metadata: systemcheck.CheckSnapshotMetadata{
			Timestamp:    time.Now().UTC(),
			ProjectRoot:  tmpRoot,
			TotalObjects: 1,
			TotalIssues:  1,
			WarningCount: 1,
			Command:      "zqk system check",
		},
		Results: results,
	}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(snapFile, raw, paths.FilePerm644))

	loaded, err := LoadCheckSnapshot(snapFile)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, "zqk system check", loaded.Metadata.Command)
	require.Len(t, loaded.Results, 1)
	assert.Equal(t, "BLI-001", loaded.Results[0].ObjectID)

	_, err = LoadCheckSnapshot(filepath.Join(tmpRoot, "nonexistent.json"))
	assert.Error(t, err)
}

func TestPlan361G05_CommercialMaker_TDEScriptActions(t *testing.T) {
	ctx := context.Background()

	// Invalid base64 payload returns decode error.
	err := tde.ExecuteAction(ctx, tde.Envelope{
		Operation:  "mubert-generate",
		PayloadB64: "!!!not-valid-base64!!!",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to decode mubert-generate payload")

	// Valid script that succeeds.
	err = tde.ExecuteAction(ctx, tde.Envelope{
		Operation:  "mubert-streaming",
		PayloadB64: base64.StdEncoding.EncodeToString([]byte("true")),
	})
	assert.NoError(t, err)

	// Valid script that fails returns command execution error.
	err = tde.ExecuteAction(ctx, tde.Envelope{
		Operation:  "ffmpeg",
		PayloadB64: base64.StdEncoding.EncodeToString([]byte("exit 1")),
	})
	assert.Error(t, err)
}

func TestPlan361G05_CleanBranches_NonDryRunWorktreeAndError(t *testing.T) {
	// Error path: running outside a git repository fails.
	nonGitDir := t.TempDir()
	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	require.NoError(t, fileutil.Chdir(nonGitDir))
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origDir); chErr != nil {
			t.Logf("restore cwd failed: %v", chErr)
		}
	})

	errCmd := NewCleanBranchesCmd()
	var errOut, errStderr bytes.Buffer
	errCmd.SetOut(&errOut)
	errCmd.SetErr(&errStderr)
	errCmd.SetContext(context.Background())
	errCmd.SetArgs([]string{"--targets", "main"})
	err = errCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, errStderr.String(), "Error in PruneStaleBranches:")

	// Real git repo with a merged branch to prune, a worktree-checked-out branch to skip,
	// and an expired quarantine ref.
	repoDir := t.TempDir()
	wtDir := filepath.Join(t.TempDir(), "wt-active")
	runGit := func(args ...string) {
		t.Helper()
		c := execwrap.Command("git", args...)
		c.Dir = repoDir
		out, gErr := c.CombinedOutput()
		require.NoError(t, gErr, "git %v failed: %s", args, string(out))
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "ZQK Test")
	runGit("config", "user.email", "test@zqk.dev")
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), paths.FilePerm644))
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")
	runGit("branch", "feat/merged-prune")
	runGit("worktree", "add", "-b", "feat/wt-active", wtDir)
	t.Cleanup(func() {
		c := execwrap.Command("git", "worktree", "remove", "--force", wtDir)
		c.Dir = repoDir
		if out, rErr := c.CombinedOutput(); rErr != nil {
			t.Logf("worktree remove: %v (%s)", rErr, string(out))
		}
	})

	require.NoError(t, fileutil.Chdir(repoDir))
	cmd := NewCleanBranchesCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(context.Background())
	cmd.SetArgs([]string{"--inactive-hours", "0", "--quarantine-days", "0", "--targets", "main"})

	err = cmd.Execute()
	require.NoError(t, err, "stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), "Skipped branch feat/wt-active")
	assert.Contains(t, stdout.String(), "Successfully pruned 1 stale branches.")

	// Verify feat/merged-prune was deleted and feat/wt-active was preserved.
	chkDeleted := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/feat/merged-prune")
	chkDeleted.Dir = repoDir
	assert.Error(t, chkDeleted.Run())

	chkKept := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/feat/wt-active")
	chkKept.Dir = repoDir
	assert.NoError(t, chkKept.Run())
}

func TestPlan361G05_CleanupQuarantine_RemovalAndErrors(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.system.cleanup.quarantine.g05",
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	// Missing flag errors on bare command for helper and runCleanupQuarantine coverage.
	bareCmd := &cobra.Command{Use: "bare"}
	require.Error(t, runCleanupQuarantine(bareCmd, nil))
	_, _, err := readCleanupCommonFlags(bareCmd)
	require.Error(t, err)
	bareCmd.Flags().Bool("dry-run", false, "")
	_, _, err = readCleanupCommonFlags(bareCmd)
	require.Error(t, err)

	// Missing older-than flag on bare command with project root set.
	_, err = initializeCleanupQuarantineContext(bareCmd)
	require.Error(t, err)
	bareCmd.Flags().Duration("older-than", time.Hour, "")
	_, err = initializeCleanupQuarantineContext(bareCmd)
	require.Error(t, err)

	// Remove an old quarantined YAML file in non-dry-run mode.
	qDir := filepath.Join(project.Root, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	require.NoError(t, fileutil.MkdirAll(qDir, paths.DirPerm755))
	oldFile := filepath.Join(qDir, "old.yaml")
	require.NoError(t, fileutil.WriteFile(oldFile, []byte("id: OLD-1\n"), paths.FilePerm644))
	oldTime := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(oldFile, oldTime, oldTime))

	rmCmd := NewCleanupQuarantineCmd()
	var buf bytes.Buffer
	rmCmd.SetOut(&buf)
	rmCmd.SetErr(&buf)
	rmCmd.SetArgs([]string{"--older-than", "1h", "--verbose"})
	require.NoError(t, rmCmd.Execute())
	_, statErr := fileutil.Stat(oldFile)
	assert.True(t, os.IsNotExist(statErr), "old quarantined file should be removed")

	// Quarantine root as a regular file triggers RunQuarantine error slice.
	projectErr := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.system.cleanup.quarantine.err.g05",
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(projectErr.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), projectErr.Root)
	qFileRoot := filepath.Join(projectErr.Root, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(qFileRoot), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(qFileRoot, []byte("not-a-dir"), paths.FilePerm644))

	failCmd := NewCleanupQuarantineCmd()
	err = runCleanupQuarantine(failCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleanup-quarantine:")
}

func TestPlan361G05_CleanupDuplicates_ContextAndNonDryRun(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.cleanup.dups.g05",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	// Missing flags on bare command return errors.
	bare := &cobra.Command{Use: "bare"}
	_, err := initializeCleanupContext(bare, nil)
	require.Error(t, err)
	bare.Flags().Bool("dry-run", false, "")
	bare.Flags().Bool("verbose", false, "")
	_, err = initializeCleanupContext(bare, nil)
	require.Error(t, err)
	bare.Flags().Bool("hash-duplicates", false, "")
	_, err = initializeCleanupContext(bare, nil)
	require.Error(t, err)
	bare.Flags().Bool("delete-hash-duplicates", false, "")
	_, err = initializeCleanupContext(bare, nil)
	require.Error(t, err)

	// Invalid kind returns error via runCleanupDuplicates.
	badKindCmd := NewCleanupDuplicatesCmd()
	err = runCleanupDuplicates(badKindCmd, []string{"not_a_real_kind_xyz"})
	require.Error(t, err)

	// PRERun annotated kind short-circuits resolveCleanupTargetKinds.
	preRunCmd := NewCleanupDuplicatesCmd()
	cli.EnsureCmdAnnotations(preRunCmd)
	preRunCmd.Annotations[cli.AnnotationKeySystemKindValidate] = cli.KindValidatePositional0Opt
	require.NoError(t, cli.ValidateAnnotatedKind(cli.KindAnnotKeysSystem, preRunCmd, []string{"goal"}, nil))
	kinds, err := resolveCleanupTargetKinds(preRunCmd, []string{"goal"}, project.Root, filepath.Join(project.Root, ".zqk", "process"))
	require.NoError(t, err)
	assert.Equal(t, []string{"goal"}, kinds)

	// Non-dry-run execution on isolated project exercises the non-dry-run logging branch.
	runCmd := NewCleanupDuplicatesCmd()
	var buf bytes.Buffer
	runCmd.SetOut(&buf)
	runCmd.SetErr(&buf)
	require.NoError(t, runCmd.Flags().Set("verbose", "true"))
	require.NoError(t, runCmd.Flags().Set("hash-duplicates", "true"))
	cliCtx := cli.ContextForProjectRoot(project.Root)
	cliCtx.Format = cli.FormatJSON
	cli.SetContext(runCmd, cliCtx)
	runCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	require.NoError(t, runCleanupDuplicates(runCmd, []string{"goal"}))
	assert.Contains(t, buf.String(), "removed: 0")
}

func TestPlan361G05_CompactStreamState_ErrorAndPreRunBranches(t *testing.T) {
	// Missing CLI context / logger returns error.
	err := runCompactStreamState(&cobra.Command{Use: "compact-stream-state"}, nil)
	require.Error(t, err)

	// PRERun annotated kind path in resolveCompactStreamTargetKinds.
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.compact.stream.g05",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	preCmd := NewCompactStreamStateCmd()
	preCmd.Flags().String("kind", objects.KindAuditEvent, "")
	preCmd.Flags().Bool("all", false, "")
	require.NoError(t, cli.ValidateAnnotatedKind(cli.KindAnnotKeysSystem, preCmd, nil, nil))
	logger := logging.GetLoggerFromProfile("system")
	kinds, err := resolveCompactStreamTargetKinds(preCmd, project.Root, logger)
	require.NoError(t, err)
	assert.Equal(t, []string{objects.KindAuditEvent}, kinds)

	// Error during CompactStreamRegistryForKind (projectRoot is a regular file -> ENOTDIR)
	// exercises both executeCompactStreamStateForKinds error handling and FormatTable warn path.
	fileBlocker := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	results, firstErr := executeCompactStreamStateForKinds(fileBlocker, []string{objects.KindAuditEvent}, logger)
	require.Error(t, firstErr)
	require.Len(t, results, 1)
	assert.NotEmpty(t, results[0].Error)

	tableCmd := NewCompactStreamStateCmd()
	var tBuf bytes.Buffer
	tableCmd.SetOut(&tBuf)
	tableCmd.SetErr(&tBuf)
	tCtx := cli.ContextForProjectRoot(project.Root)
	tCtx.Format = cli.FormatTable
	cli.SetContext(tableCmd, tCtx)
	tableCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &tBuf))
	err = emitCompactStreamStateResults(tableCmd, project.Root, results, logger, firstErr)
	assert.Error(t, err)
}
