package storage

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cov85StreamKind = "cov85_stream_kind"

func cov85StreamRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Cleanup(func() { invalidateStreamRegistryCache(root, cov85StreamKind) })
	return root
}

// blockCov85StreamStateDir puts a file where .zqk/state must be created.
func blockCov85StreamStateDir(t *testing.T, root string) {
	t.Helper()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, paths.StateDir), []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("block state dir: %v", err)
	}
}

func mkdirCov85(t *testing.T, path string) {
	t.Helper()
	if err := fileutil.MkdirAll(path, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func TestStreamRegistry_StateDirUnavailableFailsWrites(t *testing.T) {
	root := cov85StreamRoot(t)
	blockCov85StreamStateDir(t, root)

	if err := AppendStreamLocationToRegistry(root, cov85StreamKind, "CSK-1", "/seg::0"); err == nil {
		t.Error("append must fail when the state dir cannot be created")
	}
	if err := BatchAppendStreamLocationsToRegistry(root, cov85StreamKind, []StreamLocationEntry{{ID: "CSK-1", Loc: "/seg::0"}}); err == nil {
		t.Error("batch append must fail when the state dir cannot be created")
	}
	if err := BatchAddStreamDeletedIDs(root, cov85StreamKind, []string{"CSK-1"}); err == nil {
		t.Error("delete must fail when the state dir cannot be created")
	}
	if sig := GetModSigForKind(root, cov85StreamKind); sig.exists {
		t.Error("unreadable registry shards must report a missing mod signature")
	}
}

func TestStreamRegistry_UnopenableFilesFailWrites(t *testing.T) {
	root := cov85StreamRoot(t)
	mkdirCov85(t, GetRegistryPathForID(root, cov85StreamKind, "CSK-1"))
	mkdirCov85(t, streamDeletedPath(root, cov85StreamKind))

	if err := AppendStreamLocationToRegistry(root, cov85StreamKind, "CSK-1", "/seg::0"); err == nil {
		t.Error("append must fail when the registry shard is a directory")
	}
	if err := BatchAppendStreamLocationsToRegistry(root, cov85StreamKind, []StreamLocationEntry{{ID: "CSK-1", Loc: "/seg::0"}}); err == nil {
		t.Error("batch append must fail when the registry shard is a directory")
	}
	if err := AddStreamDeletedID(root, cov85StreamKind, "CSK-1"); err == nil {
		t.Error("delete must fail when the deleted set is a directory")
	}
}

func TestBatchAppendStreamLocationsToRegistry_SkipsIncompleteEntries(t *testing.T) {
	root := cov85StreamRoot(t)

	if err := BatchAppendStreamLocationsToRegistry(root, cov85StreamKind, nil); err != nil {
		t.Fatalf("empty batch: %v", err)
	}
	if err := BatchAppendStreamLocationsToRegistry(root, cov85StreamKind, []StreamLocationEntry{{ID: "CSK-noloc"}, {Loc: "/seg::1"}}); err != nil {
		t.Fatalf("all-incomplete batch: %v", err)
	}
	if ids := ListStreamIDsFromPersistentRegistry(root, cov85StreamKind); len(ids) != 0 {
		t.Fatalf("incomplete entries were registered: %v", ids)
	}
	if err := BatchAppendStreamLocationsToRegistry(root, cov85StreamKind, []StreamLocationEntry{{ID: "CSK-skip"}, {ID: "CSK-ok", Loc: "/seg::2"}}); err != nil {
		t.Fatalf("mixed batch: %v", err)
	}
	if loc := StreamLocationFromPersistentRegistry(root, cov85StreamKind, "CSK-ok"); loc != "/seg::2" {
		t.Fatalf("location = %q, want /seg::2", loc)
	}
}

func TestStreamRegistry_MergesIntoCachedSnapshotWithNilMaps(t *testing.T) {
	root := cov85StreamRoot(t)
	snap := &streamRegistrySnapshot{}
	streamRegistryMu.Lock()
	streamRegistryCache[streamRegistryCacheKey(root, cov85StreamKind)] = snap
	streamRegistryMu.Unlock()

	if err := AppendStreamLocationToRegistry(root, cov85StreamKind, "CSK-a", "/seg::0"); err != nil {
		t.Fatalf("append: %v", err)
	}
	if loc, ok := snap.getLoc("CSK-a"); !ok || loc != "/seg::0" {
		t.Fatalf("cached loc = %q,%v; want /seg::0", loc, ok)
	}
	snap.mu.Lock()
	snap.deleted = nil
	snap.mu.Unlock()
	if err := BatchAddStreamDeletedIDs(root, cov85StreamKind, []string{"", "CSK-a"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !snap.isDeleted("CSK-a") || snap.isDeleted("") {
		t.Fatal("cached snapshot must mark CSK-a deleted and ignore the empty id")
	}
}

func TestOldestStreamIDsFromPersistentRegistry_EmptyAndUnlimited(t *testing.T) {
	root := cov85StreamRoot(t)
	if ids := OldestStreamIDsFromPersistentRegistry(root, cov85StreamKind, 5); len(ids) != 0 {
		t.Fatalf("empty registry = %v", ids)
	}
	for _, id := range []string{"CSK-3", "CSK-1", "CSK-2"} {
		if err := AppendStreamLocationToRegistry(root, cov85StreamKind, id, "/seg::"+id); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	got := OldestStreamIDsFromPersistentRegistry(root, cov85StreamKind, 0)

	if !slices.Equal(got, []string{"CSK-1", "CSK-2", "CSK-3"}) {
		t.Fatalf("unlimited oldest = %v, want all ids sorted", got)
	}
}

func TestStreamRegistry_EmptyKeysAndUnterminatedFields(t *testing.T) {
	if snap := loadStreamRegistrySnapshot("", cov85StreamKind); snap != nil {
		t.Fatal("snapshot without project root must be nil")
	}
	if got := extractJSONStringFieldFast([]byte(`{"id":"CSK-unterminated`), []byte(`"id":"`)); got != "" {
		t.Fatalf("unterminated field = %q, want empty", got)
	}
}
