package storage

import (
	"path/filepath"
	"slices"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	cov85DeleteTargetID = "PRI-cov85-delete-target"
	cov85DeleteDepID    = "BLI-cov85-delete-dep"
	cov85DeleteGoneID   = "BLI-cov85-delete-gone"
)

func createCov85BufferedBLI(t *testing.T, fos *FileObjectStorage, secCtx *pkgctx.SecurityContext, id string) {
	t.Helper()
	data := []byte("kind: backlog_item\nid: " + id + "\ntitle: Cov85 Item\nstatus: planned\ndescription: cov85 delete helper fixture\n")
	if err := fos.applyCreateFromBuffer(t.Context(), id, objects.KindBacklogItem, data, secCtx); err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
}

// seedCov85ReverseRefCacheOnly persists edges to the on-disk reverse-ref cache and leaves the
// in-memory index not ready, as a fresh CLI process sees it before the first load.
func seedCov85ReverseRefCacheOnly(t *testing.T, root string, depIDs ...string) {
	t.Helper()
	resetReverseRefSyncWithCleanup(t)
	t.Cleanup(func() {
		StopReverseReferenceIndexPersistForTest(root)
		EvictReverseReferenceIndexForProject(root)
	})
	idx := NewReverseReferenceIndexForProject(root)
	idx.AddReference("BLI-cov85-baseline", "PRI-cov85-baseline")
	for _, dep := range depIDs {
		idx.AddReference(dep, cov85DeleteTargetID)
	}
	if err := idx.SaveCache(root); err != nil {
		t.Fatalf("save reverse-ref cache: %v", err)
	}
	clearReverseRefIndexForRoot(root)
	if GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("reverse-ref index must start not ready")
	}
}

func TestFindDependents_LoadsDiskCacheAndDropsMissingDependents(t *testing.T) {
	root, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	createCov85BufferedBLI(t, fos, secCtx, cov85DeleteDepID)
	seedCov85ReverseRefCacheOnly(t, root, cov85DeleteDepID, cov85DeleteGoneID)

	deps, err := fos.findDependents(t.Context(), cov85DeleteTargetID, objects.KindPriorityPlan)
	if err != nil {
		t.Fatalf("findDependents: %v", err)
	}
	if !slices.Equal(deps, []string{cov85DeleteDepID}) {
		t.Fatalf("dependents = %v, want only the existing %s", deps, cov85DeleteDepID)
	}
}

func TestFindDependents_CacheWithoutEdgesThenReadyIndexReturnsNone(t *testing.T) {
	root, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	createCov85BufferedBLI(t, fos, secCtx, cov85DeleteDepID)
	seedCov85ReverseRefCacheOnly(t, root)

	for _, phase := range []string{"cache load", "ready index"} {
		deps, err := fos.findDependents(t.Context(), cov85DeleteTargetID, objects.KindPriorityPlan)
		if err != nil || deps != nil {
			t.Fatalf("%s: findDependents = %v, %v; want nil, nil", phase, deps, err)
		}
		if !GetGlobalReverseReferenceIndex().IsReady() {
			t.Fatalf("%s: loaded cache must leave the index ready", phase)
		}
	}
}

func TestApplyNonCASDeleteFromBuffer_RemovesObjectFile(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	createCov85BufferedBLI(t, fos, secCtx, cov85DeleteDepID)
	filePath, err := fos.getObjectFilePath(cov85DeleteDepID, objects.KindBacklogItem)
	if err != nil {
		t.Fatalf("object path: %v", err)
	}
	if _, err := fileutil.Stat(filePath); err != nil {
		t.Fatalf("fixture file missing before delete: %v", err)
	}

	if err := fos.applyNonCASDeleteFromBuffer(t.Context(), cov85DeleteDepID, objects.KindBacklogItem, secCtx); err != nil {
		t.Fatalf("applyNonCASDeleteFromBuffer: %v", err)
	}
	if _, err := fileutil.Stat(filePath); !fileutil.IsNotExist(err) {
		t.Fatalf("object file still present after delete, stat err=%v", err)
	}
}

func TestApplyNonCASDeleteFromBuffer_StreamLocationMarksDeleted(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "1")
	root, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	const kind, id = "command_metric", "CMD-cov85-stream-delete"
	if !StreamStorageEnabledForKind(kind) {
		t.Fatalf("%s must be stream-backed for this test", kind)
	}
	t.Cleanup(func() { invalidateStreamRegistryCache(root, kind) })
	fos.streamLocations.Store(streamLocationKey(id, kind), filepath.Join(root, "cov85-segment.jsonl")+"::0")

	if err := fos.applyNonCASDeleteFromBuffer(t.Context(), id, kind, secCtx); err != nil {
		t.Fatalf("applyNonCASDeleteFromBuffer: %v", err)
	}
	if loc := fos.getStreamLocation(id, kind); loc != "" {
		t.Fatalf("stream location still resolvable after delete: %q", loc)
	}
	if !loadStreamRegistrySnapshot(root, kind).isDeleted(id) {
		t.Fatal("stream delete must record the id in the persistent deleted set")
	}
}

func TestApplyNonCASDeleteFromBuffer_UnknownKindFails(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)

	if err := fos.applyNonCASDeleteFromBuffer(t.Context(), "XYZ-cov85-1", "cov85_unknown_kind", secCtx); err == nil {
		t.Fatal("delete of an unknown kind must fail")
	}
}

func TestApplyDeleteFromBuffer_DraftPlaneRemoveFailureIsReturned(t *testing.T) {
	root, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	draft := ObjectDraftPlanePath(root, objects.KindBacklogItem, cov85DeleteDepID)
	// A non-empty directory at the draft path exists for the plane but cannot be removed.
	if err := fileutil.MkdirAll(draft, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir draft dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(draft, "pin.yaml"), []byte("id: pin\n"), paths.FilePerm644); err != nil {
		t.Fatalf("pin draft dir: %v", err)
	}

	if err := fos.applyDeleteFromBuffer(t.Context(), cov85DeleteDepID, objects.KindBacklogItem, secCtx); err == nil {
		t.Fatal("draft-plane delete must surface the remove failure")
	}
	if _, err := fileutil.Stat(draft); err != nil {
		t.Fatalf("draft path vanished despite failed delete: %v", err)
	}
}
