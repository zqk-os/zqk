package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	systempkg "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errWriterG17 struct{}

func (errWriterG17) Write(_ []byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestPlan361G17_TDEBashCmd(t *testing.T) {
	t.Parallel()

	t.Run("missing command flag returns error", func(t *testing.T) {
		t.Parallel()
		cmd := NewSubmitTDEBashCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(t.TempDir()))
		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must provide --command")
	})

	t.Run("stages bash envelope with depends-on", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		cmd := NewSubmitTDEBashCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		require.NoError(t, cmd.Flags().Set("command", "echo hello"))
		require.NoError(t, cmd.Flags().Set("depends-on", "TDE-1,TDE-2"))

		require.NoError(t, cmd.RunE(cmd, nil))
		assert.Contains(t, out.String(), "Successfully staged bash command to Autonomy Inbox.")
		assert.Contains(t, out.String(), "Envelope ID: TDE-BASH-")
	})

	t.Run("invalid project root file fails WAL creation", func(t *testing.T) {
		t.Parallel()
		rootFile := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, fileutil.WriteStandardFile(rootFile, []byte("x")))

		cmd := NewSubmitTDEBashCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(rootFile))
		require.NoError(t, cmd.Flags().Set("command", "echo hi"))
		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
	})
}

func TestPlan361G17_SyncAgentsErrors(t *testing.T) {
	t.Parallel()

	t.Run("processor context error when project root is a regular file", func(t *testing.T) {
		t.Parallel()
		rootFile := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, fileutil.WriteStandardFile(rootFile, []byte("x")))
		_, err := executeSyncAgentsCmd(rootFile)
		require.Error(t, err)
	})
}

func TestPlan361G17_SyncSpecsFormatsAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("json format dry-run outdated and live sync", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, bootstrap.ExtractTo(root, nil, true))
		downgradeSchedulerJobSpecToV093(t, root)

		cmd := NewSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
		if cmd.Flags().Lookup("format") == nil {
			cmd.Flags().String("format", "", "")
		}
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, cmd.Flags().Set(syncSpecsFlagDryRun, "true"))

		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "built-in spec file(s) out of date")

		var res bootstrap.SyncSpecsResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &res))
		assert.NotEmpty(t, res.Outdated)

		// Now live sync in json format succeeds.
		cmd2 := NewSyncSpecsCmd()
		cli.SetContext(cmd2, cli.ContextForProjectRoot(root))
		var out2 bytes.Buffer
		cmd2.SetOut(&out2)
		cmd2.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out2))
		if cmd2.Flags().Lookup("format") == nil {
			cmd2.Flags().String("format", "", "")
		}
		require.NoError(t, cmd2.Flags().Set("format", "json"))
		require.NoError(t, cmd2.RunE(cmd2, nil))
	})

	t.Run("sync error when project root is a regular file", func(t *testing.T) {
		t.Parallel()
		rootFile := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, fileutil.WriteStandardFile(rootFile, []byte("x")))

		cmd := NewSyncSpecsCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(rootFile))
		err := cmd.RunE(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "sync built-in specs")
	})
}

func TestPlan361G17_UpdateSpecsTraitHelpers(t *testing.T) {
	t.Parallel()

	reg := objects.NewTraitRegistry()

	cfg, err := getBaseTraitsForExtends(objects.KindBaseObject, reg)
	require.NoError(t, err)
	assert.Equal(t, "base_object_traits", cfg.Replacement)
	assert.NotEmpty(t, cfg.BaseTraits)

	cfgAud, err := getBaseTraitsForExtends(objects.KindAuditable, reg)
	require.NoError(t, err)
	assert.Equal(t, "base_auditable_traits", cfgAud.Replacement)
	assert.NotEmpty(t, cfgAud.BaseTraits)

	_, err = getBaseTraitsForExtends("unknown_kind", reg)
	require.Error(t, err)

	dummyTraitDir := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(dummyTraitDir, "dummy.yaml"), []byte("name: dummy_trait\ndescription: dummy\ncategory: standard\n")))
	emptyReg := objects.NewTraitRegistry()
	require.NoError(t, emptyReg.LoadTraitsFromDirectory(dummyTraitDir))
	_, err = getBaseTraitsForExtends(objects.KindBaseObject, emptyReg)
	require.Error(t, err)
	_, err = getBaseTraitsForExtends(objects.KindAuditable, emptyReg)
	require.Error(t, err)

	hasAll, extras := checkTraitsContainBase([]string{"identifiable", "timestamped"}, []string{"timestamped", "identifiable", "custom"})
	assert.True(t, hasAll)
	assert.Equal(t, []string{"custom"}, extras)

	hasAllMissing, _ := checkTraitsContainBase([]string{"identifiable", "timestamped"}, []string{"identifiable"})
	assert.False(t, hasAllMissing)

	content := "ontology: demo\ntraits:\n    - identifiable\n    - timestamped\n    - custom\nfields:\n"
	replaced, updated := replaceObjectTraitsSection(content, "base_object_traits", []string{"custom"})
	assert.True(t, replaced)
	assert.Contains(t, updated, "- base_object_traits")
	assert.Contains(t, updated, "- custom")

	notReplaced, same := replaceObjectTraitsSection("ontology: demo\n        traits:\n            - nested\n", "base_object_traits", nil)
	assert.False(t, notReplaced)
	assert.Contains(t, same, "nested")
}

func TestPlan361G17_UpdateSpecsFieldTraitHelpers(t *testing.T) {
	t.Parallel()

	patterns := getFieldTraitGroupPatterns()
	assert.Contains(t, patterns, "field_mutable_group")

	fields := map[string]any{"title": map[string]any{}}
	ok, name := detectFieldStart("title:", 4, fields)
	assert.True(t, ok)
	assert.Equal(t, "title", name)

	ok, _ = detectFieldStart("other:", 4, fields)
	assert.False(t, ok)

	assert.True(t, detectFieldEnd("fields:", 0, 4))
	assert.False(t, detectFieldEnd("  nested: 1", 2, 4))
	assert.True(t, detectFieldTraitsStart("traits:", 8, 4))

	lines := []string{
		"    title:",
		"        traits:",
		"            - readable",
		"            - writable",
		"            - modifiable",
		"        type: string",
	}
	newLines, msg := processFieldTraitsEnd(lines, 5, 4, "title", patterns, nil)
	assert.Contains(t, msg, "field_mutable_group")
	assert.Equal(t, []string{"            - field_mutable_group"}, newLines)

	noMatchLines := []string{
		"    title:",
		"        traits:",
		"            - custom_only",
		"        type: string",
	}
	restored, noMsg := processFieldTraitsEnd(noMatchLines, 3, 4, "title", patterns, nil)
	assert.Empty(t, noMsg)
	assert.Equal(t, []string{"            - custom_only"}, restored)
}

func TestPlan361G17_UpdateSpecsProcessingAndValidation(t *testing.T) {
	t.Parallel()

	showDiff(errWriterG17{}, "a\nb", "a\nc")

	logger := logging.GetLoggerFromProfile("system")
	_, err := processSpecFile(filepath.Join(t.TempDir(), "missing.yaml"), true, nil, logger, false)
	require.Error(t, err)

	tmpDir := t.TempDir()
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	require.NoError(t, fileutil.WriteStandardFile(badYAML, []byte("ontology: [\n")))
	upd, err := processSpecFile(badYAML, true, nil, logger, false)
	require.NoError(t, err)
	assert.Nil(t, upd)

	noOnt := filepath.Join(tmpDir, "no_ont.yaml")
	require.NoError(t, fileutil.WriteStandardFile(noOnt, []byte("extends: base_object\n")))
	upd, err = processSpecFile(noOnt, true, nil, logger, false)
	require.NoError(t, err)
	assert.Nil(t, upd)

	reg := objects.NewTraitRegistry()
	baseCfg, err := getBaseTraitsForExtends(objects.KindBaseObject, reg)
	require.NoError(t, err)

	validSpec := filepath.Join(tmpDir, "demo.yaml")
	var specLines []string
	specLines = append(specLines, "ontology: demo", "extends: base_object", "traits:")
	for _, tr := range baseCfg.BaseTraits {
		specLines = append(specLines, "    - "+tr)
	}
	specLines = append(specLines,
		"fields:",
		"    title:",
		"        traits:",
		"            - readable",
		"            - writable",
		"            - modifiable",
		"        type: string",
		"    other:",
		"        type: string",
	)
	specBody := strings.Join(specLines, "\n")
	require.NoError(t, fileutil.WriteStandardFile(validSpec, []byte(specBody)))

	upd, err = processSpecFile(validSpec, true, reg, logger, false)
	require.NoError(t, err)
	require.NotNil(t, upd)
	assert.Contains(t, upd.content, "base_object_traits")
	assert.Contains(t, upd.content, "field_mutable_group")

	changed, _, _ := updateFieldTraitGroups("ontology: demo\n", nil, reg)
	assert.False(t, changed)

	err = validateUpdatedSpecs([]specUpdate{{filepath: filepath.Join(tmpDir, "nonexistent_spec_g17.yaml")}}, tmpDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "validation failed")
}

func TestPlan361G17_UpdateSpecsRunEndToEnd(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, bootstrap.ExtractTo(root, nil, true))
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)

	reg := objects.NewTraitRegistry()
	baseCfg, err := getBaseTraitsForExtends(objects.KindBaseObject, reg)
	require.NoError(t, err)

	specLines := []string{"ontology: demo", "extends: base_object", "traits:"}
	for _, tr := range baseCfg.BaseTraits {
		specLines = append(specLines, "    - "+tr)
	}
	specLines = append(specLines, "fields:", "    title:", "        traits:", "            - readable", "            - writable", "            - modifiable", "        type: string")
	specPath := filepath.Join(specsDir, "demo.yaml")
	require.NoError(t, fileutil.WriteStandardFile(specPath, []byte(strings.Join(specLines, "\n"))))

	runCmd := func(flags map[string]string) error {
		cmd := NewUpdateSpecsCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		baseCtx := cmd.Context()
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		cmd.SetContext(pkgctx.WithCommandOutputWriter(baseCtx, &out))
		for _, bf := range []string{"dry-run", "trait-groups", "validate", "verbose", "breaking-change"} {
			if cmd.Flags().Lookup(bf) == nil {
				cmd.Flags().Bool(bf, false, "")
			}
		}
		for _, sf := range []string{"field", "operation", "reason", "migration-notes", "replaced-by"} {
			if cmd.Flags().Lookup(sf) == nil {
				cmd.Flags().String(sf, "", "")
			}
		}
		if cmd.Flags().Lookup("files") == nil {
			cmd.Flags().StringSlice("files", nil, "")
		}
		for k, v := range flags {
			require.NoError(t, cmd.Flags().Set(k, v))
		}
		return cmd.RunE(cmd, nil)
	}

	require.NoError(t, runCmd(map[string]string{"trait-groups": "true", "dry-run": "true", "verbose": "true"}))
	afterDryBytes, err := fileutil.ReadFile(specPath)
	require.NoError(t, err)
	assert.NotContains(t, string(afterDryBytes), "base_object_traits", "dry-run must not modify spec")

	require.NoError(t, runCmd(map[string]string{"trait-groups": "true", "verbose": "true"}))
	updatedBytes, err := fileutil.ReadFile(specPath)
	require.NoError(t, err)
	assert.Contains(t, string(updatedBytes), "base_object_traits")
	assert.Contains(t, string(updatedBytes), "field_mutable_group")

	require.NoError(t, runCmd(map[string]string{"trait-groups": "true"}))
}

func TestPlan361G17_SyncHelpersBranches(t *testing.T) {
	t.Parallel()

	logger := logging.NewEventLogger(context.Background())

	t.Run("git repo validation and branch/status helpers", func(t *testing.T) {
		t.Parallel()
		repoDir := t.TempDir()
		initSyncGitRepo(t, repoDir)

		require.NoError(t, validateGitRepository(repoDir, logger))

		branch, err := getCurrentBranch(repoDir)
		require.NoError(t, err)
		assert.NotEmpty(t, branch)

		_, err = getChangedFiles(repoDir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no changes to commit")

		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repoDir, "BLI-123.txt"), []byte("dirty\n")))
		changed, err := getChangedFiles(repoDir)
		require.NoError(t, err)
		assert.NotEmpty(t, changed)

		require.NoError(t, ensureBranchForPlan(map[string]any{}, repoDir, logger, true))
		require.NoError(t, ensureBranchForPlan(map[string]any{objects.FieldKeyID: "PRI-999"}, repoDir, logger, true))

		cmd := &cobra.Command{Use: "sync"}
		require.NoError(t, handleStaging(true, cmd, repoDir, logger, false))
		require.NoError(t, handleCommitting(true, false, "g17 commit", cmd, repoDir, nil, nil, nil, logger, false))
		require.Error(t, handleStaging(true, cmd, t.TempDir(), logger, false))
		require.Error(t, handleCommitting(true, false, "no changes", cmd, repoDir, nil, nil, nil, logger, false))
		require.NoError(t, handlePushing(true, true, cmd, repoDir, false, nil, &cli.Processor{}, nil, "PR T", "PR B", logger, true))

		planWithTitle := map[string]any{objects.FieldKeyID: "PRI-123", objects.FieldKeyTitle: "Auto"}
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repoDir, "BLI-456.txt"), []byte("x\n")))
		autoMsg, err := prepareCommitMessage(true, "", planWithTitle, repoDir, nil, &cli.Processor{}, logger)
		require.NoError(t, err)
		assert.Contains(t, autoMsg, "PRI-123: Auto")
	})

	t.Run("non-git errors and no-op branches", func(t *testing.T) {
		t.Parallel()
		nonGit := t.TempDir()

		_, err := getCurrentBranch(nonGit)
		require.Error(t, err)
		_, err = getChangedFiles(nonGit)
		require.Error(t, err)

		plan, err := handlePriorityPlanError(errors.New("storage down"), true, "", logger)
		require.NoError(t, err)
		assert.Nil(t, plan)

		require.NoError(t, handleHealthCheck(false, true, false, false, nonGit, logger, false))
		require.NoError(t, handleHealthCheck(true, false, false, false, nonGit, logger, false))
		require.NoError(t, handleStaging(false, &cobra.Command{}, nonGit, logger, false))
		require.NoError(t, handleCommitting(false, false, "", &cobra.Command{}, nonGit, nil, nil, nil, logger, false))
		err = handleCommitting(true, false, "", &cobra.Command{}, nonGit, nil, nil, nil, logger, false)
		require.Error(t, err)
		err = handleCommitting(false, true, "", &cobra.Command{}, nonGit, nil, nil, nil, logger, false)
		require.Error(t, err)

		msg, err := prepareCommitMessage(false, "manual", nil, nonGit, nil, nil, logger)
		require.NoError(t, err)
		assert.Equal(t, "manual", msg)

		require.NoError(t, handlePulling(false, nonGit, false, logger, false))
		require.Error(t, handlePulling(true, nonGit, false, logger, false))
		require.NoError(t, handlePushing(false, false, &cobra.Command{}, nonGit, false, nil, nil, nil, "", "", logger, false))
		require.Error(t, handlePushing(true, false, &cobra.Command{}, nonGit, false, nil, nil, nil, "", "", logger, false))

		title, body, err := preparePRTitleAndBody("T", "B", nil, context.Background(), nil, "main", logger)
		require.NoError(t, err)
		assert.Equal(t, "T", title)
		assert.Equal(t, "B", body)

		title, body, err = preparePRTitleAndBody("", "", nil, context.Background(), nil, "feat/x", logger)
		require.NoError(t, err)
		assert.Equal(t, "Update: feat/x", title)
		assert.Equal(t, "Automated PR/MR creation", body)

		verifyBacklogItemsCompletion(nil, nil, context.Background(), logger)
		verifyBacklogItemsCompletion(map[string]any{}, nil, context.Background(), logger)

		err = createPRForPlatform("bitbucket", nonGit, "main", "T", "B", logger)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported platform")
	})
}

func TestPlan361G17_SystemCheckPipelineStages(t *testing.T) {
	t.Parallel()

	sink := noopMetricsSinkSystemCheck{}
	sink.RecordStage(context.Background(), "k", "s", time.Millisecond, nil)
	sink.RecordStageWithBuckets(context.Background(), "k", "s", time.Millisecond, nil, nil)

	var order []int
	pl := &systemCheckPipelinePayload{}
	pl.addCleanup(func() { order = append(order, 1) })
	pl.addCleanup(func() { order = append(order, 2) })
	pl.cleanup()
	assert.Equal(t, []int{2, 1}, order)

	_, err := stageSystemCheckCacheLoadBuild(&pipeline.Context{Outcome: map[string]any{}}, nil)
	require.Error(t, err)

	root := t.TempDir()
	needs, stampPath := needsProactiveCASCleanup(root, true, false)
	assert.True(t, needs)
	needs, _ = needsProactiveCASCleanup(root, false, true)
	assert.True(t, needs)
	needs, _ = needsProactiveCASCleanup(root, false, false)
	assert.True(t, needs)

	require.NoError(t, fileutil.EnsureDir(filepath.Dir(stampPath)))
	require.NoError(t, fileutil.WriteFile(stampPath, []byte("ok"), paths.FilePerm644))
	needs, _ = needsProactiveCASCleanup(root, false, false)
	assert.False(t, needs)

	oldTime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(stampPath, oldTime, oldTime))
	needs, _ = needsProactiveCASCleanup(root, false, false)
	assert.True(t, needs)

	// Fresh stamp but newer WAL triggers cleanup.
	now := time.Now()
	require.NoError(t, os.Chtimes(stampPath, now, now))
	walPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(walPath)))
	require.NoError(t, fileutil.WriteFile(walPath, []byte("w"), paths.FilePerm644))
	future := now.Add(5 * time.Second)
	require.NoError(t, os.Chtimes(walPath, future, future))
	needs, _ = needsProactiveCASCleanup(root, false, false)
	assert.True(t, needs)

	// startSetupLoaderGoroutine normal + panic recovery
	doneCh := make(chan struct{}, 2)
	logger := logging.GetLoggerFromProfile("system")
	bud := goroutinelabels.DefaultBudget()
	startSetupLoaderGoroutine(bud, "g17_ok", "ok", "p1", logger, doneCh, func() {})
	startSetupLoaderGoroutine(bud, "g17_panic", "panic", "p2", logger, doneCh, func() { panic("boom") })
	<-doneCh
	<-doneCh

	// stageSystemCheckCAPProbe & stageSystemCheckFinalize
	cmd := &cobra.Command{}
	cmd.Flags().Bool("allow-degraded", false, "")
	cmd.Flags().Bool("ignore-scheduler-down", false, "")
	cmd.Flags().Int("tier", 0, "")
	var errBuf bytes.Buffer
	cmd.SetErr(&errBuf)

	journalPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "scheduler", objects.JobIDCapOrchestrator, objects.JobIDCapOrchestrator+".events.jsonl")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(journalPath)))
	require.NoError(t, fileutil.WriteFile(journalPath, []byte("{}\n"), paths.FilePerm644))
	staleTime := time.Now().Add(-5 * time.Hour)
	require.NoError(t, os.Chtimes(journalPath, staleTime, staleTime))

	plLoad := &systemCheckPipelinePayload{
		cmd:      cmd,
		checkCtx: &AsyncCheckContext{ProjectRoot: root, Logger: logger},
	}
	_, err = stageSystemCheckCAPProbe(&pipeline.Context{}, plLoad)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CAP journal is stale")

	require.NoError(t, cmd.Flags().Set("tier", "1"))
	_, err = stageSystemCheckCAPProbe(&pipeline.Context{}, plLoad)
	require.NoError(t, err)

	finOutcome := map[string]any{}
	_, err = stageSystemCheckFinalize(&pipeline.Context{Outcome: finOutcome}, plLoad)
	require.NoError(t, err)
	assert.True(t, finOutcome[pipeline.OutcomeKeyFinalizeDone].(bool))
	assert.Contains(t, errBuf.String(), "Finalizing caches")

	cmd.Flags().Bool("auto-fix", false, "")
	cmd.Flags().Bool("force", false, "")
	cmd.Flags().Bool("clear-cache", false, "")
	require.NoError(t, runProactiveCASCleanupIfNeeded(plLoad))
	require.NoError(t, cmd.Flags().Set("auto-fix", "true"))
	require.NoError(t, fileutil.WriteFile(stampPath, []byte("ok"), paths.FilePerm644))
	now2 := time.Now()
	require.NoError(t, os.Chtimes(stampPath, now2, now2))
	require.NoError(t, os.Chtimes(walPath, now2.Add(-1*time.Minute), now2.Add(-1*time.Minute)))
	require.NoError(t, runProactiveCASCleanupIfNeeded(plLoad))
}

func TestPlan361G17_UpgradeHelpersAndFormatting(t *testing.T) {
	t.Parallel()

	assert.Nil(t, configureStandaloneSystemCmd(nil, nil))

	resOnboard, err := runUpgradeAgentOnboard(t.TempDir(), nil, false, true, false)
	require.NoError(t, err)
	assert.True(t, resOnboard.Skipped)

	resDaemon, err := runUpgradeDaemonRecycle(context.Background(), t.TempDir(), false, true)
	require.NoError(t, err)
	assert.True(t, resDaemon.Skipped)

	resDaemonDry, err := runUpgradeDaemonRecycle(context.Background(), t.TempDir(), true, false)
	require.NoError(t, err)
	assert.False(t, resDaemonDry.OverseerRunning)

	mcpMissing := runUpgradeMCPDoctor(context.Background(), t.TempDir(), true, true)
	assert.False(t, mcpMissing.Configured)
	assert.NotEmpty(t, mcpMissing.MCPReconnectNote)
	assert.NotEmpty(t, mcpMissing.Warnings)

	summary := formatSystemUpgradeSummary(&SystemUpgradeResult{
		DryRun:       true,
		UpToDate:     false,
		PendingCount: 1,
		Specs:        &bootstrap.SyncSpecsResult{Outdated: []string{"a.yaml"}},
		SchedulerJobs: &SyncSeededJobsResult{
			Outdated: []string{"SCH-1"},
		},
		SeededObjects: &SyncSeededObjectsResult{
			PoliciesMissing: []string{"POL-1"},
		},
		GitHooks: &UpgradeGitHooksResult{
			Present:   true,
			OutOfSync: []string{"pre-commit"},
		},
		AgentOnboard: &UpgradeOnboardResult{
			Status: "ok",
			Files:  []string{"AGENTS.md"},
		},
		Daemons: &UpgradeDaemonResult{
			OverseerRunning: true,
			StaleDaemons:    []string{"daemon-a"},
		},
		MCP: &UpgradeMCPResult{
			Configured:       true,
			OK:               false,
			ConfigPath:       ".mcp.json",
			MCPReconnectNote: "reconnect",
		},
		SelfTest: &systempkg.SelfTestReport{
			Passed:      false,
			Total:       2,
			PassedCount: 1,
			FailedCount: 1,
		},
		PendingActions: []string{"refresh specs"},
		Warnings:       []string{"warn-1"},
	})
	assert.Contains(t, summary, "System Upgrade Preview (--dry-run)")
	assert.Contains(t, summary, "would sync 1 file(s): AGENTS.md")
	assert.Contains(t, summary, "overseer_running=true, 1 stale")
	assert.Contains(t, summary, "MCP health:     degraded (.mcp.json)")
	assert.Contains(t, summary, "Self-Test:      FAIL (1/2 passed, 1 failed, 0 skipped)")
	assert.Contains(t, summary, "Pending upgrade actions:")
	assert.Contains(t, summary, "Warnings:")

	liveSummary := formatSystemUpgradeSummary(&SystemUpgradeResult{
		DryRun:   false,
		UpToDate: true,
		Specs:    &bootstrap.SyncSpecsResult{Updated: []string{"a.yaml"}},
		SchedulerJobs: &SyncSeededJobsResult{
			Updated: []string{"SCH-1"},
		},
		SeededObjects: &SyncSeededObjectsResult{
			PoliciesBackfilled: []string{"POL-1"},
		},
		GitHooks: &UpgradeGitHooksResult{
			Present: true,
			Updated: []string{"pre-commit"},
		},
		AgentOnboard: &UpgradeOnboardResult{
			Status: "ok",
			Files:  []string{"AGENTS.md"},
		},
		Daemons: &UpgradeDaemonResult{
			Recycled:       true,
			StoppedDaemons: []string{"d1"},
			OverseerPID:    1234,
		},
		MCP: &UpgradeMCPResult{
			Configured: true,
			OK:         true,
			ConfigPath: ".mcp.json",
		},
		SelfTest: &systempkg.SelfTestReport{
			Passed:      true,
			Total:       2,
			PassedCount: 2,
		},
	})
	assert.Contains(t, liveSummary, "System Upgrade Summary")
	assert.Contains(t, liveSummary, "Workspace is up to date.")
	assert.Contains(t, liveSummary, "Self-Test:      PASS (2/2 passed, 0 failed, 0 skipped)")
}

func TestPlan361G17_UpgradeGitHooksAndProjectRoot(t *testing.T) {
	t.Parallel()

	assert.False(t, isInitializedUpgradeProject(""))
	root := t.TempDir()
	assert.False(t, isInitializedUpgradeProject(root))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
	assert.True(t, isInitializedUpgradeProject(root))

	cmd := NewUpgradeCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	gotRoot, err := requireInitializedSystemProjectRoot(cmd)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(root), gotRoot)

	// No .git dir -> Present=false
	noGitRes, err := syncUpgradeGitHooks(root, false)
	require.NoError(t, err)
	assert.False(t, noGitRes.Present)

	// With .git dir and disabled pre-push -> dryRun then live then up-to-date
	hooksDir := filepath.Join(root, ".git", "hooks")
	require.NoError(t, fileutil.MkdirAll(hooksDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(hooksDir, "pre-push"+disabledHookSuffix), []byte("disabled")))

	dryHooks, err := syncUpgradeGitHooks(root, true)
	require.NoError(t, err)
	assert.True(t, dryHooks.Present)
	assert.Contains(t, dryHooks.OutOfSync, preCommitHookName)
	assert.Contains(t, dryHooks.Skipped, "pre-push")

	liveHooks, err := syncUpgradeGitHooks(root, false)
	require.NoError(t, err)
	assert.Contains(t, liveHooks.Updated, preCommitHookName)

	upToDateHooks, err := syncUpgradeGitHooks(root, false)
	require.NoError(t, err)
	assert.Contains(t, upToDateHooks.UpToDate, preCommitHookName)

	// Custom hand-edited template + non-executable installed hook -> preserves custom template and fixes permissions.
	customHook := "#!/bin/sh\necho custom-hook\n"
	customTplPath := filepath.Join(root, "tools", "git-hooks", preCommitHookName)
	customInstalledPath := filepath.Join(hooksDir, preCommitHookName)
	require.NoError(t, fileutil.WriteStandardFile(customTplPath, []byte(customHook)))
	require.NoError(t, fileutil.WriteFile(customInstalledPath, []byte("#!/bin/sh\necho old\n"), 0o644))

	customHooksRes, err := syncUpgradeGitHooks(root, false)
	require.NoError(t, err)
	assert.Contains(t, customHooksRes.Updated, preCommitHookName)
	gotTpl, err := fileutil.ReadFile(customTplPath)
	require.NoError(t, err)
	assert.Equal(t, customHook, string(gotTpl), "custom hand-edited hook template must be preserved")
	gotInstalled, err := fileutil.ReadFile(customInstalledPath)
	require.NoError(t, err)
	assert.Equal(t, customHook, string(gotInstalled))
	info, err := fileutil.Stat(customInstalledPath)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode().Perm()&ownerExecuteBit)
}

func TestPlan361G17_SystemCheckPipelineEndToEndAndCleanup(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "g17_sys_check_pipeline",
		SeedSchemaPlane: true,
	})
	root := proj.Root
	logger := logging.GetLoggerFromProfile("system")

	// 1. Run full pipeline end-to-end via RunSystemCheckViaPipeline with empty operationID (covers OrElse branch).
	cmd := NewCheckCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &outBuf))
	if cmd.Flags().Lookup("tier") == nil {
		cmd.Flags().Int("tier", 0, "")
	}
	require.NoError(t, cmd.Flags().Set("tier", "1"))
	if cmd.Flags().Lookup("auto-fix") == nil {
		cmd.Flags().Bool("auto-fix", false, "")
	}
	require.NoError(t, cmd.Flags().Set("auto-fix", "false"))

	cliCtx := cli.ContextForProjectRoot(root)
	err := RunSystemCheckViaPipeline(cmd, cliCtx, []string{"all"}, "", context.Background())
	require.NoError(t, err)
	assert.Contains(t, errBuf.String(), "Finalizing caches and storage queues...")

	// 2. Test warmCheckLoaders with cancelled cancelCtx -> returns context.Canceled.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelCmd := &cobra.Command{}
	cancelCmd.SetContext(context.Background())
	_, err = warmCheckLoaders(&systemCheckPipelinePayload{
		cancelCtx: cancelledCtx,
		checkCtx: &AsyncCheckContext{
			Cmd:         cancelCmd,
			ProjectRoot: root,
			Logger:      logger,
		},
	})
	require.ErrorIs(t, err, context.Canceled)

	// 3. Test resolveProactiveCleanupKinds & waitForProactiveCASCleanup (normal + cancelled).
	kindDir := filepath.Join(root, paths.ProcessDir, "goal")
	require.NoError(t, fileutil.EnsureDir(kindDir))
	plCleanup := &systemCheckPipelinePayload{
		cmd:       cmd,
		cancelCtx: context.Background(),
		checkCtx: &AsyncCheckContext{
			Cmd:         cmd,
			ProjectRoot: root,
			Logger:      logger,
			OperationID: "op-g17-cleanup",
		},
	}
	kinds, err := resolveProactiveCleanupKinds(plCleanup)
	require.NoError(t, err)
	assert.NotEmpty(t, kinds)

	stampPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "proactive_cas_cleanup.stamp")
	waitForProactiveCASCleanup(plCleanup, kinds, stampPath)
	_, statErr := fileutil.Stat(stampPath)
	require.NoError(t, statErr, "proactive cleanup must write stamp file")

	// Cancelled proactive cleanup path.
	plCleanupCancel := &systemCheckPipelinePayload{
		cmd:       cmd,
		cancelCtx: cancelledCtx,
		checkCtx: &AsyncCheckContext{
			Cmd:         cmd,
			ProjectRoot: root,
			Logger:      logger,
			OperationID: "op-g17-cleanup-cancel",
		},
	}
	waitForProactiveCASCleanup(plCleanupCancel, []string{"goal"}, stampPath)

	// 4. Test runProactiveCASCleanupIfNeeded when force=true triggers cleanup.
	if cmd.Flags().Lookup("force") == nil {
		cmd.Flags().Bool("force", false, "")
	}
	require.NoError(t, cmd.Flags().Set("auto-fix", "true"))
	require.NoError(t, cmd.Flags().Set("force", "true"))
	require.NoError(t, runProactiveCASCleanupIfNeeded(plCleanup))
}

func TestPlan361G17_UpgradeRuntimeStepsDaemonMCPAndFormatting(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "g17_upgrade_runtime",
		SeedSchemaPlane: true,
	})
	root := proj.Root
	logger := logging.GetLoggerFromProfile("system")

	// 1. Start a mock overseer Unix socket server reporting a stale running daemon.
	sockPath := overseer.SocketPath(root)
	require.NoError(t, paths.EnsureUnixSocketDir(sockPath))
	_ = fileutil.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	defer func() {
		_ = ln.Close()
		_ = fileutil.Remove(sockPath)
	}()

	srvDone := make(chan struct{})
	goroutinelabels.NewGoroutine("g17_mock_overseer_accept", "accept mock overseer IPC connections").StartSimple(func() {
		defer close(srvDone)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			c := conn
			goroutinelabels.NewGoroutine("g17_mock_overseer_conn", "handle mock overseer IPC request").StartSimple(func() {
				defer c.Close()
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				resp := overseer.IPCResponse{
					Success: true,
					Daemons: []overseer.DaemonStatus{
						{
							Name:         "mock-daemon",
							ActualState:  overseer.ActualStateRunning,
							Supervised:   true,
							BinarySHA256: "stale-sha256-mismatch",
						},
					},
				}
				b, _ := json.Marshal(resp)
				_, _ = c.Write(append(b, '\n'))
			})
		}
	})

	// 2. Write a malformed .mcp.json so runUpgradeMCPDoctor exercises configured + failing checks.
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte("{invalid-json")))

	// 3. Run runtime steps in dry-run mode with onboard & daemon check enabled.
	resDry := &SystemUpgradeResult{ProjectRoot: root, DryRun: true}
	err = runSystemUpgradeRuntimeSteps(context.Background(), root, logger, systemUpgradeFlags{
		dryRun:    true,
		noRecycle: false,
		noOnboard: false,
		selfTest:  false,
	}, false, resDry)
	require.NoError(t, err)
	require.NotNil(t, resDry.Daemons)
	assert.True(t, resDry.Daemons.OverseerRunning)
	assert.Contains(t, resDry.Daemons.StaleDaemons, "mock-daemon")
	require.NotNil(t, resDry.MCP)
	assert.True(t, resDry.MCP.Configured)
	assert.False(t, resDry.MCP.OK)
	assert.NotEmpty(t, resDry.Warnings)
	assert.Greater(t, resDry.PendingCount, 0)

	// 4. Close mock overseer and exercise non-dry-run MCP doctor + formatting branches.
	_ = ln.Close()
	<-srvDone

	mcpLive := runUpgradeMCPDoctor(context.Background(), root, false, false)
	assert.True(t, mcpLive.Configured)
	assert.False(t, mcpLive.OK)

	dryNoFilesSummary := formatSystemUpgradeSummary(&SystemUpgradeResult{
		DryRun:       true,
		AgentOnboard: &UpgradeOnboardResult{Status: "ok"},
		Daemons:      &UpgradeDaemonResult{},
	})
	assert.Contains(t, dryNoFilesSummary, "Agent onboard:  ok (up to date)")
	assert.Contains(t, dryNoFilesSummary, "overseer_running=false, 0 stale")

	liveNoRecycleSummary := formatSystemUpgradeSummary(&SystemUpgradeResult{
		DryRun:   false,
		UpToDate: true,
		Daemons:  &UpgradeDaemonResult{},
	})
	assert.Contains(t, liveNoRecycleSummary, "Daemons:        no running daemons needed recycling")
}
