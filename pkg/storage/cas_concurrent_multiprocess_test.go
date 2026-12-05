package storage_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestCASConcurrentUpdateHelperProcess is the subprocess worker invoked by
// TestCASConcurrentUpdate_MultiProcess8Writers_NoDataLossOrExtraBlobs.
func TestCASConcurrentUpdateHelperProcess(t *testing.T) {
	if os.Getenv("ZQK_CAS_MULTIPROC_HELPER") != "1" {
		return
	}
	kindDir := os.Getenv("ZQK_CAS_HELPER_KIND_DIR")
	objectID := os.Getenv("ZQK_CAS_HELPER_OBJECT_ID")
	workerID := os.Getenv("ZQK_CAS_HELPER_WORKER_ID")
	iters, err := strconv.Atoi(os.Getenv("ZQK_CAS_HELPER_ITERS"))
	if err != nil || iters <= 0 {
		t.Fatalf("invalid ZQK_CAS_HELPER_ITERS: %v", err)
	}

	cas := filecas.NewContentAddressableStorage(kindDir, "goal")
	cas.SetPostSyncCallback(func(string, string, string, string) error { return nil })

	for i := range iters {
		payload := fmt.Appendf(nil, "id: %s\nkind: goal\ntitle: concurrent %s iter %d\nstatus: planned\n", objectID, workerID, i)
		if err := cas.Update(objectID, payload); err != nil {
			t.Fatalf("worker %s iter %d Update failed: %v", workerID, i, err)
		}
	}
}

// TestCASConcurrentUpdate_MultiProcess8Writers_NoDataLossOrExtraBlobs reproduces GitHub #1534:
// 8 concurrent OS processes repeatedly updating the SAME CAS object ID.
// Every process must serialize cleanly under cross-process flock (no split-inode race),
// and after all 8 finish the object must exist on Get/Read with exactly 1 live .yaml blob.
func TestCASConcurrentUpdate_MultiProcess8Writers_NoDataLossOrExtraBlobs(t *testing.T) {
	kindDir := filepath.Join(t.TempDir(), ".zqk", "process", "goal")
	if err := fileutil.MkdirAll(kindDir, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	cas := filecas.NewContentAddressableStorage(kindDir, "goal")
	cas.SetPostSyncCallback(func(string, string, string, string) error { return nil })

	objectID := "GOAL-MULTIPROC-RACE-1534"
	initial := []byte("id: GOAL-MULTIPROC-RACE-1534\nkind: goal\ntitle: initial\nstatus: planned\n")
	if err := cas.Update(objectID, initial); err != nil {
		t.Fatalf("initial Update failed: %v", err)
	}

	const workers = 8
	const iters = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for w := range workers {
		workerID := w
		wg.Add(1)
		goroutinelabels.NewGoroutine("cas_multiproc_1534_test", "spawn concurrent CAS update subprocess").StartSimple(func() {
			defer wg.Done()
			cmd := testkit.ManagedCommand(t, t.Context(), os.Args[0], "-test.run=^TestCASConcurrentUpdateHelperProcess$")
			cmd.Env = append(os.Environ(),
				"ZQK_CAS_MULTIPROC_HELPER=1",
				"ZQK_CAS_HELPER_KIND_DIR="+kindDir,
				"ZQK_CAS_HELPER_OBJECT_ID="+objectID,
				"ZQK_CAS_HELPER_WORKER_ID="+strconv.Itoa(workerID),
				"ZQK_CAS_HELPER_ITERS="+strconv.Itoa(iters),
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				errCh <- fmt.Errorf("worker %d failed: %w\noutput:\n%s", workerID, err, string(out))
			}
		})
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("multi-process concurrent Update failed: %v", err)
	}

	// Verify the object still exists via a fresh CAS instance (simulating a new CLI process).
	freshCAS := filecas.NewContentAddressableStorage(kindDir, "goal")
	finalHash, err := freshCAS.GetHashForID(objectID)
	if err != nil {
		t.Fatalf("GetHashForID failed after 8-process concurrent updates: %v", err)
	}
	finalBlob := filepath.Join(kindDir, finalHash+".yaml")
	if !fileutil.Exists(finalBlob) {
		t.Fatalf("expected live blob %s to exist after 8-process updates", finalBlob)
	}
	data, err := freshCAS.Read(objectID)
	if err != nil {
		t.Fatalf("Read(%s) failed after 8-process concurrent updates: %v", objectID, err)
	}
	if !strings.Contains(string(data), "title: concurrent ") {
		t.Fatalf("expected one of the concurrent titles, got:\n%s", string(data))
	}

	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	var yamlFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".yaml") {
			yamlFiles = append(yamlFiles, entry.Name())
		}
	}
	if len(yamlFiles) != 1 {
		t.Fatalf("expected exactly 1 live .yaml blob after 8-process concurrent updates, got %d: %v", len(yamlFiles), yamlFiles)
	}
}
