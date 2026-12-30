package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type errOutputWriter struct{}

func (errOutputWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("write boom")
}

func TestPlan361G13_RetentionTolerance_EnvAggressiveAndErrors(t *testing.T) {
	root := newSystemWave2TempRoot(t)

	// Env var fallback + BindAsyncProgress execution via Execute().
	t.Setenv(scheduler.EnvKeyBatchSize, "25")
	t.Setenv(scheduler.EnvKeyMaxBatches, "2")
	t.Setenv(scheduler.EnvKeyBulkDeleteWorkers, "2")

	cmd := NewRetentionToleranceCmd()
	bindWave2SystemCmd(cmd, root, "table")
	cmd.SetArgs([]string{"--kind", "audit_event"})
	require.NoError(t, cmd.Execute())

	// validationProgress callback via direct call.
	var progressMsgs []string
	progCmd := NewRetentionToleranceCmd()
	bindWave2SystemCmd(progCmd, root, "table")
	progCmd.SetContext(pkgctx.WithValidationProgress(progCmd.Context(), func(_ string, msg string) {
		progressMsgs = append(progressMsgs, msg)
	}))
	require.NoError(t, runRetentionToleranceWithKinds(progCmd, []string{"audit_event"}, 0, 0, 0))
	assert.NotEmpty(t, progressMsgs)

	// Aggressive one-off context branch (batch-size >= 5000, max-batches == -1).
	aggCmd := NewRetentionToleranceCmd()
	bindWave2SystemCmd(aggCmd, root, "table")
	aggCmd.SetArgs([]string{"--kind", "audit_event", "--batch-size", "5000", "--max-batches", "-1", "--bulk-delete-workers", "1"})
	require.NoError(t, aggCmd.Execute())

	// Missing project root error.
	emptyDir := t.TempDir()
	chdirForTest(t, emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_TEST_ROOT", "")
	errCmd := NewRetentionToleranceCmd()
	errCmd.SetContext(context.Background())
	cli.SetContext(errCmd, cli.ContextForProjectRoot(""))
	err := runRetentionToleranceWithKinds(errCmd, nil, 0, 0, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func TestPlan361G13_RotateLogs_SuccessAndCancelledContext(t *testing.T) {
	tmp := t.TempDir()
	logsDir := filepath.Join(tmp, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.MkdirAll(logsDir, paths.DirPerm755))

	oldLog := filepath.Join(logsDir, "old.log")
	newLog := filepath.Join(logsDir, "new.log")
	require.NoError(t, fileutil.WriteStandardFile(oldLog, []byte("old")))
	require.NoError(t, fileutil.WriteStandardFile(newLog, []byte("new")))
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(oldLog, oldTime, oldTime))

	chdirForTest(t, tmp)

	cmd := NewRotateLogsCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	require.NoError(t, cmd.Execute())
	assert.Contains(t, buf.String(), "Logs rotated successfully")
	assert.False(t, fileutil.Exists(oldLog))
	assert.True(t, fileutil.Exists(newLog))

	// Cancelled context triggers Rotate error return.
	cancelCmd := NewRotateLogsCmd()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelCmd.SetContext(ctx)
	err := cancelCmd.Execute()
	require.ErrorIs(t, err, context.Canceled)
}

func TestPlan361G13_RunAutonomyInbox_CancelledAndCapReviewState(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(stateDir, "cap_review_result.json"), []byte(`{"status":"approved"}`)))

	chdirForTest(t, tmp)
	require.NoError(t, evaluatePendingPullRequests(context.Background()))

	cmd := NewRunAutonomyInboxCmd()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd.SetContext(ctx)
	require.NoError(t, cmd.RunE(cmd, nil))

	// Exercise ticker.C branch with a short interval and bounded timeout.
	tickCmd := NewRunAutonomyInboxCmd()
	tickCtx, tickCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer tickCancel()
	tickCmd.SetContext(tickCtx)
	require.NoError(t, runAutonomyInboxWithInterval(tickCmd, 1*time.Millisecond))
}

func TestPlan361G13_SchedulerHealthMetrics_ExecuteAndNilContext(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd := NewSchedulerHealthMetricsCmd()
	out := bindWave2SystemCmd(cmd, root, "table")
	cmd.SetArgs([]string{"test"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "SHM-TEST-")

	// Nil cli.Context falls back to default context and executes createTestSchedulerHealthMetric.
	testCmd := NewSchedulerHealthMetricsTestCmd()
	var buf bytes.Buffer
	testCmd.SetOut(&buf)
	testCmd.SetErr(&buf)
	testCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	require.NoError(t, testCmd.Execute())
	assert.Contains(t, buf.String(), "SHM-TEST-")
}

func TestPlan361G13_SealSkill_DirectGuards(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd := NewSealSkillCmd()
	bindWave2SystemCmd(cmd, root, "json")

	// Direct call with 0 args hits inner len(args) != 1 check.
	err := runSealSkill(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "skill name required")

	// Invalid --version flag or traversal path hits safepath guard.
	err = runSealSkill(cmd, []string{"../escape"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid skill path")

	// Empty --version and --issuer flags exercise default fallback ("1.0.0" / "system:cli").
	skillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "g13-skill")
	require.NoError(t, fileutil.MkdirAll(skillDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: g13-skill\ndescription: G13 skill\n---\n\n# G13\n")))
	sealCmd := NewSealSkillCmd()
	out := bindWave2SystemCmd(sealCmd, root, "json")
	sealCmd.SetArgs([]string{"g13-skill", "--version", "", "--issuer", ""})
	require.NoError(t, sealCmd.Execute())
	assert.Contains(t, out.String(), "1.0.0")
	assert.Contains(t, out.String(), "system:cli")

	// Bare command without flags hits Flags().GetBool("verify") error.
	bareCmd := &cobra.Command{Use: "seal-skill"}
	bindWave2SystemCmd(bareCmd, root, "json")
	err = runSealSkill(bareCmd, []string{"g13-skill"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "verify")
}

func TestPlan361G13_SeedDefaultAgentSeating_ExecuteAndMissingRoot(t *testing.T) {
	resetSchemaCaches := func() {
		objects.ResetGlobalFieldRegistryForTesting()
		objects.ResetGlobalKindMapperForTesting()
		objects.ResetGlobalKindMappingsConfig()
	}
	resetSchemaCaches()
	t.Cleanup(resetSchemaCaches)

	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.seed.seating",
		SeedSchemaPlane: true,
		AppendStagesBeforeStorage: func(root string) []testkit.NamedTestStep {
			return []testkit.NamedTestStep{
				{
					Name: "seed_agent_pack_specs",
					Fn: func() error {
						copies := []struct {
							srcDir string
							dstDir string
						}{
							{
								srcDir: filepath.Join("..", "..", "..", "packs", "agent", "specs"),
								dstDir: filepath.Join(root, ".zqk", "specs", "objects"),
							},
							{
								srcDir: filepath.Join("..", "..", "..", "packs", "agent", "lifecycles"),
								dstDir: filepath.Join(root, ".zqk", "specs", "lifecycles"),
							},
						}
						for _, c := range copies {
							if err := fileutil.MkdirAll(c.dstDir, paths.DirPerm755); err != nil {
								return err
							}
							entries, err := os.ReadDir(c.srcDir)
							if err != nil {
								return err
							}
							for _, e := range entries {
								if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
									continue
								}
								data, err := fileutil.ReadFile(filepath.Join(c.srcDir, e.Name()))
								if err != nil {
									return err
								}
								if err := fileutil.WriteFile(filepath.Join(c.dstDir, e.Name()), data, paths.FilePerm600); err != nil {
									return err
								}
							}
						}
						return nil
					},
				},
			}
		},
	})
	t.Cleanup(func() {
		teardownSystemWave2TempRoot(project.Root)
		_ = projecttemp.RunIsolatedRootStrip(project.Root)
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv("ZQK_TEST_ROOT", project.Root)

	cmd1 := NewSeedDefaultAgentSeatingCmd()
	out1 := bindWave2SystemCmd(cmd1, project.Root, "json")
	require.NoError(t, cmd1.Execute())
	var res1 map[string]any
	require.NoError(t, json.Unmarshal(out1.Bytes(), &res1))
	assert.Equal(t, "success", res1["status"])
	assert.Greater(t, res1["created"], float64(0))

	// Second run is idempotent (created == 0).
	cmd2 := NewSeedDefaultAgentSeatingCmd()
	out2 := bindWave2SystemCmd(cmd2, project.Root, "json")
	require.NoError(t, cmd2.Execute())
	var res2 map[string]any
	require.NoError(t, json.Unmarshal(out2.Bytes(), &res2))
	assert.Equal(t, float64(0), res2["created"])

	// Empty directory without .zqk/process triggers SeedDefaultAgentSeatingPack error wrapper.
	emptyDir := t.TempDir()
	chdirForTest(t, emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_TEST_ROOT", "")
	errCmd := NewSeedDefaultAgentSeatingCmd()
	errCmd.SetContext(context.Background())
	cli.SetContext(errCmd, cli.ContextForProjectRoot(""))
	err := runSeedDefaultAgentSeating(errCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "seed default agent seating")
}

func TestPlan361G13_SeedQuestions_ExecuteAndErrorPaths(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cmd := NewSeedQuestionsCmd()
	out := bindWave2SystemCmd(cmd, root, "table")
	cmd.SetArgs([]string{"--generate"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "SEED-001")
	assert.True(t, fileutil.Exists(filepath.Join(root, paths.SeedQuestionsDir, seedQuestionsEssentialFile)))

	// Blocking file at .zqk/seed triggers MkdirAll error on --generate.
	badRoot := newSystemWave2TempRoot(t)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(badRoot, paths.ProjectDataDir, "seed"), []byte("blocker")))
	badCmd := NewSeedQuestionsCmd()
	bindWave2SystemCmd(badCmd, badRoot, "json")
	err := runSeedQuestions(badCmd, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create seed questions dir")

	// Missing project root on --generate.
	emptyDir := t.TempDir()
	chdirForTest(t, emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_TEST_ROOT", "")
	noRootCmd := NewSeedQuestionsCmd()
	noRootCmd.SetContext(context.Background())
	cli.SetContext(noRootCmd, cli.ContextForProjectRoot(""))
	err = runSeedQuestions(noRootCmd, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a ZQK project")
}

func TestPlan361G13_SelfTest_MissingRootFlagsAndWriterErrors(t *testing.T) {
	// Missing project root.
	emptyDir := t.TempDir()
	chdirForTest(t, emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_TEST_ROOT", "")
	noRootCmd := NewSelfTestCmd()
	noRootCmd.SetContext(context.Background())
	cli.SetContext(noRootCmd, cli.ContextForProjectRoot(""))
	err := runSystemSelfTest(noRootCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	// Missing flags on bare command trigger GetBool / GetDuration errors.
	root := buildSelfTestCLIWorkspace(t, true)
	bare := &cobra.Command{Use: "self-test"}
	cli.SetContext(bare, cli.ContextForProjectRoot(root))
	err = runSystemSelfTest(bare, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), selfTestFlagSkipMCP)

	bareWithSkip := &cobra.Command{Use: "self-test"}
	bareWithSkip.Flags().Bool(selfTestFlagSkipMCP, false, "")
	cli.SetContext(bareWithSkip, cli.ContextForProjectRoot(root))
	err = runSystemSelfTest(bareWithSkip, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), selfTestFlagTimeout)

	// Failing output writer in text and json modes.
	for _, fmtMode := range []string{"table", "json"} {
		wCmd := NewSelfTestCmd()
		cli.SetContext(wCmd, cli.ContextForProjectRoot(root))
		wCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), errOutputWriter{}))
		if fmtMode == "json" {
			require.NoError(t, wCmd.Flags().Set("format", "json"))
		}
		wErr := runSystemSelfTest(wCmd, nil)
		require.Error(t, wErr)
		assert.Contains(t, wErr.Error(), "write boom")
	}
}
