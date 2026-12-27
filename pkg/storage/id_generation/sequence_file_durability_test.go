package id_generation

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func installCountingSequenceSyncer(t *testing.T, failWith error) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	orig := syncSequenceFileFn
	syncSequenceFileFn = func(f *fileutil.File) error {
		calls.Add(1)
		if failWith != nil {
			return failWith
		}
		return f.Sync()
	}
	t.Cleanup(func() { syncSequenceFileFn = orig })
	return &calls
}

func allocateSequenceIDs(t *testing.T, dir, prefix string, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		got, err := AllocateSequenceRange(dir, prefix, 0, 1, 1, nil)
		if err != nil {
			t.Fatalf("AllocateSequenceRange(%s) #%d: %v", prefix, i, err)
		}
		ids = append(ids, got...)
	}
	return ids
}

func readSequenceCounter(t *testing.T, dir, prefix string) string {
	t.Helper()
	seqPath, err := resolveSequenceFilePath(dir, prefix)
	if err != nil {
		t.Fatalf("resolveSequenceFilePath: %v", err)
	}
	data, err := fileutil.ReadFile(seqPath)
	if err != nil {
		t.Fatalf("read sequence file: %v", err)
	}
	return strings.TrimSpace(string(data))
}

// GH #3519: bulk init allocated one audit ID per seeded object, and every allocation paid an
// F_FULLFSYNC on the shared sequence file. Inside a deferred scope the sync count is bounded by
// the number of distinct sequence files, not the number of IDs.
func TestDeferredSequenceSync_BoundsSyncsToOnePerSequenceFile(t *testing.T) {
	syncs := installCountingSequenceSyncer(t, nil)
	dir := t.TempDir()

	release := AcquireDeferredSequenceSync()
	if !IsSequenceSyncDeferred() {
		t.Fatal("IsSequenceSyncDeferred must be true inside the scope")
	}
	audIDs := allocateSequenceIDs(t, dir, "AUD", 150)
	chaIDs := allocateSequenceIDs(t, dir, "CHA", 50)
	if got := syncs.Load(); got != 0 {
		t.Fatalf("deferred scope issued %d sequence fsyncs during allocation, want 0", got)
	}
	if got := readSequenceCounter(t, dir, "AUD"); got != "150" {
		t.Fatalf("deferred write must stay visible to other openers: counter=%q, want 150", got)
	}

	if err := release(); err != nil {
		t.Fatalf("release barrier: %v", err)
	}
	if got := syncs.Load(); got != 2 {
		t.Fatalf("barrier issued %d sequence fsyncs, want exactly 2 (one per sequence file)", got)
	}
	if IsSequenceSyncDeferred() {
		t.Fatal("IsSequenceSyncDeferred must be false after release")
	}
	if audIDs[0] != "AUD-1" || audIDs[149] != "AUD-150" || chaIDs[49] != "CHA-50" {
		t.Fatalf("unexpected ID range: first=%s last=%s cha_last=%s", audIDs[0], audIDs[149], chaIDs[49])
	}
	if err := release(); err != nil || syncs.Load() != 2 {
		t.Fatalf("second release must be a no-op: err=%v syncs=%d", err, syncs.Load())
	}
}

func TestDeferredSequenceSync_DurabilityStillEnforcedOutsideScope(t *testing.T) {
	syncs := installCountingSequenceSyncer(t, nil)
	dir := t.TempDir()

	allocateSequenceIDs(t, dir, "AUD", 5)
	if got := syncs.Load(); got != 5 {
		t.Fatalf("outside a deferred scope every allocation must fsync: got %d syncs, want 5", got)
	}

	release := AcquireDeferredSequenceSync()
	allocateSequenceIDs(t, dir, "AUD", 5)
	if err := release(); err != nil {
		t.Fatalf("release barrier: %v", err)
	}
	allocateSequenceIDs(t, dir, "AUD", 3)
	if got := syncs.Load(); got != 5+1+3 {
		t.Fatalf("got %d syncs, want 9 (5 direct + 1 barrier + 3 direct after scope)", got)
	}
}

func TestDeferredSequenceSync_NestedScopesFlushOnLastRelease(t *testing.T) {
	syncs := installCountingSequenceSyncer(t, nil)
	dir := t.TempDir()

	outer := AcquireDeferredSequenceSync()
	inner := AcquireDeferredSequenceSync()
	allocateSequenceIDs(t, dir, "AUD", 10)
	if err := inner(); err != nil {
		t.Fatalf("inner release: %v", err)
	}
	if err := inner(); err != nil {
		t.Fatalf("repeated inner release: %v", err)
	}
	if !IsSequenceSyncDeferred() || syncs.Load() != 0 {
		t.Fatalf("inner release must not end the outer scope: deferred=%v syncs=%d", IsSequenceSyncDeferred(), syncs.Load())
	}
	if err := outer(); err != nil {
		t.Fatalf("outer release: %v", err)
	}
	if syncs.Load() != 1 {
		t.Fatalf("last release must flush once, got %d syncs", syncs.Load())
	}
}

func TestDeferredSequenceSync_BarrierFailsClosed(t *testing.T) {
	errDisk := errors.New("injected fsync failure")
	syncs := installCountingSequenceSyncer(t, errDisk)
	dir := t.TempDir()

	release := AcquireDeferredSequenceSync()
	allocateSequenceIDs(t, dir, "AUD", 3)
	err := release()
	if !errors.Is(err, errDisk) {
		t.Fatalf("barrier must surface the fsync failure, got %v", err)
	}
	if !strings.Contains(err.Error(), ConstSyncSequenceFile) {
		t.Fatalf("barrier error must name the sequence file sync, got %v", err)
	}
	if _, allocErr := AllocateSequenceRange(dir, "AUD", 0, 1, 1, nil); !errors.Is(allocErr, errDisk) {
		t.Fatalf("allocation outside the scope must fail closed on fsync failure, got %v", allocErr)
	}
	if syncs.Load() != 2 {
		t.Fatalf("got %d sync attempts, want 2 (barrier + direct allocation)", syncs.Load())
	}
}

func TestDeferredSequenceSync_ReusesOneDescriptorAndSeesExternalWriters(t *testing.T) {
	installCountingSequenceSyncer(t, nil)
	dir := t.TempDir()
	seqPath, err := resolveSequenceFilePath(dir, "AUD")
	if err != nil {
		t.Fatalf("resolveSequenceFilePath: %v", err)
	}

	release := AcquireDeferredSequenceSync()
	allocateSequenceIDs(t, dir, "AUD", 2)
	cached := cachedSequenceFile(seqPath)
	if cached == nil {
		t.Fatal("deferred scope must cache the sequence file descriptor")
	}
	// Another process advances the counter in place; the cached descriptor must re-read it.
	if err := fileutil.WriteFile(seqPath, []byte("500\n"), 0o600); err != nil {
		t.Fatalf("external counter write: %v", err)
	}
	ids := allocateSequenceIDs(t, dir, "AUD", 1)
	if ids[0] != "AUD-501" {
		t.Fatalf("allocation after external write = %s, want AUD-501", ids[0])
	}
	if cachedSequenceFile(seqPath) != cached {
		t.Fatal("allocations inside the scope must reuse the cached descriptor")
	}
	if err := release(); err != nil {
		t.Fatalf("release barrier: %v", err)
	}
	if cachedSequenceFile(seqPath) != nil {
		t.Fatal("release must drop the cached descriptor")
	}
	if _, err := cached.Write([]byte("x")); err == nil {
		t.Fatal("release must close the cached descriptor")
	}
	if got := readSequenceCounter(t, dir, "AUD"); got != "501" {
		t.Fatalf("counter after release = %q, want 501", got)
	}
}

func TestDeferredSequenceSync_ConcurrentAllocationStaysUnique(t *testing.T) {
	syncs := installCountingSequenceSyncer(t, nil)
	dir := t.TempDir()
	const workers, perWorker = 16, 20

	release := AcquireDeferredSequenceSync()
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := make(map[string]struct{}, workers*perWorker)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("sequence_durability_test", "deferred concurrent allocation").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				ids, err := AllocateSequenceRange(dir, "AUD", 0, 1, 1, nil)
				if err != nil {
					t.Errorf("AllocateSequenceRange: %v", err)
					return
				}
				mu.Lock()
				seen[ids[0]] = struct{}{}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if err := release(); err != nil {
		t.Fatalf("release barrier: %v", err)
	}
	if len(seen) != workers*perWorker {
		t.Fatalf("got %d unique IDs, want %d", len(seen), workers*perWorker)
	}
	if syncs.Load() != 1 {
		t.Fatalf("got %d syncs for %d allocations, want 1", syncs.Load(), workers*perWorker)
	}
}
