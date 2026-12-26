package filecas

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubIndexQueue struct {
	enqErr         error
	doneErr        error
	removeErr      error
	removeDoneErr  error
	removeNoWaitEr error
	flushErr       error
	hang           bool
}

func (q *stubIndexQueue) makeDone(err error) <-chan error {
	ch := make(chan error, 1)
	if !q.hang {
		ch <- err
	}
	return ch
}

func (q *stubIndexQueue) enqueueUpdate() (<-chan error, error) {
	if q.enqErr != nil {
		return nil, q.enqErr
	}
	return q.makeDone(q.doneErr), nil
}

func (q *stubIndexQueue) EnqueueUpdateWithOperationCallbackAndCreatedAt(string, string, string, string, string, *ContentAddressableStorage, concurrency.OperationCallback) (<-chan error, error) {
	return q.enqueueUpdate()
}

func (q *stubIndexQueue) EnqueueUpdateWithOperationCallback(string, string, string, string, *ContentAddressableStorage, concurrency.OperationCallback) (<-chan error, error) {
	return q.enqueueUpdate()
}

func (q *stubIndexQueue) EnqueueUpdateWithCallback(string, string, string, *ContentAddressableStorage) (<-chan error, error) {
	return q.enqueueUpdate()
}

func (q *stubIndexQueue) EnqueueInternal(string, string, string, string, string, *ContentAddressableStorage, concurrency.OperationCallback, bool, bool) (<-chan error, error) {
	return q.enqueueUpdate()
}

func (q *stubIndexQueue) EnqueueRemove(string, string, *ContentAddressableStorage) (<-chan error, error) {
	if q.removeErr != nil {
		return nil, q.removeErr
	}
	return q.makeDone(q.removeDoneErr), nil
}

func (q *stubIndexQueue) EnqueueRemoveNoWait(string, string, *ContentAddressableStorage) error {
	return q.removeNoWaitEr
}

func (q *stubIndexQueue) FlushKind(string, time.Duration) error {
	return q.flushErr
}

type failingCASLockStrategy struct {
	err error
}

func (s failingCASLockStrategy) AcquireLock(string, time.Duration) (FileLockHandle, error) {
	return nil, s.err
}

type stubPendingCache struct {
	entries    map[string]PendingVisibilityEntry
	publishErr error
}

func (c *stubPendingCache) LookupPending(id string) (PendingVisibilityEntry, bool) {
	e, ok := c.entries[id]
	return e, ok
}

func (c *stubPendingCache) PublishPending(id, kind, hash, bucketKey string) error {
	if c.publishErr != nil {
		return c.publishErr
	}
	if c.entries == nil {
		c.entries = make(map[string]PendingVisibilityEntry)
	}
	c.entries[id] = PendingVisibilityEntry{ObjectID: id, Kind: kind, Hash: hash, BucketKey: bucketKey}
	return nil
}

func (c *stubPendingCache) EvictPending(id string) error {
	delete(c.entries, id)
	return nil
}

func (c *stubPendingCache) SnapshotPending() []PendingVisibilityEntry {
	out := make([]PendingVisibilityEntry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}
	return out
}

func casMustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := fileutil.WriteFile(path, data, paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func casMustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func casMustChmodReadOnly(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod 0500 %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(dir, 0o700); err != nil && !fileutil.IsNotExist(err) {
			t.Errorf("restore chmod %s: %v", dir, err)
		}
	})
}

func newGoalBoundaryCAS(t *testing.T) (string, *ContentAddressableStorage) {
	t.Helper()
	saveCASGlobals(t)
	kindDir := t.TempDir()
	return kindDir, NewContentAddressableStorage(kindDir, "goal", &stubIndexQueue{})
}

func saveCASGlobals(t *testing.T) {
	t.Helper()
	prevMetrics := GetMetrics
	prevLock := NewAutoCleanupStrategy
	prevPending := GetCASPendingVisibilityCache
	prevNote := NoteObjectIDCachePending
	prevHV := IsHighVolumeKindForCache
	prevConfirm := ConfirmPendingAfterDurableMapping
	prevHandler := GetCacheOperationHandler
	prevTimeout := casIndexUpdateWaitTimeout
	prevSkip := GetSkipIndexUpdateWait()
	prevRestore := RestorePendingAfterFailedMutation
	prevWarnNil := WarnOnceNilCacheHandler
	t.Cleanup(func() {
		GetMetrics = prevMetrics
		NewAutoCleanupStrategy = prevLock
		GetCASPendingVisibilityCache = prevPending
		NoteObjectIDCachePending = prevNote
		IsHighVolumeKindForCache = prevHV
		ConfirmPendingAfterDurableMapping = prevConfirm
		GetCacheOperationHandler = prevHandler
		casIndexUpdateWaitTimeout = prevTimeout
		SetSkipIndexUpdateWait(prevSkip)
		RestorePendingAfterFailedMutation = prevRestore
		WarnOnceNilCacheHandler = prevWarnNil
	})
	GetMetrics = func() StorageMetrics { return noopStorageMetrics{} }
	NoteObjectIDCachePending = func(string, string, string, string, string, string) {}
	IsHighVolumeKindForCache = func(string) bool { return false }
	GetCASPendingVisibilityCache = func(string) PendingVisibilityCache { return &stubPendingCache{} }
	GetCacheOperationHandler = func() func(*pkgctx.CacheContext) error { return nil }
	NewAutoCleanupStrategy = nil
	RestorePendingAfterFailedMutation = func(string, string, string, string, string) {}
	WarnOnceNilCacheHandler = func(string, string) {}
}

func TestBoundary_NoopMetricsAndSafeFallbacks(t *testing.T) {
	saveCASGlobals(t)
	GetMetrics = nil
	m := getSafeMetrics()
	m.RecordCreate(time.Millisecond, true)
	m.RecordRead(time.Millisecond, true)
	m.RecordUpdate(time.Millisecond, true)
	m.RecordDelete(time.Millisecond, true)
	m.RecordIndexFileLock(true, time.Millisecond)
	m.RecordIndexSave(time.Millisecond, nil, 1)
	m.RecordSetMapping(time.Millisecond, nil, true)
	m.RecordIndexReload()
	m.RecordRemoveMapping(time.Millisecond, nil)

	NewAutoCleanupStrategy = nil
	ls := getSafeLockStrategy()
	h, err := ls.AcquireLock("any.lock", time.Second)
	if err != nil {
		t.Fatalf("noop AcquireLock: %v", err)
	}
	if err := h.Release(); err != nil {
		t.Fatalf("noop Release: %v", err)
	}

	var nilCAS *ContentAddressableStorage
	if nilCAS.GetIndex() != nil {
		t.Fatal("expected nil GetIndex on nil CAS")
	}
	nilCAS.HealIndexMappingAsync("G-NIL", strings.Repeat("0", 64))
	if err := nilCAS.EnsureIndexPopulated(); err != nil {
		t.Fatalf("nil EnsureIndexPopulated: %v", err)
	}
	if err := ensureExactlyOneLiveCASBlob("", "", ""); err != nil {
		t.Fatalf("empty ensureExactlyOneLiveCASBlob: %v", err)
	}
	if got := findCASBlobByFilename("", ""); got != "" {
		t.Fatalf("expected empty findCASBlobByFilename, got %q", got)
	}
	if got := listLiveCASBlobsForObjectID("", ""); len(got) != 0 {
		t.Fatalf("expected empty listLiveCASBlobsForObjectID, got %v", got)
	}
	if got := copyBlob(nil); got != nil {
		t.Fatalf("expected nil copyBlob(nil), got %v", got)
	}

	healDir := t.TempDir()
	healCAS := NewContentAddressableStorage(healDir, "goal", &stubIndexQueue{})
	SetSkipIndexUpdateWait(true)
	healCAS.HealIndexMappingAsync("G-HEAL", strings.Repeat("a", 64), "2026-12")
	SetSkipIndexUpdateWait(false)
	if err := healCAS.EnsureIndexPopulated(); err != nil {
		t.Fatalf("EnsureIndexPopulated already populated: %v", err)
	}
}

func TestBoundary_WriteFileWithSyncIntegrityAndErrors(t *testing.T) {
	kindDir, cas := newGoalBoundaryCAS(t)

	// Parent path is a regular file -> MkdirAll fails closed.
	blocker := filepath.Join(kindDir, "blocker")
	casMustWriteFile(t, blocker, []byte("x"))
	if err := cas.WriteFileWithSync(filepath.Join(blocker, "a.yaml"), []byte("id: G1\n")); err == nil {
		t.Fatal("expected WriteFileWithSync error when parent is a regular file")
	}

	// Fast-path existing file: matching content succeeds; corrupted existing file fails closed.
	data := []byte("id: G-SYNC-1\ntitle: ok\n")
	hash := CalculateSHA256Hash(data)
	blobPath := filepath.Join(kindDir, hash+".yaml")
	if err := cas.WriteFileWithSync(blobPath, data); err != nil {
		t.Fatalf("initial WriteFileWithSync: %v", err)
	}
	if err := cas.WriteFileWithSync(blobPath, data); err != nil {
		t.Fatalf("idempotent WriteFileWithSync: %v", err)
	}
	casMustWriteFile(t, blobPath, []byte("id: G-SYNC-1\ntitle: tampered\n"))
	if err := cas.WriteFileWithSync(blobPath, data); err == nil {
		t.Fatal("expected hash mismatch error on tampered existing CAS file")
	}

	// Read-only directory -> CreateTemp fails closed.
	roDir := filepath.Join(kindDir, "ro")
	casMustMkdir(t, roDir)
	casMustChmodReadOnly(t, roDir)
	if err := cas.WriteFileWithSync(filepath.Join(roDir, "new.yaml"), data); err == nil {
		t.Fatal("expected WriteFileWithSync error in read-only dir")
	}
}

func TestBoundary_CreateErrorPathsAndFallbacks(t *testing.T) {
	saveCASGlobals(t)
	base := t.TempDir()

	// Empty data fails closed.
	casOK := NewContentAddressableStorage(filepath.Join(base, "ok"), "goal", &stubIndexQueue{})
	if err := casOK.Create("G-EMPTY", nil); err == nil {
		t.Fatal("expected error creating empty object")
	}

	// kindDir blocked by file -> MkdirAll fails closed.
	blocker := filepath.Join(base, "blocker")
	casMustWriteFile(t, blocker, []byte("x"))
	casBadKind := NewContentAddressableStorage(filepath.Join(blocker, "goals"), "goal", &stubIndexQueue{})
	if err := casBadKind.Create("G-1", []byte("id: G-1\n")); err == nil {
		t.Fatal("expected error when kindDir cannot be created")
	}
	if err := casBadKind.WithSweepLock(func() error { return nil }); err == nil {
		t.Fatal("expected WithSweepLock error when kindDir is invalid")
	}

	// Bucket dir blocked by regular file -> MkdirAll fails closed.
	if err := casOK.Create("G-1", []byte("id: G-1\n"), blocker); err == nil {
		t.Fatal("expected error when bucketDir is a regular file")
	}

	// Pending publish failure + failing lock strategy -> sync fallback fails closed.
	GetCASPendingVisibilityCache = func(string) PendingVisibilityCache {
		return &stubPendingCache{publishErr: errors.New("pending-down")}
	}
	NewAutoCleanupStrategy = func() LockStrategy {
		return failingCASLockStrategy{err: errors.New("lock-down")}
	}
	if err := casOK.Create("G-PEND-FAIL", []byte("id: G-PEND-FAIL\n")); err == nil {
		t.Fatal("expected fail-closed error when pending and sync fallback both fail")
	}
	NewAutoCleanupStrategy = nil
	if err := casOK.Create("G-PEND-FALLBACK", []byte("id: G-PEND-FALLBACK\n"), filepath.Join(base, "ok", "2026-12")); err != nil {
		t.Fatalf("expected sync fallback to succeed when pending fails: %v", err)
	}
}

func TestBoundary_CreateQueuePathsAndSkipWait(t *testing.T) {
	saveCASGlobals(t)
	IsHighVolumeKindForCache = func(string) bool { return true }

	// Enqueue error falls back to synchronous SetMapping and succeeds (with created_at).
	dir1 := t.TempDir()
	casEnqErr := NewContentAddressableStorage(dir1, "audit_event", &stubIndexQueue{enqErr: errors.New("queue-full")})
	payload := []byte("id: AE-1\ncreated_at: 2026-12-23T00:00:00Z\n")
	if err := casEnqErr.Create("AE-1", payload); err != nil {
		t.Fatalf("Create with enqueue fallback: %v", err)
	}

	// Enqueue error + SetMapping lock failure -> fails closed.
	NewAutoCleanupStrategy = func() LockStrategy {
		return failingCASLockStrategy{err: errors.New("lock-denied")}
	}
	if err := casEnqErr.Create("AE-2", []byte("id: AE-2\ncreated_at: 2026-12-23T00:00:00Z\n")); err == nil {
		t.Fatal("expected error when both enqueue and sync SetMapping fail")
	}
	NewAutoCleanupStrategy = nil

	// Async done error fails closed.
	casDoneErr := NewContentAddressableStorage(t.TempDir(), "audit_event", &stubIndexQueue{doneErr: errors.New("persist-err")})
	if err := casDoneErr.Create("AE-3", payload); err == nil {
		t.Fatal("expected error when index queue done returns error")
	}

	// SkipIndexUpdateWait path uses EnqueueInternal.
	SetSkipIndexUpdateWait(true)
	casSkip := NewContentAddressableStorage(t.TempDir(), "audit_event", &stubIndexQueue{})
	if err := casSkip.Create("AE-4", []byte("id: AE-4\ncreated_at: 2026-12-23T00:00:00Z\n")); err != nil {
		t.Fatalf("Create with SkipIndexUpdateWait: %v", err)
	}
	SetSkipIndexUpdateWait(false)
}

func TestBoundary_ReadCorruptionBucketsAndMissing(t *testing.T) {
	kindDir, cas := newGoalBoundaryCAS(t)
	ClearCASBlobCache()

	// Non-"not found" error from GetHashForID (empty ID).
	if _, err := cas.Read(""); err == nil {
		t.Fatal("expected error reading empty object ID")
	}

	// Base directory: tampered blob fails VerifyContentHash.
	goodData := []byte("id: G-TAMPER\ntitle: clean\n")
	goodHash := CalculateSHA256Hash(goodData)
	casMustWriteFile(t, filepath.Join(kindDir, goodHash+".yaml"), []byte("id: G-TAMPER\ntitle: corrupt\n"))
	cas.SetIndexMappingInMemory("G-TAMPER", goodHash)
	if _, err := cas.Read("G-TAMPER"); err == nil {
		t.Fatal("expected hash verification error on tampered base blob")
	}

	// Base directory: syntactically broken YAML with matching hash fails closed.
	badYAML := []byte("id: [unclosed\n\t:bad:yaml\n")
	badHash := CalculateSHA256Hash(badYAML)
	casMustWriteFile(t, filepath.Join(kindDir, badHash+".yaml"), badYAML)
	cas.SetIndexMappingInMemory("G-BADYAML", badHash)
	if _, err := cas.Read("G-BADYAML"); err == nil {
		t.Fatal("expected YAML parse error on corrupt base blob")
	}

	// Bucket directory: valid read (miss then cache hit), tampered blob, and corrupt YAML.
	bucketDir := filepath.Join(kindDir, "2026-12")
	casMustMkdir(t, bucketDir)
	bData := []byte("id: G-BUCKET-OK\ntitle: bucket\n")
	bHash := CalculateSHA256Hash(bData)
	casMustWriteFile(t, filepath.Join(bucketDir, bHash+".yaml"), bData)
	cas.SetIndexMappingInMemory("G-BUCKET-OK", bHash)
	if got, err := cas.Read("G-BUCKET-OK"); err != nil || !strings.Contains(string(got), "G-BUCKET-OK") {
		t.Fatalf("bucket Read miss failed: %v %s", err, got)
	}
	if got, err := cas.Read("G-BUCKET-OK"); err != nil || !strings.Contains(string(got), "G-BUCKET-OK") {
		t.Fatalf("bucket Read cache hit failed: %v %s", err, got)
	}

	bTamperHash := strings.Repeat("a", 64)
	casMustWriteFile(t, filepath.Join(bucketDir, bTamperHash+".yaml"), []byte("id: G-BTAMPER\n"))
	cas.SetIndexMappingInMemory("G-BTAMPER", bTamperHash)
	if _, err := cas.Read("G-BTAMPER"); err == nil {
		t.Fatal("expected hash verification error on tampered bucket blob")
	}

	bBadYAML := []byte("id: [broken-bucket\n")
	bBadHash := CalculateSHA256Hash(bBadYAML)
	casMustWriteFile(t, filepath.Join(bucketDir, bBadHash+".yaml"), bBadYAML)
	cas.SetIndexMappingInMemory("G-BBADYAML", bBadHash)
	if _, err := cas.Read("G-BBADYAML"); err == nil {
		t.Fatal("expected YAML parse error on corrupt bucket blob")
	}

	// Indexed hash with missing file on disk retries and fails closed.
	cas.SetIndexMappingInMemory("G-GHOST", strings.Repeat("b", 64))
	if _, err := cas.Read("G-GHOST"); err == nil {
		t.Fatal("expected fail-closed error on missing hash blob")
	}
}

func TestBoundary_DeleteAndBatchDeleteErrors(t *testing.T) {
	saveCASGlobals(t)
	kindDir := t.TempDir()
	q := &stubIndexQueue{}
	cas := NewContentAddressableStorage(kindDir, "goal", q)

	if err := cas.Delete("MISSING-ID"); err == nil {
		t.Fatal("expected error deleting missing ID")
	}
	if err := cas.BatchDelete(nil); err != nil {
		t.Fatalf("empty BatchDelete: %v", err)
	}

	// Create object in a bucket without bucketKey in index -> Delete exercises removeHashFileByScan.
	bucketDir := filepath.Join(kindDir, "2026-12")
	casMustMkdir(t, bucketDir)
	d1 := []byte("id: G-DEL-1\n")
	h1 := CalculateSHA256Hash(d1)
	bPath := filepath.Join(bucketDir, h1+".yaml")
	casMustWriteFile(t, bPath, d1)
	cas.SetIndexMappingInMemory("G-DEL-1", h1)
	if err := cas.Delete("G-DEL-1"); err != nil {
		t.Fatalf("Delete bucket blob by scan: %v", err)
	}
	if fileutil.Exists(bPath) {
		t.Fatal("expected bucket blob to be removed by scan")
	}

	// Delete queue error paths: EnqueueRemove error, done error, FlushKind error.
	for _, tc := range []struct {
		id string
		q  *stubIndexQueue
	}{
		{"G-QE-1", &stubIndexQueue{removeErr: errors.New("enq-rm")}},
		{"G-QE-2", &stubIndexQueue{removeDoneErr: errors.New("done-rm")}},
		{"G-QE-3", &stubIndexQueue{flushErr: errors.New("flush-rm")}},
	} {
		c := NewContentAddressableStorage(t.TempDir(), "goal", tc.q)
		c.SetIndexMappingInMemory(tc.id, strings.Repeat("1", 64))
		if err := c.Delete(tc.id); err == nil {
			t.Fatalf("expected Delete failure for %s", tc.id)
		}
	}

	// BatchDelete: scan discovery + missing unindexed ID + queue/flush failures.
	bdDir := t.TempDir()
	bdCAS := NewContentAddressableStorage(bdDir, "goal", &stubIndexQueue{})
	unindexed := []byte("id: G-UNIDX\n")
	uHash := CalculateSHA256Hash(unindexed)
	casMustWriteFile(t, filepath.Join(bdDir, uHash+".yaml"), unindexed)
	if err := bdCAS.BatchDelete([]string{"G-UNIDX"}); err != nil {
		t.Fatalf("BatchDelete discovered unindexed blob: %v", err)
	}
	if err := bdCAS.BatchDelete([]string{"G-DOES-NOT-EXIST"}); err == nil {
		t.Fatal("expected BatchDelete error for unresolvable ID")
	}

	bdEnqFail := NewContentAddressableStorage(t.TempDir(), "goal", &stubIndexQueue{removeNoWaitEr: errors.New("no-wait")})
	bdEnqFail.SetIndexMappingInMemory("G-BF-1", strings.Repeat("2", 64))
	if err := bdEnqFail.BatchDelete([]string{"G-BF-1"}); err == nil {
		t.Fatal("expected BatchDelete error on EnqueueRemoveNoWait failure")
	}
	bdFlushFail := NewContentAddressableStorage(t.TempDir(), "goal", &stubIndexQueue{flushErr: errors.New("flush-fail")})
	bdFlushFail.SetIndexMappingInMemory("G-BF-2", strings.Repeat("3", 64))
	if err := bdFlushFail.BatchDelete([]string{"G-BF-2"}); err == nil {
		t.Fatal("expected BatchDelete error on FlushKind failure")
	}
}

func TestBoundary_UpdateNewExistingMigrationAndRollback(t *testing.T) {
	kindDir, cas := newGoalBoundaryCAS(t)
	casIndexUpdateWaitTimeout = 20 * time.Millisecond

	if err := cas.Update("G-1", nil); err == nil {
		t.Fatal("expected error updating with empty payload")
	}

	// Update new object with invalid target bucket dir (regular file) fails closed.
	blocker := filepath.Join(kindDir, "blocker")
	casMustWriteFile(t, blocker, []byte("x"))
	if err := cas.Update("G-NEW-BAD", []byte("id: G-NEW-BAD\n"), blocker); err == nil {
		t.Fatal("expected error when target bucket dir is regular file")
	}

	// Update new object into valid bucket dir and then with hanging queue timeout fallback.
	bucketA := filepath.Join(kindDir, "2026-11")
	if err := cas.Update("G-NEW-BKT", []byte("id: G-NEW-BKT\nv: 1\n"), bucketA); err != nil {
		t.Fatalf("Update new object in bucket: %v", err)
	}
	casHang := NewContentAddressableStorage(t.TempDir(), "goal", &stubIndexQueue{hang: true})
	if err := casHang.Update("G-NEW-HANG", []byte("id: G-NEW-HANG\n")); err != nil {
		t.Fatalf("Update new object with timeout sync fallback: %v", err)
	}

	// Update new object with queue enqueue error falls back to SetMapping.
	casNoQ := NewContentAddressableStorage(t.TempDir(), "goal", &stubIndexQueue{enqErr: errors.New("enq")})
	if err := casNoQ.Update("G-NEW-FB", []byte("id: G-NEW-FB\n")); err != nil {
		t.Fatalf("Update new object enqueue fallback: %v", err)
	}
	casDoneErr := NewContentAddressableStorage(t.TempDir(), "goal", &stubIndexQueue{doneErr: errors.New("done")})
	if err := casDoneErr.Update("G-NEW-DERR", []byte("id: G-NEW-DERR\n")); err == nil {
		t.Fatal("expected error when new-object update done fails")
	}

	// Existing object: same-hash re-materialization when disk blob vanished.
	v1 := []byte("id: G-EXIST\nv: 1\n")
	if err := cas.Create("G-EXIST", v1); err != nil {
		t.Fatalf("Create G-EXIST: %v", err)
	}
	h1 := CalculateSHA256Hash(v1)
	if err := fileutil.RemoveFile(filepath.Join(kindDir, h1+".yaml")); err != nil {
		t.Fatalf("remove v1 blob: %v", err)
	}
	if err := cas.Update("G-EXIST", v1); err != nil {
		t.Fatalf("same-hash Update should re-materialize blob: %v", err)
	}

	// Existing object migration error + valid migration + orphan cleanup callback.
	if err := cas.Update("G-EXIST", []byte("id: G-EXIST\nv: 2\n"), blocker); err == nil {
		t.Fatal("expected migration error when target dir is regular file")
	}
	cleanedOld := ""
	cas.SetOrphanCleanupCallback(func(path string) error {
		cleanedOld = path
		return errors.New("non-fatal-cleanup")
	})
	bucketB := filepath.Join(kindDir, "2026-12")
	if err := cas.Update("G-EXIST", []byte("id: G-EXIST\nv: 2\n"), bucketB); err != nil {
		t.Fatalf("Update migrate to bucketB: %v", err)
	}
	if cleanedOld == "" {
		t.Fatal("expected orphanCleanupCB to be invoked")
	}

	// Existing object rollback on enqueue error and on done error.
	for _, q := range []*stubIndexQueue{
		{enqErr: errors.New("enq-fail")},
		{doneErr: errors.New("done-fail")},
	} {
		rcDir := t.TempDir()
		rc := NewContentAddressableStorage(rcDir, "goal", &stubIndexQueue{})
		if err := rc.Create("G-RB", []byte("id: G-RB\nv: 1\n")); err != nil {
			t.Fatalf("Create G-RB: %v", err)
		}
		rc.writeQueue = q
		if err := rc.Update("G-RB", []byte("id: G-RB\nv: 2\n")); err == nil {
			t.Fatal("expected Update rollback error")
		}
	}
}

func TestBoundary_UpdateWithIDChangeAndPostWriteRepair(t *testing.T) {
	_, cas := newGoalBoundaryCAS(t)

	if err := cas.UpdateWithIDChange("OLD", "NEW", nil); err == nil {
		t.Fatal("expected error for empty data in UpdateWithIDChange")
	}
	if err := cas.UpdateWithIDChange("MISSING", "NEW", []byte("id: NEW\n")); err == nil {
		t.Fatal("expected error for missing oldID in UpdateWithIDChange")
	}

	// Same ID delegates to Update.
	if err := cas.UpdateWithIDChange("G-SAME", "G-SAME", []byte("id: G-SAME\n")); err != nil {
		t.Fatalf("UpdateWithIDChange same ID: %v", err)
	}

	// CacheOperationHandler success and failure paths.
	GetCacheOperationHandler = func() func(*pkgctx.CacheContext) error {
		return func(ctx *pkgctx.CacheContext) error {
			if ctx.Operation != pkgctx.CacheOperationInvalidateAndUpdate {
				return errors.New("unexpected op")
			}
			return nil
		}
	}
	if err := cas.UpdateWithIDChange("G-SAME", "G-RENAMED", []byte("id: G-RENAMED\n")); err != nil {
		t.Fatalf("UpdateWithIDChange with handler: %v", err)
	}
	GetCacheOperationHandler = func() func(*pkgctx.CacheContext) error {
		return func(*pkgctx.CacheContext) error { return errors.New("cache-fail") }
	}
	if err := cas.UpdateWithIDChange("G-RENAMED", "G-RENAMED-2", []byte("id: G-RENAMED-2\n")); err == nil {
		t.Fatal("expected UpdateWithIDChange to fail when cache handler fails")
	}

	// Required post-sync callback failure when cache handler is nil.
	GetCacheOperationHandler = func() func(*pkgctx.CacheContext) error { return nil }
	cas.SetRequiredPostSyncCallback(func(string, string, string, string) error { return errors.New("postsync-fail") })
	if err := cas.UpdateWithIDChange("G-RENAMED-2", "G-RENAMED-3", []byte("id: G-RENAMED-3\n")); err == nil {
		t.Fatal("expected UpdateWithIDChange to fail when required post-sync fails")
	}

	// EnsureCASIndexMatchesContentHash: nil/empty no-op, drift repair with bucketKey, and repair failure.
	if err := cas.EnsureCASIndexMatchesContentHash("", []byte("x"), ""); err != nil {
		t.Fatalf("empty objectID guard: %v", err)
	}
	data := []byte("id: G-REPAIR\n")
	if err := cas.EnsureCASIndexMatchesContentHash("G-REPAIR", data, "2026-12"); err != nil {
		t.Fatalf("EnsureCASIndexMatchesContentHash repair: %v", err)
	}
	NewAutoCleanupStrategy = func() LockStrategy { return failingCASLockStrategy{err: errors.New("lock-err")} }
	if err := cas.EnsureCASIndexMatchesContentHash("G-REPAIR-FAIL", data, "2026-12"); err == nil {
		t.Fatal("expected EnsureCASIndexMatchesContentHash error when SetMapping fails")
	}

	// sweepAfterDurableBlob logs when keeper missing without panicking.
	cas.sweepAfterDurableBlob("G-NO-KEEPER", strings.Repeat("e", 64))
}
