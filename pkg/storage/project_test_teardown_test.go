package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIsProbableGitWorktreeRoot(t *testing.T) {
	tmp := t.TempDir()
	if IsProbableGitWorktreeRoot(tmp) {
		t.Fatal("empty temp dir should not look like a git worktree root")
	}
	gitPath := filepath.Join(tmp, paths.GitWorktreeMetadataEntry)
	if err := fileutil.WriteFile(gitPath, []byte("gitdir: ../.git/modules/foo\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write .git file: %v", err)
	}
	if !IsProbableGitWorktreeRoot(tmp) {
		t.Fatal("dir with .git file should be detected as git worktree root")
	}
}

func TestScrubProjectRootForTempCleanup_skipsGitWorktreeRoot(t *testing.T) {
	tmp := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(tmp, paths.GitWorktreeMetadataEntry), []byte("ref: refs/heads/main\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write .git: %v", err)
	}
	preserve := filepath.Join(tmp, "must_remain.txt")
	if err := fileutil.WriteFile(preserve, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	ScrubProjectRootForTempCleanup(tmp, 10, 25)
	if _, err := fileutil.Stat(preserve); err != nil {
		t.Fatalf("scrub must not remove siblings when .git present: %v", err)
	}
}

func TestRunProjectTestTeardown_skipsDestructiveStagesOnGitRoot(t *testing.T) {
	tmp := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(tmp, paths.GitWorktreeMetadataEntry), []byte("gitdir: ../.git\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write .git: %v", err)
	}
	docs := datacell.CellCASPrimaryDir(tmp, "x")
	if err := fileutil.MkdirAll(docs, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	zqkData := filepath.Join(tmp, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.MkdirAll(zqkData, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	marker := filepath.Join(tmp, "KEEP_ME")
	if err := fileutil.WriteFile(marker, []byte("ok"), paths.FilePerm644); err != nil {
		t.Fatalf("write: %v", err)
	}

	fs, err := NewFileObjectStorageForTest(tmp)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}

	defer func() { _ = fs.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = fs.Shutdown(ctx)
	})

	opts := TempProjectTeardown(tmp, fs)
	if err := RunProjectTestTeardown(opts); err != nil {
		t.Fatalf("RunProjectTestTeardown: %v", err)
	}
	if _, err := fileutil.Stat(marker); err != nil {
		t.Fatal("destructive teardown must not scrub a git worktree root")
	}
	if _, err := fileutil.Stat(docs); err != nil {
		t.Fatalf("strip must not run on git worktree root (%s should remain)", paths.ProcessDir)
	}
}

// TestRunProjectTestTeardown_scrubsWhenStripWithoutAggressive verifies SCRUB_PROJECT_ROOT runs whenever
// StripProcessArtifacts is true, so callers need not set AggressiveTempProjectCleanup to empty t.TempDir.
func TestRunProjectTestTeardown_scrubsWhenStripWithoutAggressive(t *testing.T) {
	tmp := t.TempDir()
	docs := datacell.CellCASPrimaryDir(tmp, "x")
	if err := fileutil.MkdirAll(docs, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	zqkData := filepath.Join(tmp, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.MkdirAll(zqkData, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	orphan := filepath.Join(tmp, "leftover.txt")
	if err := fileutil.WriteFile(orphan, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write: %v", err)
	}

	opts := ProjectTestTeardownOptions{
		ProjectRoot:                  tmp,
		StripProcessArtifacts:        true,
		AggressiveTempProjectCleanup: false,
		WALTimeout:                   2 * time.Second,
		ShutdownTimeout:              2 * time.Second,
	}
	if err := RunProjectTestTeardown(opts); err != nil {
		t.Fatalf("RunProjectTestTeardown: %v", err)
	}
	entries, err := fileutil.ReadDir(tmp)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty temp root after strip+scrub, remaining: %v", entries)
	}
}

func TestFileObjectStorage_RefusesMutationsAfterShutdown(t *testing.T) {
	tmp := t.TempDir()
	fs, err := NewFileObjectStorageForTest(tmp)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	if err := fs.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	dummyObj := map[string]any{
		"id":   "CRIT-SHUTDOWN-TEST",
		"kind": "criteria",
	}

	if err := fs.Create(ctx, secCtx, dummyObj); !errors.Is(err, ErrStorageClosed) {
		t.Errorf("Create after shutdown: want ErrStorageClosed, got %v", err)
	}

	if err := fs.Update(ctx, secCtx, "CRIT-SHUTDOWN-TEST", map[string]any{"status": "active"}); !errors.Is(err, ErrStorageClosed) {
		t.Errorf("Update after shutdown: want ErrStorageClosed, got %v", err)
	}

	if err := fs.Delete(ctx, secCtx, "CRIT-SHUTDOWN-TEST", false); !errors.Is(err, ErrStorageClosed) {
		t.Errorf("Delete after shutdown: want ErrStorageClosed, got %v", err)
	}
}

func TestRunProjectTestTeardown_DrainsAsyncAndDebounceTimers(t *testing.T) {
	tmp := t.TempDir()
	fs, err := NewFileObjectStorageForTest(tmp)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}

	scheduleReverseReferenceIndexPersist(tmp)
	scheduleHighVolumeEventCachePersist(tmp)

	opts := TempProjectTeardown(tmp, fs)
	if err := RunProjectTestTeardown(opts); err != nil {
		t.Fatalf("RunProjectTestTeardown: %v", err)
	}

	// Deterministically verify teardown cancelled both pending debounce persist timers and unbound tmp.
	if revRefPersistTimer.Load() != nil {
		t.Fatal("expected reverse-reference persist debounce timer to be cancelled and cleared")
	}
	hvePersistMu.Lock()
	hveTimerPending := hvePersistTimer != nil
	hvePersistMu.Unlock()
	if hveTimerPending {
		t.Fatal("expected high-volume event cache persist debounce timer to be cancelled and cleared")
	}
	if !isTestProjectRootUnbound(tmp) {
		t.Fatal("expected temp project root to be marked unbound after teardown")
	}
	entries, err := fileutil.ReadDir(tmp)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty temp root after teardown and debounce window, found: %v", entries)
	}
}
