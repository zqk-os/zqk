package agentidle

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileStore_AccumulateRollsBackOnSaveFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Make the target file path a directory so atomic rename fails.
	blockingDir := filepath.Join(dir, "idle.json")
	if err := fileutil.MkdirAll(blockingDir, paths.DirPerm750); err != nil {
		t.Fatalf("mkdir blocking dir: %v", err)
	}

	fs := &FileStore{
		filePath: blockingDir,
		records: map[string]time.Duration{
			"a1:t1": 5 * time.Second,
		},
	}

	if err := fs.Accumulate("a1", "t1", 10*time.Second); err == nil {
		t.Fatal("expected Accumulate error when target is a directory")
	}
	got, err := fs.GetIdleTime("a1", "t1")
	if err != nil {
		t.Fatalf("GetIdleTime: %v", err)
	}
	if got != 5*time.Second {
		t.Fatalf("expected rollback to 5s, got %v", got)
	}

	// New key that fails to save must not remain in memory.
	if err := fs.Accumulate("a2", "t2", 7*time.Second); err == nil {
		t.Fatal("expected Accumulate error for new key")
	}
	recs, err := fs.GetAllRecords()
	if err != nil {
		t.Fatalf("GetAllRecords: %v", err)
	}
	if _, exists := recs["a2:t2"]; exists {
		t.Fatalf("expected failed new key to be rolled back, found in %+v", recs)
	}

	// Verify no orphan temp files remain in dir.
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("found orphan temp file: %s", e.Name())
		}
	}
}

func TestFileStore_ConcurrentAccumulatePreservesTotalAnd0600Perms(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	storePath := filepath.Join(dir, "idle.json")
	fs, err := NewFileStore(storePath)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}

	const workers = 6
	const iters = 5
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		goroutinelabels.NewGoroutine("agentidle.test", "concurrent accumulate").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				if err := fs.Accumulate("agent-c", "task-c", time.Second); err != nil {
					t.Errorf("Accumulate: %v", err)
				}
			}
		})
	}
	wg.Wait()

	want := time.Duration(workers*iters) * time.Second
	reloaded, err := NewFileStore(storePath)
	if err != nil {
		t.Fatalf("reload NewFileStore: %v", err)
	}
	got, err := reloaded.GetIdleTime("agent-c", "task-c")
	if err != nil {
		t.Fatalf("GetIdleTime: %v", err)
	}
	if got != want {
		t.Fatalf("persisted total = %v, want %v", got, want)
	}

	info, err := fileutil.Stat(storePath)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("store file perms = %o, want %o", perm, paths.FilePerm600)
	}
}

func TestCleanupTempFile_JoinsRemovalFailureExplicitly(t *testing.T) {
	t.Parallel()

	nonEmptyDir := filepath.Join(t.TempDir(), "nonempty.tmp")
	if err := fileutil.MkdirAll(nonEmptyDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile child: %v", err)
	}

	opErr := errors.New("injected save error")
	joined := cleanupTempFile(nonEmptyDir, opErr)
	if !errors.Is(joined, opErr) {
		t.Fatalf("expected joined error to wrap original error, got %v", joined)
	}
	if !strings.Contains(joined.Error(), "cleanup tmp idle store file") {
		t.Fatalf("expected joined error to mention cleanup failure, got %v", joined)
	}
}
