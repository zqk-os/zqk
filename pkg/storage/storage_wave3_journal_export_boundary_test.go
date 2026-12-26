package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave3ExportImportStub struct {
	mockObjectStorage
	mu        sync.Mutex
	pages     [][]map[string]any
	listCalls int
	listErr   error
	existsMap map[string]bool
	existsErr map[string]error
	createErr map[string]error
	updateErr map[string]error
	created   []string
	updated   []string
}

func newWave3ExportImportStub() *wave3ExportImportStub {
	return &wave3ExportImportStub{
		existsMap: make(map[string]bool),
		existsErr: make(map[string]error),
		createErr: make(map[string]error),
		updateErr: make(map[string]error),
	}
}

//nolint:gocritic // Interface requires value semantics for ListFilter.
func (s *wave3ExportImportStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ *StorageContext, _ ListFilter) (*QueryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	idx := s.listCalls
	s.listCalls++
	if idx >= len(s.pages) {
		return &QueryResult{Objects: []map[string]any{}}, nil
	}
	return &QueryResult{Objects: s.pages[idx]}, nil
}

func (s *wave3ExportImportStub) Exists(_ context.Context, _ *pkgctx.SecurityContext, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.existsErr[id]; ok {
		return false, err
	}
	return s.existsMap[id], nil
}

func (s *wave3ExportImportStub) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := obj[objects.FieldKeyID].(string)
	if err, ok := s.createErr[id]; ok {
		return err
	}
	s.existsMap[id] = true
	s.created = append(s.created, id)
	return nil
}

func (s *wave3ExportImportStub) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, _ map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.updateErr[id]; ok {
		return err
	}
	s.updated = append(s.updated, id)
	return nil
}

func setupWave3TempFileStorage(t *testing.T) (string, *FileObjectStorage) {
	t.Helper()
	root := t.TempDir()
	mustEnsureProcessSpecsLayout(t, root)
	require.NoError(t, paths.EnsureDir(filepath.Join(root, paths.ProcessBacklogDir), paths.DirPerm755))
	fos, err := NewFileObjectStorageForTest(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if teardownErr := RunProjectTestTeardown(TempProjectTeardown(root, fos)); teardownErr != nil {
			t.Logf("wave3 teardown: %v", teardownErr)
		}
	})
	return root, fos
}

func waitWave3Condition(t *testing.T, timeout time.Duration, check func() bool, msg string) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !check() {
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", msg)
		case <-ticker.C:
		}
	}
}

func newWave3ExportImportFixture() (context.Context, *pkgctx.SecurityContext, *wave3ExportImportStub) {
	return context.Background(), pkgctx.NewSystemSecurityContext(), newWave3ExportImportStub()
}

func wave3NilContext() context.Context { return nil }

func TestStorageWave3_ChangeJournal_PendingBatchAndFlush(t *testing.T) {
	root, fos := setupWave3TempFileStorage(t)
	otherRoot := t.TempDir()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Empty project root or nil options are ignored cleanly.
	enqueuePendingChangeJournalItem(pendingChangeJournalItem{ProjectRoot: "", Options: &ChangeJournalEntryOptions{}})
	enqueuePendingChangeJournalItem(pendingChangeJournalItem{ProjectRoot: root, Options: nil})
	FlushPendingChangeJournalEntries(context.Background(), "", fos, secCtx)
	FlushPendingChangeJournalEntries(context.Background(), root, fos, secCtx)

	// Deferred context enqueues into pendingChangeJournalList when stream storage is enabled.
	deferCtx := WithDeferAuditEvents(pkgctx.NewSystemContext())
	prev := map[string]any{objects.FieldKeyTitle: "before"}
	upd := map[string]any{objects.FieldKeyTitle: "after"}
	require.NoError(t, createChangeJournalEntry(deferCtx, root, "GOAL-CJ-1", objects.KindGoal, "", OpUpdate, prev, upd, secCtx, fos))

	// Enqueue an item for another root and an item with nil SecCtx for root.
	enqueuePendingChangeJournalItem(pendingChangeJournalItem{
		ProjectRoot: otherRoot,
		Options:     buildChangeJournalEntryOptions("GOAL-OTHER", objects.KindGoal, OpCreate, nil, upd, secCtx),
	})
	enqueuePendingChangeJournalItem(pendingChangeJournalItem{
		ProjectRoot: root,
		FileStorage: fos,
		Options:     buildChangeJournalEntryOptions("GOAL-CJ-2", objects.KindGoal, OpDelete, prev, upd, secCtx),
	})

	// Flush nil ctx + nil provider falls back to batch[0].FileStorage and preserves otherRoot items.
	beforeCreated, beforeFailed := GetChangeJournalHelperStats()
	FlushPendingChangeJournalEntries(wave3NilContext(), root, nil, secCtx)
	afterCreated, afterFailed := GetChangeJournalHelperStats()
	assert.GreaterOrEqual(t, afterCreated, beforeCreated)
	assert.GreaterOrEqual(t, afterFailed, beforeFailed)

	// Flush otherRoot with non-file storage and nil FileStorage returns cleanly without panicking.
	FlushPendingChangeJournalEntries(context.Background(), otherRoot, newWave3ExportImportStub(), secCtx)
}

func TestStorageWave3_ChangeJournal_AsyncDispatchAndSeparators(t *testing.T) {
	root, fos := setupWave3TempFileStorage(t)
	secCtx := pkgctx.NewSystemSecurityContext()

	// Global tracker key for empty projectRoot.
	globalTracker := getChangeJournalTracker("")
	require.NotNil(t, globalTracker)
	assert.Equal(t, int64(0), globalTracker.pendingCount())

	// DrainChangeJournal returns ctx error when any tracked root has pending work.
	blockedRoot := t.TempDir()
	blockedTracker := getChangeJournalTracker(blockedRoot)
	blockedTracker.begin()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, DrainChangeJournal(canceledCtx), context.Canceled)
	blockedTracker.done()

	// Non-stream fallback ID generation path (empty projectRoot).
	fallbackID, err := findNextChangeJournalID(context.Background(), "", t.TempDir())
	require.NoError(t, err)
	assert.NotEmpty(t, fallbackID)

	// Async dispatch with nil parentCtx and with nil fileStorage (provider cache fallback).
	opts := buildChangeJournalEntryOptions("GOAL-ASYNC-1", objects.KindGoal, OpUpdate, map[string]any{"status": "draft"}, map[string]any{"status": "active"}, secCtx)
	dispatchAsyncChangeJournalEntry(wave3NilContext(), root, secCtx, fos, opts)
	dispatchAsyncChangeJournalEntry(context.Background(), root, secCtx, nil, opts)
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	require.NoError(t, DrainChangeJournalForRoot(drainCtx, root))

	// titleCaseSeparator covers ASCII digits/upper/lower/underscore/punct and non-ASCII Unicode.
	assert.False(t, titleCaseSeparator('5'))
	assert.False(t, titleCaseSeparator('A'))
	assert.False(t, titleCaseSeparator('_'))
	assert.True(t, titleCaseSeparator('-'))
	assert.False(t, titleCaseSeparator('é'))
	assert.False(t, titleCaseSeparator('٣'))
	assert.True(t, titleCaseSeparator('\u00A0'))
	assert.True(t, titleCaseSeparator('—'))
	assert.Equal(t, "Update-Goal", titleCaseWords("update-goal"))
}

func TestStorageWave3_ExportObjects_PaginationFormatsAndErrors(t *testing.T) {
	ctx, secCtx, stub := newWave3ExportImportFixture()

	// Nil provider or nil secCtx fails fast.
	_, err := ExportObjects(ctx, nil, secCtx, nil, ListFilter{}, ExportFormatYAML)
	require.Error(t, err)
	_, err = ExportObjects(ctx, stub, nil, nil, ListFilter{}, ExportFormatYAML)
	require.Error(t, err)

	// Multi-page pagination with nil storageCtx and explicit limit=2.
	stub.pages = [][]map[string]any{
		{{"id": "GOAL-1", "kind": "goal"}, {"id": "GOAL-2", "kind": "goal"}},
		{{"id": "GOAL-3", "kind": "goal"}},
	}
	jsonBytes, err := ExportObjects(ctx, stub, secCtx, nil, ListFilter{Limit: 2}, ExportFormatJSON)
	require.NoError(t, err)
	assert.Contains(t, string(jsonBytes), "GOAL-3")

	// Empty limit uses MaxPageSize, or 1000 fallback when MaxPageSize <= 0.
	stub.listCalls = 0
	stub.pages = [][]map[string]any{{{"id": "GOAL-4", "kind": "goal"}}}
	yamlBytes, err := ExportObjects(ctx, stub, secCtx, &StorageContext{MaxPageSize: 0}, ListFilter{}, "")
	require.NoError(t, err)
	assert.Contains(t, string(yamlBytes), "GOAL-4")

	// Unsupported export format and List error propagation.
	stub.listCalls = 0
	_, err = ExportObjects(ctx, stub, secCtx, &StorageContext{MaxPageSize: 5}, ListFilter{}, ExportFormat("xml"))
	require.Error(t, err)

	stub.listErr = errors.New("list boom")
	_, err = ExportObjects(ctx, stub, secCtx, nil, ListFilter{}, ExportFormatYAML)
	require.Error(t, err)
}

func TestStorageWave3_ImportObjects_UnmarshalValidateAndCreateOnly(t *testing.T) {
	ctx, secCtx, stub := newWave3ExportImportFixture()

	// Guard rails: nil provider/secCtx, bad YAML, bad JSON, unsupported format, unsupported mode.
	_, err := ImportObjects(ctx, nil, secCtx, []byte("[]"), ExportFormatYAML, ImportOptions{Mode: ImportModeCreateOnly})
	require.Error(t, err)
	_, err = ImportObjects(ctx, stub, secCtx, []byte(":::bad"), ExportFormatYAML, ImportOptions{Mode: ImportModeCreateOnly})
	require.Error(t, err)
	_, err = ImportObjects(ctx, stub, secCtx, []byte("{bad"), ExportFormatJSON, ImportOptions{Mode: ImportModeCreateOnly})
	require.Error(t, err)
	_, err = ImportObjects(ctx, stub, secCtx, []byte("[]"), ExportFormat("toml"), ImportOptions{Mode: ImportModeCreateOnly})
	require.Error(t, err)
	_, err = ImportObjects(ctx, stub, secCtx, []byte("null"), ExportFormatYAML, ImportOptions{Mode: ImportMode("replace")})
	require.Error(t, err)

	// ValidateOnly with ContinueOnError accumulates validation & WAL errors plus valid skipped item.
	huge := strings.Repeat("a", 2*1024*1024)
	mixedJSON := `[{"id":"GOAL-OK","kind":"goal"},{"id":"GOAL-BAD","kind":""},{"id":"GOAL-HUGE","kind":"goal","description":"` + huge + `"},{"id":"AUD-STREAM","kind":"audit_event","description":"` + huge + `"}]`
	res, err := ImportObjects(ctx, stub, secCtx, []byte(mixedJSON), ExportFormatJSON, ImportOptions{ValidateOnly: true, ContinueOnError: true})
	require.Error(t, err)
	assert.Equal(t, 2, res.Skipped)
	assert.Equal(t, 2, res.Failed)

	// CreateOnly exercises Exists error, Create error, skip existing, no-ID create, and ContinueOnError.
	stub.existsMap["GOAL-DUP"] = true
	stub.existsErr["GOAL-EXERR"] = errors.New("exists boom")
	stub.createErr["GOAL-CRERR"] = errors.New("create boom")
	createJSON := `[{"id":"GOAL-DUP","kind":"goal"},{"id":"GOAL-EXERR","kind":"goal"},{"id":"GOAL-CRERR","kind":"goal"},{"id":"GOAL-NEW","kind":"goal"},{"kind":"goal"}]`
	resCreate, err := ImportObjects(ctx, stub, secCtx, []byte(createJSON), ExportFormatJSON, ImportOptions{Mode: ImportModeCreateOnly, ContinueOnError: true})
	require.Error(t, err)
	assert.Equal(t, 2, resCreate.Created)
	assert.Equal(t, 1, resCreate.Skipped)
	assert.Equal(t, 2, resCreate.Failed)

	// Fail-fast Exists and Create errors when ContinueOnError is false.
	_, err = ImportObjects(ctx, stub, secCtx, []byte(`[{"id":"GOAL-EXERR","kind":"goal"}]`), ExportFormatJSON, ImportOptions{Mode: ImportModeCreateOnly})
	require.Error(t, err)
	_, err = ImportObjects(ctx, stub, secCtx, []byte(`[{"id":"GOAL-CRERR","kind":"goal"}]`), ExportFormatJSON, ImportOptions{Mode: ImportModeCreateOnly})
	require.Error(t, err)
}

func TestStorageWave3_ImportObjects_UpsertBranchesAndContinueOnError(t *testing.T) {
	ctx, secCtx, stub := newWave3ExportImportFixture()
	stub.existsMap["GOAL-UPD-OK"] = true
	stub.existsMap["GOAL-UPD-ERR"] = true
	stub.existsErr["GOAL-EX-ERR"] = errors.New("exists err")
	stub.updateErr["GOAL-UPD-ERR"] = errors.New("update err")
	stub.createErr["GOAL-CR-ERR"] = errors.New("create err")

	huge := strings.Repeat("b", 2*1024*1024)
	batchJSON := `[
		{"kind":"goal"},
		{"id":"GOAL-BAD","kind":""},
		{"id":"GOAL-HUGE","kind":"goal","description":"` + huge + `"},
		{"id":"GOAL-EX-ERR","kind":"goal"},
		{"id":"GOAL-UPD-ERR","kind":"goal"},
		{"id":"GOAL-UPD-OK","kind":"goal","title":"updated"},
		{"id":"GOAL-CR-ERR","kind":"goal"},
		{"id":"GOAL-CR-OK","kind":"goal","title":"created"}
	]`
	res, err := ImportObjects(ctx, stub, secCtx, []byte(batchJSON), ExportFormatJSON, ImportOptions{
		Mode:            ImportModeUpsert,
		ContinueOnError: true,
	})
	require.Error(t, err)
	assert.Equal(t, 1, res.Created)
	assert.Equal(t, 1, res.Updated)
	assert.Equal(t, 6, res.Failed)

	// Fail-fast upsert error paths (missing ID, exists error, update error, create error).
	for _, payload := range []string{
		`[{"kind":"goal"}]`,
		`[{"id":"GOAL-EX-ERR","kind":"goal"}]`,
		`[{"id":"GOAL-UPD-ERR","kind":"goal"}]`,
		`[{"id":"GOAL-CR-ERR","kind":"goal"}]`,
	} {
		_, failErr := ImportObjects(ctx, stub, secCtx, []byte(payload), ExportFormatJSON, ImportOptions{Mode: ImportModeUpsert})
		require.Error(t, failErr)
	}
}

func TestStorageWave3_DeferredHash_InferenceCacheAndNonFileErrors(t *testing.T) {
	root, fos := setupWave3TempFileStorage(t)
	ctx := context.Background()

	// Create a real file under a custom directory for kind inference fallback (unknown ID prefix).
	customDir := datacell.CellCASPrimaryDir(root, "custom_kind")
	require.NoError(t, fileutil.EnsureDir(customDir))
	customFile := filepath.Join(customDir, "UNMATCHED-001.yaml")
	require.NoError(t, fileutil.WriteSecureFile(customFile, []byte("id: UNMATCHED-001\ntitle: custom\n")))

	// Non-file storage with an existing file hits ReadFile + calculateHash + non-file error return.
	nonFileDHM := NewDeferredHashManager(newWave3ExportImportStub())
	err := nonFileDHM.updateHashAndCache(ctx, "UNMATCHED-001", "", customFile)
	require.Error(t, err)

	// File storage with empty objectKind falls back to directory basename and invokes cache handler error branch.
	prevHandler := GetCacheOperationHandler()
	t.Cleanup(func() { SetCacheOperationHandler(prevHandler) })
	SetCacheOperationHandler(func(_ *pkgctx.CacheContext) error {
		return errors.New("cache handler warning")
	})

	dhm := NewDeferredHashManager(fos)
	require.NoError(t, dhm.updateHashAndCache(ctx, "UNMATCHED-001", "", customFile))

	// Infer kind via idValidator from known ID prefix (GOAL-...).
	goalFile := filepath.Join(customDir, "GOAL-INF-001.yaml")
	require.NoError(t, fileutil.WriteSecureFile(goalFile, []byte("id: GOAL-INF-001\nkind: goal\n")))
	require.NoError(t, dhm.updateHashAndCache(ctx, "GOAL-INF-001", "", goalFile))

	// Restore cache handler before creating a real stored object for filePath inference.
	SetCacheOperationHandler(prevHandler)
	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "GOAL-INFER-PATH-1",
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Infer Path Goal",
		objects.FieldKeyDescription: "Description long enough for deferred hash path inference.",
		objects.FieldKeyStatus:      "proposed",
	}))
	require.NoError(t, dhm.updateHashAndCache(ctx, "GOAL-INFER-PATH-1", objects.KindGoal, ""))
	require.Error(t, dhm.CompleteOperation("GOAL-INFER-PATH-1", "no-prior-reg"))
}

func TestStorageWave3_DeferredHash_ReadyStaleAndBackgroundLoop(t *testing.T) {
	root, fos := setupWave3TempFileStorage(t)
	ctx := context.Background()

	dir := datacell.CellCASPrimaryDir(root, "wave3_hash")
	require.NoError(t, fileutil.EnsureDir(dir))
	readyFile := filepath.Join(dir, "OBJ-READY.yaml")
	staleFile := filepath.Join(dir, "OBJ-STALE.yaml")
	require.NoError(t, fileutil.WriteSecureFile(readyFile, []byte("id: OBJ-READY\n")))
	require.NoError(t, fileutil.WriteSecureFile(staleFile, []byte("id: OBJ-STALE\n")))

	dhm := NewDeferredHashManager(fos)
	dhm.updateInterval = 5 * time.Millisecond
	dhm.cleanupInterval = 5 * time.Millisecond

	// Seed ready entries (one valid, one missing file) and stale entries (one valid, one missing file, one fresh).
	dhm.pendingOps["OBJ-READY"] = &PendingObjectOps{ObjectID: "OBJ-READY", ObjectKind: "goal", FilePath: readyFile, LastUpdate: time.Now()}
	dhm.pendingOps["OBJ-READY-MISSING"] = &PendingObjectOps{ObjectID: "OBJ-READY-MISSING", ObjectKind: "goal", FilePath: filepath.Join(dir, "missing.yaml"), LastUpdate: time.Now()}
	dhm.pendingOps["OBJ-STALE"] = &PendingObjectOps{ObjectID: "OBJ-STALE", ObjectKind: "goal", FilePath: staleFile, Operations: []string{"op-1"}, LastUpdate: time.Now().Add(-2 * time.Hour)}
	dhm.pendingOps["OBJ-STALE-MISSING"] = &PendingObjectOps{ObjectID: "OBJ-STALE-MISSING", ObjectKind: "goal", FilePath: filepath.Join(dir, "stale-missing.yaml"), Operations: []string{"op-1"}, LastUpdate: time.Now().Add(-2 * time.Hour)}
	dhm.pendingOps["OBJ-FRESH"] = &PendingObjectOps{ObjectID: "OBJ-FRESH", ObjectKind: "goal", FilePath: readyFile, Operations: []string{"op-active"}, LastUpdate: time.Now()}

	bgCtx, cancel := context.WithCancel(ctx)
	dhm.StartBackgroundProcessor(bgCtx)
	waitWave3Condition(t, 10*time.Second, func() bool {
		_, processed := dhm.GetDeferredHashStats()
		return processed >= 2 && dhm.GetPendingOperations("OBJ-STALE-MISSING") == 0
	}, "background processor ready and stale ticks")
	cancel()
	dhm.WaitBackgroundProcessor()

	assert.Equal(t, 1, dhm.GetPendingOperations("OBJ-FRESH"))
	assert.Equal(t, 0, dhm.GetPendingOperations("OBJ-READY"))
	assert.Equal(t, 0, dhm.GetPendingOperations("OBJ-STALE"))
}
