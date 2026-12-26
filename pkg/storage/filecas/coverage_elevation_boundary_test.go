package filecas

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileCAS_NoopMetricsSkipWaitAndPublishSync(t *testing.T) {
	// Mutates global metrics/lock hooks temporarily via saveCASGlobals (non-parallel).
	saveCASGlobals(t)

	GetMetrics = nil
	NewAutoCleanupStrategy = nil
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
	if _, err := getSafeLockStrategy().AcquireLock("", time.Millisecond); err != nil {
		t.Fatalf("noopLockStrategy AcquireLock: %v", err)
	}

	release := AcquireSkipIndexUpdateWait()
	if !IsBulkSeedingSkipWaitActive() || !GetSkipIndexUpdateWait() {
		t.Fatalf("expected skip wait guard active after AcquireSkipIndexUpdateWait")
	}
	release()
	release() // Idempotent second call.
	if IsBulkSeedingSkipWaitActive() {
		t.Fatalf("expected skip wait guard inactive after release")
	}

	if err := CasPublishSyncFile(nil); err != nil {
		t.Fatalf("CasPublishSyncFile(nil): %v", err)
	}
	if err := CasPublishSyncFileCoalesced(nil); err != nil {
		t.Fatalf("CasPublishSyncFileCoalesced(nil): %v", err)
	}
	tmpPath := filepath.Join(t.TempDir(), "coalesce.yaml")
	casMustWriteFile(t, tmpPath, []byte("id: COAL-1\n"))
	f, err := fileutil.Open(tmpPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			t.Errorf("close: %v", cerr)
		}
	}()
	if err := CasPublishSyncFileCoalesced(f); err != nil {
		t.Fatalf("CasPublishSyncFileCoalesced: %v", err)
	}
	if err := DrainDarwinSyncQueue(0); err != nil {
		t.Fatalf("DrainDarwinSyncQueue(0): %v", err)
	}
}

func TestFileCAS_CreateBulkSeedingAndBucketBoundaries(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// Bulk-seeding skip-wait guard skips pending publish and commits stat+postSync.
	bulkCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "bulk"), "goal", &stubIndexQueue{})
	rel := AcquireSkipIndexUpdateWait()
	if err := bulkCAS.Create("GOAL-BULK", []byte("id: GOAL-BULK\nkind: goal\n")); err != nil {
		rel()
		t.Fatalf("Create under bulk skip wait: %v", err)
	}
	rel()

	// Create into explicit bucketDir and test blocked kindDir / blocked bucketDir.
	bucketCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "bucketed"), "goal", &stubIndexQueue{})
	bucketDir := filepath.Join(bucketCAS.kindDir, "2026-12")
	if err := bucketCAS.Create("GOAL-BKT", []byte("id: GOAL-BKT\nkind: goal\n"), bucketDir); err != nil {
		t.Fatalf("Create with bucketDir: %v", err)
	}

	blocker := filepath.Join(tmpDir, "regular-file")
	casMustWriteFile(t, blocker, []byte("x"))
	if err := NewContentAddressableStorage(blocker, "goal", &stubIndexQueue{}).Create("GOAL-X", []byte("id: GOAL-X\n")); err == nil {
		t.Fatalf("expected Create error when kindDir is a regular file")
	}
	badBucket := filepath.Join(bucketCAS.kindDir, "bad-bucket-file")
	casMustWriteFile(t, badBucket, []byte("x"))
	if err := bucketCAS.Create("GOAL-X", []byte("id: GOAL-X\n"), badBucket); err == nil {
		t.Fatalf("expected Create error when bucketDir is a regular file")
	}

	// Enqueue failure falls back to synchronous SetMapping with createdAt for high-volume kinds.
	IsHighVolumeKindForCache = func(string) bool { return true }
	hvCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "hv"), "goal", &stubIndexQueue{enqErr: errors.New("queue down")})
	if err := hvCAS.Create("GOAL-HV", []byte("id: GOAL-HV\ncreated_at: \"2026-12-01T00:00:00Z\"\n")); err != nil {
		t.Fatalf("Create fallback with createdAt failed: %v", err)
	}

	// doneErr and hang timeout in waitForCreateIndexWrite.
	doneErrCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "done-err"), "goal", &stubIndexQueue{doneErr: errors.New("persist fail")})
	if err := doneErrCAS.Create("GOAL-DE", []byte("id: GOAL-DE\n")); err == nil {
		t.Fatalf("expected Create error when waitForCreateIndexWrite receives error")
	}
	casIndexUpdateWaitTimeout = 5 * time.Millisecond
	hangCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "hang"), "goal", &stubIndexQueue{hang: true})
	if err := hangCAS.Create("GOAL-HANG", []byte("id: GOAL-HANG\n")); err != nil {
		t.Fatalf("expected Create timeout fallback to succeed via SetMapping: %v", err)
	}
}

func TestFileCAS_ReadBucketedCorruptAndWriteFileSyncErrors(t *testing.T) {
	saveCASGlobals(t)
	kindDir, cas := newGoalBoundaryCAS(t)

	if _, err := cas.Read(""); err == nil {
		t.Fatalf("expected Read error for empty object ID")
	}
	if _, err := cas.Read("GOAL-MISSING"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound, got %v", err)
	}

	// Bucketed Read via readKindSubdirsBounded when blob lives only in subdir.
	payload := []byte("id: GOAL-SUB\nkind: goal\n")
	hash := CalculateSHA256Hash(payload)
	subDir := filepath.Join(kindDir, "2026-12")
	casMustMkdir(t, subDir)
	subBlob := filepath.Join(subDir, hash+".yaml")
	casMustWriteFile(t, subBlob, payload)
	cas.SetIndexMappingInMemory("GOAL-SUB", hash, "2026-12")
	got, err := cas.Read("GOAL-SUB")
	if err != nil || !strings.Contains(string(got), "GOAL-SUB") {
		t.Fatalf("expected bucketed Read success, got (%q, %v)", string(got), err)
	}

	// Hash mismatch on tampered blob triggers VerifyContentHash error.
	casMustWriteFile(t, subBlob, []byte("id: GOAL-TAMPERED\n"))
	if _, err := cas.Read("GOAL-SUB"); err == nil {
		t.Fatalf("expected Read hash mismatch error on tampered file")
	}

	// Valid hash of invalid YAML fails YAML unmarshal in verifyAndNormalizeCASRead.
	badYAML := []byte(":\t:[\n")
	badHash := CalculateSHA256Hash(badYAML)
	casMustWriteFile(t, filepath.Join(kindDir, badHash+".yaml"), badYAML)
	cas.SetIndexMappingInMemory("GOAL-BADYAML", badHash)
	if _, err := cas.Read("GOAL-BADYAML"); err == nil {
		t.Fatalf("expected Read YAML parse failure")
	}

	// Ghost mapping drops stale index entry via dropGhostIndexMapping.
	cas.SetIndexMappingInMemory("GOAL-GHOST", strings.Repeat("a", 64))
	if _, err := cas.GetFilePathForID("GOAL-GHOST"); err == nil {
		t.Fatalf("expected GetFilePathForID error for ghost mapping")
	}
	cas.dropGhostIndexMapping("")

	// WriteFileWithSync: matching fast-path, content mismatch error, and dir-blocked error.
	existingPath := filepath.Join(kindDir, "existing.yaml")
	casMustWriteFile(t, existingPath, payload)
	if err := cas.WriteFileWithSync(existingPath, payload); err != nil {
		t.Fatalf("WriteFileWithSync fast-path match failed: %v", err)
	}
	if err := cas.WriteFileWithSync(existingPath, []byte("different")); err == nil {
		t.Fatalf("expected WriteFileWithSync mismatch error")
	}
	blocker := filepath.Join(kindDir, "dir-blocker")
	casMustWriteFile(t, blocker, []byte("x"))
	if err := cas.WriteFileWithSync(filepath.Join(blocker, "leaf.yaml"), payload); err == nil {
		t.Fatalf("expected WriteFileWithSync error when parent is a file")
	}
}

func TestFileCAS_UpdateRollbackTimeoutAndIDChange(t *testing.T) {
	saveCASGlobals(t)
	kindDir, cas := newGoalBoundaryCAS(t)

	if err := cas.Update("GOAL-1", nil); err == nil {
		t.Fatalf("expected Update error for empty content")
	}
	blocker := filepath.Join(kindDir, "bucket-blocker")
	casMustWriteFile(t, blocker, []byte("x"))
	if err := cas.Update("GOAL-NEW", []byte("id: GOAL-NEW\n"), blocker); err == nil {
		t.Fatalf("expected Update error when targetBucketDir is a file")
	}

	// New object enqueue error fallback & Update same-content re-materialization.
	fallbackCAS := NewContentAddressableStorage(filepath.Join(t.TempDir(), "fb"), "goal", &stubIndexQueue{enqErr: errors.New("down")})
	dataV1 := []byte("id: GOAL-U1\nstatus: proposed\n")
	if err := fallbackCAS.Update("GOAL-U1", dataV1); err != nil {
		t.Fatalf("Update new object fallback failed: %v", err)
	}
	// Remove disk blob and call Update with same content -> ensureDurableHashFileOnDisk re-materializes it.
	h1 := CalculateSHA256Hash(dataV1)
	if err := fileutil.RemoveFile(filepath.Join(fallbackCAS.kindDir, h1+".yaml")); err != nil {
		t.Fatalf("RemoveFile: %v", err)
	}
	if err := fallbackCAS.Update("GOAL-U1", dataV1); err != nil {
		t.Fatalf("Update same-content re-materialize failed: %v", err)
	}

	// Existing object enqueue failure triggers rollbackMutation.
	if err := fallbackCAS.Update("GOAL-U1", []byte("id: GOAL-U1\nstatus: approved\n")); err == nil {
		t.Fatalf("expected Update error on enqueue failure")
	}

	// Existing object doneErr & hang timeout + orphanCleanupCB.
	q := &stubIndexQueue{}
	cbCAS := NewContentAddressableStorage(filepath.Join(t.TempDir(), "cb"), "goal", q)
	cbCalled := false
	cbCAS.SetOrphanCleanupCallback(func(string) error { cbCalled = true; return nil })
	if err := cbCAS.Create("GOAL-CB", dataV1); err != nil {
		t.Fatalf("Create: %v", err)
	}
	q.doneErr = errors.New("index err")
	if err := cbCAS.Update("GOAL-CB", []byte("id: GOAL-CB\nv: 2\n")); err == nil {
		t.Fatalf("expected Update error when doneErr is set")
	}
	q.doneErr = nil
	q.hang = true
	casIndexUpdateWaitTimeout = 5 * time.Millisecond
	if err := cbCAS.Update("GOAL-CB", []byte("id: GOAL-CB\nv: 3\n")); err != nil || !cbCalled {
		t.Fatalf("expected timeout fallback and orphanCleanupCB invocation, err=%v called=%v", err, cbCalled)
	}

	// UpdateWithIDChange: empty content, same ID, missing oldID, and handler error.
	if err := cas.UpdateWithIDChange("A", "B", nil); err == nil {
		t.Fatalf("expected UpdateWithIDChange empty content error")
	}
	if err := cbCAS.UpdateWithIDChange("GOAL-CB", "GOAL-CB", []byte("id: GOAL-CB\nv: 4\n")); err != nil {
		t.Fatalf("UpdateWithIDChange same-ID failed: %v", err)
	}
	if err := cbCAS.UpdateWithIDChange("GOAL-MISSING", "GOAL-NEW", []byte("id: GOAL-NEW\n")); err == nil {
		t.Fatalf("expected UpdateWithIDChange error for missing oldID")
	}
	GetCacheOperationHandler = func() func(*pkgctx.CacheContext) error {
		return func(*pkgctx.CacheContext) error { return errors.New("cache handler fail") }
	}
	if err := cbCAS.UpdateWithIDChange("GOAL-CB", "GOAL-CB-2", []byte("id: GOAL-CB-2\n")); err == nil {
		t.Fatalf("expected UpdateWithIDChange error when cache handler fails")
	}
}

func TestFileCAS_DeleteBatchDeleteAndOrphanHelpers(t *testing.T) {
	saveCASGlobals(t)
	kindDir, cas := newGoalBoundaryCAS(t)

	if err := cas.Delete("GOAL-MISSING"); err == nil {
		t.Fatalf("expected Delete error for missing object")
	}
	if err := cas.BatchDelete(nil); err != nil {
		t.Fatalf("expected BatchDelete(nil) to succeed: %v", err)
	}

	// Delete when blob is in a subdir without bucketKey in index exercises removeHashFileByScan.
	subPayload := []byte("id: GOAL-SCAN-DEL\nkind: goal\n")
	subHash := CalculateSHA256Hash(subPayload)
	subDir := filepath.Join(kindDir, "2026-12")
	casMustMkdir(t, subDir)
	casMustWriteFile(t, filepath.Join(subDir, subHash+".yaml"), subPayload)
	cas.SetIndexMappingInMemory("GOAL-SCAN-DEL", subHash)
	if err := cas.Delete("GOAL-SCAN-DEL"); err != nil {
		t.Fatalf("Delete scan fallback failed: %v", err)
	}

	// Delete queue/flush error paths.
	errQ := &stubIndexQueue{removeErr: errors.New("enq remove fail")}
	errCAS := NewContentAddressableStorage(filepath.Join(t.TempDir(), "delerr"), "goal", errQ)
	errCAS.SetIndexMappingInMemory("GOAL-D1", strings.Repeat("b", 64))
	if err := errCAS.Delete("GOAL-D1"); err == nil {
		t.Fatalf("expected Delete error on removeErr")
	}
	errQ.removeErr = nil
	errQ.removeDoneErr = errors.New("remove done fail")
	errCAS.SetIndexMappingInMemory("GOAL-D2", strings.Repeat("c", 64))
	if err := errCAS.Delete("GOAL-D2"); err == nil {
		t.Fatalf("expected Delete error on removeDoneErr")
	}

	// BatchDelete: unindexed ID discovered by scan, missing ID error, and queue error.
	unindexedData := []byte("id: GOAL-UNIDX\nkind: goal\n")
	unindexedHash := CalculateSHA256Hash(unindexedData)
	casMustWriteFile(t, filepath.Join(kindDir, unindexedHash+".yaml"), unindexedData)
	if err := cas.BatchDelete([]string{"GOAL-UNIDX"}); err != nil {
		t.Fatalf("BatchDelete discovered miss failed: %v", err)
	}
	if err := cas.BatchDelete([]string{"GOAL-NOT-FOUND"}); err == nil {
		t.Fatalf("expected BatchDelete error for unresolvable ID")
	}
	if err := NewContentAddressableStorage(kindDir, "goal", &stubIndexQueue{flushErr: errors.New("flush err")}).BatchDelete([]string{"GOAL-NOT-FOUND"}); err == nil {
		t.Fatalf("expected error on BatchDelete with missing ID")
	}

	// Orphan helpers & SyncKindIndex.
	if err := RemoveRetiredCASHashFileOnIDChange(""); err != nil {
		t.Fatalf("RemoveRetiredCASHashFileOnIDChange empty: %v", err)
	}
	missingOrphan := filepath.Join(kindDir, "orphan.yaml")
	casMustWriteFile(t, missingOrphan+".tmp", []byte("stale"))
	if err := RemoveOrphanCASHashFileSync(missingOrphan); err != nil {
		t.Fatalf("RemoveOrphanCASHashFileSync missing with tmp: %v", err)
	}
	if err := cas.Create("GOAL-SYNC", []byte("id: GOAL-SYNC\n")); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := SyncKindIndex(kindDir, "goal", "GOAL-SYNC"); err != nil {
		t.Fatalf("SyncKindIndex: %v", err)
	}
}

func TestFileCAS_OneBlobIndexAndStreamChunkerBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	// ensureExactlyOneLiveCASBlob empty guard, missing keeper fail-closed, and duplicate cleanup.
	if err := ensureExactlyOneLiveCASBlob("", "h", tmpDir); err != nil {
		t.Fatalf("expected nil on empty objectID: %v", err)
	}
	if err := ensureExactlyOneLiveCASBlob("OBJ-1", "missinghash", tmpDir); err == nil {
		t.Fatalf("expected fail-closed error when keeper blob is missing")
	}
	keepData := []byte("id: OBJ-DUP\nv: 2\n")
	extraData := []byte("id: OBJ-DUP\nv: 1\n")
	keepHash := CalculateSHA256Hash(keepData)
	extraHash := CalculateSHA256Hash(extraData)
	casMustWriteFile(t, filepath.Join(tmpDir, keepHash+".yaml"), keepData)
	casMustWriteFile(t, filepath.Join(tmpDir, extraHash+".yaml"), extraData)
	if err := ensureExactlyOneLiveCASBlob("OBJ-DUP", keepHash, tmpDir); err != nil {
		t.Fatalf("ensureExactlyOneLiveCASBlob cleanup failed: %v", err)
	}

	// BlobCache edge cases: nil/empty Put, Evict, removeElementLocked(nil).
	bc := NewBlobCache(2)
	bc.Put("", []byte("x"))
	bc.Put("k1", []byte("v1"))
	bc.Put("k1", []byte("v2"))
	if bc.Evict("") || bc.Evict("nope") || !bc.Evict("k1") {
		t.Fatalf("unexpected BlobCache Evict behavior")
	}
	bc.removeElementLocked(nil)

	// StreamSegmentCASMembrane boundary paths.
	memDir := filepath.Join(tmpDir, "stream")
	mem := NewStreamSegmentCASMembrane(memDir)
	if _, err := mem.PutStreamSegment("", []byte("x")); err == nil {
		t.Fatalf("expected error for empty stream ID")
	}
	if _, err := mem.PutStreamSegment("SEG-1", nil); err == nil {
		t.Fatalf("expected error for empty stream payload")
	}
	hSeg, err := mem.PutStreamSegmentChunk("SEG-1", []byte("hello chunk world"))
	if err != nil || !mem.HasChunk(hSeg) {
		t.Fatalf("PutStreamSegmentChunk failed: (%q, %v)", hSeg, err)
	}
	// Dedup hit under second ID + GetStreamSegmentChunk.
	if _, err := mem.PutStreamSegmentChunk("SEG-2", []byte("hello chunk world")); err != nil {
		t.Fatalf("PutStreamSegmentChunk dedup failed: %v", err)
	}
	if got, err := mem.GetStreamSegmentChunk("SEG-2"); err != nil || string(got) != "hello chunk world" {
		t.Fatalf("GetStreamSegmentChunk mismatch: (%q, %v)", string(got), err)
	}
	if _, err := mem.GetStreamSegment(""); err == nil {
		t.Fatalf("expected empty ID error")
	}
	if _, err := mem.GetStreamSegment("SEG-MISSING"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound for missing stream segment, got %v", err)
	}
	if _, err := mem.RehydrateChunk("../bad"); err == nil {
		t.Fatalf("expected traversal rejection")
	}
	if _, err := mem.RehydrateChunk(strings.Repeat("0", 64)); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound for missing chunk")
	}
	if mem.HasChunk("../bad") {
		t.Fatalf("expected HasChunk false for invalid hash")
	}
	if count, err := mem.CountLiveChunkBlobs(); err != nil || count != 1 {
		t.Fatalf("expected 1 chunk blob, got (%d, %v)", count, err)
	}
	// decompressPayloadWithLimit exceeded check.
	compressed, err := compressPayload([]byte("0123456789abcdef"))
	if err != nil {
		t.Fatalf("compressPayload: %v", err)
	}
	if _, err := decompressPayloadWithLimit(compressed, 4); err == nil {
		t.Fatalf("expected decompressed size limit error")
	}
}

func newTestIDIndex(kind, filePath string) *IDIndex {
	return &IDIndex{
		Version:  "1.0",
		Kind:     kind,
		FilePath: filePath,
		Mappings: make(map[string]string),
	}
}

func TestFileCAS_IndexTypesAndRefreshBoundaries(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// Zero-value IDIndex Len, ListIDs, SnapshotBucketKeys, SnapshotErasePending.
	var emptyIdx IDIndex
	if emptyIdx.Len() != 0 || len(emptyIdx.ListIDs()) != 0 || emptyIdx.SnapshotBucketKeys() != nil || emptyIdx.SnapshotErasePending() != nil {
		t.Fatalf("unexpected non-empty values on zero IDIndex")
	}
	emptyIdx.SetErasePending("OBJ-E", "")
	if len(emptyIdx.SnapshotErasePending()) != 1 {
		t.Fatalf("expected 1 erase pending entry")
	}
	emptyIdx.ClearErasePending("OBJ-E")

	// SetIndexMappingInMemory initializes BucketKeys, OldestIDs(0) & invalid timestamps.
	idx := newTestIDIndex("goal", filepath.Join(tmpDir, ".index.json"))
	cas := &ContentAddressableStorage{kindDir: tmpDir, kind: "goal", index: idx}
	cas.SetIndexMappingInMemory("OBJ-1", "h1", "2026-12")
	idx.CreatedAt = map[string]string{"OBJ-1": "not-rfc3339", "OBJ-2": "2026-12-01T00:00:00Z"}
	if got := idx.OldestIDs(0); got != nil {
		t.Fatalf("expected nil OldestIDs(0), got %v", got)
	}
	if oldest := idx.OldestIDs(5); len(oldest) != 1 {
		t.Fatalf("expected 1 valid oldest ID, got %v", oldest)
	}

	// RefreshIfChanged: nil, synthetic index, skip-wait active, and missing disk reset.
	if (*IDIndex)(nil).RefreshIfChanged() {
		t.Fatalf("expected nil IDIndex RefreshIfChanged false")
	}
	if idx.RefreshIfChanged() {
		t.Fatalf("expected synthetic RefreshIfChanged false on initial miss")
	}
	SetSkipIndexUpdateWait(true)
	if idx.RefreshIfChanged() {
		t.Fatalf("expected RefreshIfChanged false when skip-wait is active")
	}
	SetSkipIndexUpdateWait(false)

	statInfo, statErr := fileutil.Stat(tmpDir)
	if statErr != nil {
		t.Fatalf("Stat: %v", statErr)
	}
	idx.lastLoadedInfo = statInfo // fake non-nil prior info
	idx.resetMissingDiskIndexLocked()
	if len(idx.Mappings) != 0 {
		t.Fatalf("expected resetMissingDiskIndexLocked to clear mappings")
	}
}

func TestFileCAS_IndexMergeSaveReloadAndSyncErrors(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()
	idx := newTestIDIndex("goal", filepath.Join(tmpDir, ".goal.idx"))

	if err := idx.SetMappings(nil, nil); err != nil {
		t.Fatalf("SetMappings empty: %v", err)
	}
	m := map[string]string{"G-1": strings.Repeat("a", 64)}
	bk := map[string]string{"G-1": "2026-12"}
	ca := map[string]string{"G-1": "2026-12-01T00:00:00Z"}
	if err := idx.SetMappings(m, bk, ca); err != nil {
		t.Fatalf("SetMappings first: %v", err)
	}
	// Second identical SetMappings triggers unchanged fast-path after reload.
	if err := idx.SetMappings(m, bk, ca); err != nil {
		t.Fatalf("SetMappings unchanged: %v", err)
	}
	// SnapshotMappings on fresh index loads from disk.
	fresh := newTestIDIndex("goal", idx.FilePath)
	if snap := fresh.SnapshotMappings(); len(snap) != 1 {
		t.Fatalf("expected 1 snapshot mapping from disk, got %d", len(snap))
	}
	if err := idx.RemoveMapping("G-1"); err != nil {
		t.Fatalf("RemoveMapping: %v", err)
	}

	// reloadAndSnapshotDiskLocked when FilePath is a directory or corrupt JSON.
	dirIdx := newTestIDIndex("goal", tmpDir)
	if ok, dm, db, dc := dirIdx.reloadAndSnapshotDiskLocked(noopStorageMetrics{}); ok || dm != nil || db != nil || dc != nil {
		t.Fatalf("expected false when FilePath is directory")
	}
	corruptPath := filepath.Join(tmpDir, "corrupt.idx")
	casMustWriteFile(t, corruptPath, []byte("{bad json"))
	if ok, cm, cb, cc := newTestIDIndex("goal", corruptPath).reloadAndSnapshotDiskLocked(noopStorageMetrics{}); ok || cm != nil || cb != nil || cc != nil {
		t.Fatalf("expected false on corrupt JSON")
	}

	// overlayPendingVisibilityLocked with nil pending cache and with bucketKey when BucketKeys==nil.
	idx.BucketKeys = nil
	GetCASPendingVisibilityCache = func(string) PendingVisibilityCache {
		return &stubPendingCache{entries: map[string]PendingVisibilityEntry{
			"P-1": {ObjectID: "P-1", Kind: "goal", Hash: "h1", BucketKey: "2026-12"},
		}}
	}
	idx.overlayPendingVisibilityLocked()
	GetCASPendingVisibilityCache = func(string) PendingVisibilityCache { return nil }
	idx.overlayPendingVisibilityLocked()
}

func TestFileCAS_ReadOnlyAndNilIndexErrorPaths(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// CasHashYAMLExists & listLiveCASBlobsForObjectID on missing dir.
	if CasHashYAMLExists(filepath.Join(tmpDir, "missing"), "abc") {
		t.Fatalf("expected false for missing dir")
	}
	if got := listLiveCASBlobsForObjectID("OBJ-1", filepath.Join(tmpDir, "missing")); got != nil {
		t.Fatalf("expected nil for missing dir, got %v", got)
	}

	// EnsureIndexPopulated when disk index exists vs missing kindDir.
	popDir := filepath.Join(tmpDir, "pop")
	casMustMkdir(t, popDir)
	popCAS := NewContentAddressableStorage(popDir, "goal", &stubIndexQueue{})
	if err := popCAS.index.SetMappings(map[string]string{"G-DISK": "h"}, nil); err != nil {
		t.Fatalf("SetMappings: %v", err)
	}
	popCAS2 := NewContentAddressableStorage(popDir, "goal", &stubIndexQueue{})
	if err := popCAS2.EnsureIndexPopulated(); err != nil {
		t.Fatalf("EnsureIndexPopulated from disk: %v", err)
	}
	if err := popCAS2.EnsureIndexPopulated(); err != nil {
		t.Fatalf("EnsureIndexPopulated second call: %v", err)
	}
	missingCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "no-dir"), "goal", &stubIndexQueue{})
	if err := missingCAS.populateIndexFromDirScan(); err != nil {
		t.Fatalf("populateIndexFromDirScan missing dir: %v", err)
	}

	// Read-only directory triggers WriteFileWithSync / CreateTemp failures cleanly.
	roDir := filepath.Join(tmpDir, "ro")
	casMustMkdir(t, roDir)
	roCAS := NewContentAddressableStorage(roDir, "goal", &stubIndexQueue{})
	casMustChmodReadOnly(t, roDir)
	if err := roCAS.Create("G-RO", []byte("id: G-RO\n")); err == nil {
		t.Fatalf("expected Create error in read-only dir")
	}
	if err := roCAS.updateNewObjectLocked("G-RO", []byte("id: G-RO\n"), ""); err == nil {
		t.Fatalf("expected updateNewObjectLocked WriteFileWithSync error")
	}
	if err := roCAS.updateExistingObjectLocked("G-RO", []byte("id: G-RO\n"), "old", ""); err == nil {
		t.Fatalf("expected updateExistingObjectLocked WriteFileWithSync error")
	}
	if err := roCAS.ensureDurableHashFileOnDisk(filepath.Join(roDir, "missing.yaml"), []byte("x")); err == nil {
		t.Fatalf("expected ensureDurableHashFileOnDisk error in read-only dir")
	}
	if err := roCAS.index.saveMappingsNoLock(map[string]string{"G": "h"}, nil, nil); err == nil {
		t.Fatalf("expected saveMappingsNoLock CreateTemp error in read-only dir")
	}
	if err := SyncKindIndex(roDir, "goal", ""); err != nil {
		t.Fatalf("SyncKindIndex empty id: %v", err)
	}
}

func TestFileCAS_NilIndexWaitersOneBlobAndSweepErrors(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// nil index timeout branches and nil writeQueue / done channel branches.
	casIndexUpdateWaitTimeout = 5 * time.Millisecond
	nilIdxCAS := &ContentAddressableStorage{kindDir: tmpDir, kind: "goal"}
	hangCh := make(chan error)
	if err := nilIdxCAS.waitForCreateIndexWrite(hangCh, "G-1", "h", "", ""); err == nil {
		t.Fatalf("expected waitForCreateIndexWrite error when cas.index is nil")
	}
	if _, err := nilIdxCAS.enqueueNewObjectIndexUpdate(nil, "G-1", "h", ""); err == nil {
		t.Fatalf("expected enqueueNewObjectIndexUpdate nil queue error")
	}
	if err := nilIdxCAS.waitForExistingObjectIndexUpdate(nil, "G-1", "h", "", func() {}); err != nil {
		t.Fatalf("expected waitForExistingObjectIndexUpdate(nil) nil, got %v", err)
	}
	if err := nilIdxCAS.waitForExistingObjectIndexUpdate(hangCh, "G-1", "h", "", func() {}); err == nil {
		t.Fatalf("expected waitForExistingObjectIndexUpdate error when cas.index is nil")
	}
	nilIdxCAS.cleanupSupersededHashFile("same", "same", "a", "b")

	// Bulk skip wait post-sync failure when postSyncCB returns error.
	bulkCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "postsync"), "goal", &stubIndexQueue{})
	bulkCAS.SetPostSyncCallback(func(string, string, string, string) error {
		return errors.New("post sync fail")
	})
	rel := AcquireSkipIndexUpdateWait()
	if err := bulkCAS.Create("G-PS", []byte("id: G-PS\n")); err == nil {
		rel()
		t.Fatalf("expected Create post-sync error under skip-wait")
	}
	rel()

	// WithSweepLock failure when kindDir is a regular file.
	fileDir := filepath.Join(tmpDir, "file-kind-dir")
	casMustWriteFile(t, fileDir, []byte("x"))
	if err := NewContentAddressableStorage(fileDir, "goal", &stubIndexQueue{}).WithSweepLock(func() error { return nil }); err == nil {
		t.Fatalf("expected WithSweepLock error when kindDir is a file")
	}

	// DiscoverCASFilePathByScanning invalid args & blocked dir, plus RemoveOrphanCASHashFileSync non-empty dir error.
	if _, _, err := DiscoverCASFilePathByScanning("", ""); err == nil {
		t.Fatalf("expected DiscoverCASFilePathByScanning error on empty args")
	}
	if _, _, err := DiscoverCASFilePathByScanning("G-1", fileDir); err == nil {
		t.Fatalf("expected DiscoverCASFilePathByScanning error on file dir")
	}
	nonEmpty := filepath.Join(tmpDir, "non-empty-orphan")
	casMustMkdir(t, nonEmpty)
	casMustWriteFile(t, filepath.Join(nonEmpty, "keep.txt"), []byte("x"))
	if err := RemoveOrphanCASHashFileSync(nonEmpty); err == nil {
		t.Fatalf("expected RemoveOrphanCASHashFileSync error on non-empty dir")
	}
}

func TestFileCAS_OneBlobSubdirFallbackStreamErrorsAndPublishSync(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// ensureExactlyOneLiveCASBlob finds keeper in subdir by filename when YAML ID differs.
	sub := filepath.Join(tmpDir, "oneblob", "2026-12")
	casMustMkdir(t, sub)
	blobData := []byte("id: OTHER-ID\n")
	keeperHash := CalculateSHA256Hash(blobData)
	casMustWriteFile(t, filepath.Join(sub, keeperHash+".yaml"), blobData)
	if err := ensureExactlyOneLiveCASBlob("G-ALIAS", keeperHash, filepath.Join(tmpDir, "oneblob")); err != nil {
		t.Fatalf("expected ensureExactlyOneLiveCASBlob filename fallback in subdir to succeed: %v", err)
	}

	// Zero-value BlobCache Put & StreamSegmentCASMembrane error paths.
	zeroCache := &BlobCache{max: 2}
	zeroCache.Put("k", []byte("v"))
	if _, err := decompressPayloadWithLimit([]byte("not-zlib"), 16); err == nil {
		t.Fatalf("expected invalid zlib error")
	}
	memDir := filepath.Join(tmpDir, "mem-err")
	casMustMkdir(t, memDir)
	mem := NewStreamSegmentCASMembrane(memDir)
	if c, err := mem.CountLiveChunkBlobs(); err != nil || c != 0 {
		t.Fatalf("expected 0 chunk blobs before writes, got (%d, %v)", c, err)
	}
	casMustWriteFile(t, mem.mappingPath, []byte("{corrupt"))
	if err := mem.loadMappings(); err == nil {
		t.Fatalf("expected loadMappings error on corrupt JSON")
	}
	blockerFile := filepath.Join(tmpDir, "mem-blocker")
	casMustWriteFile(t, blockerFile, []byte("x"))
	if err := NewStreamSegmentCASMembrane(blockerFile).persistMappingsLocked(); err == nil {
		t.Fatalf("expected persistMappingsLocked error when kindDir is a file")
	}

	// Cross-platform CasPublishSync* edges (strict, coalesced dedup, removed file, shutdown, nil ctx drain).
	p := filepath.Join(tmpDir, "sync.yaml")
	casMustWriteFile(t, p, []byte("id: S\n"))
	f, err := fileutil.Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	SetDarwinStrictSync(true)
	if err := CasPublishSyncFileCoalesced(f); err != nil {
		t.Fatalf("CasPublishSyncFileCoalesced strict: %v", err)
	}
	SetDarwinStrictSync(false)
	if err := CasPublishSyncFileCoalesced(f); err != nil {
		t.Fatalf("CasPublishSyncFileCoalesced #1: %v", err)
	}
	if err := CasPublishSyncFileCoalesced(f); err != nil {
		t.Fatalf("CasPublishSyncFileCoalesced #2 (dedup): %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := DrainDarwinSyncQueueContext(nil); err != nil { //nolint:staticcheck // intentionally testing nil ctx fallback
		t.Fatalf("DrainDarwinSyncQueueContext(nil): %v", err)
	}
	if err := InitiateDarwinSyncShutdown(); err != nil {
		t.Fatalf("InitiateDarwinSyncShutdown: %v", err)
	}
	t.Cleanup(ResetDarwinSyncShutdownForTesting)
	if err := CasPublishSyncDir(tmpDir); err != nil {
		t.Fatalf("CasPublishSyncDir during shutdown: %v", err)
	}

	// Deleted file path errors in CasPublishSyncFile and CasPublishSyncFileCoalesced.
	ResetDarwinSyncShutdownForTesting()
	gonePath := filepath.Join(tmpDir, "gone.yaml")
	casMustWriteFile(t, gonePath, []byte("id: GONE\n"))
	goneF, err := fileutil.Open(gonePath)
	if err != nil {
		t.Fatalf("Open gone: %v", err)
	}
	if rmErr := fileutil.RemoveFile(gonePath); rmErr != nil {
		t.Fatalf("RemoveFile gone: %v", rmErr)
	}
	if serr := CasPublishSyncFile(goneF); serr != nil {
		t.Logf("CasPublishSyncFile on unlinked file: %v", serr)
	}
	if serr := CasPublishSyncFileCoalesced(goneF); serr != nil {
		t.Logf("CasPublishSyncFileCoalesced on unlinked file: %v", serr)
	}
	if cerr := goneF.Close(); cerr != nil {
		t.Errorf("close goneF: %v", cerr)
	}
}

func TestFileCAS_WriteFileLinkRaceAndHooks(t *testing.T) {
	saveCASGlobals(t)
	prevFile, prevDir := CasPublishSyncFile, CasPublishSyncDir
	t.Cleanup(func() {
		CasPublishSyncFile = prevFile
		CasPublishSyncDir = prevDir
	})

	tmpDir := t.TempDir()
	cas := NewContentAddressableStorage(tmpDir, "goal", &stubIndexQueue{})
	payload := []byte("id: RACE-1\n")

	// Link race where peer creates matching file before Link runs.
	racePath1 := filepath.Join(tmpDir, "race1.yaml")
	CasPublishSyncFile = func(*fileutil.File) error {
		return fileutil.WriteFile(racePath1, payload, fileutil.StandardFilePerm)
	}
	if err := cas.WriteFileWithSync(racePath1, payload); err != nil {
		t.Fatalf("WriteFileWithSync link race match: %v", err)
	}

	// Link race where peer creates mismatched file before Link runs.
	racePath2 := filepath.Join(tmpDir, "race2.yaml")
	CasPublishSyncFile = func(*fileutil.File) error {
		return fileutil.WriteFile(racePath2, []byte("id: OTHER\n"), fileutil.StandardFilePerm)
	}
	if err := cas.WriteFileWithSync(racePath2, payload); err == nil {
		t.Fatalf("expected link race hash mismatch error")
	}

	// Hook errors from CasPublishSyncFile and CasPublishSyncDir.
	CasPublishSyncFile = func(*fileutil.File) error { return errors.New("sync file boom") }
	if err := cas.WriteFileWithSync(filepath.Join(tmpDir, "f-err.yaml"), payload); err == nil {
		t.Fatalf("expected CasPublishSyncFile error")
	}
	CasPublishSyncFile = prevFile
	CasPublishSyncDir = func(string) error { return errors.New("sync dir boom") }
	if err := cas.WriteFileWithSync(filepath.Join(tmpDir, "d-err.yaml"), payload); err == nil {
		t.Fatalf("expected CasPublishSyncDir error")
	}
}

func TestFileCAS_CrudScanReadRetryAndTempCleanup(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()
	cas := NewContentAddressableStorage(tmpDir, "goal", &stubIndexQueue{})

	// Read retry loop on IsNotExist when index points to missing hash blob.
	cas.SetIndexMappingInMemory("GOAL-RETRY", strings.Repeat("d", 64))
	if _, err := cas.Read("GOAL-RETRY"); err == nil {
		t.Fatalf("expected Read error for missing blob after retries")
	}
	if _, err := cas.GetFilePathForID(""); err == nil {
		t.Fatalf("expected GetFilePathForID error on empty ID")
	}
	cas.writeQueue = &stubIndexQueue{removeErr: errors.New("drop err")}
	cas.dropGhostIndexMapping("GOAL-DROP")
	cas.writeQueue = nil

	// removeHashFileByScan in base dir and on missing dir.
	baseHash := strings.Repeat("e", 64)
	casMustWriteFile(t, filepath.Join(tmpDir, baseHash+".yaml"), []byte("id: X\n"))
	cas.removeHashFileByScan(baseHash)
	NewContentAddressableStorage(filepath.Join(tmpDir, "absent"), "goal", &stubIndexQueue{}).removeHashFileByScan(baseHash)

	// scanForObjectID and DiscoverCASFilePathsByScanning with empty-ID and duplicate-ID blobs.
	noIDHash := CalculateSHA256Hash([]byte("title: no-id\n"))
	dup1 := CalculateSHA256Hash([]byte("id: GOAL-DUP\nv: 1\n"))
	dup2 := CalculateSHA256Hash([]byte("id: GOAL-DUP\nv: 2\n"))
	casMustWriteFile(t, filepath.Join(tmpDir, noIDHash+".yaml"), []byte("title: no-id\n"))
	casMustWriteFile(t, filepath.Join(tmpDir, dup1+".yaml"), []byte("id: GOAL-DUP\nv: 1\n"))
	casMustWriteFile(t, filepath.Join(tmpDir, dup2+".yaml"), []byte("id: GOAL-DUP\nv: 2\n"))
	if _, err := cas.scanForObjectID("GOAL-NEVER"); err == nil {
		t.Fatalf("expected scanForObjectID miss")
	}
	if _, err := NewContentAddressableStorage(filepath.Join(tmpDir, "absent"), "goal", &stubIndexQueue{}).scanForObjectID("X"); err == nil {
		t.Fatalf("expected scanForObjectID miss on absent dir")
	}
	found, err := DiscoverCASFilePathsByScanning([]string{"GOAL-DUP", "GOAL-NOT-THERE"}, tmpDir)
	if err != nil || len(found) != 1 {
		t.Fatalf("expected 1 discovered path for duplicate blobs, got (%v, %v)", found, err)
	}

	// cleanupStaleCASIndexTempFiles removes stale .tmp- file, and RemoveOrphanCASHashFileSync logs non-empty .tmp dir.
	staleTmp := filepath.Join(tmpDir, ".goal.idx.tmp-stale")
	casMustWriteFile(t, staleTmp, []byte("old"))
	if cerr := fileutil.Chtimes(staleTmp, time.Now().Add(-5*time.Minute), time.Now().Add(-5*time.Minute)); cerr != nil {
		t.Fatalf("Chtimes: %v", cerr)
	}
	cleanupStaleCASIndexTempFiles(tmpDir, ".goal.idx", "")

	orphanBase := filepath.Join(tmpDir, "missing-orphan.yaml")
	casMustMkdir(t, orphanBase+".tmp")
	casMustWriteFile(t, filepath.Join(orphanBase+".tmp", "child"), []byte("x"))
	if rerr := RemoveOrphanCASHashFileSync(orphanBase); rerr != nil {
		t.Fatalf("expected RemoveOrphanCASHashFileSync missing base to return nil: %v", rerr)
	}
}

func TestFileCAS_IndexPopUpdateAndDeleteErrorPaths(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// (*IDIndex)(nil).Len(), SetIndexMappingInMemory when Mappings==nil, EnsureIndexPopulated from disk.
	if (*IDIndex)(nil).Len() != 0 {
		t.Fatalf("expected nil IDIndex Len 0")
	}
	nilMapIdx := &IDIndex{Version: "1.0", Kind: "goal", FilePath: filepath.Join(tmpDir, "disk.idx")}
	if err := nilMapIdx.SaveMappingsLocked(map[string]string{"G-D": "h"}, nil, nil); err != nil {
		t.Fatalf("SaveMappingsLocked: %v", err)
	}
	popCAS := &ContentAddressableStorage{kindDir: tmpDir, kind: "goal", index: &IDIndex{Version: "1.0", Kind: "goal", FilePath: nilMapIdx.FilePath}}
	if err := popCAS.EnsureIndexPopulated(); err != nil || popCAS.index.Len() != 1 {
		t.Fatalf("expected EnsureIndexPopulated from disk, len=%d err=%v", popCAS.index.Len(), err)
	}
	popCAS.SetIndexMappingInMemory("G-MEM", "h2")
	if err := (*ContentAddressableStorage)(nil).populateIndexFromDirScan(); err != nil {
		t.Fatalf("expected nil CAS populateIndexFromDirScan nil: %v", err)
	}

	// updateNewObjectLocked & waitForExistingObjectIndexUpdate when index.FilePath is a directory.
	casIndexUpdateWaitTimeout = 5 * time.Millisecond
	badIdxCAS := &ContentAddressableStorage{
		kindDir:    tmpDir,
		kind:       "goal",
		index:      newTestIDIndex("goal", tmpDir),
		writeQueue: &stubIndexQueue{hang: true},
	}
	if err := badIdxCAS.updateNewObjectLocked("G-BAD", []byte("id: G-BAD\n"), ""); err == nil {
		t.Fatalf("expected updateNewObjectLocked SetMapping error")
	}
	if err := badIdxCAS.waitForExistingObjectIndexUpdate(make(chan error), "G-BAD", "h", "", func() {}); err == nil {
		t.Fatalf("expected waitForExistingObjectIndexUpdate SetMapping error")
	}

	// Delete error when hashFile is a non-empty directory, and BatchDelete when kindDir is a file.
	dirHash := strings.Repeat("f", 64)
	casMustMkdir(t, filepath.Join(tmpDir, dirHash+".yaml"))
	casMustWriteFile(t, filepath.Join(tmpDir, dirHash+".yaml", "hold"), []byte("1"))
	delCAS := NewContentAddressableStorage(tmpDir, "goal", &stubIndexQueue{})
	delCAS.SetIndexMappingInMemory("G-DIRDEL", dirHash)
	if err := delCAS.Delete("G-DIRDEL"); err == nil {
		t.Fatalf("expected Delete error when hashFile is a non-empty directory")
	}
	fileKind := filepath.Join(tmpDir, "file-kind")
	casMustWriteFile(t, fileKind, []byte("x"))
	if err := NewContentAddressableStorage(fileKind, "goal", &stubIndexQueue{}).BatchDelete([]string{"G-MISS"}); err == nil {
		t.Fatalf("expected BatchDelete scan error when kindDir is a file")
	}

	// Read-only createLocked, UpdateWithIDChange, same-hash updateExistingObjectLocked, and one-blob cleanup error.
	roDir := filepath.Join(tmpDir, "ro-ops")
	casMustMkdir(t, roDir)
	roBlob1 := []byte("id: G-RO-BLOB\nv: 1\n")
	roBlob2 := []byte("id: G-RO-BLOB\nv: 2\n")
	h1, h2 := CalculateSHA256Hash(roBlob1), CalculateSHA256Hash(roBlob2)
	casMustWriteFile(t, filepath.Join(roDir, h1+".yaml"), roBlob1)
	casMustWriteFile(t, filepath.Join(roDir, h2+".yaml"), roBlob2)
	roCAS := NewContentAddressableStorage(roDir, "goal", &stubIndexQueue{})
	roCAS.SetIndexMappingInMemory("G-RO-ID", "missing")
	casMustChmodReadOnly(t, roDir)
	if err := roCAS.createLocked("G-C", []byte("id: G-C\nnew: true\n"), roDir, ""); err == nil {
		t.Fatalf("expected createLocked error in read-only dir")
	}
	if err := roCAS.updateExistingObjectLocked("G-S", []byte("id: G-S\nmissing: true\n"), "missing-hash", ""); err == nil {
		t.Fatalf("expected same-hash updateExistingObjectLocked error")
	}
	if err := roCAS.UpdateWithIDChange("G-RO-ID", "G-RO-ID-2", []byte("id: G-RO-ID-2\nnew: true\n")); err == nil {
		t.Fatalf("expected UpdateWithIDChange error in read-only dir")
	}
	if err := ensureExactlyOneLiveCASBlob("G-RO-BLOB", h1, roDir); err == nil {
		t.Fatalf("expected ensureExactlyOneLiveCASBlob cleanup error in read-only dir")
	}
}

func TestFileCAS_ResidualBoundaryCoverageWave(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()

	// 1) SetIndexMappingInMemory when Mappings==nil, resetMissingDiskIndexLocked when Mappings==nil, saveMappingsNoLock empty skip.
	var nilIdx IDIndex
	(&ContentAddressableStorage{index: &nilIdx}).SetIndexMappingInMemory("X", "h")
	(&IDIndex{}).resetMissingDiskIndexLocked()
	if err := (&IDIndex{Kind: "goal", FilePath: filepath.Join(tmpDir, "skip.idx")}).saveMappingsNoLock(nil, nil, nil); err != nil {
		t.Fatalf("saveMappingsNoLock empty skip: %v", err)
	}

	// 2) mergeExplicitMappingsLocked preservedCreatedAt + SyncKindIndex save failure on read-only dir.
	idx := newTestIDIndex("goal", filepath.Join(tmpDir, "ca.idx"))
	if err := idx.SetMappings(map[string]string{"G-1": "h1"}, nil, map[string]string{"G-1": "2026-12-01T00:00:00Z"}); err != nil {
		t.Fatalf("SetMappings 1: %v", err)
	}
	if err := idx.SetMappings(map[string]string{"G-2": "h2"}, nil, map[string]string{"G-2": "2026-12-02T00:00:00Z"}); err != nil {
		t.Fatalf("SetMappings 2: %v", err)
	}
	roSyncDir := filepath.Join(tmpDir, "ro-sync")
	casMustMkdir(t, roSyncDir)
	syncData := []byte("id: G-SYNC-RO\n")
	casMustWriteFile(t, filepath.Join(roSyncDir, CalculateSHA256Hash(syncData)+".yaml"), syncData)
	casMustChmodReadOnly(t, roSyncDir)
	if err := SyncKindIndex(roSyncDir, "goal", "G-SYNC-RO"); err == nil {
		t.Fatalf("expected SyncKindIndex Save error in read-only dir")
	}

	// 3) peek empty id:, populateIndexFromDirScan skipping empty-id & nested unreadable subdirs, listLiveCASBlobs nested dir.
	scanDir := filepath.Join(tmpDir, "scan-mix")
	casMustMkdir(t, filepath.Join(scanDir, "2026-12", "nested"))
	emptyIDData := []byte("id:   \ntitle: blank\n")
	casMustWriteFile(t, filepath.Join(scanDir, "2026-12", CalculateSHA256Hash(emptyIDData)+".yaml"), emptyIDData)
	casMustWriteFile(t, filepath.Join(scanDir, "2026-12", "ignore.txt"), []byte("x"))
	if blobs := listLiveCASBlobsForObjectID("X", scanDir); len(blobs) != 0 {
		t.Fatalf("expected 0 blobs, got %v", blobs)
	}
	scanCAS := NewContentAddressableStorage(scanDir, "goal", &stubIndexQueue{})
	if err := scanCAS.populateIndexFromDirScan(); err != nil {
		t.Fatalf("populateIndexFromDirScan: %v", err)
	}
}

func TestFileCAS_UpdateAndWriteErrorResidualWave(t *testing.T) {
	saveCASGlobals(t)
	tmpDir := t.TempDir()
	prevFile := CasPublishSyncFile
	t.Cleanup(func() { CasPublishSyncFile = prevFile })

	// updateNewObjectLocked with nil writeQueue & bad index.FilePath (dir), and createLocked EnsureCASIndexMatchesContentHash failure.
	casIndexUpdateWaitTimeout = 5 * time.Millisecond
	dirIdxCAS := &ContentAddressableStorage{
		kindDir:    tmpDir,
		kind:       "goal",
		index:      newTestIDIndex("goal", tmpDir),
		writeQueue: &stubIndexQueue{enqErr: errors.New("q down")},
	}
	if err := dirIdxCAS.createLocked("G-IDX-ERR", []byte("id: G-IDX-ERR\n"), tmpDir, ""); err == nil {
		t.Fatalf("expected createLocked EnsureCASIndexMatchesContentHash error")
	}
	if err := dirIdxCAS.updateNewObjectLocked("G-NEW-ERR", []byte("id: G-NEW-ERR\n"), ""); err != nil {
		t.Fatalf("expected updateNewObjectLocked fallback commit to succeed, got %v", err)
	}
	if err := dirIdxCAS.EnsureCASIndexMatchesContentHash("G-DRIFT", []byte("id: G-DRIFT\n"), "2026-12"); err == nil {
		t.Fatalf("expected EnsureCASIndexMatchesContentHash SetMapping error")
	}
	if err := (&ContentAddressableStorage{kindDir: tmpDir, kind: "goal", writeQueue: &stubIndexQueue{hang: true}}).updateNewObjectLocked("G-NIL", []byte("id: G-NIL\n"), ""); err == nil {
		t.Fatalf("expected updateNewObjectLocked nil index error")
	}
	(*ContentAddressableStorage)(nil).SetIndexMappingInMemory("X", "h")
	(*ContentAddressableStorage)(nil).removeIndexMappingInMemory("X")
	(&ContentAddressableStorage{kindDir: tmpDir}).removeIndexMappingInMemory("X")

	// UpdateWithIDChange index errors + non-empty oldHashFile removal error, cleanupSupersededHashFile error, BatchDelete non-empty dir.
	nonEmptyOld := filepath.Join(tmpDir, strings.Repeat("a", 64)+".yaml")
	casMustMkdir(t, nonEmptyOld)
	casMustWriteFile(t, filepath.Join(nonEmptyOld, "hold"), []byte("1"))
	dirIdxCAS.cleanupSupersededHashFile("old", "new", nonEmptyOld, "newp")
	dirIdxCAS.SetIndexMappingInMemory("G-OLD-ID", strings.Repeat("a", 64))
	if err := dirIdxCAS.UpdateWithIDChange("G-OLD-ID", "G-NEW-ID", []byte("id: G-NEW-ID\n")); err != nil {
		t.Fatalf("expected UpdateWithIDChange to log index/cleanup errors and finish: %v", err)
	}

	// BatchDelete with non-empty hash directory exercises RemoveFile error + Stat fallback.
	bulkDelDir := filepath.Join(tmpDir, "bdel")
	casMustMkdir(t, bulkDelDir)
	bdHash := strings.Repeat("b", 64)
	casMustMkdir(t, filepath.Join(bulkDelDir, bdHash+".yaml"))
	casMustWriteFile(t, filepath.Join(bulkDelDir, bdHash+".yaml", "hold"), []byte("1"))
	bulkDelCAS := NewContentAddressableStorage(bulkDelDir, "goal", &stubIndexQueue{})
	bulkDelCAS.SetIndexMappingInMemory("G-BD-DIR", bdHash)
	if err := bulkDelCAS.BatchDelete([]string{"G-BD-DIR"}); err != nil {
		t.Fatalf("BatchDelete non-empty dir best-effort cleanup: %v", err)
	}

	// WriteFileWithSync Link non-EEXIST error when dir becomes read-only before Link; StreamSegment chunksDir read-only WriteSecureFile error.
	linkDir := filepath.Join(tmpDir, "link-err")
	casMustMkdir(t, linkDir)
	CasPublishSyncFile = func(*fileutil.File) error {
		return fileutil.Chmod(linkDir, 0o500)
	}
	t.Cleanup(func() {
		if cerr := fileutil.Chmod(linkDir, 0o700); cerr != nil && !fileutil.IsNotExist(cerr) {
			t.Errorf("restore chmod: %v", cerr)
		}
	})
	if err := NewContentAddressableStorage(linkDir, "goal", &stubIndexQueue{}).WriteFileWithSync(filepath.Join(linkDir, "x.yaml"), []byte("id: X\n")); err == nil {
		t.Fatalf("expected WriteFileWithSync Link permission error")
	}

	memDir := filepath.Join(tmpDir, "mem-ro")
	mem := NewStreamSegmentCASMembrane(memDir)
	casMustMkdir(t, mem.chunksDir)
	casMustChmodReadOnly(t, mem.chunksDir)
	if _, err := mem.PutStreamSegment("SEG-RO", []byte("cannot write chunk")); err == nil {
		t.Fatalf("expected PutStreamSegment WriteSecureFile error in read-only chunksDir")
	}
}

func TestFileCAS_PostCleanupAndHeapResidual(t *testing.T) {
	saveCASGlobals(t)
	prevDir := CasPublishSyncDir
	t.Cleanup(func() { CasPublishSyncDir = prevDir })
	tmpDir := t.TempDir()

	// OldestIDs with 6 entries and limit 2 exercises minHeap.down right-child swap.
	heapIdx := newTestIDIndex("goal", filepath.Join(tmpDir, "heap.idx"))
	heapIdx.CreatedAt = map[string]string{
		"G-1": "2026-12-06T00:00:00Z",
		"G-2": "2026-12-05T00:00:00Z",
		"G-3": "2026-12-04T00:00:00Z",
		"G-4": "2026-12-03T00:00:00Z",
		"G-5": "2026-12-02T00:00:00Z",
		"G-6": "2026-12-01T00:00:00Z",
	}
	if oldest := heapIdx.OldestIDs(2); len(oldest) != 2 {
		t.Fatalf("expected 2 oldest IDs, got %v", oldest)
	}

	// Simulate blob vanishing right after WriteFileWithSync via CasPublishSyncDir hook.
	vanishDir := filepath.Join(tmpDir, "vanish")
	casMustMkdir(t, vanishDir)
	vanishData := []byte("id: G-VAN\n")
	vanishFile := filepath.Join(vanishDir, CalculateSHA256Hash(vanishData)+".yaml")
	CasPublishSyncDir = func(string) error { return fileutil.RemoveFile(vanishFile) }
	vanishCAS := NewContentAddressableStorage(vanishDir, "goal", &stubIndexQueue{})
	rel := AcquireSkipIndexUpdateWait()
	if err := vanishCAS.Create("G-VAN", vanishData); err == nil {
		rel()
		t.Fatalf("expected Create stat failure when hash file vanishes under skip-wait")
	}
	rel()
	if err := vanishCAS.ensureDurableHashFileOnDisk(vanishFile, vanishData); err == nil {
		t.Fatalf("expected ensureDurableHashFileOnDisk stat failure after re-materialize vanishes")
	}
	CasPublishSyncDir = prevDir

	// Simulate newHashFile vanishing during cleanupSupersededHashFile in updateExistingObjectLocked.
	postCAS := NewContentAddressableStorage(filepath.Join(tmpDir, "post"), "goal", &stubIndexQueue{})
	if err := postCAS.Create("G-POST", []byte("id: G-POST\nv: 1\n")); err != nil {
		t.Fatalf("Create: %v", err)
	}
	v2 := []byte("id: G-POST\nv: 2\n")
	v2File := filepath.Join(postCAS.kindDir, CalculateSHA256Hash(v2)+".yaml")
	postCAS.SetOrphanCleanupCallback(func(string) error { return fileutil.RemoveFile(v2File) })
	if err := postCAS.Update("G-POST", v2); err == nil {
		t.Fatalf("expected Update post-cleanup verification failure when newHashFile vanishes")
	}
}

func TestFileCAS_FinalCoverageLift(t *testing.T) {
	saveCASGlobals(t)
	casIndexUpdateWaitTimeout = 5 * time.Millisecond
	tmpDir := t.TempDir()

	// Empty CreatedAt OldestIDs + waitForCreateIndexWrite timeout with createdAt and failing SetMapping.
	if got := (&IDIndex{}).OldestIDs(5); got != nil {
		t.Fatalf("expected nil OldestIDs on empty index, got %v", got)
	}
	dirIdx := newTestIDIndex("goal", tmpDir)
	dirIdxCAS := &ContentAddressableStorage{kindDir: tmpDir, kind: "goal", index: dirIdx, writeQueue: &stubIndexQueue{hang: true}}
	if err := dirIdxCAS.waitForCreateIndexWrite(make(chan error), "G-CR", "h", "", "2026-12-01T00:00:00Z"); err == nil {
		t.Fatalf("expected waitForCreateIndexWrite SetMapping error with createdAt")
	}

	// updateExistingObjectLocked: same-hash ensureDurableHashFileOnDisk error in read-only dir & post-cleanup index drift error.
	roDir := filepath.Join(tmpDir, "ro-same")
	casMustMkdir(t, roDir)
	sameData := []byte("id: G-SAME\n")
	roSameCAS := NewContentAddressableStorage(roDir, "goal", &stubIndexQueue{})
	casMustChmodReadOnly(t, roDir)
	if err := roSameCAS.updateExistingObjectLocked("G-SAME", sameData, CalculateSHA256Hash(sameData), ""); err == nil {
		t.Fatalf("expected same-hash ensureDurableHashFileOnDisk error")
	}

	driftDir := filepath.Join(tmpDir, "drift")
	casMustMkdir(t, driftDir)
	driftCAS := &ContentAddressableStorage{kindDir: driftDir, kind: "goal", index: newTestIDIndex("goal", driftDir), writeQueue: &stubIndexQueue{}}
	v1 := []byte("id: G-DR\nv: 1\n")
	v2 := []byte("id: G-DR\nv: 2\n")
	casMustWriteFile(t, filepath.Join(driftDir, CalculateSHA256Hash(v1)+".yaml"), v1)
	driftCAS.SetIndexMappingInMemory("G-DR", CalculateSHA256Hash(v1))
	driftCAS.SetOrphanCleanupCallback(func(string) error {
		driftCAS.removeIndexMappingInMemory("G-DR")
		return nil
	})
	if err := driftCAS.Update("G-DR", v2); err == nil {
		t.Fatalf("expected Update EnsureCASIndexMatchesContentHash failure after orphan callback cleared memory mapping")
	}
}

func TestFileCAS_FinalResidualErrors(t *testing.T) {
	saveCASGlobals(t)
	prevQueue := GlobalIndexWriteQueue
	t.Cleanup(func() { GlobalIndexWriteQueue = prevQueue })
	tmpDir := t.TempDir()

	// mergeExplicitMappingsLocked preservedCreatedAt + SyncKindIndex Save failure on pre-indexed read-only dir.
	caIdx := newTestIDIndex("goal", filepath.Join(tmpDir, "ca2.idx"))
	if err := caIdx.SetMappings(map[string]string{"G-1": "h1"}, nil, map[string]string{"G-1": "2026-12-01T00:00:00Z"}); err != nil {
		t.Fatalf("SetMappings: %v", err)
	}
	caIdx.CreatedAt["G-MEM"] = "2026-12-03T00:00:00Z"
	if err := caIdx.SetMappings(map[string]string{"G-2": "h2"}, nil, map[string]string{"G-2": "2026-12-02T00:00:00Z"}); err != nil {
		t.Fatalf("SetMappings preservedCreatedAt: %v", err)
	}

	syncDir := filepath.Join(tmpDir, "sync-ro")
	casMustMkdir(t, syncDir)
	sData := []byte("id: G-SR\n")
	sHash := CalculateSHA256Hash(sData)
	casMustWriteFile(t, filepath.Join(syncDir, sHash+".yaml"), sData)
	if err := NewContentAddressableStorage(syncDir, "goal", &stubIndexQueue{}).GetIndex().SetMappings(map[string]string{"G-SR": sHash}, nil); err != nil {
		t.Fatalf("SetMappings syncDir: %v", err)
	}
	casMustChmodReadOnly(t, syncDir)
	if err := SyncKindIndex(syncDir, "goal", "G-SR"); err == nil {
		t.Fatalf("expected SyncKindIndex Save error in read-only dir")
	}

	// WriteFileWithSync Link EEXIST against directory, nil GlobalIndexWriteQueue dropGhostIndexMapping, and 0000 subdir in listLiveCASBlobs.
	dirTarget := filepath.Join(tmpDir, "dir-target")
	casMustMkdir(t, dirTarget)
	if err := NewContentAddressableStorage(tmpDir, "goal", &stubIndexQueue{}).WriteFileWithSync(dirTarget, []byte("id: G-DIR\n")); err == nil {
		t.Fatalf("expected WriteFileWithSync error when target path is a directory")
	}
	GlobalIndexWriteQueue = nil
	(&ContentAddressableStorage{kindDir: tmpDir, kind: "goal", index: newTestIDIndex("goal", filepath.Join(tmpDir, "q"))}).dropGhostIndexMapping("G-NILQ")

	unreadableSub := filepath.Join(tmpDir, "blobs-unreadable", "2026-12")
	casMustMkdir(t, unreadableSub)
	if cerr := fileutil.Chmod(unreadableSub, 0o000); cerr != nil {
		t.Fatalf("Chmod 0000: %v", cerr)
	}
	t.Cleanup(func() {
		if cerr := fileutil.Chmod(unreadableSub, 0o700); cerr != nil && !fileutil.IsNotExist(cerr) {
			t.Errorf("restore chmod: %v", cerr)
		}
	})
	if got := listLiveCASBlobsForObjectID("X", filepath.Dir(unreadableSub)); len(got) != 0 {
		t.Fatalf("expected 0 blobs in unreadable subdir, got %v", got)
	}
}
