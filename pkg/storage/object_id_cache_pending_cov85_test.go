package storage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func resetCov85PendingJournals(t *testing.T) string {
	t.Helper()
	ResetObjectIDCachePendingForTest()
	t.Cleanup(ResetObjectIDCachePendingForTest)
	return t.TempDir()
}

func cov85PendingFilePath(root, id string) string {
	return filepath.Join(root, paths.ProcessDir, "goals", id+".yaml")
}

// breakCov85PendingCacheDir replaces .zqk/cache with a file so later journal writes fail
// while the already-loaded journal has no load error.
func breakCov85PendingCacheDir(t *testing.T, root string) {
	t.Helper()
	cacheDir := filepath.Dir(objectIDCachePendingPath(root))
	if err := fileutil.RemoveAll(cacheDir); err != nil {
		t.Fatalf("remove cache dir: %v", err)
	}
	if err := fileutil.WriteFile(cacheDir, []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("replace cache dir: %v", err)
	}
}

func TestObjectIDCachePending_EmptyRootOrIDIsNoOp(t *testing.T) {
	root := resetCov85PendingJournals(t)

	NoteObjectIDCachePending("", string(ObjectIDCachePendingOpUpdate), "GOAL-1", "goal", "", "r")
	NoteObjectIDCachePending(root, string(ObjectIDCachePendingOpUpdate), "", "goal", "", "r")
	ClearObjectIDCachePending("", "GOAL-1")
	ClearObjectIDCachePending(root, "")

	if IsObjectIDCachePending("", "GOAL-1") || IsObjectIDCachePending(root, "") {
		t.Fatal("empty root or id must never be pending")
	}
	if err := FlushObjectIDCachePending(""); err != nil {
		t.Fatalf("flush empty root: %v", err)
	}
	if got := ListObjectIDCachePending(""); got != nil {
		t.Fatalf("list for empty root = %v, want nil", got)
	}
	if _, err := fileutil.Stat(objectIDCachePendingPath(root)); !fileutil.IsNotExist(err) {
		t.Fatalf("no-op calls must not create a journal, stat err=%v", err)
	}
}

func TestObjectIDCachePending_UnknownOpRecordedAsUpdate(t *testing.T) {
	root := resetCov85PendingJournals(t)

	NoteObjectIDCachePending(root, "rename", "GOAL-op", "goal", cov85PendingFilePath(root, "GOAL-op"), "r")

	list := ListObjectIDCachePending(root)
	if len(list) != 1 || list[0].Op != ObjectIDCachePendingOpUpdate {
		t.Fatalf("pending = %+v, want one update entry", list)
	}
	ClearObjectIDCachePending(root, "GOAL-absent")
	if !IsObjectIDCachePending(root, "GOAL-op") {
		t.Fatal("clearing an absent id must leave other entries pending")
	}
}

func TestObjectIDCachePending_LoadsJournalWithoutEntries(t *testing.T) {
	root := resetCov85PendingJournals(t)
	path := objectIDCachePendingPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte(`{"generation": 7}`), paths.FilePerm644); err != nil {
		t.Fatalf("write journal: %v", err)
	}

	if gen := ObjectIDCachePendingGeneration(root); gen != 7 {
		t.Fatalf("generation = %d, want 7 from disk", gen)
	}
	NoteObjectIDCachePending(root, string(ObjectIDCachePendingOpInvalidate), "GOAL-gen", "goal", "", "r")
	if gen := ObjectIDCachePendingGeneration(root); gen != 8 {
		t.Fatalf("generation after note = %d, want 8", gen)
	}
}

func TestObjectIDCachePending_PersistFailureAfterLoadIsRetained(t *testing.T) {
	root := resetCov85PendingJournals(t)
	NoteObjectIDCachePending(root, string(ObjectIDCachePendingOpUpdate), "GOAL-ok", "goal", cov85PendingFilePath(root, "GOAL-ok"), "r")
	if err := ObjectIDCachePendingLastIOError(root); err != nil {
		t.Fatalf("healthy journal reported %v", err)
	}
	breakCov85PendingCacheDir(t, root)

	ClearObjectIDCachePending(root, "GOAL-ok")

	if ObjectIDCachePendingLastIOError(root) == nil {
		t.Fatal("persist failure after a clean load must be retained")
	}
}

func TestFlushObjectIDCachePending_ReturnsPersistFailure(t *testing.T) {
	root := resetCov85PendingJournals(t)
	release := AcquireSkipIndexUpdateWait()
	defer release()
	NoteObjectIDCachePending(root, string(ObjectIDCachePendingOpUpdate), "GOAL-defer", "goal", cov85PendingFilePath(root, "GOAL-defer"), "r")
	if err := fileutil.MkdirAll(filepath.Dir(objectIDCachePendingPath(root)), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	breakCov85PendingCacheDir(t, root)

	if err := FlushObjectIDCachePending(root); err == nil {
		t.Fatal("flush of a deferred journal must report the persist failure")
	}
	if err := FlushObjectIDCachePending(t.TempDir()); err != nil {
		t.Fatalf("flush of a root with no journal: %v", err)
	}
}
