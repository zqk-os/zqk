package storage

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func newWave7WriteBehindFixture(t *testing.T) (*wave1TestEnv, *ObjectWriteBuffer, *ObjectWAL, *ObjectWriteBehindWorker) {
	t.Helper()
	env := newWave1TestEnv(t)
	wal, err := NewObjectWAL(env.root)
	require.NoError(t, err)
	buf := NewObjectWriteBuffer()
	env.fos.storeWAL(wal)
	env.fos.storeWriteBuffer(buf)
	worker := NewObjectWriteBehindWorker(buf, wal, env.root, env.fos)
	t.Cleanup(func() {
		worker.Stop()
		if closeErr := wal.Close(); closeErr != nil {
			t.Logf("close wal: %v", closeErr)
		}
	})
	return env, buf, wal, worker
}

func TestStorageWave7WriteBehindStream_WorkerLifecycleReplayAndMetrics(t *testing.T) {
	env, buf, wal, worker := newWave7WriteBehindFixture(t)

	// Queue metadata & idempotent Stop before Start
	assert.True(t, worker.IsDrained())
	assert.Equal(t, int64(0), worker.GetPendingCount())
	assert.Contains(t, worker.GetName(), env.root)
	assert.True(t, worker.IsCritical())
	worker.Stop()

	// Seed WAL with 2 pending entries before Start so startup replay runs
	payload := []byte("id: GOAL-W7-REP1\nkind: goal\ntitle: Replayed\ndescription: Desc\nstatus: originated\n")
	require.NoError(t, wal.Append(&WALRecord{
		Op: "create", Kind: objects.KindGoal, ID: "GOAL-W7-REP1",
		DataB64: base64.StdEncoding.EncodeToString(payload),
	}))
	require.NoError(t, wal.Sync())

	var applied atomic.Int32
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		applied.Add(1)
		return nil
	}
	worker.backlogCheckInterval = 15 * time.Millisecond

	// Start with nil ctx (defaults to Background) and verify idempotency on second Start
	require.NoError(t, worker.Start(nil)) //nolint:staticcheck // intentional nil ctx guard coverage
	require.NoError(t, worker.Start(context.Background()))
	assert.Equal(t, int32(1), applied.Load())

	// Exercise wakeCh branch and Notify path
	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-WAKE", 2, payload)
	worker.wakeCh <- struct{}{}
	require.NoError(t, buf.WaitUntilEmpty(context.Background()))
	assert.Equal(t, int32(2), applied.Load())

	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-NOTIF", 3, payload)
	worker.Notify()
	assert.Equal(t, int32(3), applied.Load())

	// Shutdown interfaces
	require.NoError(t, worker.InitiateShutdown())
	require.NoError(t, worker.Drain(context.Background()))
}

func newWave7WorkerRuntime(t *testing.T) (*wave1TestEnv, *ObjectWriteBuffer, *ObjectWAL, *ObjectWriteBehindWorker, logging.Logger) {
	t.Helper()
	env, buf, wal, worker := newWave7WriteBehindFixture(t)
	return env, buf, wal, worker, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func TestStorageWave7WriteBehindStream_WorkerProcessingReentryWaitAndErrors(t *testing.T) {
	env, buf, _, worker, logger := newWave7WorkerRuntime(t)
	ctx := context.Background()

	// Empty buffer early exit
	worker.processOneOrMore(ctx, env.secCtx, logger)

	// Re-entrant call (writeBehindProcessingOnStack == true) + processAgain loop
	var reentered atomic.Bool
	worker.applyFn = func(c context.Context, op *PendingOp, sc *pkgctx.SecurityContext) error {
		if op.ID == "GOAL-W7-RE1" && !reentered.Swap(true) {
			buf.Enqueue("create", objects.KindGoal, "GOAL-W7-RE2", 2, nil)
			worker.processOneOrMore(c, sc, logger)
		}
		return nil
	}
	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-RE1", 1, nil)
	worker.processOneOrMore(ctx, env.secCtx, logger)
	assert.True(t, reentered.Load())
	assert.Equal(t, 0, buf.Len())

	// Concurrent caller waits on processCond while processing is active
	entered := make(chan struct{})
	release := make(chan struct{})
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		close(entered)
		<-release
		return nil
	}
	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-CONC", 3, nil)
	var wg sync.WaitGroup
	wg.Add(1)
	goroutinelabels.NewGoroutine("test", "wave7-worker-holder").StartSimple(func() {
		defer wg.Done()
		worker.processOneOrMore(ctx, env.secCtx, logger)
	})
	<-entered
	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test", "wave7-worker-waiter").StartSimple(func() {
		defer close(waitDone)
		worker.processOneOrMore(ctx, env.secCtx, logger)
	})
	close(release)
	wg.Wait()
	<-waitDone

	// Retryable error holds op at head without dropping
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		return errors.New(ConstStreamSaveQueueIsFull)
	}
	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-RETRY", 4, nil)
	worker.processOneOrMore(ctx, env.secCtx, logger)
	assert.Equal(t, 1, buf.Len())

	// Non-retryable error holds op at head without dropping
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		return errors.New("hard non-retryable apply failure")
	}
	worker.processOneOrMore(ctx, env.secCtx, logger)
	assert.Equal(t, 1, buf.Len())

	// Checkpoint interval flush (50 ops) + defer flush
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error { return nil }
	for i := int64(5); i < 60; i++ {
		buf.Enqueue("create", objects.KindGoal, "GOAL-W7-CHK", i, nil)
	}
	worker.processOneOrMore(ctx, env.secCtx, logger)
	assert.Equal(t, 0, buf.Len())
}

func TestStorageWave7WriteBehindStream_WorkerCompactAndBacklogPaths(t *testing.T) {
	env, buf, wal, worker, logger := newWave7WorkerRuntime(t)
	ctx := context.Background()

	// tryCompactWAL guard: non-empty buffer returns early
	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-C1", 1, nil)
	worker.tryCompactWAL(logger)
	assert.Equal(t, 1, buf.Len())
	buf.RemoveFront(buf.Peek())

	// tryCompactWAL guard: recent lastCompactTime returns early
	worker.lastCompactTime = time.Now()
	worker.tryCompactWAL(logger)

	// tryCompactWAL guard: WAL below minWALSizeToCompactBytes returns early
	worker.lastCompactTime = time.Time{}
	worker.tryCompactWAL(logger)

	// Grow WAL above minWALSizeToCompactBytes (100KB) and compact successfully
	bigBlob := strings.Repeat("x", 110*1024)
	require.NoError(t, fileutil.WriteFile(GetWALPath(env.root), []byte(bigBlob), paths.FilePerm600))
	worker.lastCompactTime = time.Time{}
	worker.tryCompactWAL(logger)
	assert.False(t, worker.lastCompactTime.IsZero())

	// processBacklogIfNeeded: non-empty buffer skips replay
	buf.Enqueue("create", objects.KindGoal, "GOAL-W7-B1", 10, nil)
	worker.processBacklogIfNeeded(ctx, env.secCtx, logger)
	buf.RemoveFront(buf.Peek())

	// processBacklogIfNeeded: replays unapplied WAL records into empty buffer
	require.NoError(t, WriteAppliedSeq(env.root, 0))
	require.NoError(t, wal.Append(&WALRecord{Op: "delete", Kind: objects.KindGoal, ID: "GOAL-W7-B2"}))
	require.NoError(t, wal.Sync())
	var replayedCount atomic.Int32
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error {
		replayedCount.Add(1)
		return nil
	}
	worker.processBacklogIfNeeded(ctx, env.secCtx, logger)
	assert.GreaterOrEqual(t, replayedCount.Load(), int32(1))

	// Cancelled ctx hits runReplayThenRun ctx.Done() early exit
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, _, _, cancelWorker := newWave7WriteBehindFixture(t)
	require.NoError(t, cancelWorker.Start(cancelCtx))
	cancelWorker.Stop()
}

func TestStorageWave7WriteBehindStream_WorkerBatchYieldAndReplayErrors(t *testing.T) {
	env, buf, _, worker, logger := newWave7WorkerRuntime(t)
	ctx := context.Background()

	// Exercise batchSize=2500 yield + checkpoint flush
	worker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error { return nil }
	for i := int64(1); i <= 2505; i++ {
		buf.Enqueue("create", objects.KindGoal, "GOAL-W7-BATCH", i, nil)
	}
	worker.processOneOrMore(ctx, env.secCtx, logger)
	assert.Equal(t, 0, buf.Len())

	// WriteAppliedSeq failure in flushCheckpoint when projectRoot is a regular file
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm600))
	failChkBuf := NewObjectWriteBuffer()
	failChkBuf.Enqueue("create", objects.KindGoal, "GOAL-W7-CHKERR", 1, nil)
	failChkWorker := NewObjectWriteBehindWorker(failChkBuf, nil, fileRoot, env.fos)
	failChkWorker.applyFn = func(_ context.Context, _ *PendingOp, _ *pkgctx.SecurityContext) error { return nil }
	failChkWorker.processOneOrMore(ctx, env.secCtx, logger)
	assert.Equal(t, 0, failChkBuf.Len())

	// ReplayWALChunk error in both processBacklogIfNeeded and runReplayThenRun (WAL path is a directory)
	errEnv, errBuf, _, errWorker := newWave7WriteBehindFixture(t)
	walPath := GetWALPath(errEnv.root)
	require.NoError(t, fileutil.RemoveAll(walPath))
	require.NoError(t, fileutil.MkdirAll(walPath, paths.DirPerm755))
	require.NoError(t, WriteAppliedSeq(errEnv.root, 0))
	errWorker.processBacklogIfNeeded(ctx, errEnv.secCtx, logger)
	require.NoError(t, errWorker.Start(ctx))
	errWorker.Stop()
	assert.Equal(t, 0, errBuf.Len())

	// tryCompactWAL failure path when WAL compaction target (.tmp) is blocked by a non-empty directory
	compEnv, _, _, compWorker := newWave7WriteBehindFixture(t)
	bigBlob := strings.Repeat("y", 110*1024)
	compWALPath := GetWALPath(compEnv.root)
	require.NoError(t, fileutil.WriteFile(compWALPath, []byte(bigBlob), paths.FilePerm600))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(compWALPath+".tmp", "nested"), paths.DirPerm755))
	compWorker.lastCompactTime = time.Time{}
	compWorker.tryCompactWAL(logger)
	assert.True(t, compWorker.lastCompactTime.IsZero())
}

func TestStorageWave7WriteBehindStream_WriteBufferOperationsAndWALBatch(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	root := t.TempDir()
	wal, err := NewObjectWAL(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Logf("close wal: %v", closeErr)
		}
	})

	buf := NewObjectWriteBuffer()
	assert.Nil(t, buf.Peek())
	buf.RemoveFront(&PendingOp{Kind: objects.KindGoal, ID: "MISS"})
	buf.ClearPendingForKey(objects.KindGoal, "EMPTY")

	// Enqueue, GetPending, ListPendingIDs, PendingDeletesForKind, ClearPendingForKey
	buf.Enqueue("create", objects.KindGoal, "GOAL-1", 1, []byte("v1"))
	buf.Enqueue("update", objects.KindGoal, "GOAL-1", 2, []byte("v2"))
	buf.Enqueue("delete", objects.KindGoal, "GOAL-2", 3, nil)
	buf.Enqueue("create", objects.KindGoal, "GOAL-3", 4, []byte("v3"))

	assert.Equal(t, int64(2), buf.GetPending(objects.KindGoal, "GOAL-1").Seq)
	assert.ElementsMatch(t, []string{"GOAL-1", "GOAL-3"}, buf.ListPendingIDs(objects.KindGoal))
	assert.True(t, buf.PendingDeletesForKind(objects.KindGoal)["GOAL-2"])

	// Removing first op for GOAL-1 leaves byKey pointing to seq=2
	first := buf.Peek()
	require.NotNil(t, first)
	buf.RemoveFront(first)
	assert.Equal(t, int64(2), buf.GetPending(objects.KindGoal, "GOAL-1").Seq)

	// ClearPendingForKey removes GOAL-1 and rebuilds byKey for remaining items
	buf.ClearPendingForKey(objects.KindGoal, "GOAL-1")
	assert.Nil(t, buf.GetPending(objects.KindGoal, "GOAL-1"))
	assert.NotNil(t, buf.GetPending(objects.KindGoal, "GOAL-3"))

	// EnqueueFromWALRecord: invalid base64 errors, valid succeeds
	require.Error(t, buf.EnqueueFromWALRecord(&WALRecord{Op: "create", Kind: objects.KindGoal, ID: "BAD", DataB64: "!!!"}))
	require.NoError(t, buf.EnqueueFromWALRecord(&WALRecord{
		Op: "create", Kind: objects.KindGoal, ID: "GOAL-4", Seq: 5,
		DataB64: base64.StdEncoding.EncodeToString([]byte("ok")),
	}))

	// AppendToWALAndBuffer (non-stream + stream minimal WAL) & AppendBatchToWALAndBuffer
	require.NoError(t, AppendToWALAndBuffer(wal, buf, "create", objects.KindGoal, "GOAL-5", []byte("goal-data"), true))
	require.NoError(t, AppendToWALAndBuffer(wal, buf, "create", objects.KindCommandMetric, "CMD-1", []byte("stream-data"), false))
	require.NoError(t, AppendBatchToWALAndBuffer(wal, buf, nil, true))
	require.Error(t, AppendBatchToWALAndBuffer(wal, buf, []*WALRecord{{Kind: objects.KindGoal, ID: "BAD", DataB64: "!!!"}}, false))

	batchRecs := []*WALRecord{
		{Op: "create", Kind: objects.KindGoal, ID: "GOAL-6", DataB64: base64.StdEncoding.EncodeToString([]byte("g6"))},
		{Op: "create", Kind: objects.KindCommandMetric, ID: "CMD-2", DataB64: base64.StdEncoding.EncodeToString([]byte("c2"))},
	}
	require.NoError(t, AppendBatchToWALAndBuffer(wal, buf, batchRecs, true))
	assert.Empty(t, batchRecs[1].DataB64)
}

func TestStorageWave7WriteBehindStream_WriteBufferBackpressureAndWaitUntilEmpty(t *testing.T) {
	// Nil buffer WaitUntilEmpty returns nil
	var nilBuf *ObjectWriteBuffer
	require.NoError(t, nilBuf.WaitUntilEmpty(context.Background()))

	// Back-pressure blocks Enqueue until RemoveFront signals
	buf := NewObjectWriteBuffer()
	buf.SetMaxBacklog(1)
	buf.Enqueue("create", objects.KindGoal, "G1", 1, nil)

	enqueued := make(chan struct{})
	goroutinelabels.NewGoroutine("test", "wave7-backpressure-enq").StartSimple(func() {
		buf.Enqueue("create", objects.KindGoal, "G2", 2, nil)
		close(enqueued)
	})
	buf.RemoveFront(buf.Peek())
	<-enqueued
	assert.Equal(t, 1, buf.Len())

	// WaitUntilEmpty with cond != nil: cancelled ctx returns error; draining returns nil
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, buf.WaitUntilEmpty(cancelCtx), context.Canceled)

	drainDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test", "wave7-wait-empty").StartSimple(func() {
		drainDone <- buf.WaitUntilEmpty(context.Background())
	})
	buf.RemoveFront(buf.Peek())
	require.NoError(t, <-drainDone)

	// WaitUntilEmpty with cond == nil fallback polling branch
	noCond := &ObjectWriteBuffer{byKey: make(map[string]*PendingOp)}
	require.NoError(t, noCond.WaitUntilEmpty(context.Background()))
	noCond.Enqueue("create", objects.KindGoal, "G3", 3, nil)
	require.ErrorIs(t, noCond.WaitUntilEmpty(cancelCtx), context.Canceled)

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer shortCancel()
	require.Error(t, noCond.WaitUntilEmpty(shortCtx))
}

func newWave7StreamSegDir(t *testing.T, kind string) (string, string) {
	t.Helper()
	root := t.TempDir()
	segDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, kind)
	require.NoError(t, fileutil.MkdirAll(segDir, paths.DirPerm755))
	return root, segDir
}

func TestStorageWave7WriteBehindStream_StreamChainAttachCommitAndRecovery(t *testing.T) {
	root, segDir := newWave7StreamSegDir(t, objects.KindAuditEvent)
	segPath := filepath.Join(segDir, "2026-06.json")
	t.Cleanup(func() { removeStreamChainTip(segPath) })

	// streamChainTipPath canonical & non-canonical fallback
	assert.Contains(t, streamChainTipPath(segPath), paths.StreamChainTipsSubdir)
	assert.Contains(t, streamChainTipPath(filepath.Join(root, "custom", "seg.json")), "."+paths.StreamChainTipsSubdir)

	// resolveStreamSigner priority chain
	assert.Equal(t, "s1", resolveStreamSigner(map[string]any{StreamFieldSigner: "s1", "created_by": "c1"}))
	assert.Equal(t, "c1", resolveStreamSigner(map[string]any{"created_by": "c1", "actor": "a1"}))
	assert.Equal(t, "a1", resolveStreamSigner(map[string]any{"actor": "a1"}))
	assert.Equal(t, pkgctx.SystemAccountID, resolveStreamSigner(map[string]any{}))

	// ComputeStreamEntryHash & attachStreamChainFields error on unmarshalable value
	_, err := ComputeStreamEntryHash(map[string]any{"bad": make(chan int)})
	require.Error(t, err)
	_, err = attachStreamChainFields(segPath, map[string]any{"bad": make(chan int)})
	require.Error(t, err)

	// Attach & commit 2 chained records
	rec1 := map[string]any{"id": "AUD-W7-C1", "event": "create"}
	tip1, err := attachStreamChainFields(segPath, rec1)
	require.NoError(t, err)
	commitStreamChainTip(segPath, tip1)

	rec2 := map[string]any{"id": "AUD-W7-C2", "event": "update"}
	tip2, err := attachStreamChainFields(segPath, rec2)
	require.NoError(t, err)
	commitStreamChainTip(segPath, tip2)

	// Load tip from in-memory cache, then evict memory cache to hit persisted .tip file
	assert.Equal(t, tip2, loadStreamChainTipLocked(segPath))
	streamChainCacheMu.Lock()
	delete(streamChainCache, segPath)
	streamChainCacheMu.Unlock()
	assert.Equal(t, tip2, loadStreamChainTipLocked(segPath))

	// Remove tip file + cache and write segment lines (with blank line) to exercise segment scan recovery
	removeStreamChainTip("")
	removeStreamChainTip(segPath)
	line1 := `{"id":"AUD-W7-C1","entry_hash":"` + tip1.LastHash + `"}`
	line2 := `{"id":"AUD-W7-C2","entry_hash":"` + tip2.LastHash + `"}`
	require.NoError(t, fileutil.WriteFile(segPath, []byte(line1+"\n\n"+line2+"\n"), paths.FilePerm600))
	recovered := loadStreamChainTipLocked(segPath)
	assert.Equal(t, 2, recovered.Count)
	assert.Equal(t, tip2.LastHash, recovered.LastHash)

	// writeStreamChainTipAtomic error paths: missing dir and rename onto non-empty dir
	require.Error(t, writeStreamChainTipAtomic(filepath.Join(root, "no-such-dir", "x.tip"), []byte("{}")))
	dirAsTip := filepath.Join(root, "dir.tip")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirAsTip, "nested"), paths.DirPerm755))
	require.Error(t, writeStreamChainTipAtomic(dirAsTip, []byte("{}")))
}

func TestStorageWave7WriteBehindStream_StreamChainVerifyViolationsAndMultiKind(t *testing.T) {
	root, segDir := newWave7StreamSegDir(t, objects.KindAuditEvent)

	// VerifyStreamChains with empty root and missing kind dir
	emptyRes, err := VerifyStreamChains("", objects.KindAuditEvent)
	require.NoError(t, err)
	assert.True(t, emptyRes.Valid)

	// Missing file returns open error
	_, _, err = VerifyStreamFileChain(objects.KindAuditEvent, filepath.Join(segDir, "missing.json"))
	require.Error(t, err)

	// Build a valid 2-entry segment + verify clean pass
	validSeg := filepath.Join(segDir, "01-valid.json")
	t.Cleanup(func() { removeStreamChainTip(validSeg) })
	r1 := map[string]any{"id": "E1", "prev_hash": StreamChainGenesisHash, "signer": "sys"}
	h1, err := ComputeStreamEntryHash(r1)
	require.NoError(t, err)
	r2 := map[string]any{"id": "E2", "prev_hash": h1, "signer": "sys"}
	h2, err := ComputeStreamEntryHash(r2)
	require.NoError(t, err)
	validContent := "{\"id\":\"E1\",\"prev_hash\":\"" + StreamChainGenesisHash + "\",\"signer\":\"sys\",\"entry_hash\":\"" + h1 + "\"}\n\n" +
		"{\"id\":\"E2\",\"prev_hash\":\"" + h1 + "\",\"signer\":\"sys\",\"entry_hash\":\"" + h2 + "\"}\n"
	require.NoError(t, fileutil.WriteFile(validSeg, []byte(validContent), paths.FilePerm600))
	commitStreamChainTip(validSeg, streamChainTip{Count: 2, LastHash: h2})

	count, violations, err := VerifyStreamFileChain(objects.KindAuditEvent, validSeg)
	require.NoError(t, err)
	assert.Equal(t, 2, count)
	assert.Empty(t, violations)

	// Exercise verifyStreamChainTip branches: lagging valid, lagging mismatch, equal mismatch, truncated mismatch, corrupted tip
	commitStreamChainTip(validSeg, streamChainTip{Count: 1, LastHash: h1})
	assert.Empty(t, verifyStreamChainTip(objects.KindAuditEvent, validSeg, 2, h2, []string{h1, h2}))
	commitStreamChainTip(validSeg, streamChainTip{Count: 1, LastHash: "wrong"})
	assert.NotEmpty(t, verifyStreamChainTip(objects.KindAuditEvent, validSeg, 2, h2, []string{h1, h2}))
	commitStreamChainTip(validSeg, streamChainTip{Count: 2, LastHash: "wrong"})
	assert.NotEmpty(t, verifyStreamChainTip(objects.KindAuditEvent, validSeg, 2, h2, []string{h1, h2}))
	commitStreamChainTip(validSeg, streamChainTip{Count: 5, LastHash: "wrong"})
	assert.Len(t, verifyStreamChainTip(objects.KindAuditEvent, validSeg, 2, h2, []string{h1, h2}), 2)
	require.NoError(t, fileutil.WriteFile(streamChainTipPath(validSeg), []byte("{corrupt"), paths.FilePerm600))
	assert.NotEmpty(t, verifyStreamChainTip(objects.KindAuditEvent, validSeg, 2, h2, []string{h1, h2}))

	// Malformed JSON, missing entry_hash, prev_hash mismatch, tampered entry_hash, plus subdir & non-json file & broken symlink
	badSeg := filepath.Join(segDir, "02-bad.json")
	badContent := "{not-json\n{\"id\":\"NOHASH\"}\n{\"id\":\"TAMPER\",\"prev_hash\":\"badprev\",\"signer\":\"sys\",\"entry_hash\":\"deadbeef\"}\n"
	require.NoError(t, fileutil.WriteFile(badSeg, []byte(badContent), paths.FilePerm600))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(segDir, "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(segDir, "notes.txt"), []byte("ignore"), paths.FilePerm600))
	require.NoError(t, os.Symlink(filepath.Join(segDir, "dangling-target"), filepath.Join(segDir, "03-broken.json")))

	res, err := VerifyStreamChains(root, objects.KindAuditEvent, "missing_stream_kind")
	require.NoError(t, err)
	assert.False(t, res.Valid)
	assert.Equal(t, 3, res.FilesChecked)
	assert.NotEmpty(t, res.Violations)
}

func TestStorageWave7WriteBehindStream_PrivilegedWriterMembranePathsAndSockets(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.PrivilegedWriterSocket().Name(), "")

	// Socket path resolution helpers
	projSock := ProjectScopedPrivilegedWriterSocketPath(root)
	assert.NotEmpty(t, projSock)
	assert.Equal(t, projSock, DefaultPrivilegedWriterSocketPath(root))
	assert.Equal(t, projSock, PrivilegedWriterSocketPathForProject(root))
	assert.NotEmpty(t, ProjectScopedPrivilegedWriterSocketPath(""))
	assert.NotEmpty(t, DefaultPrivilegedWriterSocketPath())

	// isGlobalTempSocket classification
	assert.False(t, isGlobalTempSocket(projSock))
	assert.True(t, isGlobalTempSocket("/tmp/global-privileged-writer.sock"))
	assert.True(t, isGlobalTempSocket("/var/tmp/global-privileged-writer.sock"))
	assert.False(t, isGlobalTempSocket("/opt/zqk/custom.sock"))

	// Stale socket file is cleaned up and returns false
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(projSock), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(projSock, []byte("stale"), paths.FilePerm600))
	assert.False(t, privilegedWriterSocketExists(root))
	assert.False(t, fileutil.Exists(projSock))

	// Active UNIX socket listener makes exists + reachable true
	ln, err := net.Listen("unix", projSock)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Logf("close unix listener: %v", closeErr)
		}
	})
	assert.True(t, privilegedWriterSocketExists(root))
	assert.True(t, PrivilegedWriterSocketReachable(root))

	// Fallback glob scan under ShortRuntimeSocketDir: empty root -> false, stale file -> false, live socket -> true
	emptyRoot := t.TempDir()
	assert.False(t, PrivilegedWriterSocketReachable(emptyRoot))

	altRoot := t.TempDir()
	shortDir := paths.ShortRuntimeSocketDir(altRoot)
	require.NotEmpty(t, shortDir)
	require.NoError(t, fileutil.MkdirAll(shortDir, paths.DirPerm755))
	staleAlt := filepath.Join(shortDir, "stale-privileged-writer.sock")
	require.NoError(t, fileutil.WriteFile(staleAlt, []byte("stale"), paths.FilePerm600))
	t.Cleanup(func() {
		if rmErr := fileutil.Remove(staleAlt); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			t.Logf("remove stale alt sock: %v", rmErr)
		}
	})
	assert.False(t, PrivilegedWriterSocketReachable(altRoot))

	liveAlt := filepath.Join(shortDir, "live-privileged-writer.sock")
	altLn, altErr := net.Listen("unix", liveAlt)
	require.NoError(t, altErr)
	t.Cleanup(func() {
		if closeErr := altLn.Close(); closeErr != nil {
			t.Logf("close alt listener: %v", closeErr)
		}
	})
	assert.True(t, PrivilegedWriterSocketReachable(altRoot))

	// Env override socket path + outside-project-root global temp socket refusal
	t.Setenv(zqkenv.PrivilegedWriterSocket().Name(), projSock)
	assert.Equal(t, projSock, resolvePrivilegedWriterSocketPath(root))
	t.Setenv(zqkenv.PrivilegedWriterSocket().Name(), "")
	t.Chdir(t.TempDir())
	assert.Contains(t, DefaultPrivilegedWriterSocketPath(), privilegedWriterSocketBasename)
	assert.False(t, privilegedWriterSocketExists())
	assert.False(t, PrivilegedWriterSocketReachable())
	_, globErr := dialPrivilegedWriter()
	require.Error(t, globErr)
	assert.Contains(t, globErr.Error(), "global tmp socket")
}

func TestStorageWave7WriteBehindStream_PrivilegedWriterMembranePolicyAndDispatch(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	// isCellularMembraneEnforced via env and marker files
	assert.False(t, isCellularMembraneEnforced("", root))
	modeBPath := filepath.Join(root, paths.ProjectDataDir, "mode_b")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(modeBPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(modeBPath, []byte("1"), paths.FilePerm600))
	assert.True(t, isCellularMembraneEnforced(root))
	require.NoError(t, fileutil.Remove(modeBPath))
	t.Setenv(zqkenv.CellularMembraneModeB().Name(), "1")
	assert.True(t, isCellularMembraneEnforced(root))
	t.Setenv(zqkenv.CellularMembraneModeB().Name(), "")

	// privilegedWriterLocalWriteAllowed branches including daemon role
	t.Setenv(zqkenv.IsDaemon().Name(), "1")
	assert.True(t, privilegedWriterLocalWriteAllowed(root))
	t.Setenv(zqkenv.IsDaemon().Name(), "")

	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	assert.False(t, privilegedWriterLocalWriteAllowed(root))

	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "1")
	assert.True(t, privilegedWriterLocalWriteAllowed(root))

	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), root)
	assert.True(t, privilegedWriterLocalWriteAllowed(root))

	// executeThroughMembrane: fail-closed when daemon unavailable, then live UNIX socket dispatch
	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.PrivilegedWriterSocket().Name(), filepath.Join(root, "nonexistent.sock"))
	err := executeThroughMembrane(func() error { return nil }, func(_ *IPCWriter) error { return nil }, root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fail-closed")

	liveSock := ProjectScopedPrivilegedWriterSocketPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(liveSock), paths.DirPerm755))
	ln, listenErr := net.Listen("unix", liveSock)
	require.NoError(t, listenErr)
	t.Cleanup(func() { require.NoError(t, ln.Close()) })
	t.Setenv(zqkenv.PrivilegedWriterSocket().Name(), liveSock)
	daemonCalled := false
	require.NoError(t, executeThroughMembrane(func() error { return nil }, func(_ *IPCWriter) error { daemonCalled = true; return nil }, root))
	assert.True(t, daemonCalled)

	// Daemon RPC wrappers with pre-cancelled ctx exercise write/rename/delete daemon callbacks
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	fos := &FileObjectStorage{projectRoot: root}
	validGoal := []byte("id: GOAL-1\nkind: goal\ntitle: T\ndescription: Valid desc\nstatus: active\n")
	require.Error(t, fos.writeCASThroughMembrane(cancelCtx, "GOAL-1", objects.KindGoal, validGoal, false, func() error { return nil }))
	require.Error(t, fos.renameCASThroughMembrane(cancelCtx, "GOAL-1", "GOAL-2", objects.KindGoal, func() error { return nil }))
	require.Error(t, fos.deleteCASThroughMembrane(cancelCtx, "GOAL-1", objects.KindGoal, func() error { return nil }))

	// Local fallthrough path for nil + non-nil receiver + package fn + pre-membrane refusals
	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "1")
	var nilFOS *FileObjectStorage
	called := 0
	inc := func() error { called++; return nil }
	require.Error(t, writeCASThroughMembrane(ctx, "CRIT-1", objects.KindCriteria, []byte("id: CRIT-1\nkind: criteria\n"), false, inc))
	require.Error(t, writeCASThroughMembrane(ctx, "GOAL-1", objects.KindGoal, []byte("id: GOAL-1\nkind: goal\ntitle: NoDesc\n"), false, inc))
	require.NoError(t, nilFOS.writeCASThroughMembrane(ctx, "GOAL-1", objects.KindGoal, validGoal, false, inc))
	require.NoError(t, writeCASThroughMembrane(ctx, "GOAL-1", objects.KindGoal, validGoal, false, inc))
	require.NoError(t, nilFOS.renameCASThroughMembrane(ctx, "GOAL-1", "GOAL-2", objects.KindGoal, inc))
	require.NoError(t, nilFOS.deleteCASThroughMembrane(ctx, "GOAL-1", objects.KindGoal, inc))
	require.NoError(t, fos.writeCASThroughMembrane(ctx, "GOAL-1", objects.KindGoal, validGoal, false, inc))
	require.NoError(t, fos.renameCASThroughMembrane(ctx, "GOAL-1", "GOAL-2", objects.KindGoal, inc))
	require.NoError(t, fos.deleteCASThroughMembrane(ctx, "GOAL-1", objects.KindGoal, inc))
	assert.Equal(t, 7, called)
}
