package storage

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func statReverseRefCacheForTest(t *testing.T, root string) (int64, int64) {
	t.Helper()
	cachePath := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	info, err := fileutil.Stat(cachePath)
	if err != nil {
		t.Fatalf("stat cache %s: %v", cachePath, err)
	}
	return info.ModTime().UnixNano(), info.Size()
}

func assertReverseRefFingerprintMatchesDisk(t *testing.T, idx *ReverseReferenceIndex, root, label string) {
	t.Helper()
	modTime, size := statReverseRefCacheForTest(t, root)
	if !idx.cacheFingerprintValid.Load() {
		t.Fatalf("%s: expected cacheFingerprintValid == true", label)
	}
	if !idx.matchesCacheFingerprint(modTime, size) {
		t.Fatalf("%s: fingerprint (%d, %d) != disk (%d, %d)",
			label, idx.cacheModTimeUnixNano.Load(), idx.cacheFileSize.Load(), modTime, size)
	}
}

func assertReverseRefFingerprintCleared(t *testing.T, idx *ReverseReferenceIndex, label string) {
	t.Helper()
	if idx.cacheFingerprintValid.Load() {
		t.Fatalf("%s: expected cacheFingerprintValid == false", label)
	}
	if idx.cacheModTimeUnixNano.Load() != 0 || idx.cacheFileSize.Load() != 0 {
		t.Fatalf("%s: expected zeroed fingerprint, got (%d, %d)",
			label, idx.cacheModTimeUnixNano.Load(), idx.cacheFileSize.Load())
	}
}

// TestReverseReferenceIndex_MultiprocessCoherency_StaticFingerprintInvariant verifies
// the Static Floor Invariant: LoadCache populates the disk stat fingerprint, SaveCache
// refreshes it after writing (preventing self-reload), and Clear resets it.
func TestReverseReferenceIndex_MultiprocessCoherency_StaticFingerprintInvariant(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)
	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{"BLI-FP-BASE", "CRIT-FP-BASE"},
	})

	daemonIdx := NewReverseReferenceIndexForProject(tmpDir)
	loaded, err := daemonIdx.LoadCache(tmpDir)
	if err != nil || !loaded {
		t.Fatalf("LoadCache failed: loaded=%v err=%v", loaded, err)
	}
	assertReverseRefFingerprintMatchesDisk(t, daemonIdx, tmpDir, "after LoadCache")

	// SaveCache refreshes fingerprint so the writer's own save never triggers a self-reload.
	daemonIdx.AddReference("BLI-FP-SELF", "CRIT-FP-SELF")
	if err := daemonIdx.SaveCache(tmpDir); err != nil {
		t.Fatalf("SaveCache failed: %v", err)
	}
	assertReverseRefFingerprintMatchesDisk(t, daemonIdx, tmpDir, "after SaveCache")

	// Add an uncommitted in-memory edge; without an external disk write, reads must NOT self-reload and drop it.
	daemonIdx.AddReference("BLI-FP-UNCOMMITTED", "CRIT-FP-UNCOMMITTED")
	deps, err := daemonIdx.GetDependentsWithContext(context.Background(), "CRIT-FP-UNCOMMITTED")
	if err != nil {
		t.Fatalf("GetDependentsWithContext: %v", err)
	}
	if !slices.Contains(deps, "BLI-FP-UNCOMMITTED") {
		t.Fatalf("spurious self-reload dropped uncommitted edge: got %v", deps)
	}

	// Clear resets fingerprint and ready state.
	daemonIdx.Clear()
	if daemonIdx.IsReady() {
		t.Fatal("expected IsReady() == false after Clear")
	}
	assertReverseRefFingerprintCleared(t, daemonIdx, "after Clear")
}

// TestReverseReferenceIndex_MultiprocessCoherency_InterleavedRead verifies
// Operational Dynamic Proof (Reads): a long-running daemon with IsReady()==true
// immediately observes edges written by an external CLI process.
func TestReverseReferenceIndex_MultiprocessCoherency_InterleavedRead(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)
	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{"BLI-READ-BASE", "CRIT-READ-BASE"},
	})

	daemonIdx := NewReverseReferenceIndexForProject(tmpDir)
	if loaded, err := daemonIdx.LoadCache(tmpDir); err != nil || !loaded {
		t.Fatalf("daemon LoadCache: loaded=%v err=%v", loaded, err)
	}
	daemonCountIdx := NewReverseReferenceIndexForProject(tmpDir)
	if loaded, err := daemonCountIdx.LoadCache(tmpDir); err != nil || !loaded {
		t.Fatalf("daemonCountIdx LoadCache: loaded=%v err=%v", loaded, err)
	}
	if !daemonIdx.IsReady() || daemonCountIdx.ReferencedIDCount() != 1 {
		t.Fatalf("unexpected initial daemon state: ready=%v count=%d",
			daemonIdx.IsReady(), daemonCountIdx.ReferencedIDCount())
	}

	// External CLI process loads cache, adds TST-1 -> CRIT-1 and REQ-1 -> CRIT-1, and saves.
	cliIdx := NewReverseReferenceIndexForProject(tmpDir)
	if loaded, err := cliIdx.LoadCache(tmpDir); err != nil || !loaded {
		t.Fatalf("cli LoadCache: loaded=%v err=%v", loaded, err)
	}
	cliIdx.AddReference("TST-1", "CRIT-1")
	cliIdx.AddReference("REQ-1", "CRIT-1")
	if err := cliIdx.SaveCache(tmpDir); err != nil {
		t.Fatalf("cli SaveCache: %v", err)
	}

	deps, err := daemonIdx.GetDependentsWithContext(context.Background(), "CRIT-1")
	if err != nil {
		t.Fatalf("daemon GetDependentsWithContext(CRIT-1): %v", err)
	}
	if !slices.Contains(deps, "TST-1") || !slices.Contains(deps, "REQ-1") {
		t.Fatalf("daemon missed external CLI edges for CRIT-1: got %v, want [TST-1 REQ-1]", deps)
	}
	if count := daemonCountIdx.ReferencedIDCount(); count != 2 {
		t.Fatalf("daemonCountIdx.ReferencedIDCount() = %d, want 2 after external CLI write", count)
	}
}

// TestReverseReferenceIndex_MultiprocessCoherency_InterleavedWriteNoLostUpdate verifies
// Operational Dynamic Proof (Writes & Deletions): a daemon holding a stale in-memory
// snapshot reloads external CLI additions and deletions before applying its own CUD delta
// and flushing to disk, preventing lost updates.
func TestReverseReferenceIndex_MultiprocessCoherency_InterleavedWriteNoLostUpdate(t *testing.T) {
	tmpDir := setupIsolatedReverseRefTempRoot(t)
	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{
		{"BLI-BASE-COH", "CRIT-BASE-COH"},
		{"OLD-1", "CRIT-3"},
	})

	BindReverseReferenceIndexProjectRoot(tmpDir)
	ensureReverseReferenceIndexLoadedForIndex(GetGlobalReverseReferenceIndex(), tmpDir)
	ensureReverseReferenceIndexLoadedForIndex(GetReverseReferenceIndexForProject(tmpDir), tmpDir)
	if !GetGlobalReverseReferenceIndex().IsReady() || !GetReverseReferenceIndexForProject(tmpDir).IsReady() {
		t.Fatal("expected daemon global and project indices to be ready before external CLI write")
	}

	// External CLI process adds TST-2 -> CRIT-2 and removes OLD-1 -> CRIT-3 on disk.
	cliIdx := NewReverseReferenceIndexForProject(tmpDir)
	if loaded, err := cliIdx.LoadCache(tmpDir); err != nil || !loaded {
		t.Fatalf("cli LoadCache: loaded=%v err=%v", loaded, err)
	}
	cliIdx.AddReference("TST-2", "CRIT-2")
	cliIdx.RemoveReference("OLD-1", "CRIT-3")
	if err := cliIdx.SaveCache(tmpDir); err != nil {
		t.Fatalf("cli SaveCache: %v", err)
	}

	// Without reading first, daemon performs a CUD create adding BLI-1 -> CRIT-2 and flushes.
	updateReverseReferenceIndexOnCreateForProject(tmpDir, "BLI-1", map[string]any{
		objects.FieldKeyID:            "BLI-1",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyCriteriaRefs:  []string{"CRIT-2"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	})
	FlushReverseReferenceIndexPersist()

	// Fresh verifier process must observe BOTH TST-2 and BLI-1, baseline preserved, and OLD-1 dropped.
	crit2Deps := loadFreshReverseRefDependents(t, tmpDir, "CRIT-2")
	if !slices.Contains(crit2Deps, "TST-2") || !slices.Contains(crit2Deps, "BLI-1") {
		t.Fatalf("lost update on CRIT-2: got %v, want both TST-2 and BLI-1", crit2Deps)
	}
	if crit3Deps := loadFreshReverseRefDependents(t, tmpDir, "CRIT-3"); slices.Contains(crit3Deps, "OLD-1") {
		t.Fatalf("deleted external edge OLD-1 -> CRIT-3 was resurrected: got %v", crit3Deps)
	}
	if baseDeps := loadFreshReverseRefDependents(t, tmpDir, "CRIT-BASE-COH"); !slices.Contains(baseDeps, "BLI-BASE-COH") {
		t.Fatalf("baseline edge BLI-BASE-COH -> CRIT-BASE-COH was lost: got %v", baseDeps)
	}
}

func seedAndLoadDaemonReverseRefIndexForTest(t *testing.T, childID, targetID string) (string, *ReverseReferenceIndex) {
	t.Helper()
	tmpDir := setupIsolatedReverseRefTempRoot(t)
	seedDiskReverseRefSnapshot(t, tmpDir, [][2]string{{childID, targetID}})
	daemonIdx := NewReverseReferenceIndexForProject(tmpDir)
	if loaded, err := daemonIdx.LoadCache(tmpDir); err != nil || !loaded {
		t.Fatalf("daemon LoadCache: loaded=%v err=%v", loaded, err)
	}
	return tmpDir, daemonIdx
}

// TestReverseReferenceIndex_MultiprocessCoherency_NegativeAdversarialBoundaries verifies
// Negative Adversarial Boundaries: corrupt/truncated disk JSON fails closed without panicking
// or wiping valid in-memory state, and missing cache files preserve Plan 130 invariants.
func TestReverseReferenceIndex_MultiprocessCoherency_NegativeAdversarialBoundaries(t *testing.T) {
	t.Run("corrupt_disk_cache_fails_closed_preserving_memory", func(t *testing.T) {
		tmpDir, daemonIdx := seedAndLoadDaemonReverseRefIndexForTest(t, "BLI-KEEP-CORRUPT", "CRIT-KEEP-CORRUPT")

		cachePath := daemonIdx.getCacheFilePath(tmpDir)
		if err := fileutil.WriteStandardFile(cachePath, []byte(`{"metadata":{"version":"1.0"`)); err != nil {
			t.Fatalf("write corrupt cache: %v", err)
		}

		deps, err := daemonIdx.GetDependentsWithContext(context.Background(), "CRIT-KEEP-CORRUPT")
		if err != nil {
			t.Fatalf("GetDependentsWithContext on corrupt disk cache returned error: %v", err)
		}
		if !slices.Contains(deps, "BLI-KEEP-CORRUPT") {
			t.Fatalf("corrupt disk cache wiped valid in-memory state: got %v", deps)
		}
		if count := daemonIdx.ReferencedIDCount(); count != 1 {
			t.Fatalf("ReferencedIDCount after corrupt disk cache = %d, want 1", count)
		}
	})

	t.Run("missing_disk_cache_preserves_fail_closed_invariants", func(t *testing.T) {
		// 1. Ready daemon whose cache file is deleted externally does not panic or wipe memory.
		tmpDir, daemonIdx := seedAndLoadDaemonReverseRefIndexForTest(t, "BLI-KEEP-MISSING", "CRIT-KEEP-MISSING")
		cachePath := daemonIdx.getCacheFilePath(tmpDir)
		if err := fileutil.Remove(cachePath); err != nil {
			t.Fatalf("remove cache file: %v", err)
		}

		deps, err := daemonIdx.GetDependentsWithContext(context.Background(), "CRIT-KEEP-MISSING")
		if err != nil {
			t.Fatalf("GetDependentsWithContext after cache removal returned error: %v", err)
		}
		if !slices.Contains(deps, "BLI-KEEP-MISSING") {
			t.Fatalf("missing cache file wiped valid in-memory state: got %v", deps)
		}

		// 2. Plan 130 invariant: cold CUD with missing cache never persists a partial snapshot.
		coldDir := setupIsolatedReverseRefTempRoot(t)
		BindReverseReferenceIndexProjectRoot(coldDir)
		coldCachePath := filepath.Join(coldDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)

		updateReverseReferenceIndexOnCreateForProject(coldDir, "BLI-COLD-P135", map[string]any{
			objects.FieldKeyID:            "BLI-COLD-P135",
			objects.FieldKeyKind:          objects.KindBacklogItem,
			objects.FieldKeyCriteriaRefs:  []string{"CRIT-COLD-P135"},
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		})
		FlushPendingReverseReferenceIndexPersist()
		FlushReverseReferenceIndexPersist()

		if GetGlobalReverseReferenceIndex().IsReady() || GetReverseReferenceIndexForProject(coldDir).IsReady() {
			t.Fatal("cold CUD with missing cache unexpectedly marked index ready")
		}
		if fileutil.Exists(coldCachePath) {
			t.Fatalf("cold CUD with missing cache persisted partial cache at %s", coldCachePath)
		}
	})
}
