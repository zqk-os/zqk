package id_generation

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerator_CollectExistingIDs_Boundaries(t *testing.T) {
	dir := t.TempDir()
	// Subdirectory and non-YAML file should be skipped; .yaml and .yml collected.
	if err := fileutil.MkdirAll(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"ignore.txt", "BLI-001.yaml", "BLI-002.yml"} {
		if err := fileutil.WriteFile(filepath.Join(dir, name), []byte("id: x\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
	}

	g := NewGenerator(nil, dir)
	ids, err := g.collectExistingIDs(dir, "backlog_item")
	if err != nil {
		t.Fatalf("collectExistingIDs error: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 YAML IDs, got %v", ids)
	}

	// Passing a regular file as kindDir returns a ReadDir error.
	notADir := filepath.Join(dir, "not_a_dir")
	if err := fileutil.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := g.collectExistingIDs(notADir, "backlog_item"); err == nil {
		t.Fatal("expected error when kindDir is a regular file")
	}
}

func TestBatchIDGenerator_CachedMaxSequenceAndScanBoundaries(t *testing.T) {
	dir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(dir, "nested"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"readme.txt", "COV-003.yaml", "COV-007.yml"} {
		if err := fileutil.WriteFile(filepath.Join(dir, name), []byte("id: x\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
	}

	// Scan with both filesystem files and CAS provider returning higher sequence.
	casProvider := func(_ context.Context, _, _, _ string) ([]string, error) {
		return []string{"COV-012", "OTHER-999"}, nil
	}
	gen := NewBatchIDGeneratorWithCAS(context.Background(), dir, "test_kind", "COV", 3, 1, casProvider)

	// Cache miss initially.
	if got := gen.getCachedMaxSequence(); got != -1 {
		t.Fatalf("expected -1 on cache miss, got %d", got)
	}

	maxSeq, err := gen.GetMaxSequence()
	if err != nil {
		t.Fatalf("GetMaxSequence error: %v", err)
	}
	if maxSeq != 12 {
		t.Fatalf("expected maxSeq=12 from CAS provider, got %d", maxSeq)
	}

	// Second generator on same dir+prefix should hit fresh cache via getCachedMaxSequence.
	gen2 := NewBatchIDGenerator(context.Background(), dir, "test_kind", "COV", 3, 1)
	if got := gen2.getCachedMaxSequence(); got != 12 {
		t.Fatalf("expected cached maxSeq=12, got %d", got)
	}
	maxSeq2, err := gen2.GetMaxSequence()
	if err != nil {
		t.Fatalf("GetMaxSequence(cached) error: %v", err)
	}
	if maxSeq2 != 12 {
		t.Fatalf("expected cached maxSeq2=12, got %d", maxSeq2)
	}

	// Mark cache entry stale and verify getCachedMaxSequence returns -1.
	cacheKey := dir + ":COV"
	dirScanCacheLock.Lock()
	if entry, ok := dirScanCache[cacheKey]; ok {
		entry.mu.Lock()
		entry.scanTime = time.Now().Add(-dirScanConfig.CacheTTL - time.Second)
		entry.mu.Unlock()
	}
	dirScanCacheLock.Unlock()

	if got := gen2.getCachedMaxSequence(); got != -1 {
		t.Fatalf("expected -1 on stale cache, got %d", got)
	}

	// Fast-path cache hit in scanDirectory keyed by kindDir.
	fastDir := t.TempDir()
	fastKey := fastDir + ":FAST"
	dirScanCacheLock.Lock()
	dirScanCache[fastKey] = &dirScanResult{maxSequence: 42, scanTime: time.Now()}
	dirScanCacheLock.Unlock()
	t.Cleanup(func() {
		dirScanCacheLock.Lock()
		delete(dirScanCache, fastKey)
		dirScanCacheLock.Unlock()
	})
	genFast := NewBatchIDGenerator(context.Background(), fastDir, "test_kind", "FAST", 3, 1)
	if err := genFast.scanDirectory(); err != nil {
		t.Fatalf("scanDirectory(fast-path) error: %v", err)
	}
	if genFast.GetLastSequence() != 42 {
		t.Fatalf("expected lastSequence=42 from fast-path cache, got %d", genFast.GetLastSequence())
	}

	// Empty directory with startAt=5 returns startAt-1 (4).
	emptyDir := t.TempDir()
	genEmpty := NewBatchIDGenerator(context.Background(), emptyDir, "test_kind", "EMP", 3, 5)
	emptyMax, err := genEmpty.GetMaxSequence()
	if err != nil {
		t.Fatalf("GetMaxSequence(empty) error: %v", err)
	}
	if emptyMax != 4 {
		t.Fatalf("expected emptyMax=4 (startAt-1), got %d", emptyMax)
	}

	// Cancelled context returns cancellation error from scanDirectory.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	genCancel := NewBatchIDGenerator(cancelledCtx, t.TempDir(), "test_kind", "CNC", 3, 1)
	if _, err := genCancel.GetMaxSequence(); err == nil {
		t.Fatal("expected error for cancelled context in GetMaxSequence")
	}

	// Non-retryable ReadDir error (regular file as kindDir) fails immediately.
	filePath := filepath.Join(t.TempDir(), "file.yaml")
	if err := fileutil.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	genBadDir := NewBatchIDGenerator(context.Background(), filePath, "test_kind", "BAD", 3, 1)
	if _, err := genBadDir.GetMaxSequence(); err == nil {
		t.Fatal("expected error when kindDir is a regular file")
	}
}

func TestAllocateSequenceRange_Boundaries(t *testing.T) {
	// Empty dir fails.
	if _, err := AllocateSequenceRange("", "TST", 3, 1, 1, nil); err == nil {
		t.Fatal("expected error for empty dir")
	}

	// Non-existent dir fails open.
	if _, err := AllocateSequenceRange(filepath.Join(t.TempDir(), "missing", "nested"), "TST", 3, 1, 1, nil); err == nil {
		t.Fatal("expected error for non-existent directory")
	}

	// count <= 0 defaults to 1, empty prefix uses fallback "seq" filename.
	dir := t.TempDir()
	ids, err := AllocateSequenceRange(dir, "", 0, 1, 0, nil)
	if err != nil {
		t.Fatalf("AllocateSequenceRange(empty prefix, count=0) error: %v", err)
	}
	if len(ids) != 1 || ids[0] != "1" {
		t.Fatalf("expected [\"1\"], got %v", ids)
	}

	// Corrupt/negative sequence file content resets to 0 and respects startAt + seedMax.
	seqPath := filepath.Join(dir, sequenceFilePrefix+"NEG"+sequenceFileSuffix)
	if err := fileutil.WriteFile(seqPath, []byte("-5\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ids, err = AllocateSequenceRange(dir, "NEG", 3, 10, 2, nil)
	if err != nil {
		t.Fatalf("AllocateSequenceRange(negative seq) error: %v", err)
	}
	if len(ids) != 2 || ids[0] != "NEG-010" || ids[1] != "NEG-011" {
		t.Fatalf("expected [NEG-010 NEG-011], got %v", ids)
	}

	// Non-numeric sequence file content falls back to 0 + seedMax.
	seqPathBad := filepath.Join(dir, sequenceFilePrefix+"BAD"+sequenceFileSuffix)
	if err := fileutil.WriteFile(seqPathBad, []byte("not-an-int\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ids, err = AllocateSequenceRange(dir, "BAD-", 3, 1, 1, func() (int, error) { return 25, nil })
	if err != nil {
		t.Fatalf("AllocateSequenceRange(corrupt seq) error: %v", err)
	}
	if len(ids) != 1 || ids[0] != "BAD-026" {
		t.Fatalf("expected [BAD-026], got %v", ids)
	}
}

func TestQueueManager_IsDrainedAndPendingCount(t *testing.T) {
	// ci-retrigger: fresh head SHA after Actions startup_failure storm

	qm := NewQueueManager(context.Background())
	t.Cleanup(qm.Stop)

	dir := t.TempDir()
	q := qm.GetOrCreateQueue(dir, "test_kind", "QMG", 3, 1, 10)
	// Drain the queue below threshold so NeedsRefill() == true.
	for q.Size() > 0 {
		if _, err := q.Pop(); err != nil {
			t.Fatalf("Pop error: %v", err)
		}
	}

	if qm.GetPendingCount() < 1 {
		t.Fatalf("expected pending count >= 1 after emptying queue, got %d", qm.GetPendingCount())
	}
	if qm.IsDrained() {
		t.Fatal("expected IsDrained() == false when queue needs refill")
	}

	// Refill and drain with a short deadline.
	if err := q.ForceRefill(context.Background()); err != nil {
		t.Fatalf("ForceRefill error: %v", err)
	}
	if q.NeedsRefill() {
		t.Fatalf("expected queue above min after ForceRefill, size=%d", q.Size())
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := qm.Drain(drainCtx); err != nil {
		t.Fatalf("Drain error: %v", err)
	}
	drainTimer := time.NewTimer(2 * time.Second)
	defer drainTimer.Stop()
	drainTicker := time.NewTicker(10 * time.Millisecond)
	defer drainTicker.Stop()
	for {
		if qm.IsDrained() {
			return
		}
		select {
		case <-drainTimer.C:
			t.Fatalf("expected IsDrained() == true after ForceRefill and Drain (size=%d pending=%d)", q.Size(), qm.GetPendingCount())
		case <-drainTicker.C:
		}
	}
}

func TestQueueManager_DrainResetsWorkerRunningOnEarlyExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	qm := NewQueueManager(ctx)
	t.Cleanup(qm.Stop)

	// Simulate workerRunning set just as context cancels so StartWithContext exits
	// before invoking the worker body's defer.
	qm.workerRunning.Store(1)
	cancel()

	drainCtx, drainCancel := context.WithTimeout(context.Background(), time.Second)
	defer drainCancel()
	if err := qm.Drain(drainCtx); err != nil {
		t.Fatalf("Drain error: %v", err)
	}
	if qm.IsWorkerRunning() {
		t.Fatal("expected IsWorkerRunning() == false after Drain")
	}
	if !qm.IsDrained() {
		t.Fatal("expected IsDrained() == true after Drain")
	}
}

func TestBatchIDGenerator_SetSequenceFileDirAndGenerateBatch(t *testing.T) {
	dir := t.TempDir()
	seqDir := t.TempDir()
	gen := NewBatchIDGenerator(context.Background(), dir, "test_kind", "SEQ", 3, 1)
	gen.SetSequenceFileDir(seqDir)

	ids, err := gen.GenerateBatchIDs(3)
	if err != nil {
		t.Fatalf("GenerateBatchIDs error: %v", err)
	}
	if len(ids) != 3 || ids[0] != "SEQ-001" || ids[2] != "SEQ-003" {
		t.Fatalf("unexpected batch IDs: %v", ids)
	}

	// Zero/negative count clamps to 1 via AllocateSequenceRange.
	clampedIDs, err := gen.GenerateBatchIDs(0)
	if err != nil {
		t.Fatalf("GenerateBatchIDs(0) error: %v", err)
	}
	if len(clampedIDs) != 1 || clampedIDs[0] != "SEQ-004" {
		t.Fatalf("expected [SEQ-004] for count=0 clamp, got %v", clampedIDs)
	}
}
