package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newPlan370Storage(t *testing.T) (*FileObjectStorage, string, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	root := t.TempDir()
	fs, err := NewFileObjectStorageForTesting(t, root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := RunProjectTestTeardown(TempProjectTeardown(root, fs)); err != nil {
			t.Logf("teardown: %v", err)
		}
	})
	return fs, root, WithCLIOperation(context.Background()), pkgctx.NewSystemSecurityContext()
}

type plan370StubCASReader struct {
	hashes map[string]string
	data   map[string][]byte
	ids    []string
	err    error
}

func (s *plan370StubCASReader) GetHashForID(id string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	h, ok := s.hashes[id]
	if !ok {
		return "", ErrObjectNotFound
	}
	return h, nil
}

func (s *plan370StubCASReader) Read(id string) ([]byte, error) {
	d, ok := s.data[id]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return d, nil
}

func (s *plan370StubCASReader) ListIDs() ([]string, error) {
	return s.ids, nil
}

type plan370CleanupRecorder struct {
	fn func()
}

func (r *plan370CleanupRecorder) Cleanup(fn func()) {
	r.fn = fn
}

func TestPlan370Group05_TestBootstrap(t *testing.T) {
	rec := &plan370CleanupRecorder{}
	root := t.TempDir()
	fsTesting, err := NewFileObjectStorageForTesting(rec, root)
	require.NoError(t, err)
	require.NotNil(t, fsTesting)
	require.NotNil(t, rec.fn)
	rec.fn()

	fsNilT, err := NewFileObjectStorageForTesting(nil, t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsNilT.Close())
}

func TestPlan370Group05_TestBootstrapLayoutBranches(t *testing.T) {
	nestedRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(nestedRoot, paths.ProcessInternalObjectSpecsDir, "pm"), 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(nestedRoot, paths.ProcessInternalObjectSpecsDir, "pm", "backlog_item.yaml"), []byte("kind: backlog_item\n"), 0o600))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(nestedRoot, paths.ProcessInternalLifecyclesDir, "kernel"), 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(nestedRoot, paths.ProcessInternalLifecyclesDir, "kernel", "base_object_lifecycle.yaml"), []byte("statuses: []\n"), 0o600))
	require.NoError(t, ensureHermeticTestRootLayout(nestedRoot))

	partialRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(partialRoot, paths.ProcessInternalObjectSpecsDir), 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(partialRoot, paths.ProcessInternalObjectSpecsDir, "backlog_item.yaml"), []byte("kind: backlog_item\n"), 0o600))
	require.NoError(t, ensureHermeticTestRootLayout(partialRoot))

	t.Setenv("ZQK_PROJECT_ROOT", nestedRoot)
	assert.Equal(t, nestedRoot, findModuleRootForTestBootstrap())
	t.Setenv("ZQK_PROJECT_ROOT", "")
	assert.NotEmpty(t, findModuleRootForTestBootstrap())
}

func TestPlan370Group05_ScansAndDiscoverObjectKinds(t *testing.T) {
	fs, root, ctxUnused, scUnused := newPlan370Storage(t)
	_, _ = ctxUnused, scUnused
	goalDir := fs.GetKindDir(objects.KindGoal)
	require.NoError(t, fileutil.MkdirAll(goalDir, 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "GOAL-SCAN-1.yaml"), []byte("id: GOAL-SCAN-1\n"), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "GOAL-SCAN-2.yml"), []byte("id: GOAL-SCAN-2\n"), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, ".hidden.yaml"), []byte("id: hidden\n"), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, strings.Repeat("a", 64)+".yaml"), []byte("id: hash\n"), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "readme.txt"), []byte("skip\n"), 0o600))

	got := fs.ScanIDBasedFilesRecursive(goalDir, objects.KindGoal)
	assert.Contains(t, got, "GOAL-SCAN-1")
	assert.Contains(t, got, "GOAL-SCAN-2")
	assert.NotContains(t, got, ".hidden")
	cached := fs.ScanIDBasedFilesRecursive(goalDir, objects.KindGoal)
	assert.Equal(t, got, cached)

	acctDir := fs.GetKindDir(objects.KindAccount)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(acctDir, "subdir"), 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(acctDir, "account-alice.yaml"), []byte("id: account:alice\n"), 0o600))
	acctMap := fs.ScanIDBasedFilesWithPaths(acctDir, objects.KindAccount)
	assert.Contains(t, acctMap, "account:alice")

	kinds := fs.DiscoverObjectKinds()
	assert.Contains(t, kinds, objects.KindGoal)
	assert.Empty(t, fs.ScanIDBasedFilesWithPaths(filepath.Join(root, "does-not-exist"), objects.KindGoal))
}

func TestPlan370Group05_ScansBucketedAuditDir(t *testing.T) {
	fs, root, ctxUnused, scUnused := newPlan370Storage(t)
	_, _ = ctxUnused, scUnused
	auditDir := fs.GetKindDir(objects.KindAuditEvent)
	dateSubdir := filepath.Join(auditDir, "2026-12-01")
	require.NoError(t, fileutil.MkdirAll(dateSubdir, 0o750))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(auditDir, "not-a-date"), 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(auditDir, "top.yaml"), []byte("id: top\n"), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dateSubdir, "AUD-BKT-1.yaml"), []byte("id: AUD-BKT-1\n"), 0o600))

	got := fs.ScanIDBasedFilesRecursive(auditDir, objects.KindAuditEvent)
	assert.Contains(t, got, "AUD-BKT-1")
	assert.Empty(t, fs.ScanIDBasedFilesRecursive(filepath.Join(root, "missing-metric"), objects.KindMilestone))
}

func TestPlan370Group05_StreamRegistryAndCacheEntries(t *testing.T) {
	fs, root, ctx, scUnused := newPlan370Storage(t)
	assert.NotNil(t, scUnused)
	fs.setStreamLocation("AUD-MEM-1", objects.KindAuditEvent, "seg1.json::10")
	assert.Equal(t, "seg1.json::10", fs.getStreamLocation("AUD-MEM-1", objects.KindAuditEvent))
	fs.removeStreamLocation("AUD-MEM-1", objects.KindAuditEvent)
	assert.Equal(t, "", fs.getStreamLocation("AUD-MEM-1", objects.KindAuditEvent))

	segDir, err := GetStreamSegmentDir(root, objects.KindAuditEvent)
	require.NoError(t, err)
	require.NoError(t, fileutil.MkdirAll(segDir, 0o750))
	segPath := filepath.Join(segDir, "2026-12-31_pid1.json")
	rec1, err := json.Marshal(map[string]any{"id": "AUD-STR-1", "kind": "audit_event", "event_type": "create", "status": "pending", "created_at": time.Now().UTC().Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, err)
	rec2, err := json.Marshal(map[string]any{"id": "AUD-STR-2", "kind": "audit_event", "status": "pending"})
	require.NoError(t, err)
	require.NoError(t, err)
	content := append(append(rec1, '\n'), append(rec2, '\n')...)
	require.NoError(t, fileutil.WriteFile(segPath, content, 0o600))

	require.NoError(t, AppendStreamLocationToRegistry(root, objects.KindAuditEvent, "AUD-STR-1", FormatStreamLocation(segPath, 0)))
	require.NoError(t, AppendStreamLocationToRegistry(root, objects.KindAuditEvent, "AUD-STR-2", FormatStreamLocation(segPath, int64(len(rec1)+1))))
	require.NoError(t, AppendStreamLocationToRegistry(root, objects.KindAuditEvent, "AUD-BAD-1", FormatStreamLocation(segPath, 999999)))
	fs.setStreamLocation("AUD-MEM-2", objects.KindAuditEvent, "bad-loc-no-sep")

	ids := fs.listStreamIDsForKind(objects.KindAuditEvent)
	assert.Contains(t, ids, "AUD-STR-1")

	entries, err := fs.BuildHighVolumeCacheEntriesFromStream(ctx, objects.KindAuditEvent, nil)
	require.NoError(t, err)
	assert.Len(t, entries, 2)

	nonStream, err := fs.BuildHighVolumeCacheEntriesFromStream(ctx, objects.KindGoal, nil)
	require.NoError(t, err)
	assert.Nil(t, nonStream)

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = fs.BuildHighVolumeCacheEntriesFromStream(cancelCtx, objects.KindAuditEvent, nil)
	assert.Error(t, err)
}

func TestPlan370Group05_ListMainAndAuditEventsByIDs(t *testing.T) {
	fs, _, ctx, secCtx := newPlan370Storage(t)
	res, err := fs.List(context.TODO(), secCtx, nil, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	assert.Empty(t, res.Objects)

	// Nil context path in List
	resNil, err := fs.List(nil, secCtx, nil, ListFilter{Kind: objects.KindGoal}) //nolint:staticcheck // Intentionally testing nil ctx fallback in List
	require.NoError(t, err)
	assert.NotNil(t, resNil)

	emptyRes, err := fs.listAuditEventsByIDs(ctx, &plan370StubCASReader{}, objects.KindAuditEvent, nil, nil)
	require.NoError(t, err)
	assert.Nil(t, emptyRes)

	stub := &plan370StubCASReader{
		hashes: map[string]string{"AUD-1": "h1-plan370", "AUD-2": "h2-plan370"},
		data: map[string][]byte{
			"AUD-1": []byte("id: AUD-1\nkind: audit_event\nevent_type: login\nstatus: recorded\n"),
			"AUD-2": []byte(":::bad-yaml"),
		},
	}
	got, err := fs.listAuditEventsByIDs(ctx, stub, objects.KindAuditEvent, []string{"AUD-1", "AUD-2", "AUD-MISS"}, map[string]any{"event_type": "login"})
	require.NoError(t, err)
	assert.Len(t, got, 1)

	// Second call hits GlobalParseCache via hash
	gotCached, err := fs.listAuditEventsByIDs(ctx, stub, objects.KindAuditEvent, []string{"AUD-1"}, map[string]any{"event_type": "login"})
	require.NoError(t, err)
	assert.Len(t, gotCached, 1)

	// Error from GetHashForID and empty paths in listObjectsFromPaths
	errStub := &plan370StubCASReader{err: errors.New("hash boom"), data: map[string][]byte{}}
	_, err = fs.listAuditEventsByIDs(ctx, errStub, objects.KindAuditEvent, []string{"AUD-X"}, nil)
	require.NoError(t, err)
	outPaths, err := fs.listObjectsFromPaths(ctx, nil, objects.KindAuditEvent, nil)
	require.NoError(t, err)
	assert.Nil(t, outPaths)
}

func TestPlan370Group05_StreamListAndCountWorkers(t *testing.T) {
	fs, root, ctx, secCtx := newPlan370Storage(t)
	segDir, err := GetStreamSegmentDir(root, objects.KindAuditEvent)
	require.NoError(t, err)
	assert.NotEmpty(t, segDir)
	require.NoError(t, fileutil.MkdirAll(segDir, 0o750))
	segPath := filepath.Join(segDir, "2026-12-31_pid1.json")
	oldSeg := filepath.Join(segDir, "2020-01-01_pid1.json")
	line1, err := json.Marshal(map[string]any{"id": "AUD-W-1", "kind": "audit_event", "status": "pending", "created_at": "2026-12-31T10:00:00Z"})
	require.NoError(t, err)
	require.NoError(t, err)
	line2, err := json.Marshal(map[string]any{"id": "AUD-W-2", "kind": "audit_event", "status": "completed", "created_at": "2026-12-31T11:00:00Z"})
	require.NoError(t, err)
	require.NoError(t, err)
	body := append(append(line1, '\n'), append([]byte("\n{bad-json}\n"), append(line2, '\n')...)...)
	oldLine, err := json.Marshal(map[string]any{"id": "AUD-W-0", "kind": "audit_event", "status": "completed", "created_at": "2020-01-01T00:00:00Z"})
	require.NoError(t, err)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(segPath, body, 0o600))
	require.NoError(t, fileutil.WriteFile(oldSeg, oldLine, 0o600))
	require.NoError(t, AppendStreamLocationToRegistry(root, objects.KindAuditEvent, "AUD-W-1", FormatStreamLocation(segPath, 0)))
	require.NoError(t, AppendStreamLocationToRegistry(root, objects.KindAuditEvent, "AUD-W-2", FormatStreamLocation(segPath, int64(len(line1)+13))))

	res, err := fs.listStreamBackedOnly(ctx, secCtx, nil, ListFilter{
		Kind:    objects.KindAuditEvent,
		Filters: map[string]any{"status": "pending"},
		SortBy:  "id",
		SortAsc: true,
		Offset:  0,
	}, 10, true, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, res.Objects)

	entries, err := fileutil.ReadDir(segDir)
	require.NoError(t, err)
	filteredSegs := fs.filterStreamSegmentFiles(entries, segDir, map[string]any{
		"created_at": map[string]any{"gte": "2026-12-01T00:00:00Z", "lte": "2026-12-31T23:59:59Z"},
	})
	assert.NotEmpty(t, filteredSegs)

	cnt, err := fs.countStreamSegmentsWithFilters(ctx, secCtx, ListFilter{
		Kind:    objects.KindAuditEvent,
		Filters: map[string]any{"status": "pending"},
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, cnt, 1)
	assert.Nil(t, compileStatusPreFilterRegex(map[string]any{}))
	assert.NotNil(t, compileStatusPreFilterRegex(map[string]any{"status": "pending"}))
	assert.False(t, lineContainsAllSubstrings([]byte(`{"a":"b"}`), [][]byte{[]byte(`"c"`)}))
}

func TestPlan370Group05_StreamScanAndCancelEdges(t *testing.T) {
	fs, root, ctx, secCtx := newPlan370Storage(t)
	scanStreamSegmentFile(ctx, filepath.Join(root, "missing.json"), func([]byte) bool { return true })

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err := fs.listStreamSegmentsWithLimit(cancelCtx, secCtx, ListFilter{Kind: objects.KindAuditEvent}, 5)
	assert.NoError(t, err)

	var col atomic.Int32
	col.Store(5)
	ch := createClosedWorkChannel([]string{"unused"})
	wr := fs.runStreamListWorker(ctx, ch, ListFilter{Kind: objects.KindAuditEvent}, 5, nil, map[string]bool{}, map[string]bool{}, &col)
	assert.Empty(t, wr.objects)
}

func TestPlan370Group05_CountHelpersAndFilters(t *testing.T) {
	fs, root, ctx, secCtx := newPlan370Storage(t)
	goalDir := fs.GetKindDir(objects.KindGoal)
	nMissing, err := fs.countFiles(ctx, filepath.Join(root, "nope"), false)
	require.NoError(t, err)
	assert.Equal(t, 0, nMissing)

	CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "GOAL-CNT-1",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Count Goal",
		objects.FieldKeyDescription:   "Count desc",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")

	nFiles, err := fs.countFiles(ctx, goalDir, false)
	require.NoError(t, err)
	assert.Equal(t, 1, nFiles)

	progCtx := pkgctx.WithValidationProgress(ctx, func(_, _ string) {})
	nFilt, err := fs.countWithFilters(progCtx, goalDir, ListFilter{Kind: objects.KindGoal, Filters: map[string]any{"status": "active"}}, false)
	require.NoError(t, err)
	assert.Equal(t, 1, nFilt)

	assert.False(t, fs.evaluateCountFilterPath(ctx, filepath.Join(root, "missing.yaml"), ListFilter{Kind: objects.KindGoal}))
	casCnt, err := fs.countFromCASIndex(ctx, objects.KindGoal, goalDir)
	require.NoError(t, err)
	assert.Equal(t, 1, casCnt)

	idSet := map[string]bool{}
	fs.collectLegacyIDsIntoSet(objects.KindGoal, goalDir, idSet)
	_, fast := fs.countFromDiskCacheFastPath(objects.KindGoal, goalDir)
	_ = fast
}

func TestPlan370Group05_MoveAndReferenceUpdates(t *testing.T) {
	fs, _, ctx, secCtx := newPlan370Storage(t)
	CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "GOAL-MV-1",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Move Source Goal",
		objects.FieldKeyDescription:   "Move description with enough length",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")
	CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "REQ-MV-1",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Dependent Req Title",
		objects.FieldKeyDescription:   "Requirement description with enough length",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"goal_refs":                   []any{"GOAL-MV-1"},
	}, "originated")

	require.Error(t, fs.Move(ctx, secCtx, "GOAL-MV-1", objects.KindMilestone, true))
	moved, err := fs.Read(ctx, secCtx, "GOAL-MV-1")
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, moved[objects.FieldKeyKind])

	// Reconcile status when moving to kind with different lifecycle or no lifecycle
	st := fs.reconcileMovedObjectStatus(ctx, map[string]any{"status": "bogus_status"}, "X-1", objects.KindGoal, objects.KindMilestone)
	assert.NotEqual(t, "bogus_status", st)
	assert.Equal(t, "conceptual", fs.reconcileMovedObjectStatus(ctx, map[string]any{"status": "bogus"}, "X-2", objects.KindGoal, "unknown_kind_xyz"))

	// Integrity check failure on tampered CAS file
	errTamper := fs.verifyMoveSourceIntegrity(ctx, objects.KindGoal, "GOAL-MV-1", "unused", []byte("tampered-bytes"))
	assert.Error(t, errTamper)
	assert.NoError(t, fs.updateReferencesForMovedObject(ctx, secCtx, "GOAL-MV-1", objects.KindGoal, objects.KindMilestone))
}

func TestPlan370Group05_ProjectionPassthroughAndRebuild(t *testing.T) {
	fs, _, ctx, secCtx := newPlan370Storage(t)
	mockProj := newMockProjectionProvider()
	proj := NewFileFirstProjectionStorage(fs, mockProj)
	assert.Equal(t, fs, proj.UnderlyingObjectStorageProvider())
	assert.Equal(t, fs, proj.GetFileSSOT())
	assert.Equal(t, mockProj, proj.GetProjection())

	obj := map[string]any{
		objects.FieldKeyID:            "GOAL-PROJ-1",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Proj Goal",
		objects.FieldKeyDescription:   "Proj desc",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, proj.Create(ctx, secCtx, obj))
	_, err := proj.Read(ctx, secCtx, "GOAL-PROJ-1")
	require.NoError(t, err)
	exists, err := proj.Exists(ctx, secCtx, "GOAL-PROJ-1")
	require.NoError(t, err)
	assert.True(t, exists)
	_, err = proj.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	_, err = proj.List(ctx, secCtx, nil, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	_, err = proj.Query(ctx, secCtx, nil, Query{Kind: objects.KindGoal})
	assert.Error(t, err)
	_, err = proj.Search(ctx, secCtx, nil, SearchQuery{Query: "Proj"})
	require.NoError(t, err)
	_, err = proj.Aggregate(ctx, secCtx, nil, ListFilter{Kind: objects.KindGoal}, nil)
	assert.Error(t, err)
	if _, gErr := proj.GetRelated(ctx, secCtx, "GOAL-PROJ-1", "", 1); gErr != nil {
		t.Log(gErr)
	}
	if _, gErr := proj.GetPath(ctx, secCtx, "GOAL-PROJ-1", "GOAL-PROJ-1"); gErr != nil {
		t.Log(gErr)
	}
	if _, gErr := proj.GetNeighbors(ctx, secCtx, "GOAL-PROJ-1", "out"); gErr != nil {
		t.Log(gErr)
	}
}

func TestPlan370Group05_ProjectionBulkTxMoveRenameShutdown(t *testing.T) {
	mockProj := newMockProjectionProvider()
	fs, _, ctx, secCtx := newPlan370Storage(t)
	proj := NewFileFirstProjectionStorage(fs, mockProj)

	tx, err := proj.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback(ctx))

	if _, bErr := proj.BulkCreate(ctx, secCtx, []map[string]any{{
		objects.FieldKeyID: "GOAL-BLK-1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Bulk", objects.FieldKeyDescription: "Desc",
		objects.FieldKeyStatus: "originated", objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}}); bErr != nil {
		t.Log(bErr)
	}
	if _, bErr := proj.BulkGet(ctx, secCtx, []string{"GOAL-BLK-1"}); bErr != nil {
		t.Log(bErr)
	}
	if _, bErr := proj.BulkUpdate(ctx, secCtx, []BulkUpdateItem{{ID: "GOAL-BLK-1", Updates: map[string]any{"title": "Bulk2"}}}); bErr != nil {
		t.Log(bErr)
	}
	if _, bErr := proj.BulkDelete(ctx, secCtx, []string{"GOAL-BLK-1"}, false); bErr != nil {
		t.Log(bErr)
	}

	// Update when projection doesn't have the object yet -> falls back to projection.Create
	CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
		objects.FieldKeyID: "GOAL-UP-1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Update Target Goal", objects.FieldKeyDescription: "Update target description with enough length",
		objects.FieldKeyStatus: "originated", objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")
	require.NoError(t, proj.Update(ctx, secCtx, "GOAL-UP-1", map[string]any{"title": "Updated Target Goal"}))
	assert.Contains(t, mockProj.created, "GOAL-UP-1")

	require.Error(t, proj.Move(ctx, secCtx, "GOAL-UP-1", objects.KindMilestone, false))
	require.NoError(t, proj.Rename(ctx, secCtx, "GOAL-UP-1", "GOAL-UP-2", false))
	require.NoError(t, proj.Delete(WithTestHardDelete(ctx), secCtx, "GOAL-UP-2", false))

	resDry, err := proj.RebuildProjectionFromSSOTDetailed(ctx, secCtx, true)
	require.NoError(t, err)
	assert.NotNil(t, resDry)
	nilProj := NewFileFirstProjectionStorage(fs, nil)
	resNil, err := nilProj.RebuildProjectionFromSSOTDetailed(ctx, secCtx, false)
	require.NoError(t, err)
	assert.Equal(t, 0, resNil.RebuiltCount)
	require.NoError(t, proj.Shutdown(ctx))
}

func TestPlan370Group05_ProjectionFailClosedErrors(t *testing.T) {
	fs, _, ctx, secCtx := newPlan370Storage(t)
	t.Setenv("ZQK_SYSTEM_PROJECTION_FAIL_CLOSED", "1")
	failProj := &failingProjection{err: fmt.Errorf("proj down")}
	proj := NewFileFirstProjectionStorage(fs, failProj)

	err := proj.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID: "GOAL-FAIL-1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Fail", objects.FieldKeyDescription: "Desc",
		objects.FieldKeyStatus: "originated", objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	})
	assert.Error(t, err)
	CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
		objects.FieldKeyID: "GOAL-FAIL-2", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Fail2 Goal Title", objects.FieldKeyDescription: "Fail2 description with enough length",
		objects.FieldKeyStatus: "originated", objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")
	assert.Error(t, proj.Update(ctx, secCtx, "GOAL-FAIL-2", map[string]any{"title": "X"}))
	assert.Error(t, proj.Delete(ctx, secCtx, "GOAL-FAIL-2", false))
	_, rebuildErr := proj.RebuildProjectionFromSSOT(ctx, secCtx)
	assert.Error(t, rebuildErr)
	if sErr := proj.Shutdown(ctx); sErr != nil {
		t.Log(sErr)
	}
}
