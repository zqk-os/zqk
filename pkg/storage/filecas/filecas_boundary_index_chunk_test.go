package filecas

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBoundary_IDIndexLoadRefreshSaveAndLockFailures(t *testing.T) {
	saveCASGlobals(t)
	dir := t.TempDir()

	// Stream kind empty save and missing-dir empty save are no-ops.
	streamIdx := &IDIndex{Version: "1.0", Kind: objects.KindAuditEvent, FilePath: filepath.Join(dir, "s.index"), Mappings: map[string]string{}}
	if err := streamIdx.Save(); err != nil {
		t.Fatalf("stream empty Save: %v", err)
	}
	if err := streamIdx.SaveMappingsLocked(map[string]string{}, nil, nil); err != nil {
		t.Fatalf("stream empty SaveMappingsLocked: %v", err)
	}
	missingDirIdx := &IDIndex{Version: "1.0", Kind: "goal", FilePath: filepath.Join(dir, "nope", "idx.json"), Mappings: map[string]string{}}
	if err := missingDirIdx.Save(); err != nil {
		t.Fatalf("missing dir empty Save: %v", err)
	}
	if err := missingDirIdx.SaveMappingsLocked(map[string]string{}, nil, nil); err != nil {
		t.Fatalf("missing dir empty SaveMappingsLocked: %v", err)
	}

	// LoadLocked: corrupt JSON and unreadable directory path fail closed.
	corruptPath := filepath.Join(dir, "corrupt.index")
	casMustWriteFile(t, corruptPath, []byte("{bad-json"))
	corruptIdx := &IDIndex{Kind: "goal", FilePath: corruptPath}
	if err := corruptIdx.LoadLocked(); err == nil {
		t.Fatal("expected LoadLocked error on corrupt JSON")
	}
	dirPath := filepath.Join(dir, "dir-as-index")
	casMustMkdir(t, dirPath)
	if err := (&IDIndex{Kind: "goal", FilePath: dirPath}).LoadLocked(); err == nil {
		t.Fatal("expected LoadLocked error when FilePath is directory")
	}

	// LoadLocked with null mappings, bucket_keys, created_at, erase_pending, and pending merge rules.
	pending := &stubPendingCache{entries: map[string]PendingVisibilityEntry{
		"OTHER-KIND": {ObjectID: "OTHER-KIND", Kind: "other", Hash: "h-other"},
		"EMPTY-HASH": {ObjectID: "EMPTY-HASH", Kind: "goal", Hash: ""},
		"G-DUR":      {ObjectID: "G-DUR", Kind: "goal", Hash: "stale-pending"},
		"G-SAME":     {ObjectID: "G-SAME", Kind: "goal", Hash: "same-hash"},
		"G-GAP":      {ObjectID: "G-GAP", Kind: "goal", Hash: "gap-hash", BucketKey: "2026-12"},
	}}
	GetCASPendingVisibilityCache = func(string) PendingVisibilityCache { return pending }
	idxPath := filepath.Join(dir, "rich.index")
	richJSON := `{"version":"1.0","kind":"goal","mappings":{"G-DUR":"durable-hash","G-SAME":"same-hash"},"bucket_keys":{"G-DUR":"2026-11"},"created_at":{"G-DUR":"2026-11-01T00:00:00Z"},"erase_pending":{"G-DUR":"EVT-1"}}`
	casMustWriteFile(t, idxPath, []byte(richJSON))
	richIdx := &IDIndex{Kind: "goal", FilePath: idxPath}
	if err := richIdx.LoadLocked(); err != nil {
		t.Fatalf("rich LoadLocked: %v", err)
	}
	if richIdx.Mappings["G-DUR"] != "durable-hash" || richIdx.Mappings["G-GAP"] != "gap-hash" || richIdx.BucketKeys["G-GAP"] != "2026-12" {
		t.Fatalf("unexpected pending merge result: mappings=%v buckets=%v", richIdx.Mappings, richIdx.BucketKeys)
	}
	// Null mappings JSON populates version/kind and initializes empty map.
	nullPath := filepath.Join(dir, "null.index")
	casMustWriteFile(t, nullPath, []byte(`{"version":"2.0","kind":"goal","mappings":null}`))
	nullIdx := &IDIndex{FilePath: nullPath}
	if err := nullIdx.LoadLocked(); err != nil {
		t.Fatalf("null LoadLocked: %v", err)
	}
	if nullIdx.Version != "2.0" || nullIdx.Kind != "goal" || nullIdx.Mappings == nil {
		t.Fatalf("unexpected nullIdx state: %+v", nullIdx)
	}
	// Removing index file after load clears mappings on subsequent LoadLocked.
	if err := fileutil.RemoveFile(idxPath); err != nil {
		t.Fatalf("remove rich index: %v", err)
	}
	if err := richIdx.LoadLocked(); err != nil {
		t.Fatalf("LoadLocked after delete: %v", err)
	}
	if len(richIdx.Mappings) != 0 {
		t.Fatalf("expected cleared mappings after index deletion, got %v", richIdx.Mappings)
	}
}

func TestBoundary_IDIndexSetMappingsNoOpErrorsAndHeap(t *testing.T) {
	saveCASGlobals(t)
	dir := t.TempDir()
	idxPath := filepath.Join(dir, "idx.json")
	idx := &IDIndex{
		Version:  "1.0",
		Kind:     "goal",
		FilePath: idxPath,
		Mappings: make(map[string]string),
	}

	confirmed := 0
	ConfirmPendingAfterDurableMapping = func(string, string, string) { confirmed++ }
	if err := idx.SetMappings(map[string]string{"G-1": "h1"}, map[string]string{"G-1": "2026-12"}, map[string]string{"G-1": "2026-12-01T00:00:00Z"}); err != nil {
		t.Fatalf("initial SetMappings: %v", err)
	}
	// Second identical SetMappings hits unchanged no-op path and still confirms pending.
	if err := idx.SetMappings(map[string]string{"G-1": "h1"}, map[string]string{"G-1": "2026-12"}, map[string]string{"G-1": "2026-12-01T00:00:00Z"}); err != nil {
		t.Fatalf("unchanged SetMappings: %v", err)
	}
	if confirmed != 2 {
		t.Fatalf("expected 2 pending confirmations, got %d", confirmed)
	}

	// Lock failure in SetMappings and RemoveMapping fails closed.
	NewAutoCleanupStrategy = func() LockStrategy { return failingCASLockStrategy{err: errors.New("lock-fail")} }
	if err := idx.SetMappings(map[string]string{"G-2": "h2"}, nil); err == nil {
		t.Fatal("expected SetMappings lock failure")
	}
	if err := idx.RemoveMapping("G-1"); err == nil {
		t.Fatal("expected RemoveMapping lock failure")
	}
	NewAutoCleanupStrategy = nil

	// saveMappingsNoLock error paths: parent is regular file, read-only dir, rename target is dir.
	blocker := filepath.Join(dir, "blocker")
	casMustWriteFile(t, blocker, []byte("x"))
	if err := (&IDIndex{Kind: "goal", FilePath: filepath.Join(blocker, "idx.json")}).saveMappingsNoLock(map[string]string{"a": "b"}, nil, nil); err == nil {
		t.Fatal("expected MkdirAll error in saveMappingsNoLock")
	}
	roDir := filepath.Join(dir, "ro-idx")
	casMustMkdir(t, roDir)
	casMustChmodReadOnly(t, roDir)
	if err := (&IDIndex{Kind: "goal", FilePath: filepath.Join(roDir, "idx.json")}).saveMappingsNoLock(map[string]string{"a": "b"}, nil, nil); err == nil {
		t.Fatal("expected CreateTemp error in read-only dir")
	}
	renameDir := filepath.Join(dir, "rename-target-dir")
	casMustMkdir(t, renameDir)
	if err := (&IDIndex{Kind: "goal", FilePath: renameDir}).saveMappingsNoLock(map[string]string{"a": "b"}, nil, nil); err == nil {
		t.Fatal("expected RenameFile error when FilePath is directory")
	}

	// RefreshIfChanged guards & OldestIDs heap sift coverage.
	var nilIdx *IDIndex
	if nilIdx.RefreshIfChanged() {
		t.Fatal("expected nil RefreshIfChanged=false")
	}
	if (&IDIndex{FilePath: filepath.Join(blocker, "bad.idx")}).RefreshIfChanged() {
		t.Fatal("expected stat-error RefreshIfChanged=false")
	}
	if evtID, ok := nilIdx.GetErasePendingEventID("x"); ok || evtID != "" {
		t.Fatal("expected nil GetErasePendingEventID to return empty, false")
	}
	if nilIdx.IsErasePending("x") || nilIdx.SnapshotErasePending() != nil {
		t.Fatal("expected nil ErasePending guards to return zero values")
	}
	nilIdx.SetErasePending("x", "e")
	nilIdx.ClearErasePending("x")

	createdMap := make(map[string]string, 10)
	mappings := make(map[string]string, 10)
	for i := 9; i >= 0; i-- {
		id := fmt.Sprintf("G-%02d", i)
		mappings[id] = fmt.Sprintf("%064d", i)
		createdMap[id] = fmt.Sprintf("2026-12-%02dT00:00:00Z", i+1)
	}
	heapIdx := &IDIndex{Mappings: mappings, CreatedAt: createdMap}
	oldest := heapIdx.OldestIDs(4)
	if len(oldest) != 4 || oldest[0] != "G-00" {
		t.Fatalf("unexpected OldestIDs: %v", oldest)
	}
}

func TestBoundary_DiscoveryScanPendingAndSyncKindIndex(t *testing.T) {
	saveCASGlobals(t)
	kindDir := t.TempDir()
	bucketDir := filepath.Join(kindDir, "2026-12")
	casMustMkdir(t, bucketDir)

	data := []byte("id: G-SYNC-OBJ\ntitle: scan\n")
	hash := CalculateSHA256Hash(data)
	casMustWriteFile(t, filepath.Join(bucketDir, hash+".yaml"), data)

	// SyncKindIndex populates index from disk and persists.
	if err := SyncKindIndex(kindDir, "goal", "G-SYNC-OBJ"); err != nil {
		t.Fatalf("SyncKindIndex: %v", err)
	}

	// GetHashForID: pending visibility hit, negative miss cache, and scanForObjectID in bucket with skip-wait.
	cas2 := NewContentAddressableStorage(t.TempDir(), "goal", &stubIndexQueue{})
	if _, err := cas2.scanForObjectID(""); err == nil {
		t.Fatal("expected scanForObjectID error for empty targetID")
	}
	pendHash := strings.Repeat("c", 64)
	pending := &stubPendingCache{entries: map[string]PendingVisibilityEntry{
		"G-PEND": {ObjectID: "G-PEND", Kind: "goal", Hash: pendHash, BucketKey: "2026-12"},
	}}
	GetCASPendingVisibilityCache = func(string) PendingVisibilityCache { return pending }
	if got, err := cas2.GetHashForID("G-PEND"); err != nil || got != pendHash {
		t.Fatalf("expected pending cache hash %s, got (%s, %v)", pendHash, got, err)
	}
	// Ghost blob protected by pending cache is not dropped.
	if _, err := cas2.GetFilePathForID("G-PEND"); err == nil {
		t.Fatal("expected GetFilePathForID error for missing pending blob")
	}
	if _, err := cas2.GetIndex().GetHash("G-PEND"); err != nil {
		t.Fatal("expected pending-protected mapping to remain in index")
	}

	// Ghost blob NOT in pending cache drops ghost mapping.
	cas2.SetIndexMappingInMemory("G-DROP", strings.Repeat("d", 64))
	if _, err := cas2.GetFilePathForID("G-DROP"); err == nil {
		t.Fatal("expected GetFilePathForID error for ghost blob")
	}
	if _, err := cas2.GetIndex().GetHash("G-DROP"); err == nil {
		t.Fatal("expected ghost mapping to be dropped")
	}

	// scanForObjectID with SkipIndexUpdateWait=true in bucket subdir.
	SetSkipIndexUpdateWait(true)
	scanDir := t.TempDir()
	bkt := filepath.Join(scanDir, "2026-12")
	casMustMkdir(t, bkt)
	casMustWriteFile(t, filepath.Join(bkt, hash+".yaml"), data)
	casScan := NewContentAddressableStorage(scanDir, "goal", &stubIndexQueue{})
	if got, err := casScan.scanForObjectID("G-SYNC-OBJ"); err != nil || got != hash {
		t.Fatalf("scanForObjectID bucket hit failed: (%s, %v)", got, err)
	}
	// Repeat lookup on nonexistent ID hits negative miss cache.
	if _, err := casScan.GetHashForID("G-ABSENT"); err == nil {
		t.Fatal("expected first miss error")
	}
	if _, err := casScan.GetHashForID("G-ABSENT"); err == nil {
		t.Fatal("expected cached negative miss error")
	}
	SetSkipIndexUpdateWait(false)
}

func TestBoundary_StreamSegmentMembraneChunkerAndDirs(t *testing.T) {
	saveCASGlobals(t)
	dir := t.TempDir()

	// Default chunker sizing and empty payload rejection.
	chunker := NewStreamSegmentChunker(0)
	if _, err := chunker.Chunk(nil); err == nil {
		t.Fatal("expected error chunking empty payload")
	}
	zeroChunker := &StreamSegmentChunker{chunkSize: 0}
	if chunks, err := zeroChunker.Chunk([]byte("hello-stream")); err != nil || len(chunks) != 1 {
		t.Fatalf("zero chunkSize fallback failed: len=%d err=%v", len(chunks), err)
	}

	// Corrupt mapping file fails loadMappings cleanly.
	corruptDir := t.TempDir()
	casMustWriteFile(t, filepath.Join(corruptDir, StreamSegmentMappingFile), []byte("{corrupt"))
	mCorrupt := NewStreamSegmentCASMembrane(corruptDir)
	if err := mCorrupt.loadMappings(); err == nil {
		t.Fatal("expected loadMappings error on corrupt JSON")
	}

	// CountLiveChunkBlobs on missing dir returns 0, on regular file returns error.
	m := NewStreamSegmentCASMembrane(dir)
	if cnt, err := m.CountLiveChunkBlobs(); err != nil || cnt != 0 {
		t.Fatalf("missing chunksDir count = (%d, %v)", cnt, err)
	}
	if err := fileutil.WriteFile(m.ChunksDir(), []byte("file-not-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write chunks blocker: %v", err)
	}
	if _, err := m.CountLiveChunkBlobs(); err == nil {
		t.Fatal("expected CountLiveChunkBlobs error when chunksDir is file")
	}
	if _, err := m.PutStreamSegment("SEG-FAIL", []byte("payload")); err == nil {
		t.Fatal("expected PutStreamSegment error when chunksDir is file")
	}
	if err := fileutil.RemoveFile(m.ChunksDir()); err != nil {
		t.Fatalf("remove chunks blocker: %v", err)
	}

	// Empty ID and empty payload validation.
	if _, err := m.PutStreamSegment("  ", []byte("x")); err == nil {
		t.Fatal("expected empty ID error")
	}
	if _, err := m.PutStreamSegment("SEG-1", nil); err == nil {
		t.Fatal("expected empty payload error")
	}
	if _, err := m.GetStreamSegment("  "); err == nil {
		t.Fatal("expected empty ID error on GetStreamSegment")
	}
	if _, err := m.GetStreamSegment("SEG-MISS"); err == nil {
		t.Fatal("expected miss error on GetStreamSegment")
	}
}

func TestBoundary_StreamSegmentMembraneRehydrateAndRO(t *testing.T) {
	saveCASGlobals(t)
	m := NewStreamSegmentCASMembrane(t.TempDir())

	// Valid put + tampered blob + corrupt zlib + path traversal + directory-as-blob.
	hashes, err := m.PutStreamSegment("SEG-OK", []byte("valid-stream-segment-bytes"))
	if err != nil || len(hashes) != 1 {
		t.Fatalf("PutStreamSegment: %v", err)
	}
	if m.HasChunk("../evil") || !m.HasChunk(hashes[0]) {
		t.Fatal("unexpected HasChunk results")
	}
	for _, bad := range []string{"", "  ", "..", "../escape", "a/b"} {
		if _, err := m.RehydrateChunk(bad); err == nil {
			t.Fatalf("expected RehydrateChunk to reject %q", bad)
		}
	}
	// Corrupt zlib bytes at valid hash path.
	blobPath := filepath.Join(m.ChunksDir(), hashes[0]+StreamSegmentChunkExtension)
	casMustWriteFile(t, blobPath, []byte("not-zlib-data"))
	if _, err := m.RehydrateChunk(hashes[0]); err == nil {
		t.Fatal("expected decompression error on corrupt zlib blob")
	}
	// Valid zlib of WRONG payload triggers SHA256 integrity mismatch.
	wrongCompressed, err := compressPayload([]byte("tampered-content"))
	if err != nil {
		t.Fatalf("compressPayload: %v", err)
	}
	casMustWriteFile(t, blobPath, wrongCompressed)
	if _, err := m.RehydrateChunk(hashes[0]); err == nil {
		t.Fatal("expected SHA256 integrity mismatch error")
	}
	// Directory at blob path triggers non-ENOENT read error.
	dirHash := strings.Repeat("9", 64)
	casMustMkdir(t, filepath.Join(m.ChunksDir(), dirHash+StreamSegmentChunkExtension))
	if _, err := m.RehydrateChunk(dirHash); err == nil {
		t.Fatal("expected read error when chunk blob is directory")
	}
	// Decompression limit exceeded fails closed.
	if _, err := decompressPayloadWithLimit(wrongCompressed, 4); err == nil {
		t.Fatal("expected decompression limit error")
	}

	// Read-only kindDir causes persistMappingsLocked to fail closed and roll back in-memory mapping.
	roMemDir := filepath.Join(t.TempDir(), "ro-membrane")
	casMustMkdir(t, filepath.Join(roMemDir, StreamSegmentChunkDir))
	mRO := NewStreamSegmentCASMembrane(roMemDir)
	casMustChmodReadOnly(t, roMemDir)
	if _, err := mRO.PutStreamSegment("SEG-RO", []byte("data")); err == nil {
		t.Fatal("expected fail-closed mapping persistence error in read-only kindDir")
	}
}

func TestBoundary_OrphanHelpersAndDarwinSyncGuards(t *testing.T) {
	saveCASGlobals(t)
	if err := RemoveOrphanCASHashFileSync(""); err != nil {
		t.Fatalf("empty orphan remove: %v", err)
	}
	if err := RemoveOrphanCASHashFileSync(filepath.Join(t.TempDir(), "nonexistent.yaml")); err != nil {
		t.Fatalf("nonexistent orphan remove: %v", err)
	}

	// Read-only dir causes RemoveOrphanCASHashFileSync and RemoveRetiredCASHashFileOnIDChange to fail closed.
	roDir := filepath.Join(t.TempDir(), "ro-orphan")
	casMustMkdir(t, roDir)
	fPath := filepath.Join(roDir, strings.Repeat("a", 64)+".yaml")
	casMustWriteFile(t, fPath, []byte("id: G-ORPH\n"))
	casMustChmodReadOnly(t, roDir)
	if err := RemoveOrphanCASHashFileSync(fPath); err == nil {
		t.Fatal("expected RemoveOrphanCASHashFileSync error in read-only dir")
	}
	if err := RemoveRetiredCASHashFileOnIDChange(fPath); err == nil {
		t.Fatal("expected RemoveRetiredCASHashFileOnIDChange error in read-only dir")
	}

	// Darwin sync nil-file, default timeout, and cancelled-context guards.
	if err := CasPublishSyncFileOS(nil); err != nil {
		t.Fatalf("expected nil for CasPublishSyncFileOS(nil), got %v", err)
	}
	if err := DrainDarwinSyncQueue(0); err != nil {
		t.Fatalf("DrainDarwinSyncQueue(0): %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := DrainDarwinSyncQueueContext(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected DrainDarwinSyncQueueContext err: %v", err)
	}
}
