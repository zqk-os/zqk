package filecas

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNoopStorageMetricsAndLockStrategy(t *testing.T) {
	var m noopStorageMetrics
	m.RecordCreate(time.Millisecond, true)
	m.RecordRead(time.Millisecond, true)
	m.RecordUpdate(time.Millisecond, true)
	m.RecordDelete(time.Millisecond, true)
	m.RecordIndexFileLock(true, time.Millisecond)
	m.RecordIndexSave(time.Millisecond, nil, 1)
	m.RecordSetMapping(time.Millisecond, nil, true)
	m.RecordIndexReload()
	m.RecordRemoveMapping(time.Millisecond, nil)

	var ls noopLockStrategy
	handle, err := ls.AcquireLock("ignored", time.Second)
	if err != nil {
		t.Fatalf("noopLockStrategy.AcquireLock error: %v", err)
	}
	if err := handle.Release(); err != nil {
		t.Fatalf("noopLockHandle.Release error: %v", err)
	}

	// Nil global hook fallbacks return non-nil safe implementations.
	origMetrics := GetMetrics
	origLock := NewAutoCleanupStrategy
	GetMetrics = nil
	NewAutoCleanupStrategy = nil
	t.Cleanup(func() {
		GetMetrics = origMetrics
		NewAutoCleanupStrategy = origLock
	})
	if getSafeMetrics() == nil {
		t.Fatal("getSafeMetrics returned nil")
	}
	if getSafeLockStrategy() == nil {
		t.Fatal("getSafeLockStrategy returned nil")
	}
}

func TestSyncKindIndex_PopulatesAndSaves(t *testing.T) {
	origMetrics := GetMetrics
	origLock := NewAutoCleanupStrategy
	GetMetrics = func() StorageMetrics { return noopStorageMetrics{} }
	NewAutoCleanupStrategy = func() LockStrategy { return noopLockStrategy{} }
	t.Cleanup(func() {
		GetMetrics = origMetrics
		NewAutoCleanupStrategy = origLock
	})

	kindDir := t.TempDir()
	data := []byte("id: BLI-sync-1\nkind: backlog_item\ntitle: SyncKindIndex test\nstatus: originated\n")
	hash := CalculateSHA256Hash(data)
	if err := fileutil.WriteFile(filepath.Join(kindDir, hash+".yaml"), data, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := SyncKindIndex(kindDir, "backlog_item", ""); err != nil {
		t.Fatalf("SyncKindIndex(empty id) error: %v", err)
	}
	if err := SyncKindIndex(kindDir, "backlog_item", "BLI-missing"); err != nil {
		t.Fatalf("SyncKindIndex(missing id) error: %v", err)
	}
	if err := SyncKindIndex(kindDir, "backlog_item", "BLI-sync-1"); err != nil {
		t.Fatalf("SyncKindIndex(existing id) error: %v", err)
	}
}

func TestCleanupStaleCASIndexTempFiles_Boundaries(t *testing.T) {
	// Empty dir / base are no-ops.
	cleanupStaleCASIndexTempFiles("", "index.yaml", "")
	cleanupStaleCASIndexTempFiles(t.TempDir(), "", "")
	// Missing dir is a no-op.
	cleanupStaleCASIndexTempFiles(filepath.Join(t.TempDir(), "does-not-exist"), "index.yaml", "")

	dir := t.TempDir()
	otherFile := filepath.Join(dir, "unrelated.yaml")
	justWrote := filepath.Join(dir, "index.yaml.tmp-justwrote")
	freshTmp := filepath.Join(dir, "index.yaml.tmp-fresh")
	for _, p := range []string{otherFile, justWrote, freshTmp} {
		if err := fileutil.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	cleanupStaleCASIndexTempFiles(dir, "index.yaml", justWrote)

	for _, kept := range []string{otherFile, justWrote, freshTmp} {
		if !fileutil.Exists(kept) {
			t.Fatalf("expected %s to remain after cleanup", kept)
		}
	}
}

func TestStringMapsEqual_Cases(t *testing.T) {
	if !StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"a": "1"}) {
		t.Fatal("expected equal maps to return true")
	}
	if StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"a": "1", "b": "2"}) {
		t.Fatal("expected different length maps to return false")
	}
	if StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"a": "2"}) {
		t.Fatal("expected mismatched value maps to return false")
	}
	if StringMapsEqual(map[string]string{"a": "1"}, map[string]string{"b": "1"}) {
		t.Fatal("expected mismatched key maps to return false")
	}
}

func TestOrphanHelpers_RemoveSyncAndRetired(t *testing.T) {
	// Empty path is a no-op.
	if err := RemoveRetiredCASHashFileOnIDChange(""); err != nil {
		t.Fatalf("RemoveRetiredCASHashFileOnIDChange(empty) error: %v", err)
	}

	dir := t.TempDir()
	retired := filepath.Join(dir, "retired.yaml")
	if err := fileutil.WriteFile(retired, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := RemoveRetiredCASHashFileOnIDChange(retired); err != nil {
		t.Fatalf("RemoveRetiredCASHashFileOnIDChange error: %v", err)
	}
	if fileutil.Exists(retired) {
		t.Fatal("expected retired file to be removed")
	}

	// RemoveOrphanCASHashFileSync on existing file removes it cleanly.
	orphan := filepath.Join(dir, "orphan.yaml")
	if err := fileutil.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := RemoveOrphanCASHashFileSync(orphan); err != nil {
		t.Fatalf("RemoveOrphanCASHashFileSync(existing) error: %v", err)
	}
	if fileutil.Exists(orphan) || fileutil.Exists(orphan+".tmp") {
		t.Fatal("expected orphan and tmp file to be removed")
	}

	// RemoveOrphanCASHashFileSync on missing file also cleans up stray .tmp.
	missing := filepath.Join(dir, "missing.yaml")
	if err := fileutil.WriteFile(missing+".tmp", []byte("stray"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := RemoveOrphanCASHashFileSync(missing); err != nil {
		t.Fatalf("RemoveOrphanCASHashFileSync(missing) error: %v", err)
	}
	if fileutil.Exists(missing + ".tmp") {
		t.Fatal("expected stray .tmp file to be removed")
	}
}

func TestNegativeMissCacheAndRefreshIfStale(t *testing.T) {
	// Nil receiver / nil index boundaries.
	var nilCAS *ContentAddressableStorage
	if nilCAS.RefreshIfStale() {
		t.Fatal("nil CAS RefreshIfStale should return false")
	}

	cas := &ContentAddressableStorage{}
	if cas.RefreshIfStale() {
		t.Fatal("CAS with nil index RefreshIfStale should return false")
	}
	if !cas.isNegativeMiss("") {
		t.Fatal("empty objectID should always be treated as negative miss")
	}
	cas.recordNegativeMiss("")
	cas.clearNegativeMiss("")

	// Record, hit, clear.
	cas.recordNegativeMiss("OBJ-1")
	if !cas.isNegativeMiss("OBJ-1") {
		t.Fatal("expected OBJ-1 to be a negative miss")
	}
	cas.clearNegativeMiss("OBJ-1")
	if cas.isNegativeMiss("OBJ-1") {
		t.Fatal("expected OBJ-1 to be cleared")
	}

	// Expired negative miss and wrong-type entry.
	cas.negativeMisses.Store("OBJ-OLD", time.Now().Add(-time.Hour))
	if cas.isNegativeMiss("OBJ-OLD") {
		t.Fatal("expected expired negative miss to return false")
	}
	cas.negativeMisses.Store("OBJ-BADTYPE", "not-a-time")
	if cas.isNegativeMiss("OBJ-BADTYPE") {
		t.Fatal("expected non-time entry to return false")
	}

	// Out-of-process index modification triggers RefreshIfStale and clears negativeMisses.
	dir := t.TempDir()
	idxPath := filepath.Join(dir, "index.json")
	idx := &IDIndex{FilePath: idxPath, Mappings: make(map[string]string)}
	cas.index = idx
	if err := fileutil.WriteFile(idxPath, []byte(`{"mappings":{"OBJ-2":"hash2"}}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cas.recordNegativeMiss("OBJ-2")
	if !cas.RefreshIfStale() {
		t.Fatal("expected RefreshIfStale to detect newly written index file")
	}
	if cas.isNegativeMiss("OBJ-2") {
		t.Fatal("expected RefreshIfStale to clear negativeMisses")
	}
	// Second call without on-disk change returns false.
	if cas.RefreshIfStale() {
		t.Fatal("expected second RefreshIfStale without changes to return false")
	}
}

func TestIDIndex_LoadLockedErrorAndDeletionResets(t *testing.T) {
	dir := t.TempDir()
	idxPath := filepath.Join(dir, "index.json")

	// ListIDs on nil Mappings returns empty non-nil slice.
	nilMapIdx := &IDIndex{FilePath: idxPath}
	if got := nilMapIdx.ListIDs(); got == nil || len(got) != 0 {
		t.Fatalf("expected empty non-nil slice from ListIDs on nil map, got %#v", got)
	}

	// Write valid index, load it, then remove index file on disk and reload -> resets mappings.
	if err := fileutil.WriteFile(idxPath, []byte(`{"mappings":{"OBJ-A":"hashA"},"bucket_keys":{"OBJ-A":"b1"},"created_at":{"OBJ-A":"2026-01-01"}}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	idx := &IDIndex{FilePath: idxPath, Mappings: make(map[string]string)}
	if err := idx.LoadLocked(); err != nil {
		t.Fatalf("LoadLocked(valid) error: %v", err)
	}
	if len(idx.Mappings) != 1 {
		t.Fatalf("expected 1 mapping, got %d", len(idx.Mappings))
	}
	if err := fileutil.RemoveFileIfExists(idxPath); err != nil {
		t.Fatalf("RemoveFileIfExists: %v", err)
	}
	if err := idx.LoadLocked(); err != nil {
		t.Fatalf("LoadLocked(after delete) error: %v", err)
	}
	if len(idx.Mappings) != 0 || idx.BucketKeys != nil || idx.CreatedAt != nil {
		t.Fatalf("expected mappings/metadata reset after index removal, got %+v", idx)
	}

	// Corrupt JSON returns parse error.
	if err := fileutil.WriteFile(idxPath, []byte(`{not-valid-json`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := idx.LoadLocked(); err == nil {
		t.Fatal("expected parse error for corrupt index JSON")
	}

	// Directory path as FilePath returns read error.
	dirIdx := &IDIndex{FilePath: dir, Mappings: make(map[string]string)}
	if err := dirIdx.LoadLocked(); err == nil {
		t.Fatal("expected read error when index path is a directory")
	}
}
