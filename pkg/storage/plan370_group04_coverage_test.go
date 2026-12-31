package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newPlan370G04Storage(t *testing.T) (*FileObjectStorage, string, *pkgctx.SecurityContext) {
	t.Helper()
	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	f, err := NewFileObjectStorageForTest(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := RunProjectTestTeardown(TempProjectTeardown(root, f)); err != nil {
			t.Logf("teardown: %v", err)
		}
	})
	return f, root, pkgctx.NewSystemSecurityContext()
}

type errYAMLMarshalerG04 struct{}

func (errYAMLMarshalerG04) MarshalYAML() (any, error) {
	return nil, errors.New("yaml marshal error")
}

type mockCASListReaderG04 struct {
	ids     []string
	listErr error
	hashes  map[string]string
	data    map[string][]byte
	readErr map[string]error
}

func (m *mockCASListReaderG04) GetHashForID(id string) (string, error) {
	if h, ok := m.hashes[id]; ok {
		return h, nil
	}
	return "", ErrObjectNotFound
}

func (m *mockCASListReaderG04) Read(id string) ([]byte, error) {
	if err, ok := m.readErr[id]; ok {
		return nil, err
	}
	if b, ok := m.data[id]; ok {
		return b, nil
	}
	return nil, ErrObjectNotFound
}

func (m *mockCASListReaderG04) ListIDs() ([]string, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.ids, nil
}

func TestPlan370Group04_DynamicHelperValues(t *testing.T) {
	t.Run("datetime_and_object", func(t *testing.T) {
		assert.Equal(t, testDateTimeFixed, generateDateTimeValue(nil))
		assert.Equal(t, testDateTimeFixed, generateDateTimeValue(map[string]any{"pattern": ConstStreamTD2D2D2Z}))
		assert.Equal(t, testDateFixed, generateDateTimeValue(map[string]any{"pattern": "^\\d{4}-\\d{2}-\\d{2}$"}))
		obj := generateObjectValue(nil)
		assert.Equal(t, "value", obj["key"])
		assert.Equal(t, 42, obj["num"])
	})

	cases := []struct {
		name     string
		fieldDef any
		minLen   int
	}{
		{name: "non_map", fieldDef: "invalid", minLen: 1},
		{name: "string", fieldDef: map[string]any{objects.FieldKeyType: "string", "validation": map[string]any{"required": true}}, minLen: 1},
		{name: "integer", fieldDef: map[string]any{objects.FieldKeyType: "integer"}, minLen: 1},
		{name: "number", fieldDef: map[string]any{objects.FieldKeyType: "number"}, minLen: 1},
		{name: "boolean", fieldDef: map[string]any{objects.FieldKeyType: "boolean"}, minLen: 2},
		{name: "list", fieldDef: map[string]any{objects.FieldKeyType: "list"}, minLen: 1},
		{name: "enum_with_vals", fieldDef: map[string]any{objects.FieldKeyType: "enum", "validation": map[string]any{"enum": []any{"a", "b"}}}, minLen: 2},
		{name: "enum_empty", fieldDef: map[string]any{objects.FieldKeyType: "enum"}, minLen: 1},
		{name: "datetime", fieldDef: map[string]any{objects.FieldKeyType: "datetime"}, minLen: 1},
		{name: "object", fieldDef: map[string]any{objects.FieldKeyType: "object"}, minLen: 1},
		{name: "default_type", fieldDef: map[string]any{objects.FieldKeyType: "custom"}, minLen: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vals := generateTestValuesWithBoundaries("f", tc.fieldDef)
			assert.GreaterOrEqual(t, len(vals), tc.minLen)
		})
	}
}

func TestPlan370Group04_FileStorageCoreAndNilReceivers(t *testing.T) {
	var nilF *FileObjectStorage
	assert.Nil(t, nilF.GetTestCleanup())
	assert.Nil(t, nilF.loadWriteBuffer())
	assert.Nil(t, nilF.loadWAL())
	assert.Nil(t, nilF.loadWriteBehindWorker())
	assert.NoError(t, nilF.CheckTestRepoWriteGuard())
	assert.Nil(t, nilF.augmentCtxForAuditDuringWriteBehindApply(nil)) //nolint:staticcheck // intentionally testing nil context guard

	f, _, secCtx0 := newPlan370G04Storage(t)
	_ = secCtx0
	assert.NoError(t, f.saveHashRegistry(nil))
	hr := NewHashRegistry(context.Background(), f.GetKindDir("goal"), "goal")
	f.SetReplayPhase(true)
	assert.NoError(t, f.saveHashRegistry(hr))
	f.SetReplayPhase(false)
	f.initCtxMu.Lock()
	f.initCtx = context.Background()
	f.initCtxMu.Unlock()
	assert.NoError(t, f.saveHashRegistry(hr))

	buf := NewObjectWriteBuffer()
	buf.Enqueue(OpCreate, "goal", "GOAL-1", 1, []byte("{}"))
	f.storeWriteBuffer(buf)
	assert.NoError(t, f.TryCompactWAL())

	err := f.ValidateObject(context.Background(), map[string]any{
		objects.FieldKeyKind: "goal",
	}, "goal", "")
	assert.Error(t, err)
}

func TestPlan370Group04_BulkOperationsErrorPaths(t *testing.T) {
	f, _, secCtx := newPlan370G04Storage(t)
	ctx := WithCLIOperation(context.Background())

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err := f.BulkCreate(cancelledCtx, secCtx, []map[string]any{{objects.FieldKeyKind: "goal"}})
	assert.ErrorIs(t, err, context.Canceled)

	res, err := f.BulkCreate(ctx, secCtx, []map[string]any{
		{objects.FieldKeyTitle: "missing kind"},
		{objects.FieldKeyKind: "unknown_kind_xyz"},
		{objects.FieldKeyKind: "goal", objects.FieldKeyID: "INVALID-ID"},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.FailureCount)

	emptyRootF := &FileObjectStorage{}
	emptyRootF.flushBulkListingIndexes()

	needsRollback := true
	tx, txErr := f.BeginTransaction(ctx)
	require.NoError(t, txErr)
	rollbackBulkTx(ctx, tx, &needsRollback)
}

func TestPlan370Group04_BulkDeleteBoundaries(t *testing.T) {
	f, _, secCtx := newPlan370G04Storage(t)
	cliCtx := WithCLIOperation(context.Background())

	_, err := f.BulkDelete(context.Background(), secCtx, []string{"GOAL-1"}, false)
	assert.Error(t, err)

	emptyRes, err := f.BulkDelete(cliCtx, secCtx, nil, false)
	require.NoError(t, err)
	assert.Equal(t, 0, emptyRes.TotalCount)

	err = f.Create(cliCtx, secCtx, map[string]any{
		objects.FieldKeyKind:   "agent_task",
		objects.FieldKeyID:     "ATK-G04-BULK-1",
		objects.FieldKeyTitle:  "Bulk task",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	})
	require.NoError(t, err)

	delRes, err := f.BulkDelete(cliCtx, secCtx, []string{"GOAL-MISSING-999", "ATK-G04-BULK-1", "ATK-MISSING-999"}, false)
	require.NoError(t, err)
	assert.Equal(t, 3, delRes.TotalCount)
	assert.GreaterOrEqual(t, delRes.FailureCount, 1)

	require.NoError(t, f.Close())
	_, err = f.BulkDelete(cliCtx, secCtx, []string{"GOAL-1"}, false)
	assert.ErrorIs(t, err, ErrStorageClosed)
}

func TestPlan370Group04_CASAndRawOperations(t *testing.T) {
	f, root, secCtx0 := newPlan370G04Storage(t)
	_ = secCtx0
	ctx := context.Background()

	_, err := f.getContentAddressableStorage("unknown_kind_xyz")
	assert.Error(t, err)
	assert.Error(t, f.DeleteObjectRaw(ctx, "unknown_kind_xyz", "ID-1"))
	assert.Error(t, f.RenameObjectRaw(ctx, "unknown_kind_xyz", "ID-1", "ID-2"))
	assert.Error(t, f.RenameObjectRaw(ctx, "agent_task", "ATK-NONEXISTENT-1", "ATK-NONEXISTENT-2"))
	assert.Error(t, f.WriteObjectRaw(ctx, "unknown_kind_xyz", "ID-1", []byte("id: ID-1\n")))
	assert.NoError(t, f.WriteObjectRaw(ctx, objects.KindAuditEvent, "AUD-G04-1", []byte("id: AUD-G04-1\nkind: audit_event\n")))

	_, err = f.PutStreamSegmentChunk("unknown_kind_xyz", "ID-1", []byte("data"))
	assert.Error(t, err)
	_, err = f.PutStreamSegment("unknown_kind_xyz", "ID-1", []byte("data"))
	assert.Error(t, err)
	_, err = f.GetStreamSegmentChunk("unknown_kind_xyz", "ID-1")
	assert.Error(t, err)

	f.logSkippedGlobalQueueBind("msg", "/other/root")
	nonTempF := &FileObjectStorage{projectRoot: "/non/temp/project/root"}
	nonTempF.logSkippedGlobalQueueBind("msg", "/other/root")

	_, err = f.RecoverCASObjectViaStorage(ctx, nil, "UNKNOWnprefix-1", nil)
	assert.Error(t, err)
	_, err = (&FileObjectStorage{idValidator: f.idValidator}).RecoverCASObjectViaStorage(ctx, nil, "ATK-1", nil)
	assert.Error(t, err)
	_, recErr := f.RecoverCASObjectViaStorage(ctx, nil, "ATK-G04-REC-1", &caspkg.CASRecoveryOptions{})
	_ = recErr
	_ = root
}

func TestPlan370Group04_CASDiscoveryAndScan(t *testing.T) {
	ctx := context.Background()
	f, root, secCtx0 := newPlan370G04Storage(t)
	assert.NotNil(t, secCtx0)

	assert.True(t, (&FileObjectStorage{}).idBelongsToKind("ATK-1", "agent_task"))
	assert.False(t, f.EnsureCASIndexFromPath("", "agent_task", "/a.yaml"))
	assert.False(t, f.EnsureCASIndexFromPath("GOAL-1", "agent_task", "/a.yaml"))
	assert.False(t, f.EnsureCASIndexFromPath("ATK-1", "agent_task", "/not_a_hash.yaml"))
	assert.False(t, f.EnsureCASIndexFromPath("ID-1", "unknown_kind_xyz", "/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.yaml"))
	assert.False(t, f.EnsureCASIndexFromPath("ATK-1", "agent_task", filepath.Join(root, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.yaml")))

	assert.Error(t, f.EnsureCASIndexFromPaths("unknown_kind_xyz", map[string]string{"ID-1": "/a.yaml"}))
	assert.NoError(t, f.EnsureCASIndexFromPaths("agent_task", map[string]string{
		"GOAL-1": "/a.yaml",
		"ATK-1":  "/not_a_hash.yaml",
		"ATK-2":  filepath.Join(root, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.yaml"),
	}))

	assert.NoError(t, f.EnsureCASIndexPopulatedFromScan(ctx, objects.KindAuditEvent))
	assert.Error(t, f.EnsureCASIndexPopulatedFromScan(ctx, "unknown_kind_xyz"))
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	kindDir := f.GetKindDir("agent_task")
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	dummyHash := filepath.Join(kindDir, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.yaml")
	require.NoError(t, fileutil.WriteFile(dummyHash, []byte("id: ATK-1\n"), paths.FilePerm600))
	assert.ErrorIs(t, f.EnsureCASIndexPopulatedFromScan(cancelledCtx, "agent_task"), context.Canceled)
}

func TestPlan370Group04_HelpersImpl(t *testing.T) {
	f, root, secCtx := newPlan370G04Storage(t)
	ctx := context.Background()

	nonTemp := &FileObjectStorage{projectRoot: "/non-temp-repo-root-g04"}
	assert.Error(t, nonTemp.CheckTestRepoWriteGuard())

	require.NoError(t, fileutil.MkdirAll(filepath.Dir(paths.SessionStatePath(root)), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(paths.SessionStatePath(root), []byte("SES-G04-1\n"), paths.FilePerm600))
	obj := map[string]any{objects.FieldKeyKind: "agent_task", objects.FieldKeyID: "ATK-G04-META"}
	f.ensureObjectMetadata(ctx, obj, secCtx, true)

	_, err := f.kindDirectoryName("unknown_kind_xyz")
	assert.Error(t, err)

	err = saveHashRegistryWithExponentialBackoff(func() error { return errors.New("boom") })
	assert.Error(t, err)
	assert.NoError(t, f.saveHashRegistryWithRetry(nil, "", "", ""))

	err = f.writeObjectFileWithPerm(ctx, filepath.Join(root, "bad.yaml"), map[string]any{"bad": errYAMLMarshalerG04{}}, paths.FilePerm600)
	assert.Error(t, err)

	blockingFile := filepath.Join(root, "blocking_file")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm600))
	err = f.writeObjectFileViaQueue(ctx, filepath.Join(blockingFile, "sub.yaml"), []byte("a: 1\n"), paths.FilePerm600)
	assert.Error(t, err)

	ksPath := filepath.Join(root, "keystore", "entry.yaml")
	assert.NoError(t, f.writeObjectFileViaQueue(ctx, ksPath, []byte("a: 1\n"), paths.FilePerm600))
}

func TestPlan370Group04_InitImplAndShutdown(t *testing.T) {
	badRoot := t.TempDir()
	zqkFile := filepath.Join(badRoot, ".zqk")
	require.NoError(t, fileutil.WriteFile(zqkFile, []byte("not a dir"), paths.FilePerm600))
	_, _, err := resolveFileObjectStorageProjectAndProcessDir(badRoot)
	assert.Error(t, err)

	root := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, root)
	initCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f, err := NewFileObjectStorage(root, &FileObjectStorageOptions{InitContext: initCtx})
	require.NoError(t, err)

	f.logGlobalWiringSkip("msg", "/other", "/non/temp/root")
	assert.NoError(t, f.Close())

	t.Run("test_data_dir_override", func(t *testing.T) {
		dataRoot := t.TempDir()
		customData := filepath.Join(dataRoot, "custom_process")
		require.NoError(t, fileutil.MkdirAll(customData, paths.DirPerm755))
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", dataRoot)
		t.Setenv("ZQK_PATHS_TEST_DATA_DIR", customData)
		t.Chdir(dataRoot)
		gotRoot, gotProcess, resolveErr := resolveFileObjectStorageProjectAndProcessDir("")
		if resolveErr == nil {
			assert.Equal(t, dataRoot, gotRoot)
			_ = gotProcess
		}
	})
}

func TestPlan370Group04_ListCASGeneralImpl(t *testing.T) {
	f, _, secCtx := newPlan370G04Storage(t)
	ctx := context.Background()
	filter := ListFilter{Kind: "agent_task", Limit: 10, Offset: 50}
	storageCtx := &StorageContext{EnableGrouping: true, MaxGroupSize: 10}

	mockFail := &mockCASListReaderG04{listErr: errors.New("list boom")}
	_, err := f.listCASPathGeneral(ctx, secCtx, storageCtx, filter, 10, false, mockFail, nil)
	assert.Error(t, err)

	mockEmpty := &mockCASListReaderG04{}
	res, err := f.listCASPathGeneral(ctx, secCtx, storageCtx, filter, 10, false, mockEmpty, nil)
	require.NoError(t, err)
	assert.Empty(t, res.Objects)

	_, _, err = f.resolveCASListCandidateIDs(ctx, ListFilter{Kind: "unknown_kind_xyz"}, mockEmpty)
	assert.Error(t, err)

	mockReadErr := &mockCASListReaderG04{
		ids:     []string{"ATK-1"},
		readErr: map[string]error{"ATK-1": errors.New("io boom")},
	}
	assert.Nil(t, f.loadCASOrDiskFallbackObject("agent_task", mockReadErr, nil, "ATK-1"))

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = f.listCASPathGeneral(cancelledCtx, secCtx, storageCtx, filter, 10, false, mockEmpty, nil)
	assert.Error(t, err)

	buf := NewObjectWriteBuffer()
	buf.Enqueue(OpCreate, "agent_task", "ATK-PEND-1", 1, []byte("{}"))
	buf.Enqueue(OpDelete, "agent_task", "ATK-DEL-1", 2, nil)
	f.storeWriteBuffer(buf)
	idSet := map[string]bool{"ATK-DEL-1": true}
	f.applyWriteBehindToListIDSet("agent_task", idSet)
	assert.True(t, idSet["ATK-PEND-1"])
	assert.False(t, idSet["ATK-DEL-1"])
}

func TestPlan370Group04_BulkCreateDuplicateAndCoreDelete(t *testing.T) {
	f, _, secCtx := newPlan370G04Storage(t)
	ctx := WithCLIOperation(context.Background())

	res, err := f.BulkCreate(ctx, nil, []map[string]any{
		{objects.FieldKeyKind: "goal", objects.FieldKeyID: "GOAL-G04-NIL-1", objects.FieldKeyTitle: "NilSec"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.TotalCount)

	require.NoError(t, f.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:   "goal",
		objects.FieldKeyID:     "GOAL-G04-DEL-1",
		objects.FieldKeyTitle:  "Goal to delete",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
	}))
	delRes, err := f.BulkDelete(ctx, secCtx, []string{"GOAL-G04-DEL-1"}, false)
	require.NoError(t, err)
	assert.Equal(t, 1, delRes.TotalCount)
}

func TestPlan370Group04_CASRenameAndPostSync(t *testing.T) {
	f, _, secCtx0 := newPlan370G04Storage(t)
	_ = secCtx0
	ctx := context.Background()

	cas, err := f.GetContentAddressableStorage("backlog_item")
	require.NoError(t, err)
	raw := []byte("id: BLI-G04-REN-1\nkind: backlog_item\nstatus: in_progress\ntitle: Rename me\n")
	err = cas.Update("BLI-G04-REN-1", raw)
	require.NoError(t, err)
	assert.NoError(t, f.RenameObjectRaw(ctx, "backlog_item", "BLI-G04-REN-1", "BLI-G04-REN-2"))

	origHandler := GetCacheOperationHandler()
	t.Cleanup(func() { SetCacheOperationHandler(origHandler) })

	SetCacheOperationHandler(nil)
	_, err = f.GetContentAddressableStorage("backlog_item")
	require.NoError(t, err)

	SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return errors.New("cache err") })
	_, err = f.GetContentAddressableStorage("backlog_item")
	require.NoError(t, err)
}

func TestPlan370Group04_CASDiscoveryHappyPaths(t *testing.T) {
	f, _, secCtx0 := newPlan370G04Storage(t)
	_ = secCtx0

	cas, err := f.GetContentAddressableStorage("backlog_item")
	require.NoError(t, err)
	raw := []byte("id: BLI-G04-DISC-1\nkind: backlog_item\nstatus: in_progress\ntitle: Discover me\n")
	err = cas.Update("BLI-G04-DISC-1", raw)
	require.NoError(t, err)

	fp, err := f.GetFilePathForObject("BLI-G04-DISC-1", "backlog_item")
	require.NoError(t, err)
	assert.True(t, f.EnsureCASIndexFromPath("BLI-G04-DISC-1", "backlog_item", fp))

	require.NoError(t, cas.GetIndex().RemoveMapping("BLI-G04-DISC-1"))
	assert.NoError(t, f.EnsureCASIndexFromPaths("backlog_item", map[string]string{"BLI-G04-DISC-1": fp}))
}

func TestPlan370Group04_HelpersBackoffAndListFallback(t *testing.T) {
	attempts := 0
	err := saveHashRegistryWithExponentialBackoff(func() error {
		attempts++
		if attempts == 1 {
			return errors.New("transient")
		}
		return nil
	})
	assert.NoError(t, err)
	assert.Equal(t, 2, attempts)

	f, root, secCtx0 := newPlan370G04Storage(t)
	_ = secCtx0
	hr := NewHashRegistry(context.Background(), f.GetKindDir("goal"), "goal")
	assert.NoError(t, f.saveHashRegistryWithRetry(hr, "", "", ""))

	yamlPath := filepath.Join(root, "fallback_atk.yaml")
	require.NoError(t, fileutil.WriteFile(yamlPath, []byte("id: ATK-G04-FB\nkind: agent_task\n"), paths.FilePerm600))
	mockNotFound := &mockCASListReaderG04{}
	obj := f.loadCASOrDiskFallbackObject("agent_task", mockNotFound, map[string]string{"ATK-G04-FB": yamlPath}, "ATK-G04-FB")
	require.NotNil(t, obj)
	assert.Equal(t, "ATK-G04-FB", obj[objects.FieldKeyID])
}

type mockCASCallbackRegG04 struct {
	orphanCb   filecas.OrphanCleanupCallback
	postSyncCb filecas.PostSyncCallback
}

func (m *mockCASCallbackRegG04) SetOrphanCleanupCallback(cb filecas.OrphanCleanupCallback) {
	m.orphanCb = cb
}

func (m *mockCASCallbackRegG04) SetRequiredPostSyncCallback(cb filecas.PostSyncCallback) {
	m.postSyncCb = cb
}

func TestPlan370Group04_BucketedDiscoveryAndRefList(t *testing.T) {
	f, _, secCtx := newPlan370G04Storage(t)
	ctx := context.Background()

	kindDir := f.GetKindDir("backlog_item")
	bucketDir := filepath.Join(kindDir, "2026-01")
	require.NoError(t, fileutil.MkdirAll(bucketDir, paths.DirPerm755))

	h1 := "1111111111111111111111111111111111111111111111111111111111111111"
	p1 := filepath.Join(bucketDir, h1+".yaml")
	require.NoError(t, fileutil.WriteFile(p1, []byte("id: BLI-G04-BKT-1\nkind: backlog_item\n"), paths.FilePerm600))
	assert.True(t, f.EnsureCASIndexFromPath("BLI-G04-BKT-1", "backlog_item", p1))

	h2 := "2222222222222222222222222222222222222222222222222222222222222222"
	p2 := filepath.Join(bucketDir, h2+".yaml")
	require.NoError(t, fileutil.WriteFile(p2, []byte("id: BLI-G04-BKT-2\nkind: backlog_item\n"), paths.FilePerm600))
	assert.NoError(t, f.EnsureCASIndexFromPaths("backlog_item", map[string]string{"BLI-G04-BKT-2": p2}))
	assert.NoError(t, f.EnsureCASIndexPopulatedFromScan(ctx, "backlog_item"))

	CreateCASVisible(t, f, ctx, secCtx, map[string]any{
		objects.FieldKeyKind:   "goal",
		objects.FieldKeyID:     "GOAL-G04-REF-1",
		objects.FieldKeyTitle:  "Ref Goal",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
	}, "active")
	require.NoError(t, f.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:   "requirement",
		objects.FieldKeyID:     "REQ-G04-REF-1",
		objects.FieldKeyTitle:  "Ref Req",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		"goal_refs":            []any{"GOAL-G04-REF-1"},
	}))
	_, err := f.List(ctx, secCtx, nil, ListFilter{Kind: "requirement", Filters: map[string]any{"goal_refs": "GOAL-G04-REF-1"}})
	assert.NoError(t, err)
}

func TestPlan370Group04_CASCallbacksAndBulkGuard(t *testing.T) {
	f, root, secCtx := newPlan370G04Storage(t)
	ctx := WithCLIOperation(context.Background())

	origHandler := GetCacheOperationHandler()
	t.Cleanup(func() { SetCacheOperationHandler(origHandler) })

	reg := &mockCASCallbackRegG04{}
	bindCASRequiredPostSyncCallback(reg)
	SetCacheOperationHandler(nil)
	assert.Error(t, reg.postSyncCb("ID-1", "backlog_item", "h1", "/p1"))

	SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return errors.New("sync err") })
	assert.Error(t, reg.postSyncCb("ID-1", "backlog_item", "h1", "/p1"))

	stoppedQ := f.GetOrphanCleanupQueue()
	if stoppedQ != nil {
		if shErr := stoppedQ.InitiateShutdown(); shErr != nil {
			t.Logf("shutdown: %v", shErr)
		}
		f.configureCASOrphanCleanupCallback(reg)
		assert.NoError(t, reg.orphanCb(filepath.Join(root, "nonexistent.yaml")))
	}

	prev := func(string) (string, bool) { return "", false }
	cacheChecker.Store(prev)
	t.Cleanup(func() { cacheChecker.Store((func(string) (string, bool))(nil)) })
	cleanup := setupBulkCacheChecker()
	cleanup()

	guardedF := &FileObjectStorage{
		projectRoot: "/non-temp-repo-root-g04",
		idValidator: f.idValidator,
		casCache:    f.casCache,
	}
	_, bdErr := guardedF.BulkDelete(ctx, secCtx, []string{"BLI-G04-GUARD-1"}, false)
	if bdErr != nil {
		t.Logf("guarded bulk delete: %v", bdErr)
	}
}
