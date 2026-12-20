package storage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReverseReferenceIndex_DeleteWithMissingCacheDoesNotPersistIncompleteCache(t *testing.T) {
	resetReverseReferenceIndexSyncForTest(t)
	t.Cleanup(func() {
		resetReverseReferenceIndexSyncForTest(t)
	})

	tmpDir := t.TempDir()
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(tmpDir)
		EvictReverseReferenceIndexForProject(tmpDir)
	})

	GetGlobalReverseReferenceIndex().Clear()
	EvictReverseReferenceIndexForProject(tmpDir)
	revRefBoundRoot.Store(tmpDir)
	GetGlobalReverseReferenceIndex().setProjectRoot(tmpDir)

	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	if fileutil.Exists(cachePath) {
		t.Fatal("expected cache to be absent before deletion")
	}

	updateReverseReferenceIndexOnDeleteForProject(tmpDir, "CRIT-DELETED-NOCACHE")
	FlushPendingReverseReferenceIndexPersist()

	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("deletion with a missing cache marked the index ready")
	}
	ensureReverseReferenceIndexLoadedForIndex(GetGlobalReverseReferenceIndex(), tmpDir)
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("loading after deletion with a missing cache marked the index ready-empty")
	}
	if fileutil.Exists(cachePath) {
		data, err := fileutil.ReadFile(cachePath)
		if err != nil {
			t.Fatalf("read cache: %v", err)
		}
		t.Fatalf("deletion with a missing cache persisted an incomplete cache:\n%s", data)
	}
}
