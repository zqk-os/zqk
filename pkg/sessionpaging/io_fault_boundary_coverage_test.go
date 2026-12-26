package sessionpaging

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newBlockedStateRoot(t *testing.T) string {
	t.Helper()
	blockedRoot := t.TempDir()
	stateFile := paths.StateDirPath(blockedRoot)
	if err := fileutil.MkdirAll(filepath.Dir(stateFile), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state parent: %v", err)
	}
	if err := fileutil.WriteStandardFile(stateFile, []byte("file-blocks-dir")); err != nil {
		t.Fatalf("write blocking state file: %v", err)
	}
	return blockedRoot
}

func TestStore_IOFaultAndEmptyPageIDBoundaries(t *testing.T) {
	t.Parallel()

	// Empty pageID triggers ErrEmptyPageID in validateIDs.
	okStore, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := okStore.Put("sess-1", "   ", []byte("x")); !errors.Is(err, ErrEmptyPageID) {
		t.Fatalf("Put blank pageID = %v, want ErrEmptyPageID", err)
	}
	if _, err := okStore.Get("sess-1", ""); !errors.Is(err, ErrEmptyPageID) {
		t.Fatalf("Get empty pageID = %v, want ErrEmptyPageID", err)
	}

	// File blocking state dir causes EnsureDir / ReadDir / WalkDir ENOTDIR errors on darwin & linux.
	blockedStore, err := NewStore(newBlockedStateRoot(t))
	if err != nil {
		t.Fatalf("NewStore blocked: %v", err)
	}
	if err := blockedStore.Put("sess-1", "p1", []byte("data")); err == nil {
		t.Fatal("expected Put error when .zqk is a regular file")
	}
	if _, err := blockedStore.Get("sess-1", "p1"); err == nil {
		t.Fatal("expected Get error when .zqk is a regular file")
	}
	if _, err := blockedStore.ListPageIDs("sess-1"); err == nil {
		t.Fatal("expected ListPageIDs error when .zqk is a regular file")
	}
	if err := blockedStore.evictOldest("sess-1"); err == nil {
		t.Fatal("expected evictOldest error when .zqk is a regular file")
	}
}

func TestStore_DirectoryCollisionAtPagePath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Resolve target page path and plant a directory there so WriteDurableSecureFile and ReadFile fail with EISDIR.
	pagePath, err := store.pagePath("sess-dir", "colliding-page")
	if err != nil {
		t.Fatalf("pagePath: %v", err)
	}
	if err := fileutil.MkdirAll(pagePath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir colliding page path: %v", err)
	}

	if err := store.Put("sess-dir", "colliding-page", []byte("payload")); err == nil {
		t.Fatal("expected Put error when target page path is a directory")
	}
	if _, err := store.Get("sess-dir", "colliding-page"); err == nil || errors.Is(err, ErrPageNotFound) {
		t.Fatalf("expected non-ErrPageNotFound IO error on Get directory collision, got %v", err)
	}
}

func TestColdStore_IOFaultAndEvictFailureBoundaries(t *testing.T) {
	t.Parallel()

	// File blocking state dir provokes episodePath EnsureDir errors in Put, Recall, and EvictHotToCold.
	blockedCold, err := NewColdStore(newBlockedStateRoot(t))
	if err != nil {
		t.Fatalf("NewColdStore blocked: %v", err)
	}
	if err := blockedCold.Put("sess-1", "ep-1", []byte("data")); err == nil {
		t.Fatal("expected ColdStore.Put error when .zqk is a regular file")
	}
	if _, err := blockedCold.Recall("sess-1", "ep-1"); err == nil {
		t.Fatal("expected ColdStore.Recall error when .zqk is a regular file")
	}

	// EvictHotToCold propagates cold.Put failure while hot store is valid.
	hot, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore hot: %v", err)
	}
	if err := hot.Put("sess-1", "ep-1", []byte("hot-data")); err != nil {
		t.Fatalf("hot.Put: %v", err)
	}
	if _, err := EvictHotToCold(hot, blockedCold, "sess-1", "ep-1"); err == nil {
		t.Fatal("expected EvictHotToCold to fail when cold.Put fails")
	}

	// Directory at episode file path triggers non-ErrEpisodeNotFound ReadFile error in Recall.
	cold, err := NewColdStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewColdStore: %v", err)
	}
	epPath, err := cold.episodePath("sess-1", "ep-dir")
	if err != nil {
		t.Fatalf("episodePath: %v", err)
	}
	if err := fileutil.MkdirAll(epPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir colliding episode path: %v", err)
	}
	if _, err := cold.Recall("sess-1", "ep-dir"); err == nil || errors.Is(err, ErrEpisodeNotFound) {
		t.Fatalf("expected non-ErrEpisodeNotFound IO error on Recall directory collision, got %v", err)
	}
}
