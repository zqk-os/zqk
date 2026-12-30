package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubAlignErrStorage struct {
	storage.ObjectStorageProvider
	listErr error
}

func (s *stubAlignErrStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	return nil, s.listErr
}

func TestRunAlign_ScoreDashboardTableGapsAndErrors(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	store := &mockAlignStorage{
		objects: map[string]map[string]any{
			"GOAL-1": {
				objects.FieldKeyID:     "GOAL-1",
				"_kind":                objects.KindGoal,
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			"REQ-1": {
				objects.FieldKeyID:       "REQ-1",
				"_kind":                  objects.KindRequirement,
				objects.FieldKeyStatus:   objects.ObjectStatusActive,
				objects.FieldKeyGoalRefs: []string{"GOAL-1"},
			},
			"BLI-1": {
				objects.FieldKeyID:              "BLI-1",
				"_kind":                         objects.KindBacklogItem,
				objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
				objects.FieldKeyRequirementRefs: []string{"REQ-1"},
			},
			"BLI-2": {
				objects.FieldKeyID:     "BLI-2",
				"_kind":                objects.KindBacklogItem,
				objects.FieldKeyStatus: objects.ObjectStatusPlanned,
			},
		},
	}

	t.Run("score only outputs numeric percentage", func(t *testing.T) {
		cmd := NewAlignCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		initTestAlignContext(t, cmd, proj.Root, store, &out)
		require.NoError(t, runAlign(cmd, false, "", true, false, false, ""))
		assert.Equal(t, "50.0\n", out.String())
	})

	t.Run("dashboard mode renders dashboard", func(t *testing.T) {
		cmd := NewAlignCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		initTestAlignContext(t, cmd, proj.Root, store, &out)
		require.NoError(t, runAlign(cmd, false, "", false, true, false, ""))
		assert.Contains(t, out.String(), "50.0")
	})

	t.Run("table mode with gaps only", func(t *testing.T) {
		cmd := NewAlignCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		initTestAlignContext(t, cmd, proj.Root, store, &out)
		require.NoError(t, cmd.Flags().Set("format", "table"))
		require.NoError(t, runAlign(cmd, true, "", false, false, false, ""))
		assert.NotEmpty(t, out.String())
	})

	t.Run("gaps only with goal filter", func(t *testing.T) {
		cmd := NewAlignCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		initTestAlignContext(t, cmd, proj.Root, store, &out)
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runAlign(cmd, true, "GOAL-1", false, false, false, ""))
		assert.Contains(t, out.String(), `"goal_filter": "GOAL-1"`)
	})

	t.Run("list error propagates", func(t *testing.T) {
		cmd := NewAlignCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		errStore := &stubAlignErrStorage{listErr: errors.New("boom")}
		initTestAlignContext(t, cmd, proj.Root, errStore, &out)
		err := runAlign(cmd, false, "", false, false, false, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list backlog_item")
	})
}

func TestWave7ResolveAlignItemGoalRefs_StringAndReadFallback(t *testing.T) {
	t.Parallel()
	store := &mockAlignStorage{
		objects: map[string]map[string]any{
			"REQ-DIRECT": {
				objects.FieldKeyID:       "REQ-DIRECT",
				"_kind":                  objects.KindRequirement,
				objects.FieldKeyGoalRefs: []string{"GOAL-9"},
			},
		},
	}
	sess := &SystemStorageSession{StorageProvider: store}
	reqToGoalRefs := map[string]map[string]bool{}
	obj := map[string]any{
		objects.FieldKeyRequirementRefs: []string{"REQ-DIRECT"},
		"requirement_ref":               "REQ-DIRECT",
	}
	refs := wave7ResolveAlignItemGoalRefs(context.Background(), sess, obj, reqToGoalRefs)
	assert.True(t, refs["GOAL-9"])
	assert.True(t, reqToGoalRefs["REQ-DIRECT"]["GOAL-9"])
}

type stubBatchTx struct {
	storage.ObjectStorageProvider
	commitErr  error
	rolledBack bool
}

func (s *stubBatchTx) Commit(_ context.Context) error {
	return s.commitErr
}

func (s *stubBatchTx) Rollback(_ context.Context) error {
	s.rolledBack = true
	return nil
}

func TestAutoFixBatchCmd_FlagValidationAndMissingDirs(t *testing.T) {
	t.Run("runAutoFixBatch requires batch-file and project-root", func(t *testing.T) {
		cmd := NewAutoFixBatchCmd()
		err := runAutoFixBatch(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--batch-file is required")

		require.NoError(t, cmd.Flags().Set("batch-file", "/tmp/b.json"))
		err = runAutoFixBatch(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--project-root is required")
	})

	t.Run("runAutoFixProcessPending requires project-root and handles missing dir", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		t.Setenv(zqkenv.TestRoot().Name(), "")

		cmd := NewAutoFixProcessPendingCmd()
		err := runAutoFixProcessPending(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--project-root is required")

		root := t.TempDir()
		require.NoError(t, cmd.Flags().Set("project-root", root))
		require.NoError(t, runAutoFixProcessPending(cmd, nil))

		autofixDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
		require.NoError(t, fileutil.MkdirAll(autofixDir, paths.DirPerm755))
		require.NoError(t, runAutoFixProcessPending(cmd, nil))
	})
}

func TestAutoFixBatchStages_ErrorAndEdgePaths(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	root := t.TempDir()

	now := time.Now().UTC()
	t.Run("ingest stage rejects non-string and missing file", func(t *testing.T) {
		pctx := &pipeline.Context{}
		_, err := runAutoFixIngestStage(root, "b.json", now, pctx, 123)
		require.Error(t, err)
		_, err = runAutoFixIngestStage(root, "b.json", now, pctx, filepath.Join(root, "missing.json"))
		require.Error(t, err)
	})

	t.Run("normalize stage rejects bad payloads", func(t *testing.T) {
		pctx := &pipeline.Context{}
		_, err := runAutoFixNormalizeStage(logger, "b.json", pctx, "not-env")
		require.Error(t, err)
		_, err = runAutoFixNormalizeStage(logger, "b.json", pctx, &pipeline.Envelope{Payload: 42})
		require.Error(t, err)
		_, err = runAutoFixNormalizeStage(logger, "b.json", pctx, &pipeline.Envelope{Payload: []byte("{bad")})
		require.Error(t, err)
	})

	t.Run("commit and finalize stages reject bad payloads", func(t *testing.T) {
		pctx := &pipeline.Context{}
		proc := NewAutoFixBatchProcessor(root, logger, nil)
		_, err := runAutoFixCommitStage(cli.ContextForProjectRoot(root), nil, proc, 10, pctx, "bad")
		require.Error(t, err)
		_, err = runAutoFixCommitStage(cli.ContextForProjectRoot(root), nil, proc, 10, pctx, &pipeline.Envelope{Payload: "bad"})
		require.Error(t, err)
		_, err = runAutoFixFinalizeStage("b.json", root, proc, logger, now, pctx, "bad")
		require.Error(t, err)
		out, err := runAutoFixFinalizeStage("b.json", root, proc, logger, now, pctx, &pipeline.Envelope{Payload: "not-batch"})
		require.NoError(t, err)
		assert.NotNil(t, out)
	})
}

func TestAutoFixBatchHelpers_CommitTraceNormalizeAndRename(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	assert.Nil(t, normalizeAutoFixBatchIssues(nil))
	flattened := normalizeAutoFixBatchIssues(&AutoFixBatch{
		Objects: []AutoFixBatchObject{
			{ObjectID: "BLI-1", ObjectKind: objects.KindBacklogItem, Issues: []Issue{{Category: "cat", Message: "msg"}}},
		},
	})
	require.Len(t, flattened, 1)
	assert.Equal(t, "BLI-1", flattened[0].ObjectID)

	trace := []AutoFixIssueTrace{{Status: autoFixTraceStatusFixedPrepared}, {Status: autoFixTraceStatusFixedPrepared}}
	updateAutoFixTracePersistence(trace, []int{0, 1, 99}, true)
	assert.Equal(t, autoFixTraceStatusFixedPersisted, trace[0].Status)
	assert.True(t, trace[0].Persisted)
	updateAutoFixTracePersistence(trace, []int{1}, false)
	assert.Equal(t, autoFixTraceStatusFixedNotPersist, trace[1].Status)
	assert.False(t, trace[1].Persisted)

	res := &ProcessBatchResult{Fixed: 1, Trace: trace}
	tx := &stubBatchTx{commitErr: errors.New("commit failed")}
	commitAutoFixChunk(context.Background(), tx, "BATCH-1", 0, 1, 1, 0, 0, logger, res)
	assert.True(t, tx.rolledBack)
	assert.Equal(t, 0, res.Fixed)
	assert.Equal(t, 1, res.Failed)
	assert.Equal(t, autoFixTraceStatusChunkRolledBack, res.Trace[0].Status)

	okTx := &stubBatchTx{}
	commitAutoFixChunk(context.Background(), okTx, "BATCH-1", 0, 1, 0, 1, 0, logger, res)

	state := &autofixBatchState{valCache: validation.NewValidationStateCache(t.TempDir(), 0)}
	issues := []AutoFixBatchIssue{{ObjectID: "BLI-MISSING"}}
	_, skipped, failed := handleAutoFixObjectReadErr(state, "BLI-MISSING", issues, storage.ErrObjectNotFound, res)
	assert.Equal(t, 1, skipped)
	assert.Equal(t, 0, failed)
	_, skipped, failed = handleAutoFixObjectReadErr(state, "BLI-ERR", issues, errors.New("io err"), res)
	assert.Equal(t, 0, skipped)
	assert.Equal(t, 1, failed)

	assert.Equal(t, 1, recordStaleAutoFixIssues(issues, res))

	dir := t.TempDir()
	require.NoError(t, renameBatchFileAfterProcessing(filepath.Join(dir, "nope.json"), true))
	already := filepath.Join(dir, "FIXED_b.json")
	require.NoError(t, fileutil.WriteFile(already, []byte("{}"), 0o600))
	require.NoError(t, renameBatchFileAfterProcessing(already, true))
	pending := filepath.Join(dir, "AUTOFIX-1.json")
	require.NoError(t, fileutil.WriteFile(pending, []byte("{}"), 0o600))
	require.NoError(t, renameBatchFileAfterProcessing(pending, false))
	_, statErr := fileutil.Stat(filepath.Join(dir, "PROCESSED_AUTOFIX-1.json"))
	require.NoError(t, statErr)
}
