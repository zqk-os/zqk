package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/audit"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/teleology"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func attachGroup01TestOutput(cmd *cobra.Command) *bytes.Buffer {
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	return &out
}

func prepareGroup01IsolatedProject(t *testing.T) string {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Chdir(proj.Root)
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	return proj.Root
}

func TestAggregateAuditPipeline_HelpersAndNilCmd(t *testing.T) {
	t.Parallel()

	_, ok := aggregateAuditPayloadFrom(nil, true)
	assert.False(t, ok)

	_, ok = aggregateAuditPayloadFrom("wrong-type", false)
	assert.False(t, ok)

	_, ok = aggregateAuditPayloadFrom(&aggregateAuditPipelinePayload{}, true)
	assert.False(t, ok)

	p, ok := aggregateAuditPayloadFrom(&aggregateAuditPipelinePayload{}, false)
	assert.True(t, ok)
	assert.NotNil(t, p)

	p2, ok := aggregateAuditPayloadFrom(&aggregateAuditPipelinePayload{aggCtx: &AggregateAuditContext{}}, true)
	assert.True(t, ok)
	assert.NotNil(t, p2)

	cmd := &cobra.Command{Use: "aggregate-audit"}
	baseCtx, bldr := initAggregationPipelineBuilder(cmd, pipelineKindAggregateAudit)
	assert.NotNil(t, baseCtx)
	assert.NotNil(t, bldr)

	err := RunAggregateAuditViaPipeline(nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cmd required")
}

func TestAggregateAuditPipeline_RunSuccessAndCPUProfileError(t *testing.T) {
	root := prepareGroup01IsolatedProject(t)

	cmd := NewAggregateAuditCmd()
	attachGroup01TestOutput(cmd)
	require.NoError(t, cmd.Flags().Set("window", "1h"))
	require.NoError(t, RunAggregateAuditViaPipeline(cmd, nil))

	badCmd := NewAggregateAuditCmd()
	attachGroup01TestOutput(badCmd)
	require.NoError(t, badCmd.Flags().Set("cpu-profile", filepath.Join(root, "nonexistent", "dir", "cpu.prof")))
	err := RunAggregateAuditViaPipeline(badCmd, nil)
	require.Error(t, err)

	badWindowCmd := NewAggregateAuditCmd()
	attachGroup01TestOutput(badWindowCmd)
	require.NoError(t, badWindowCmd.Flags().Set("window", "not-a-duration"))
	err = RunAggregateAuditViaPipeline(badWindowCmd, nil)
	require.Error(t, err)

	badDecideCmd := NewAggregateAuditCmd()
	attachGroup01TestOutput(badDecideCmd)
	require.NoError(t, badDecideCmd.Flags().Set("window", "1h"))
	require.NoError(t, badDecideCmd.Flags().Set("cleanup-metric", "AAM-001"))
	require.Error(t, RunAggregateAuditViaPipeline(badDecideCmd, nil))

	badCommitCmd := NewAggregateAuditCmd()
	attachGroup01TestOutput(badCommitCmd)
	require.NoError(t, badCommitCmd.Flags().Set("window", "1h"))
	require.NoError(t, badCommitCmd.Flags().Set("cleanup-metric", "AAM-NONEXISTENT"))
	require.NoError(t, badCommitCmd.Flags().Set("archive", "true"))
	require.Error(t, RunAggregateAuditViaPipeline(badCommitCmd, nil))
}

func TestAlign_BuildResultYAMLAndStorageErrors(t *testing.T) {
	t.Parallel()

	taxonomy := &teleology.TaxonomyConfig{Enabled: true}
	report := &teleology.TeleologicalAlignmentReport{
		DriftCount:        2,
		TaxonomyBoundary:  "TAX-CORE",
		TeleologicalScore: 80.0,
	}
	parked := []map[string]any{{objects.FieldKeyID: "BLI-PARKED"}}
	withoutGoals := []map[string]any{{objects.FieldKeyID: "BLI-GAP"}}

	res := wave7BuildAlignResult(
		3, 1, 1, 1, 2,
		50.0, 40.0, 1,
		"VIS-ACTIVE", " VIS-FILTER ", "",
		true, false,
		nil, withoutGoals, parked, taxonomy, report,
	)
	assert.Equal(t, "VIS-FILTER", res["vision_filter"])
	assert.Equal(t, true, res["include_inactive"])
	assert.Equal(t, parked, res["parked"])
	assert.NotNil(t, res["teleological_alignment"])
	assert.Contains(t, res["semantic_drift_warning"], "2 item(s) exhibit teleological drift")

	cmd := NewAlignCmd()
	out := attachGroup01TestOutput(cmd)
	require.NoError(t, cmd.Flags().Set("format", "yaml"))
	sess := &SystemStorageSession{Ctx: cli.ContextForProjectRoot(t.TempDir())}
	err := wave7RenderAlignOutput(cmd, sess, wave7AlignOutputParams{
		result:         res,
		alignmentScore: 40.0,
	})
	require.NoError(t, err)
	assert.Contains(t, out.String(), "alignment_score:")

	errSess := &SystemStorageSession{StorageProvider: &stubAlignErrStorage{listErr: errors.New("list failed")}}
	reqMap := wave7LoadAlignReqToGoals(context.Background(), errSess)
	assert.Empty(t, reqMap)
	activeVis, scoring := wave7LoadAlignStrategicSet(context.Background(), errSess, "", "", false)
	assert.Empty(t, activeVis)
	assert.Empty(t, scoring)
}

func TestAsyncCheckNonBlocking_PrepareAndFormats(t *testing.T) {
	t.Run("prepareAsyncCheckCoordination error and success", func(t *testing.T) {
		cmd := NewCheckCmd()
		_, err := prepareAsyncCheckCoordination(cmd, func(*cobra.Command) (*cli.Context, error) {
			return nil, errors.New("missing cli context")
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing cli context")

		root := t.TempDir()
		setup, err := prepareAsyncCheckCoordination(cmd, func(*cobra.Command) (*cli.Context, error) {
			return cli.ContextForProjectRoot(root), nil
		})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(setup.operationID, "check_"))
		assert.Equal(t, root, setup.projectRoot)
		if setup.cleanup != nil {
			setup.cleanup()
		}
	})

	for _, tc := range []struct {
		name     string
		format   string
		expected string
	}{
		{name: "json", format: "json", expected: `"status": "started"`},
		{name: "yaml", format: "yaml", expected: "status: started"},
		{name: "table", format: "table", expected: "System check started in background"},
	} {
		t.Run("runCheckAsyncNonBlocking_"+tc.name, func(t *testing.T) {
			root := t.TempDir()
			cmd := NewCheckCmd()
			out := attachGroup01TestOutput(cmd)
			cli.SetContext(cmd, cli.ContextForProjectRoot(root))
			require.NoError(t, cmd.Flags().Set("format", tc.format))

			err := runCheckAsyncNonBlocking(cmd, nil)
			require.NoError(t, err)
			assert.Contains(t, out.String(), tc.expected)
		})
	}
}

func TestAuditBuffer_CommandsFormatsAndHelpers(t *testing.T) {
	rootCmd := NewAuditBufferCmd()
	require.NotNil(t, rootCmd)
	for _, sub := range []string{"stats", "flush", "enable", "disable"} {
		found, _, err := rootCmd.Find([]string{sub})
		require.NoError(t, err)
		assert.Equal(t, sub, found.Name())
	}

	buf := storage.GetGlobalAuditEventBuffer()
	defer buf.SetEnabled(false)

	t.Run("enable and disable", func(t *testing.T) {
		cmd := NewAuditBufferEnableCmd()
		out := attachGroup01TestOutput(cmd)
		require.NoError(t, runAuditBufferEnable(cmd, nil))
		assert.Contains(t, out.String(), "enabled")

		dCmd := NewAuditBufferDisableCmd()
		dOut := attachGroup01TestOutput(dCmd)
		require.NoError(t, runAuditBufferDisable(dCmd, nil))
		assert.Contains(t, dOut.String(), "disabled")
	})

	t.Run("flush", func(t *testing.T) {
		cmd := NewAuditBufferFlushCmd()
		out := attachGroup01TestOutput(cmd)
		require.NoError(t, runAuditBufferFlush(cmd, nil))
		assert.Contains(t, out.String(), "flushed")
	})

	t.Run("stats formats", func(t *testing.T) {
		buf.SetEnabled(true)
		if err := buf.AddEvent(map[string]any{
			objects.FieldKeyEventType:  "cache_invalidation",
			objects.FieldKeySeverity:   "low",
			objects.FieldKeyTargetKind: objects.KindGoal,
		}); err != nil {
			t.Logf("AddEvent: %v", err)
		}
		for _, format := range []string{"json", "yaml", "table"} {
			cmd := NewAuditBufferStatsCmd()
			out := attachGroup01TestOutput(cmd)
			cli.AddCommonFlags(cmd)
			require.NoError(t, cmd.Flags().Set("format", format))
			require.NoError(t, runAuditBufferStats(cmd, nil))
			assert.NotEmpty(t, out.String())
		}
		buf.SetEnabled(false)
		require.NoError(t, buf.Flush())

		badCmd := NewAuditBufferStatsCmd()
		cli.AddCommonFlags(badCmd)
		require.NoError(t, badCmd.Flags().Set("format", "xml"))
		err := runAuditBufferStats(badCmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported format")
	})

	t.Run("extractAuditBufferGroups variants", func(t *testing.T) {
		direct := []map[string]any{{"key": "k1"}}
		assert.Equal(t, direct, extractAuditBufferGroups(direct))

		mixed := []any{map[string]any{"key": "k2"}, "ignored"}
		got := extractAuditBufferGroups(mixed)
		require.Len(t, got, 1)
		assert.Equal(t, "k2", got[0]["key"])

		assert.Nil(t, extractAuditBufferGroups(123))
	})
}

func TestAuditReport_ExecutionAndOutputs(t *testing.T) {
	t.Run("missing project root returns error", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		t.Setenv(zqkenv.TestRoot().Name(), "")

		cmd := NewAuditReportCmd()
		err := runAuditReport(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")
	})

	root := prepareGroup01IsolatedProject(t)

	t.Run("stdout markdown output", func(t *testing.T) {
		cmd := NewAuditReportCmd()
		out := attachGroup01TestOutput(cmd)
		require.NoError(t, runAuditReport(cmd, nil))
		assert.NotEmpty(t, out.String())
	})

	for _, tc := range []struct {
		name      string
		format    string
		focus     string
		relPath   string
		wantEmpty bool
	}{
		{name: "json output to file suppresses stdout notice", format: "json", focus: "failures", relPath: filepath.Join("nested", "report.json"), wantEmpty: true},
		{name: "yaml output to file succeeds", format: "yaml", focus: "all", relPath: filepath.Join("nested2", "report.yaml"), wantEmpty: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outFile := filepath.Join(root, tc.relPath)
			cmd := NewAuditReportCmd()
			out := attachGroup01TestOutput(cmd)
			require.NoError(t, cmd.Flags().Set("focus", tc.focus))
			require.NoError(t, cmd.Flags().Set("format", tc.format))
			require.NoError(t, cmd.Flags().Set("output", outFile))
			require.NoError(t, runAuditReport(cmd, nil))
			if tc.wantEmpty {
				assert.Empty(t, out.String())
			}
			data, err := fileutil.ReadFile(outFile)
			require.NoError(t, err)
			assert.NotEmpty(t, data)
		})
	}

	t.Run("missing focus flag and output write errors", func(t *testing.T) {
		bareCmd := &cobra.Command{Use: "audit-report"}
		err := runAuditReport(bareCmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "focus flag")

		// Writing to an existing directory fails WriteFile
		dirTarget := filepath.Join(root, "existing_dir")
		require.NoError(t, fileutil.MkdirAll(dirTarget, 0o755))
		cmdDir := NewAuditReportCmd()
		attachGroup01TestOutput(cmdDir)
		require.NoError(t, cmdDir.Flags().Set("output", dirTarget))
		err = runAuditReport(cmdDir, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to write report")

		// Parent path is a regular file -> MkdirAll fails
		fileParent := filepath.Join(root, "not_a_dir")
		require.NoError(t, fileutil.WriteFile(fileParent, []byte("x"), 0o600))
		cmdParent := NewAuditReportCmd()
		attachGroup01TestOutput(cmdParent)
		require.NoError(t, cmdParent.Flags().Set("output", filepath.Join(fileParent, "report.md")))
		err = runAuditReport(cmdParent, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to create output directory")
	})
}

func TestAuditStream_StreamAuditRecords(t *testing.T) {
	t.Parallel()

	ch := make(chan audit.AuditRecord, 1)
	ch <- audit.AuditRecord{
		ID:     "EVT-1",
		Action: "test_event",
	}
	close(ch)

	var out bytes.Buffer
	err := streamAuditRecords(context.Background(), ch, &out)
	require.NoError(t, err)
	assert.Contains(t, out.String(), `"EVT-1"`)
}

func TestAutoFixCacheInvalidation_Branches(t *testing.T) {
	origGetter := getAsyncValidatorForCacheInvalidation
	t.Cleanup(func() {
		getAsyncValidatorForCacheInvalidation = origGetter
	})

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	root := t.TempDir()

	t.Run("nil async validator and nil cmd", func(t *testing.T) {
		getAsyncValidatorForCacheInvalidation = func(context.Context, string, int) *validation.AsyncValidator {
			return nil
		}
		fixCtx := &AutoFixContext{
			Ctx:    cli.ContextForProjectRoot(root),
			Logger: logger,
		}
		invalidateValidationCacheForObject(fixCtx, "OBJ-1")
	})

	t.Run("running async validator skips invalidation", func(t *testing.T) {
		v := validation.NewAsyncValidator(pkgctx.NewSystemContext(), root, 1, time.Hour)
		require.NoError(t, v.Start())
		t.Cleanup(func() {
			if err := v.Stop(); err != nil {
				t.Errorf("stop validator: %v", err)
			}
		})

		getAsyncValidatorForCacheInvalidation = func(context.Context, string, int) *validation.AsyncValidator {
			return v
		}
		cmd := &cobra.Command{Use: "check"}
		cmd.SetContext(context.Background())
		fixCtx := &AutoFixContext{
			Cmd:    cmd,
			Ctx:    cli.ContextForProjectRoot(root),
			Logger: logger,
		}
		invalidateValidationCacheForObject(fixCtx, "OBJ-2")
	})

	t.Run("stopped async validator invalidates cache", func(t *testing.T) {
		v := validation.NewAsyncValidator(pkgctx.NewSystemContext(), root, 1, time.Hour)
		getAsyncValidatorForCacheInvalidation = func(context.Context, string, int) *validation.AsyncValidator {
			return v
		}
		fixCtx := &AutoFixContext{
			Ctx:    cli.ContextForProjectRoot(root),
			Logger: logger,
		}
		invalidateValidationCacheForObject(fixCtx, "OBJ-3")
	})
}

func TestAutoFixBatch_AdditionalCoveragePaths(t *testing.T) {
	t.Run("newAutofixStorageProvider error and nil factory paths", func(t *testing.T) {
		origFactory := autofixStorageFactoryProvider
		t.Cleanup(func() { autofixStorageFactoryProvider = origFactory })

		autofixStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
			return nil, errors.New("factory failed")
		}
		_, err := newAutofixStorageProvider(context.Background(), t.TempDir())
		require.Error(t, err)

		autofixStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
			return nil, nil
		}
		_, err = newAutofixStorageProvider(context.Background(), t.TempDir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "storage factory is nil")
	})

	t.Run("runAutoFixProcessPending with sync-glossary when autofix dir missing", func(t *testing.T) {
		root := t.TempDir()
		cmd := NewAutoFixProcessPendingCmd()
		require.NoError(t, cmd.Flags().Set("project-root", root))
		require.NoError(t, cmd.Flags().Set("sync-glossary", "true"))
		require.Error(t, runAutoFixProcessPending(cmd, nil))
	})

	t.Run("applyAutoFixLiveIssues and batch metrics/audit", func(t *testing.T) {
		t.Setenv(metricsrecording.AsyncAuditMetricsEventsEnv(), "1")
		root := prepareGroup01IsolatedProject(t)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		cliCtx := cli.ContextForProjectRoot(root)
		cmd := NewAutoFixBatchCmd()

		parsedObj := &parser.ParsedObject{
			ID:   "BLI-LIVE-1",
			Kind: objects.KindBacklogItem,
			Properties: map[string]any{
				objects.FieldKeyID:    "BLI-LIVE-1",
				objects.FieldKeyKind:  objects.KindBacklogItem,
				objects.FieldKeyTitle: "Live autofix target",
			},
		}
		fixCtx := initializeAutoFixContext(cliCtx, cmd, parsedObj, filepath.Join(root, paths.ProjectDataDir, "x.yaml"), objects.KindBacklogItem, nil, nil)
		specFixer := NewSpecBasedAutoFixer(cliCtx, logger)
		res := &ProcessBatchResult{}

		issues := []AutoFixBatchIssue{
			{
				ObjectID:   "BLI-LIVE-1",
				ObjectKind: objects.KindBacklogItem,
				Issue:      Issue{Category: "instance_validation", Message: "Field schema_version is required", AutoFixable: true},
			},
			{
				ObjectID:   "BLI-LIVE-1",
				ObjectKind: objects.KindBacklogItem,
				Issue:      Issue{Category: "unknown_category", Message: "unfixable", AutoFixable: false},
			},
		}
		fixed, skipped, traceIndexes := applyAutoFixLiveIssues(fixCtx, parsedObj, issues, nil, specFixer, nil, "BATCH-LIVE", logger, res)
		assert.GreaterOrEqual(t, fixed+skipped, 2)
		assert.NotNil(t, traceIndexes)

		res.Processed = 2
		res.Fixed = 1
		res.Failed = 1
		res.Errors = []string{"sample error"}
		sp, err := newAutofixStorageProvider(pkgctx.NewSystemContext(), root)
		require.NoError(t, err)
		t.Cleanup(func() { shutdownAutofixFileStorage(sp) })
		createBatchMetrics(pkgctx.NewSystemContext(), sp, "BATCH-LIVE", res, time.Second)
		createBatchAuditEvent(pkgctx.NewSystemContext(), root, "BATCH-LIVE", res, time.Second, sp)
	})
}

func TestAutoFixBatch_LiveChunkAndTxError(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.autofix.livechunk",
		SeedSchemaPlane: true,
	})
	t.Chdir(proj.Root)
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	secCtx := pkgctx.NewSystemSecurityContext()
	liveObj := map[string]any{
		objects.FieldKeyID:     "BLI-LIVE-CHUNK",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyTitle:  "Live chunk autofix",
		objects.FieldKeyStatus: objects.ObjectStatusPlanned,
	}
	require.NoError(t, proj.FileStorage.Create(storage.WithCLIOperation(context.Background()), secCtx, liveObj))

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	cliCtx := cli.ContextForProjectRoot(proj.Root)
	cmd := NewAutoFixBatchCmd()
	proc := NewAutoFixBatchProcessor(proj.Root, logger, proj.FileStorage)

	batch := &AutoFixBatch{
		BatchID:     "B-LIVE-CHUNK",
		ProjectRoot: proj.Root,
		Issues: []AutoFixBatchIssue{
			{
				ObjectID:   "BLI-LIVE-CHUNK",
				ObjectKind: objects.KindBacklogItem,
				Issue:      Issue{Category: "instance_validation", Message: "Field description is required", AutoFixable: true},
			},
			{
				ObjectID:   "BLI-LIVE-CHUNK",
				ObjectKind: objects.KindBacklogItem,
				Issue:      Issue{Category: "unknown_category", Message: "unfixable", AutoFixable: false},
			},
		},
	}
	res := proc.ProcessBatch(cliCtx, cmd, batch, "B-LIVE-CHUNK", 0)
	assert.GreaterOrEqual(t, res.Processed, 1)

	unlock, lockErr := acquireExclusiveAutoFixCheckLock(NewCheckCmd())
	require.NoError(t, lockErr)
	assert.Nil(t, unlock)

	_, plErr := proc.pl.Run(&pipeline.Context{Ctx: context.Background()}, "invalid-fn-payload")
	require.Error(t, plErr)

	origTx := autofixTxWrapperProvider
	t.Cleanup(func() { autofixTxWrapperProvider = origTx })
	autofixTxWrapperProvider = func(context.Context, storage.ObjectStorageProvider) (*storage.TransactionalStorageWrapper, error) {
		return nil, errors.New("tx init failed")
	}
	txRes := &ProcessBatchResult{}
	state := &autofixBatchState{stdctx: context.Background(), storageProvider: proj.FileStorage}
	proc.processAutoFixChunk(cliCtx, cmd, state, batch, "B-TX-ERR", batch.Issues, 0, 1, txRes)
	assert.Equal(t, len(batch.Issues), txRes.Failed)
}

func TestAutoFixBatch_EdgeErrorBranches(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// ReadDir non-NotExist error when .zqk is a file.
	zqkFile := filepath.Join(root, paths.ProjectDataDir)
	require.NoError(t, fileutil.WriteStandardFile(zqkFile, []byte("not-a-dir")))
	ppCmd := NewAutoFixProcessPendingCmd()
	require.NoError(t, ppCmd.Flags().Set("project-root", root))
	require.Error(t, runAutoFixProcessPending(ppCmd, nil))

	// runAutoFixIngestStage and runAutoFixCommitStage with nil pctx.Outcome.
	batchFile := filepath.Join(t.TempDir(), "AUTOFIX-NIL-OUTCOME.json")
	require.NoError(t, fileutil.WriteStandardFile(batchFile, []byte(`{"batch_id":"B-NIL"}`)))
	ingestOut, err := runAutoFixIngestStage(t.TempDir(), "AUTOFIX-NIL-OUTCOME.json", time.Now(), &pipeline.Context{}, batchFile)
	require.NoError(t, err)
	assert.NotNil(t, ingestOut)

	proc := NewAutoFixBatchProcessor(t.TempDir(), logger, nil)
	commitOut, err := runAutoFixCommitStage(cli.ContextForProjectRoot(t.TempDir()), NewAutoFixBatchCmd(), proc, 5, &pipeline.Context{}, &pipeline.Envelope{Payload: &AutoFixBatch{BatchID: "B-EMPTY"}})
	require.NoError(t, err)
	assert.NotNil(t, commitOut)

	// renameBatchFileAfterProcessing error when destination is a non-empty directory.
	renameDir := t.TempDir()
	srcFile := filepath.Join(renameDir, "AUTOFIX-ERR.json")
	require.NoError(t, fileutil.WriteStandardFile(srcFile, []byte("{}")))
	destDir := filepath.Join(renameDir, "FIXED_AUTOFIX-ERR.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(destDir, "keep"), paths.DirPerm755))
	require.Error(t, renameBatchFileAfterProcessing(srcFile, true))
}
