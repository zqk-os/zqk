package id_generation

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestBatchGenerator_LegacyNilCtxAndScanPaths(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	// Nil context and prefix without trailing dash are normalized.
	gen := NewBatchIDGeneratorWithCAS(nil, tmpDir, "backlog_item", "NOPAD", 3, 5, nil) //nolint:staticcheck // intentionally testing nil ctx fallback
	if gen.GetLastSequence() != 4 {
		t.Fatalf("expected initial lastSequence 4, got %d", gen.GetLastSequence())
	}

	// Scan-based batch allocation when sequenceFileDir is cleared.
	gen.SetSequenceFileDir("")
	gen.scanThreshold = 2
	batch, err := gen.GenerateBatchIDs(0)
	if err != nil || len(batch) != 1 || batch[0] != "NOPAD-005" {
		t.Fatalf("expected clamped batch [NOPAD-005], got (%v, %v)", batch, err)
	}
	// Trigger rescan threshold path on subsequent batch.
	batch2, err := gen.GenerateBatchIDs(2)
	if err != nil || len(batch2) != 2 || batch2[0] != "NOPAD-006" {
		t.Fatalf("expected [NOPAD-006 NOPAD-007], got (%v, %v)", batch2, err)
	}

	// Invalid sequenceFileDir (points to regular file) must fail without scan fallback.
	blocker := filepath.Join(tmpDir, "blocker-file")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	gen.SetSequenceFileDir(blocker)
	if _, err := gen.GenerateBatchIDs(2); err == nil {
		t.Fatalf("expected error when sequenceFileDir is a regular file")
	}
	if _, err := gen.GenerateNextID(); err == nil {
		t.Fatalf("expected GenerateNextID error when sequenceFileDir is invalid")
	}
}

func TestBatchGenerator_LegacyRegistryAndQueuedFallback(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	// Legacy registry miss then fast-path hit.
	g1 := GetBatchIDGeneratorLegacy(context.Background(), tmpDir, "goal", "LEG", 3, 1)
	g2 := GetBatchIDGeneratorLegacy(context.Background(), tmpDir, "goal", "LEG", 3, 1)
	if g1 == nil || g1 != g2 {
		t.Fatalf("expected legacy registry to return same instance on fast-path hit")
	}

	// Queue-backed generator with nil ctx and drained queue falls back to direct generation.
	qGen := GetBatchIDGeneratorWithBufferAndCAS(nil, tmpDir, "goal", "QFB", 3, 1, 6, nil) //nolint:staticcheck // intentionally testing nil ctx fallback
	for {
		if _, err := qGen.queue.Pop(); err != nil {
			break
		}
	}
	id, err := qGen.GenerateNextID()
	if err != nil || !strings.HasPrefix(id, "QFB-") {
		t.Fatalf("expected fallback ID with QFB- prefix, got (%q, %v)", id, err)
	}
}

func TestBatchGeneratorScan_RetryBackoffTimeoutAndErrors(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// waitRetryBackoff: timer completes cleanly and cancelled context aborts early.
	if err := waitRetryBackoff(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("waitRetryBackoff success path failed: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitRetryBackoff(cancelCtx, time.Second); err == nil {
		t.Fatalf("expected waitRetryBackoff error on cancelled context")
	}

	// readDirWithTimeout: cancelled context, zero-timeout error, and non-directory error.
	cfg := DefaultDirectoryScanConfig()
	if _, _, retryable := readDirWithTimeout(cancelCtx, tmpDir, 0, cfg); retryable {
		t.Fatalf("expected cancelled context readDirWithTimeout not retryable")
	}
	tinyCfg := &DirectoryScanConfig{ReadDirTimeout: time.Nanosecond, RetryMaxAttempts: 1}
	_, readErr, retryable := readDirWithTimeout(context.Background(), tmpDir, 0, tinyCfg)
	if readErr != nil && !retryable {
		t.Fatalf("expected timeout error from readDirWithTimeout to be retryable, got %v", readErr)
	}

	// Regular file as kindDir causes non-retryable error in scanDirectory.
	fileAsDir := filepath.Join(tmpDir, "regular")
	if err := fileutil.WriteStandardFile(fileAsDir, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	gen := NewBatchIDGenerator(context.Background(), fileAsDir, "goal", "ERR", 3, 1)
	gen.ctx = nil
	if err := gen.scanDirectory(); err == nil {
		t.Fatalf("expected scanDirectory error when kindDir is a regular file")
	}

	// isRetryableReadDirError coverage across all branches.
	if isRetryableReadDirError(nil) {
		t.Fatalf("expected nil error not retryable")
	}
	if !isRetryableReadDirError(errors.New("i/o timeout")) || !isRetryableReadDirError(errors.New("temporary failure")) {
		t.Fatalf("expected timeout and temporary errors to be retryable")
	}
	if isRetryableReadDirError(errors.New("permission denied")) || isRetryableReadDirError(errors.New("unexpected error")) {
		t.Fatalf("expected permission and generic errors not retryable")
	}

	// maxSeqFromID: non-matching, smaller, and integer overflow.
	if got := gen.maxSeqFromID("OTHER-999", 5); got != 5 {
		t.Fatalf("expected 5 for non-matching ID, got %d", got)
	}
	if got := gen.maxSeqFromID("ERR-002", 5); got != 5 {
		t.Fatalf("expected 5 when parsed seq is smaller, got %d", got)
	}
	if got := gen.maxSeqFromID("ERR-999999999999999999999999999", 5); got != 5 {
		t.Fatalf("expected 5 on strconv overflow, got %d", got)
	}
}

func TestGenerator_NilCancelledAndBoundaryErrors(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	var nilGen *Generator
	if _, err := nilGen.GenerateNextID(context.Background(), "goal", StrategyConfig{}); err == nil {
		t.Fatalf("expected error on nil Generator")
	}
	if _, err := NewGenerator(nil, tmpDir).GenerateNextID(context.Background(), "goal", StrategyConfig{}); err == nil {
		t.Fatalf("expected error on nil idValidator")
	}

	gen := NewGenerator(validation.NewIDValidator(""), tmpDir)
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gen.GenerateNextID(cancelCtx, "goal", StrategyConfig{}); err == nil {
		t.Fatalf("expected error on cancelled context")
	}

	// Default strategy (empty Strategy) and explicit BufferSize field.
	if err := fileutil.MkdirAll(datacell.CellCASPrimaryDir(tmpDir, "goals"), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	id, err := gen.GenerateNextID(context.Background(), "goal", StrategyConfig{BufferSize: 4})
	if err != nil || !strings.HasPrefix(id, "GOAL-") {
		t.Fatalf("expected GOAL- ID with default strategy and BufferSize, got (%q, %v)", id, err)
	}

	// UUID strategy when kindDir is a regular file triggers collectExistingIDs error path.
	blockerRoot := filepath.Join(tmpDir, "blocker-root")
	processDir := datacell.CellCASPrimaryDir(blockerRoot, "goals")
	if err := fileutil.MkdirAll(filepath.Dir(processDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll parent: %v", err)
	}
	if err := fileutil.WriteStandardFile(processDir, []byte("not-a-dir")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	badGen := NewGenerator(validation.NewIDValidator(""), blockerRoot)
	if _, err := badGen.GenerateNextID(context.Background(), "goal", StrategyConfig{Strategy: "uuid"}); err == nil {
		t.Fatalf("expected collectExistingIDs failure when kindDir is a file")
	}
}

func TestGeneratorPool_HighVolumeDedicatedAndFullPool(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	pool := NewGeneratorPool(1, 1, 2)

	// First low-volume kind fills pool (maxPoolSize=1), second call hits pool reuse.
	g1, ded1 := pool.GetOrCreateGeneratorWithCAS(context.Background(), tmpDir, "goal", "P1", 3, 1, nil)
	g1Again, ded1Again := pool.GetOrCreateGeneratorWithCAS(context.Background(), tmpDir, "goal", "P1", 3, 1, nil)
	if ded1 || ded1Again || g1 != g1Again {
		t.Fatalf("expected pooled reuse for low-volume kind")
	}

	// Second low-volume kind finds pool full -> unpooled generator returned.
	g2, ded2 := pool.GetOrCreateGeneratorWithCAS(context.Background(), tmpDir, "epic", "P2", 3, 1, nil)
	if ded2 || g2 == nil {
		t.Fatalf("expected non-nil unpooled generator when pool is full")
	}

	// High-volume kind creates dedicated generator and hits dedicated fast-path on second call.
	pool.RecordGeneration(tmpDir, "backlog_item", "HV", 5)
	g3, ded3 := pool.GetOrCreateGeneratorWithCAS(context.Background(), tmpDir, "backlog_item", "HV", 3, 1, nil)
	g3Again, ded3Again := pool.GetOrCreateGeneratorWithCAS(context.Background(), tmpDir, "backlog_item", "HV", 3, 1, nil)
	if !ded3 || !ded3Again || g3 != g3Again {
		t.Fatalf("expected dedicated generator hit for high-volume kind")
	}

	// VolumeTracker period rollover and CalculateOptimalPoolSize clamping.
	pool.RecordGeneration(tmpDir, "backlog_item", "HV", 10005)
	if vol := pool.volumeTracker.GetVolume(filepath.Join(tmpDir) + ":backlog_item:HV"); vol >= 10000 {
		t.Fatalf("expected volume rollover below periodSize, got %d", vol)
	}
	if got := CalculateOptimalPoolSize(2, 5, 20); got != 10 {
		t.Fatalf("expected minimum optimal pool size 10, got %d", got)
	}
	if got := CalculateOptimalPoolSize(100, 5, 30); got != 30 {
		t.Fatalf("expected clamped max pool size 30, got %d", got)
	}
}

func TestQueueManager_WorkerRefillTickerAndDrain(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	// Nil ctx and small bufferSize clamp in NewIDQueue.
	nilCtxQueue := NewIDQueue(nil, tmpDir, "goal", "NQ", 3, 1, 5) //nolint:staticcheck // intentionally testing nil ctx fallback
	if nilCtxQueue.maxSize != 50 || nilCtxQueue.minSize != 10 {
		t.Fatalf("expected clamped queue bounds (50,10), got (%d,%d)", nilCtxQueue.maxSize, nilCtxQueue.minSize)
	}

	// Isolated QueueManager with fast refillInterval to exercise background worker tick.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	qm := NewQueueManager(ctx)
	qm.refillInterval = 5 * time.Millisecond

	if qm.refillQueues() {
		t.Fatalf("expected refillQueues=false when no queues exist")
	}

	q := qm.GetOrCreateQueue(tmpDir, "goal", "QM", 3, 1, 50)
	qSame := qm.GetOrCreateQueue(tmpDir, "goal", "QM", 3, 1, 50)
	if q != qSame {
		t.Fatalf("expected GetOrCreateQueue fast-path hit to return same queue")
	}

	// Drain all 50 items so Pop hits empty error and NeedsRefill becomes true.
	for i := 0; i < 50; i++ {
		if _, err := q.Pop(); err != nil {
			t.Fatalf("unexpected Pop failure at %d: %v", i, err)
		}
	}
	if _, err := q.Pop(); err == nil {
		t.Fatalf("expected Pop error on empty queue")
	}
	if !qm.hasQueuesNeedingRefill() {
		t.Fatalf("expected hasQueuesNeedingRefill=true after draining queue")
	}

	// Wait deterministically for background worker ticker to refill queue.
	if !waitForConditionWithTimeout(ctx, func() bool { return !q.NeedsRefill() }, 2*time.Second, 5*time.Millisecond) {
		t.Fatalf("expected background worker to refill queue before timeout")
	}

	// Cancelled ForceRefill and cancelled refillFromGenerator paths.
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if err := q.ForceRefill(cCtx); err == nil {
		t.Fatalf("expected ForceRefill error on cancelled context")
	}
	if ids, done, err := generateRefillBatch(q.generator, 0); !done || err != nil || ids != nil {
		t.Fatalf("expected (nil, true, nil) for needed=0, got (%v, %v, %v)", ids, done, err)
	}
	if err := q.refillFromGenerator(q.generator, 2, cCtx, true); err == nil {
		t.Fatalf("expected refillFromGenerator error on cancelled context")
	}

	// Drain with context deadline, then wakeWorkerIfNeeded after cancel.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	if err := qm.Drain(drainCtx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	qm.wakeWorkerIfNeeded()
}

func TestSequenceFileAndStrategies_BoundaryPaths(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// resolveSequenceFilePath edge cases.
	if _, err := resolveSequenceFilePath("", "PRE"); err == nil {
		t.Fatalf("expected error for empty sequence dir")
	}
	if _, err := resolveSequenceFilePath(tmpDir, "../escape"); err == nil {
		t.Fatalf("expected error for traversal prefix")
	}
	p, err := resolveSequenceFilePath(tmpDir, "---")
	if err != nil || !strings.HasSuffix(p, ".next_seq_seq") {
		t.Fatalf("expected .next_seq_seq fallback path, got (%q, %v)", p, err)
	}

	// AllocateSequenceRange: count<=0, minDigits<=0, invalid existing file content + seedMax.
	seqPath := filepath.Join(tmpDir, ".next_RAW_seq")
	if err := fileutil.WriteStandardFile(seqPath, []byte("not-a-number\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	ids, err := AllocateSequenceRange(tmpDir, "RAW", 0, 1, 0, func() (int, error) { return 7, nil })
	if err != nil || len(ids) != 1 || ids[0] != "RAW-8" {
		t.Fatalf("expected [RAW-8] with minDigits=0 and seedMax=7, got (%v, %v)", ids, err)
	}

	// Closed file error branches in acquireSequenceFlock, readCurrentSequence, writeNextSequence.
	f, err := fileutil.OpenFile(seqPath, fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := acquireSequenceFlock(f); err == nil {
		t.Fatalf("expected acquireSequenceFlock error on closed file")
	}
	if _, err := readCurrentSequence(f, nil); err == nil {
		t.Fatalf("expected readCurrentSequence error on closed file")
	}
	if err := writeNextSequence(f, 9); err == nil {
		t.Fatalf("expected writeNextSequence error on closed file")
	}

	// UUIDStrategy & SequentialStrategy nil/cancelled/empty-prefix/length boundaries.
	var nilUUID *UUIDStrategy
	if _, err := nilUUID.GenerateNextID(context.Background(), "goal", "GOA", nil); err == nil {
		t.Fatalf("expected error on nil UUIDStrategy")
	}
	uShort := NewUUIDStrategyWithParams(map[string]any{"short": true})
	if uShort.Description() == "" {
		t.Fatalf("expected non-empty description")
	}
	uZero := &UUIDStrategy{length: 0}
	if got, err := uZero.GenerateNextID(context.Background(), "goal", "GOA", nil); err != nil || !strings.HasPrefix(got, "GOA-") {
		t.Fatalf("expected valid ID with zero-length default, got (%q, %v)", got, err)
	}
	if _, err := uZero.GenerateNextID(context.Background(), "goal", "  ", nil); err == nil {
		t.Fatalf("expected error on empty prefix for UUIDStrategy")
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, err := uZero.GenerateNextID(cCtx, "goal", "GOA", nil); err == nil {
		t.Fatalf("expected cancelled error on UUIDStrategy")
	}

	var nilSeq *SequentialStrategy
	if _, err := nilSeq.GenerateNextID(context.Background(), "goal", "GOA", nil); err == nil {
		t.Fatalf("expected error on nil SequentialStrategy")
	}
	seq := NewSequentialStrategyWithParams(map[string]any{"min_digits": 0, "start_at": 1})
	if _, err := seq.GenerateNextID(cCtx, "goal", "GOA", nil); err == nil {
		t.Fatalf("expected cancelled error on SequentialStrategy")
	}
	if _, err := seq.GenerateNextID(context.Background(), "goal", "", nil); err == nil {
		t.Fatalf("expected empty prefix error on SequentialStrategy")
	}
}

func TestSequenceFlockContention_AndUUIDCollisionExhaustion(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// AllocateSequenceRange error paths: empty dir and sequence path blocked by directory.
	if _, err := AllocateSequenceRange("", "PRE", 3, 1, 1, nil); err == nil {
		t.Fatalf("expected error for empty dir")
	}
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, ".next_DIR_seq"), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if _, err := AllocateSequenceRange(tmpDir, "DIR", 3, 1, 1, nil); err == nil {
		t.Fatalf("expected OpenFile error when sequence path is a directory")
	}

	// Real EWouldBlock flock contention retry in acquireSequenceFlock.
	lockPath := filepath.Join(tmpDir, ".next_CONTEND_seq")
	holder, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR|fileutil.O_CREATE, paths.FilePerm600)
	if err != nil {
		t.Fatalf("OpenFile holder: %v", err)
	}
	defer func() {
		if cerr := holder.Close(); cerr != nil {
			t.Errorf("close holder: %v", cerr)
		}
	}()
	if err := syscallutil.FileFlock(holder, syscallutil.LockEx|syscallutil.LockNB); err != nil {
		t.Fatalf("FileFlock holder: %v", err)
	}
	waiter, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR, paths.FilePerm600)
	if err != nil {
		t.Fatalf("OpenFile waiter: %v", err)
	}
	defer func() {
		if cerr := waiter.Close(); cerr != nil {
			t.Errorf("close waiter: %v", cerr)
		}
	}()

	unlocked := make(chan struct{})
	timer := time.AfterFunc(12*time.Millisecond, func() {
		if ferr := syscallutil.FileFlock(holder, syscallutil.LockUn); ferr != nil {
			t.Errorf("unlock holder: %v", ferr)
		}
		close(unlocked)
	})
	defer timer.Stop()
	if err := acquireSequenceFlock(waiter); err != nil {
		t.Fatalf("expected acquireSequenceFlock to succeed after contention clears: %v", err)
	}
	<-unlocked

	// Exhaust all 16 single-hex UUID combinations to deterministically cover collision retries + exhaustion error.
	u1 := NewUUIDStrategyWithParams(map[string]any{"length": 1})
	allHex := make([]string, 0, 16)
	for _, ch := range "0123456789abcdef" {
		allHex = append(allHex, "HX-"+string(ch))
	}
	if _, err := u1.GenerateNextID(context.Background(), "goal", "HX", allHex); err == nil {
		t.Fatalf("expected collision exhaustion error when all 1-hex IDs exist")
	}
}

func TestQueueRefillFallback_AndScanInitErrors(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// Scan-based GenerateBatchIDs error when kindDir is a regular file.
	fileDir := filepath.Join(tmpDir, "not-a-dir")
	if err := fileutil.WriteStandardFile(fileDir, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	scanErrGen := NewBatchIDGenerator(context.Background(), fileDir, "goal", "SE", 3, 1)
	scanErrGen.SetSequenceFileDir("")
	if _, err := scanErrGen.GenerateBatchIDs(1); err == nil {
		t.Fatalf("expected GenerateBatchIDs scan failure when kindDir is a file")
	}

	// refillQueues ForceRefill fallback when generator sequenceFileDir is invalid.
	qm := NewQueueManager(context.Background())
	defer qm.Stop()
	q := qm.GetOrCreateQueue(tmpDir, "goal", "FB", 3, 1, 10)
	for i := 0; i < 50; i++ {
		if _, perr := q.Pop(); perr != nil {
			t.Fatalf("Pop %d: %v", i, perr)
		}
	}
	q.generator.SetSequenceFileDir(fileDir)
	if !qm.refillQueues() {
		t.Fatalf("expected refillQueues=true when queue needs refill")
	}

	// collectExistingIDs with KindAccount skips nothing invalid and handles regular files cleanly.
	gen := NewGenerator(validation.NewIDValidator(""), tmpDir)
	accDir := filepath.Join(tmpDir, "accounts")
	if err := fileutil.MkdirAll(accDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(accDir, "ACC-001.yaml"), []byte("id: ACC-001\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	accIDs, err := gen.collectExistingIDs(accDir, objects.KindAccount)
	if err != nil || len(accIDs) != 1 {
		t.Fatalf("expected 1 account ID, got (%v, %v)", accIDs, err)
	}

	// Drain with an already-cancelled context exercises Drain's ctx.Done() path.
	qmDrain := NewQueueManager(context.Background())
	defer qmDrain.Stop()
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if err := qmDrain.Drain(cCtx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected Drain error on cancelled ctx: %v", err)
	}

	// Concurrent GetBatchIDGeneratorLegacy calls exercise write-lock double-check path.
	legDir := filepath.Join(tmpDir, "legacy-conc")
	var wg sync.WaitGroup
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		goroutinelabels.NewGoroutine("test.legacy_idgen_conc", "concurrent GetBatchIDGeneratorLegacy").
			WithContext(ctx).
			WithWaitGroup(&wg).
			StartSimple(func() {
				if g := GetBatchIDGeneratorLegacy(ctx, legDir, "goal", "LC", 3, 1); g == nil {
					t.Errorf("expected non-nil legacy generator")
				}
			})
	}
	wg.Wait()
}

func TestBatchGeneratorScan_RetryLoop_NonParallel(t *testing.T) {
	// Non-parallel test: safely swaps package-level scan config and seams with deterministic restore.
	origCfg := dirScanConfig
	origReadDir := readDirFn
	origWaitBackoff := waitRetryBackoffFn
	t.Cleanup(func() {
		dirScanConfig = origCfg
		readDirFn = origReadDir
		waitRetryBackoffFn = origWaitBackoff
	})

	tmpDir := t.TempDir()
	gen := NewBatchIDGenerator(context.Background(), tmpDir, "goal", "RT", 3, 1)

	// 1. Deterministic timeout retry exhaustion: readDirFn stays blocked until cleanup,
	// so ReadDirTimeout always wins the select without racing filesystem latency.
	releaseTimeoutReads := make(chan struct{})
	t.Cleanup(func() { close(releaseTimeoutReads) })
	readDirFn = func(string) ([]fileutil.DirEntry, error) {
		<-releaseTimeoutReads
		return nil, nil
	}
	dirScanConfig = &DirectoryScanConfig{
		ReadDirTimeout:     1 * time.Millisecond,
		RetryMaxAttempts:   3,
		RetryInitialDelay:  1 * time.Millisecond,
		RetryMaxDelay:      1 * time.Millisecond,
		RetryBackoffFactor: 2.0,
		CacheTTL:           5 * time.Second,
	}
	if _, err := gen.readDirEntriesWithRetry(context.Background()); err == nil {
		t.Fatalf("expected deterministic retry exhaustion error on blocked ReadDir")
	}

	// 2. Deterministic context cancellation during retry backoff: readDirFn returns a
	// retryable error immediately, and waitRetryBackoffFn cancels ctx before delegating
	// to waitRetryBackoff with a long delay so ctx.Done() deterministically wins.
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dirScanConfig.ReadDirTimeout = 5 * time.Second
	dirScanConfig.RetryInitialDelay = 5 * time.Second
	dirScanConfig.RetryMaxDelay = 5 * time.Second
	readDirFn = func(string) ([]fileutil.DirEntry, error) {
		return nil, errors.New("temporary read failure")
	}
	waitRetryBackoffFn = func(ctx context.Context, delay time.Duration) error {
		cancel()
		return waitRetryBackoff(ctx, delay)
	}
	if _, err := gen.readDirEntriesWithRetry(cancelCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during retry backoff, got: %v", err)
	}

	// 3. Deterministic context cancellation while readDirWithTimeout is in flight.
	releaseCancelRead := make(chan struct{})
	t.Cleanup(func() { close(releaseCancelRead) })
	readDirFn = func(string) ([]fileutil.DirEntry, error) {
		<-releaseCancelRead
		return nil, nil
	}
	preCanceledCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err, retryable := readDirWithTimeout(preCanceledCtx, tmpDir, 0, dirScanConfig); !errors.Is(err, context.Canceled) || retryable {
		t.Fatalf("expected non-retryable context.Canceled, got err=%v retryable=%v", err, retryable)
	}
}
