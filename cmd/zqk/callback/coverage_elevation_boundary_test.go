package callback

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/outputtypes"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func newCanceledBoundaryContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

type failingPayloadReader struct{}

func (failingPayloadReader) Read(_ []byte) (int, error) {
	return 0, errors.New("forced stdin read failure")
}

type failingYAMLValue struct{}

func (failingYAMLValue) MarshalYAML() (any, error) {
	return nil, errors.New("forced yaml marshal error")
}

type boundaryErrWriter struct {
	short bool
}

func (w boundaryErrWriter) Write(p []byte) (int, error) {
	if w.short {
		return len(p) - 1, nil
	}
	return 0, errors.New("forced write failure")
}

type flushErrWriter struct {
	buf      bytes.Buffer
	flushErr error
}

func (f *flushErrWriter) Write(p []byte) (int, error) { return f.buf.Write(p) }
func (f *flushErrWriter) Flush() error                { return f.flushErr }

type flushNoErrWriter struct {
	buf     bytes.Buffer
	flushed bool
}

func (f *flushNoErrWriter) Write(p []byte) (int, error) { return f.buf.Write(p) }
func (f *flushNoErrWriter) Flush()                      { f.flushed = true }

type syncErrWriter struct {
	buf     bytes.Buffer
	syncErr error
	synced  bool
}

func (s *syncErrWriter) Write(p []byte) (int, error) { return s.buf.Write(p) }
func (s *syncErrWriter) Sync() error {
	s.synced = true
	return s.syncErr
}

type stubLeaseStore struct {
	getErr     error
	acquireErr error
	renewErr   error
	releaseErr error
	lease      *LeaderLease
}

func (s *stubLeaseStore) GetLease(_ context.Context) (*LeaderLease, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.lease, nil
}

func (s *stubLeaseStore) AcquireLease(_ context.Context, nodeID string, ttl time.Duration, now time.Time) (*LeaderLease, bool, error) {
	if s.acquireErr != nil {
		return nil, false, s.acquireErr
	}
	l := &LeaderLease{LeaderID: nodeID, FencingToken: 1, ExpiresAt: now.Add(ttl)}
	s.lease = l
	return l, true, nil
}

func (s *stubLeaseStore) RenewLease(_ context.Context, nodeID string, token int64, ttl time.Duration, now time.Time) (*LeaderLease, error) {
	if s.renewErr != nil {
		return nil, s.renewErr
	}
	l := &LeaderLease{LeaderID: nodeID, FencingToken: token, ExpiresAt: now.Add(ttl)}
	s.lease = l
	return l, nil
}

func (s *stubLeaseStore) ReleaseLease(_ context.Context, _ string, _ int64) error {
	return s.releaseErr
}

func TestCallbackCLI_FlagsPayloadFormatsAndHelpers(t *testing.T) {
	// Wrong-typed flags exercise error fallback branches in getCallback*Flag helpers
	badCmd := &cobra.Command{}
	badCmd.Flags().Int("log-file", 1, "")
	badCmd.Flags().String("append", "nope", "")
	badCmd.Flags().String("queue-size", "nope", "")
	assert.Equal(t, "fb", getCallbackStringFlag(badCmd, "log-file", "fb"))
	assert.True(t, getCallbackBoolFlag(badCmd, "append", true))
	assert.Equal(t, 7, getCallbackIntFlag(badCmd, "queue-size", 7))

	// resolveCallbackLogFile fails when projectRoot is a regular file
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	_, err := resolveCallbackLogFile(blockingFile, "")
	require.Error(t, err)

	// readCallbackPayload surfaces reader error
	readCmd := &cobra.Command{}
	readCmd.SetContext(pkgctx.WithStdinReader(context.Background(), failingPayloadReader{}))
	_, err = readCallbackPayload(readCmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read stdin")

	// resolveCallbackSorter priority
	sorter, err := resolveCallbackSorter(callbackSortPriority)
	require.NoError(t, err)
	_, ok := sorter.(*PrioritySorter)
	assert.True(t, ok)

	// resolveCallbackFormat covers all switch arms
	formatCases := map[string]string{
		"jsonl":   outputtypes.IDJSONL,
		"json":    outputtypes.IDJSON,
		"yaml":    outputtypes.IDYAML,
		"table":   outputtypes.IDText,
		"unknown": outputtypes.IDText,
	}
	for raw, want := range formatCases {
		c := NewNotifyCmd()
		require.NoError(t, c.Flags().Set("format", raw))
		assert.Equal(t, want, resolveCallbackFormat(c))
	}

	// summarizeCallbackMeshMessage defaults and 240-char truncation
	assert.Equal(t, "scheduler callback unknown done", summarizeCallbackMeshMessage(map[string]any{}))
	longMsg := summarizeCallbackMeshMessage(map[string]any{
		"job_id": "job-1",
		"status": "failed",
		"error":  strings.Repeat("e", 300),
	})
	assert.Len(t, longMsg, callbackMeshMessageMaxLen)
}

func TestCallbackCLI_HandleCallbackBranches(t *testing.T) {
	// Clear ambient project/test root env overrides so empty-root discovery hits "project root not found".
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	// handleCallback with empty ProjectRoot in uninitialized dir -> project root not found
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	err := handleCallback(cli.ContextForProjectRoot(""), NewNotifyCmd())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	// handleCallback resolveCallbackLogFile error when projectRoot is a regular file
	blockingFile := filepath.Join(t.TempDir(), "file-root")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	err = handleCallback(cli.ContextForProjectRoot(blockingFile), NewNotifyCmd())
	require.Error(t, err)

	// handleCallback with queue-size > 0 and valid payload
	projectRoot := t.TempDir()
	logPath := filepath.Join(projectRoot, "queued.log")
	cmdQueued := NewNotifyCmd()
	require.NoError(t, cmdQueued.Flags().Set("log-file", logPath))
	require.NoError(t, cmdQueued.Flags().Set("queue-size", "4"))
	cmdQueued.SetContext(pkgctx.WithStdinReader(context.Background(), strings.NewReader(`{"job_id":"q1","success":true}`)))
	cli.SetContext(cmdQueued, cli.ContextForProjectRoot(projectRoot))
	require.NoError(t, cmdQueued.Execute())
	GetProcessor().Shutdown()

	// handleCallback ProcessDirect error when log-file is an existing directory
	dirAsLog := filepath.Join(projectRoot, "dir-as-log")
	require.NoError(t, fileutil.MkdirAll(dirAsLog, 0o755))
	cmdDirErr := NewNotifyCmd()
	require.NoError(t, cmdDirErr.Flags().Set("log-file", dirAsLog))
	cmdDirErr.SetContext(pkgctx.WithStdinReader(context.Background(), strings.NewReader(`{"job_id":"d1"}`)))
	err = handleCallback(cli.ContextForProjectRoot(projectRoot), cmdDirErr)
	require.Error(t, err)

	// maybeStampSchedulerMeshStatus error swallowing + maybeClearInflight error swallowing (non-empty dir)
	maybeStampSchedulerMeshStatus(true, blockingFile, map[string]any{"job_id": "j1"})
	nonEmptyDir := filepath.Join(projectRoot, "non-empty")
	require.NoError(t, fileutil.MkdirAll(nonEmptyDir, 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("x"), 0o600))
	maybeClearInflight(nonEmptyDir)
}

func TestWireFramingAndProtocol_BoundaryCoverage(t *testing.T) {
	// PackBatch reusing sufficient dst capacity
	f1 := Frame{Header: NewFrameHeader(1, FlagNone, 2), Payload: []byte("hi")}
	dst := make([]byte, 0, HeaderSize+16)
	packed, err := PackBatch([]Frame{f1}, dst)
	require.NoError(t, err)
	assert.Len(t, packed, HeaderSize+2)

	// UnpackBatchInto with truncated/corrupt bytes
	_, err = UnpackBatchInto([]byte("bad"), nil)
	require.Error(t, err)

	// WireBufferPool default cap, nil release, undersized release
	pool := NewWireBufferPool(0)
	assert.Equal(t, DefaultPooledBufferSize, pool.capacity)
	pool.Release(nil)
	pool.Release(&PooledBuffer{Buf: make([]byte, 8)})

	// EncodeFramePooled oversized payload (> DefaultPooledBufferSize)
	oversizedPayload := bytes.Repeat([]byte("a"), DefaultPooledBufferSize+128)
	enc, release, err := EncodeFramePooled(NewFrameHeader(9, FlagNone, uint32(len(oversizedPayload))), oversizedPayload)
	require.NoError(t, err)
	assert.Len(t, enc, HeaderSize+len(oversizedPayload))
	release()

	// WireProtocolCodec: EncodeEntry small buf reallocation & DecodeEntry invalid JSON with valid CRC
	codec := NewWireProtocolCodec()
	entry := &CallbackEntry{JobID: "wp-1", Seq: 5, Timestamp: time.Now().UTC(), Payload: map[string]any{"k": "v"}}
	wireBytes, err := codec.EncodeEntry(entry, make([]byte, 0, 4))
	require.NoError(t, err)
	assert.Greater(t, len(wireBytes), WireHeaderSize)

	badJSON := []byte("{invalid-json")
	frame := make([]byte, WireHeaderSize+len(badJSON))
	codec.writeHeader(frame[:WireHeaderSize], 1, time.Now().UnixNano(), uint32(len(badJSON)))
	copy(frame[WireHeaderSize:], badJSON)
	binary.BigEndian.PutUint32(frame[28:32], crc32.Checksum(badJSON, crc32CastagnoliTable))
	_, _, err = codec.DecodeEntry(frame)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unmarshal entry payload")

	// WireBatchFramer empty & error branches
	framer := NewWireBatchFramer()
	emptyEnc, err := framer.EncodeBatch(nil, make([]byte, 4))
	require.NoError(t, err)
	assert.Empty(t, emptyEnc)
	_, err = framer.EncodeBatch([]*CallbackEntry{nil}, nil)
	require.Error(t, err)
	emptyDec, err := framer.DecodeBatch(nil)
	require.NoError(t, err)
	assert.Nil(t, emptyDec)
	_, err = framer.DecodeBatch([]byte("short"))
	require.Error(t, err)

	// AdaptiveCircuitBreaker multiple half-open probes
	cb := NewAdaptiveCircuitBreaker(AdaptiveCircuitBreakerConfig{
		FailureThreshold:  1,
		RecoveryTimeout:   time.Nanosecond,
		MaxHalfOpenProbes: 2,
	})
	cb.RecordFailure()
	cb.mu.Lock()
	cb.lastFailureTime = time.Now().Add(-time.Second)
	cb.mu.Unlock()
	require.NoError(t, cb.AllowRequest())
	require.NoError(t, cb.AllowRequest())
	assert.ErrorIs(t, cb.AllowRequest(), ErrCircuitHalfOpenProbing)
}

func TestProcessorAndQueue_BoundaryCoverage(t *testing.T) {
	root := t.TempDir()
	proc := NewProcessorForTest()
	defer proc.Shutdown()

	// Uninitialized Enqueue and GetQueueSize
	require.Error(t, proc.Enqueue(map[string]any{"job_id": "u1"}))
	assert.Equal(t, 0, proc.GetQueueSize())

	// Initialize twice cancels previous processorCtx
	logFile := filepath.Join(root, "p.log")
	require.NoError(t, proc.Initialize(root, logFile, true, 4, nil, outputtypes.IDText))
	require.NoError(t, proc.Initialize(root, logFile, true, 4, nil, outputtypes.IDText))

	// ProcessDirect with file-as-projectRoot and empty logFile
	blockingFile := filepath.Join(root, "blocking-file")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	require.Error(t, proc.ProcessDirect(blockingFile, "", true, map[string]any{"job_id": "j1"}, outputtypes.IDText))

	// writeLogEntryToFile with empty logFile (valid root and file-as-root)
	p2 := NewProcessorForTest()
	p2.projectRoot = root
	p2.outputFormat = ""
	entry := &CallbackEntry{Timestamp: time.Now().UTC(), Payload: map[string]any{"job_id": "j2", "error": "boom"}}
	require.NoError(t, p2.writeLogEntryToFile(entry))

	p2.projectRoot = blockingFile
	require.Error(t, p2.writeLogEntryToFile(entry))

	// writeLogEntryToFile parent dir creation failure, format errors, and dir-as-file open failure
	p2.logFile = filepath.Join(blockingFile, "child.log")
	require.Error(t, p2.writeLogEntryToFile(entry))

	p2.logFile = filepath.Join(root, "fmt.log")
	p2.outputFormat = outputtypes.IDJSONL
	badJSONEntry := &CallbackEntry{Timestamp: time.Now().UTC(), Payload: map[string]any{"ch": make(chan int)}}
	require.Error(t, p2.writeLogEntryToFile(badJSONEntry))
	_, err := p2.formatJSON(badJSONEntry)
	require.Error(t, err)
	_, err = p2.formatYAML(&CallbackEntry{Timestamp: time.Now().UTC(), Payload: map[string]any{"bad": failingYAMLValue{}}})
	require.Error(t, err)

	p2.logFile = root
	p2.outputFormat = outputtypes.IDText
	require.Error(t, p2.writeLogEntryToFile(entry))

	// Queue sorting tie-breakers, NewQueue(nil, nil), duplicate StartProcessing, ctx cancel, and processor error
	now := time.Now().UTC()
	ts := &TimestampSorter{}
	sorted := ts.Sort([]*CallbackEntry{
		{Timestamp: now, Priority: 5, JobID: "b"},
		{Timestamp: now, Priority: 10, JobID: "c"},
		{Timestamp: now, Priority: 5, JobID: "a"},
	})
	assert.Equal(t, []string{"c", "a", "b"}, []string{sorted[0].JobID, sorted[1].JobID, sorted[2].JobID})

	q := NewQueue(4, nil, nil)
	errSeen := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	q.StartProcessing(ctx, func(_ *CallbackEntry) error {
		select {
		case errSeen <- struct{}{}:
		default:
		}
		return errors.New("boom")
	})
	q.StartProcessing(ctx, func(_ *CallbackEntry) error { return nil }) // duplicate ignored
	require.NoError(t, q.Enqueue(&CallbackEntry{JobID: "q-err", Payload: map[string]any{}}))
	select {
	case <-errSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for queue processor callback")
	}
	cancel()
	q.StopProcessing()
}

func TestSubscribers_WALShockwaveMetricsBoundaries(t *testing.T) {
	// KernelWALSubscriber ensureWAL error and criterion_satisfied event synthesis
	blockingFile := filepath.Join(t.TempDir(), "not-dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	walBad := NewKernelWALSubscriber(blockingFile)
	require.Error(t, walBad.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{"job_id": "j1"}}))

	walOK := NewKernelWALSubscriber(t.TempDir())
	require.NoError(t, walOK.Notify(context.Background(), &CallbackEntry{
		Timestamp: time.Now().UTC(),
		Payload: map[string]any{
			"job_id":      "j-crit",
			"object_id":   "REQ-1",
			"kind":        "requirement",
			"criteria_id": "CRIT-1",
		},
	}))

	// MultiSubscriberDispatcher nil registration and empty dispatch
	disp := NewMultiSubscriberDispatcher(nil)
	disp.Register(nil)
	assert.Nil(t, disp.RegisterResilient(nil, ResilientSubscriberConfig{}))
	require.NoError(t, disp.Dispatch(context.Background(), &CallbackEntry{}))

	// ShockwaveSubscriber closed, nil bus, nil ctx, zero timestamp, async drop with logger
	bus := storage.NewInvalidationShockwaveBus()
	sw := NewShockwaveSubscriber(bus)
	require.NoError(t, sw.Notify(nil, &CallbackEntry{Payload: map[string]any{"object_id": "OBJ-1"}})) //nolint:staticcheck // intentionally testing nil ctx guard
	require.NoError(t, sw.Close())
	assert.ErrorIs(t, sw.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{}}), ErrSubscriberClosed)

	nilBusSub := &ShockwaveSubscriber{}
	assert.ErrorIs(t, nilBusSub.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{}}), ErrNilBus)

	// Unstarted async channel of size 1 deterministically triggers full-queue drop + logger path
	fullAsync := &ShockwaveSubscriber{
		name:    "full-async",
		bus:     bus,
		async:   true,
		eventCh: make(chan storage.MutationEvent, 1),
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
	require.NoError(t, fullAsync.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{"job_id": "j1"}}))
	require.NoError(t, fullAsync.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{"job_id": "j2"}}))

	// MetricsSubscriber percentile clamping and bucketToDuration edges
	var zeroBuckets [LatencyBucketCount]int64
	assert.Greater(t, calculatePercentile(zeroBuckets, 5, 2.0), time.Duration(0))
	assert.Equal(t, time.Duration(0), bucketToDuration(0, 1, 1))
	assert.Equal(t, time.Nanosecond, bucketToDuration(1, 1, 1))
}

func TestResilientSubscriber_QueueAndBlockBoundaries(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	entry := &CallbackEntry{JobID: "r1", Payload: map[string]any{}}

	// Defaults + nil inner subscriber
	nilRes := NewResilientSubscriber(nil, ResilientSubscriberConfig{})
	require.NoError(t, nilRes.Notify(context.Background(), entry))

	// Tripped breaker logs warning when Logger is set
	cb := NewAdaptiveCircuitBreaker(AdaptiveCircuitBreakerConfig{FailureThreshold: 1, RecoveryTimeout: time.Hour})
	cb.Trip()
	tripped := NewResilientSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), ResilientSubscriberConfig{
		Breaker: cb,
		Logger:  logger,
	})
	require.Error(t, tripped.Notify(context.Background(), entry))

	// Throttled silent drop
	rsSilent := NewResilientSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), ResilientSubscriberConfig{
		QueueCapacity:      1,
		HighWatermark:      1,
		DropPolicy:         DropNewest,
		BackpressurePolicy: BackpressureDropSilent,
	})
	_, pushErr := rsSilent.Queue().Push(entry)
	require.NoError(t, pushErr)
	require.NoError(t, rsSilent.Notify(context.Background(), entry))

	// Unthrottled but full DropNewest -> pushErr silent vs error
	rsSilent.Queue().throttled.Store(false)
	require.NoError(t, rsSilent.Notify(context.Background(), entry))

	rsErr := NewResilientSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), ResilientSubscriberConfig{
		QueueCapacity:      1,
		HighWatermark:      1,
		DropPolicy:         DropNewest,
		BackpressurePolicy: BackpressureDropError,
	})
	_, pushErr = rsErr.Queue().Push(entry)
	require.NoError(t, pushErr)
	rsErr.Queue().throttled.Store(false)
	assert.ErrorIs(t, rsErr.Notify(context.Background(), entry), ErrQueueFull)

	// Unthrottled full DropOldest -> evicted != nil path
	rsOldest := NewResilientSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), ResilientSubscriberConfig{
		QueueCapacity:      1,
		HighWatermark:      1,
		DropPolicy:         DropOldest,
		BackpressurePolicy: BackpressureDropError,
	})
	_, pushErr = rsOldest.Queue().Push(entry)
	require.NoError(t, pushErr)
	rsOldest.Queue().throttled.Store(false)
	require.NoError(t, rsOldest.Notify(context.Background(), entry))

	// BackpressureBlock: default BlockTimeout + cancelled ctx, and short timeout expiry
	rsBlock := NewResilientSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), ResilientSubscriberConfig{
		MaxConcurrent:      1,
		BackpressurePolicy: BackpressureBlock,
	})
	rsBlock.sem <- struct{}{}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, rsBlock.Notify(cancelCtx, entry), context.Canceled)

	rsBlock.cfg.BlockTimeout = time.Millisecond
	require.Error(t, rsBlock.Notify(context.Background(), entry))
	<-rsBlock.sem

	// Unknown backpressure policy hits !acquired guard
	rsUnknown := NewResilientSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), ResilientSubscriberConfig{
		MaxConcurrent:      1,
		BackpressurePolicy: BackpressureStrategy(99),
	})
	require.Error(t, rsUnknown.Notify(context.Background(), entry))
}

func TestHashingRingAndRebalancer_BoundaryCoverage(t *testing.T) {
	ring := NewConsistentHashingRing(HashRingConfig{VnodeCount: 0})
	assert.Equal(t, DefaultVirtualNodeCount, ring.vnodeCount)
	require.NoError(t, ring.AddNode("n1"))

	// Corrupt vnodes map to hit missing owner guard in GetNode
	ring.mu.Lock()
	for k := range ring.vnodes {
		delete(ring.vnodes, k)
	}
	ring.mu.Unlock()
	_, err := ring.GetNode("k1")
	require.Error(t, err)

	// Rebalancer helpers: resolveHashOwner empty, ringsEquivalent mismatch, owner change, PlanHandoff skip
	assert.Equal(t, "", resolveHashOwner(nil, nil, 123))
	reb := NewPartitionRebalancer()
	s1 := ringSnapshot{ring: []uint32{10}, vnodes: map[uint32]string{10: "n1"}}
	s2 := ringSnapshot{ring: []uint32{10}, vnodes: map[uint32]string{10: "n2"}}
	assert.False(t, reb.ringsEquivalent(s1, s2))
	migs := reb.collectOwnerChangeMigrations(s1, s2, time.Now().UTC())
	require.Len(t, migs, 1)
	assert.Equal(t, "n1", migs[0].SourceNode)
	assert.Equal(t, "n2", migs[0].TargetNode)

	r2 := NewConsistentHashingRing(HashRingConfig{VnodeCount: 2})
	require.NoError(t, r2.AddNode("a"))
	require.NoError(t, r2.AddNode("b"))
	r2.mu.Lock()
	for h, owner := range r2.vnodes {
		if owner == "a" {
			r2.vnodes[h] = "b"
			break
		}
	}
	r2.mu.Unlock()
	plan, err := reb.PlanHandoff("a", r2)
	require.NoError(t, err)
	assert.Len(t, plan, 1)
}

func TestRingBufferAndWALTruncation_BoundaryCoverage(t *testing.T) {
	rb := NewRingBuffer(0)
	assert.Equal(t, DefaultRingBufferCapacity, rb.Capacity())
	rb.Push(&CallbackEntry{Seq: 1})
	assert.Equal(t, int64(0), rb.Watermark())

	srb := NewShardedRingBuffer(0, 0)
	assert.Equal(t, DefaultShardedRingBufferShards, srb.NumShards())
	assert.Equal(t, DefaultShardedRingBufferShards, normalizePowerOfTwo(2))
	assert.Nil(t, srb.Shard(-1))
	assert.Equal(t, 0, srb.ShardIndexFor(nil))
	assert.False(t, srb.Push(nil))
	assert.Empty(t, srb.DrainShard(-1, 5))

	assert.Equal(t, "id-1", extractKeyFromPayload(map[string]any{"id": "id-1"}))
	assert.Equal(t, "", extractKeyFromPayload(map[string]any{}))

	// ensureSequence from payload seq (int64 + non-numeric fallback)
	eSeq := &CallbackEntry{Payload: map[string]any{"seq": int64(42)}}
	srb.Push(eSeq)
	assert.Equal(t, int64(42), eSeq.Seq)
	eBadSeq := &CallbackEntry{Payload: map[string]any{"seq": "bad"}}
	srb.Push(eBadSeq)
	assert.Greater(t, eBadSeq.Seq, int64(0))

	// Auto-truncation success and error paths
	var truncCalled atomic.Int64
	srbAuto := NewShardedRingBuffer(4, 2, WithAutoTruncateDelta(1), WithWALTruncator(WALTruncateFunc(func(wm int64) error {
		truncCalled.Store(wm)
		return nil
	})))
	srbAuto.Push(&CallbackEntry{JobID: "a", Seq: 5})
	srbAuto.DrainAll(10)
	assert.Equal(t, int64(5), truncCalled.Load())

	srbAuto.SetTruncateHook(func(_ int64) error { return errors.New("trunc fail") })
	srbAuto.Push(&CallbackEntry{JobID: "a", Seq: 10})
	srbAuto.DrainAll(10)

	// TruncateLifecycleWALFile boundaries
	_, _, err := TruncateLifecycleWALFile("", 10)
	require.Error(t, err)
	r, tr, err := TruncateLifecycleWALFile(filepath.Join(t.TempDir(), "w.wal"), 0)
	require.NoError(t, err)
	assert.Equal(t, 0, r+tr)

	blockingFile := filepath.Join(t.TempDir(), "block")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	_, _, err = TruncateLifecycleWALFile(filepath.Join(blockingFile, "w.wal"), 5)
	require.Error(t, err)

	dirRoot := t.TempDir()
	walPath := filepath.Join(dirRoot, "events.wal")
	require.NoError(t, fileutil.WriteFile(walPath, []byte(`{"seq":1}`+"\n"), 0o600))
	require.NoError(t, fileutil.MkdirAll(walPath+".truncating", 0o755))
	_, _, err = TruncateLifecycleWALFile(walPath, 5)
	require.Error(t, err)

	// writeWALRecord errors and NewLifecycleWALFileTruncator error path
	require.Error(t, writeWALRecord(boundaryErrWriter{}, []byte("line")))
	assert.ErrorIs(t, writeWALRecord(boundaryErrWriter{short: true}, []byte("line")), io.ErrShortWrite)
	_, _, err = filterWALFile(dirRoot, filepath.Join(dirRoot, "out.wal"), 5)
	require.Error(t, err)
	require.Error(t, NewLifecycleWALFileTruncator("").TruncateBefore(5))
}

func TestLeaderElector_BoundaryAndStoreCoverage(t *testing.T) {
	// Default config values
	el, err := NewLeaderElector(LeaderElectorConfig{NodeID: "node-a"})
	require.NoError(t, err)
	assert.Equal(t, DefaultLeaseTTL, el.config.LeaseTTL)
	assert.Nil(t, el.CurrentLease())
	el.config.Clock = nil
	assert.False(t, el.now().IsZero())

	// LeaderID when follower observes another leader
	el.mu.Lock()
	el.observedLeader = &LeaderLease{LeaderID: "other", ExpiresAt: time.Now().Add(time.Minute)}
	el.mu.Unlock()
	assert.Equal(t, "other", el.LeaderID())

	// ValidateFencingToken when fencingToken > highestValidatedToken
	el.fencingToken.Store(10)
	el.highestValidatedToken.Store(2)
	assert.False(t, el.ValidateFencingToken(5))
	assert.True(t, el.ValidateFencingToken(10))

	// Campaign when already leader renews (success and failure)
	store := &stubLeaseStore{}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	disp := NewMultiSubscriberDispatcher(logger)
	disp.Register(NewFuncSubscriber("fail", func(context.Context, *CallbackEntry) error { return errors.New("disp err") }))
	el2, err := NewLeaderElector(LeaderElectorConfig{
		NodeID:     "node-b",
		Store:      store,
		Dispatcher: disp,
		Logger:     logger,
	})
	require.NoError(t, err)
	won, err := el2.Campaign(context.Background())
	require.NoError(t, err)
	assert.True(t, won)
	won, err = el2.Campaign(context.Background())
	require.NoError(t, err)
	assert.True(t, won)

	store.renewErr = errors.New("renew failed")
	won, err = el2.Campaign(context.Background())
	require.Error(t, err)
	assert.False(t, won)

	// Campaign acquire error reverts role to follower
	store.acquireErr = errors.New("acquire failed")
	won, err = el2.Campaign(context.Background())
	require.Error(t, err)
	assert.False(t, won)
	assert.Equal(t, RoleFollower, el2.Role())

	// MemoryLeaderLeaseStore cancelled ctx, nil GetLease, expired RenewLease
	mem := NewMemoryLeaderLeaseStore()
	l, err := mem.GetLease(context.Background())
	require.NoError(t, err)
	assert.Nil(t, l)

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = mem.GetLease(cctx)
	require.Error(t, err)
	_, _, err = mem.AcquireLease(cctx, "n", time.Second, time.Now())
	require.Error(t, err)
	_, err = mem.RenewLease(cctx, "n", 1, time.Second, time.Now())
	require.Error(t, err)
	require.Error(t, mem.ReleaseLease(cctx, "n", 1))
	require.Error(t, el2.Renew(cctx))

	now := time.Now()
	got, _, err := mem.AcquireLease(context.Background(), "n1", time.Second, now)
	require.NoError(t, err)
	_, err = mem.RenewLease(context.Background(), "n1", got.FencingToken, time.Second, now.Add(2*time.Second))
	assert.ErrorIs(t, err, ErrLeaseExpired)
}

func TestLeaderElector_TickNotifyAndLifecycle(t *testing.T) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	store := &stubLeaseStore{}
	el, err := NewLeaderElector(LeaderElectorConfig{
		NodeID: "node-t",
		Store:  store,
		Logger: logger,
	})
	require.NoError(t, err)

	// Stop before Start is a no-op; double Start is a no-op
	require.NoError(t, el.Stop())
	require.NoError(t, el.Start(context.Background()))
	require.NoError(t, el.Start(context.Background()))
	require.NoError(t, el.Stop())

	// tick() as follower with GetLease error, then winning failover with logger
	el.loopCtx = context.Background()
	store.getErr = errors.New("store down")
	el.tick()
	store.getErr = nil
	el.tick()
	assert.True(t, el.IsLeader())

	// tick() as leader with failing Renew logs warning and vacates leadership
	store.renewErr = errors.New("lost lease")
	el.tick()
	assert.False(t, el.IsLeader())

	// Re-acquire leadership, then observe rival leader via Notify -> demotes local leader
	store.renewErr = nil
	_, err = el.Campaign(context.Background())
	require.NoError(t, err)
	require.NoError(t, el.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{objects.FieldKeyCallbackType: "other"}}))
	require.NoError(t, el.Notify(context.Background(), &CallbackEntry{
		Payload: map[string]any{
			objects.FieldKeyCallbackType: CallbackTypeLeaderElection,
			FieldKeyTransition:           TransitionElected,
			FieldKeyLeaderID:             "rival",
			FieldKeyFencingToken:         int64(99),
			FieldKeyExpiresAt:            "not-a-timestamp",
		},
	}))
	assert.False(t, el.IsLeader())
	el.updateFencingToken(0)
}

func TestGossipSWIM_BoundaryAndIndirectProbeCoverage(t *testing.T) {
	now := time.Now().UTC()
	transport := NewMemoryGossipTransport()
	transport.SetUnreachable("dead-relay", true)
	transport.SetUnreachable("dead-target", true)
	_, err := transport.PingReq(context.Background(), "dead-relay", "peer-a")
	require.Error(t, err)
	_, err = transport.PingReq(context.Background(), "relay-ok", "dead-target")
	require.Error(t, err)

	pool := NewGossipMemberPool(func() time.Time { return now })
	require.NoError(t, pool.AddMember(NodeMetadata{ID: "peer-1"})) // default state -> NodeAlive
	assert.False(t, pool.SetState("missing", NodeDead, 1))
	assert.True(t, pool.UpdateState("peer-1", NodeDead, 0))
	assert.False(t, pool.UpdateState("peer-1", NodeAlive, 0)) // invalid same-incarnation transition
	assert.False(t, canTransitionAtSameIncarnation(NodeState("bogus"), NodeAlive))

	require.NoError(t, pool.AddMember(NodeMetadata{ID: "alive-a", State: NodeAlive}))
	selected := pool.SelectRandomMembers(5, "peer-1")
	require.Len(t, selected, 1)

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	disp := NewMultiSubscriberDispatcher(logger)
	disp.Register(NewFuncSubscriber("fail", func(context.Context, *CallbackEntry) error { return errors.New("disp fail") }))
	var callbackHits atomic.Int32
	det, err := NewSWIMFailureDetector(GossipConfig{
		LocalNodeID:    "local",
		PingInterval:   50 * time.Millisecond,
		PingTimeout:    20 * time.Millisecond,
		SuspectTimeout: 10 * time.Millisecond,
		Clock:          func() time.Time { return now },
		Transport:      transport,
		Dispatcher:     disp,
		Logger:         logger,
		OnMembershipChanged: func(_ NodeMetadata, _, _ NodeState) {
			callbackHits.Add(1)
		},
	}, nil)
	require.NoError(t, err)

	// Probe with no peers
	require.NoError(t, det.Probe(context.Background()))

	// Ping & PingReq with nil ctx, relay returning (false, nil), and timeout
	ack, err := det.Ping(nil, "peer-x") //nolint:staticcheck // intentionally testing nil ctx guard
	require.NoError(t, err)
	assert.True(t, ack)

	transport.SetPingReqHook("relay-false", func(_ context.Context, _, _ string) (bool, error) { return false, nil })
	ack, err = det.PingReq(nil, "peer-x", []string{"relay-false"}) //nolint:staticcheck // intentionally testing nil ctx guard
	require.NoError(t, err)
	assert.False(t, ack)

	transport.SetPingReqHook("relay-slow", func(ctx context.Context, _, _ string) (bool, error) {
		<-ctx.Done()
		return false, ctx.Err()
	})
	_, err = det.PingReq(context.Background(), "peer-x", []string{"relay-slow"})
	require.Error(t, err)

	// Indirect probe succeeds and clears suspicion on a suspect peer
	require.NoError(t, det.Pool().AddMember(NodeMetadata{ID: "peer-suspect", State: NodeSuspect}))
	require.NoError(t, det.Pool().AddMember(NodeMetadata{ID: "relay-good", State: NodeAlive}))
	transport.SetDirectUnreachable("peer-suspect", true)
	det.loopCtx = context.Background()
	det.tick()
	det.handleProbeSuccess(context.Background(), NodeMetadata{ID: "peer-suspect", State: NodeSuspect})
	assert.Greater(t, callbackHits.Load(), int32(0))
}

func TestGossipSWIM_NotifyAndSuspectTimeoutBoundaries(t *testing.T) {
	now := time.Now().UTC()
	det, err := NewSWIMFailureDetector(GossipConfig{
		LocalNodeID:    "local",
		SuspectTimeout: time.Second,
		Clock:          func() time.Time { return now },
	}, nil)
	require.NoError(t, err)

	// checkSuspectTimeouts skips local node even if marked suspect
	det.Pool().SetState("local", NodeSuspect, 0)
	det.checkSuspectTimeouts(context.Background())
	det.dispatchStateChange(context.Background(), "local", NodeSuspect, NodeAlive, 1, "")

	// Notify early returns: nil entry, wrong type, empty nodeID, local non-suspect
	require.NoError(t, det.Notify(context.Background(), nil))
	require.NoError(t, det.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{objects.FieldKeyCallbackType: "other"}}))
	require.NoError(t, det.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{objects.FieldKeyCallbackType: CallbackTypeGossipMembership}}))
	require.NoError(t, det.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{
		objects.FieldKeyCallbackType: CallbackTypeGossipMembership,
		FieldKeyNodeID:               "local",
		FieldKeyGossipState:          string(NodeAlive),
	}}))
}

func TestDLQRedrive_BoundaryAndIntegrityCoverage(t *testing.T) {
	pq := NewPoisonPillQuarantine(0)
	assert.Equal(t, 500, pq.Capacity())

	mgr := NewDistributedDLQManager(WithCapacity(10), WithMaxAttempts(1))
	okSub := NewFuncSubscriber("ok", func(context.Context, *CallbackEntry) error { return nil })
	failSub := NewFuncSubscriber("fail", func(context.Context, *CallbackEntry) error { return errors.New("fail") })

	env1, err := mgr.Enqueue(context.Background(), &CallbackEntry{JobID: "j1", Payload: map[string]any{}}, "sub-1", "e1")
	require.NoError(t, err)
	env2, err := mgr.Enqueue(context.Background(), &CallbackEntry{JobID: "j2", Payload: map[string]any{}}, "sub-1", "e2")
	require.NoError(t, err)

	// List with Limit and stale order entry
	mgr.mu.Lock()
	mgr.order = append([]string{"stale-id"}, mgr.order...)
	mgr.mu.Unlock()
	limited := mgr.List(DLQFilter{Limit: 1})
	require.Len(t, limited, 1)

	// Redrive failure moves env1 to poisonPills; Get retrieves poison pill
	require.Error(t, mgr.Redrive(context.Background(), env1.ID, failSub))
	gotPill, err := mgr.Get(env1.ID)
	require.NoError(t, err)
	assert.Equal(t, env1.ID, gotPill.ID)

	// Redrive errors: nil sub, nonexistent id, envelope already at MaxAttempts
	assert.ErrorIs(t, mgr.Redrive(context.Background(), env2.ID, nil), ErrNilSubscriber)
	assert.ErrorIs(t, mgr.Redrive(context.Background(), "missing", okSub), ErrEnvelopeNotFound)
	mgr.mu.Lock()
	mgr.envelopes[env2.ID].AttemptCount = mgr.envelopes[env2.ID].MaxAttempts
	mgr.mu.Unlock()
	assert.ErrorIs(t, mgr.Redrive(context.Background(), env2.ID, okSub), ErrMaxAttemptsExceeded)

	// RedriveBatch nil sub & cancelled ctx
	_, err = mgr.RedriveBatch(context.Background(), DLQFilter{}, nil)
	assert.ErrorIs(t, err, ErrNilSubscriber)
	env3, err := mgr.Enqueue(context.Background(), &CallbackEntry{JobID: "j3", Payload: map[string]any{}}, "sub-1", "e3")
	require.NoError(t, err)
	cctx := newCanceledBoundaryContext()
	_, err = mgr.RedriveBatch(cctx, DLQFilter{}, okSub)
	assert.ErrorIs(t, err, context.Canceled)

	// Purge retaining non-matching items
	purged, err := mgr.Purge(DLQFilter{Topic: "non-matching"})
	require.NoError(t, err)
	assert.Equal(t, 0, purged)
	assert.NotEmpty(t, env3.ID)

	// StartAutoRedrive nil sub, default interval, duplicate start, ctx cancel
	assert.ErrorIs(t, mgr.StartAutoRedrive(context.Background(), 0, nil), ErrNilSubscriber)
	autoCtx, autoCancel := context.WithCancel(context.Background())
	require.NoError(t, mgr.StartAutoRedrive(autoCtx, 0, okSub))
	require.NoError(t, mgr.StartAutoRedrive(autoCtx, 10*time.Millisecond, okSub))
	autoCancel()
	mgr.Stop()

	// Closed manager errors
	assert.ErrorIs(t, mgr.Redrive(context.Background(), env3.ID, okSub), ErrDLQClosed)
	_, err = mgr.RedriveBatch(context.Background(), DLQFilter{}, okSub)
	assert.ErrorIs(t, err, ErrDLQClosed)
	_, err = mgr.Purge(DLQFilter{})
	assert.ErrorIs(t, err, ErrDLQClosed)
	assert.ErrorIs(t, mgr.StartAutoRedrive(context.Background(), time.Millisecond, okSub), ErrDLQClosed)

	// Checksum, integrity, backoff, jitter, extractTopic edge cases
	assert.Equal(t, "", CalculateChecksum(nil))
	assert.NotEmpty(t, CalculateChecksum(&CallbackEntry{JobID: "j", Payload: map[string]any{"bad": make(chan int)}}))
	assert.ErrorIs(t, ValidateIntegrity(nil), ErrInvalidEnvelope)
	assert.ErrorIs(t, ValidateIntegrity(&QuarantineEnvelope{Entry: &CallbackEntry{}}), ErrCorruptedEnvelope)
	assert.Greater(t, CalculateBackoff(1, 0, 0), time.Duration(0))
	assert.Equal(t, time.Duration(0), computeJitter(0))
	assert.Equal(t, "default", extractTopic(&CallbackEntry{Payload: map[string]any{}}))
}

func TestTokenBucketAndFlowControl_BoundaryCoverage(t *testing.T) {
	// TokenBucketLimiter: InitialTokens clamped, TryAcquire after Close, waitForTokens with rate>0 and close/cancel
	tb, err := NewTokenBucketLimiter(TokenBucketConfig{Capacity: 5, InitialTokens: 10, RefillRate: 0})
	require.NoError(t, err)
	assert.Equal(t, int64(5), tb.AvailableTokens())
	require.NoError(t, tb.Close())
	assert.False(t, tb.TryAcquire(1))

	tbWait, err := NewTokenBucketLimiter(TokenBucketConfig{Capacity: 2, StartEmpty: true, RefillRate: 1})
	require.NoError(t, err)
	cctx := newCanceledBoundaryContext()
	require.Error(t, tbWait.waitForTokens(cctx, 2, make(chan struct{})))
	chClosed := make(chan struct{})
	close(chClosed)
	require.NoError(t, tbWait.waitForTokens(context.Background(), 2, chClosed))
	require.NoError(t, tbWait.Close())
	assert.ErrorIs(t, tbWait.waitForTokens(context.Background(), 2, make(chan struct{})), ErrLimiterClosed)

	// DRR queue boundaries: empty id, duplicate reg, nil entry, default cost, unknown QueueDepth, closed DequeueBlocking
	drr := NewDeficitRoundRobinQueue(DeficitRoundRobinConfig{})
	assert.ErrorIs(t, drr.RegisterSubscriber("", 10, 20, 5), ErrInvalidConfiguration)
	require.NoError(t, drr.RegisterSubscriber("s1", 10, 20, 5))
	assert.ErrorIs(t, drr.RegisterSubscriber("s1", 10, 20, 5), ErrSubscriberExists)
	assert.ErrorIs(t, drr.Enqueue("", &CallbackEntry{}, 1), ErrInvalidConfiguration)
	require.NoError(t, drr.Enqueue("s1", &CallbackEntry{JobID: "j1"}, 0))
	assert.Equal(t, 0, drr.QueueDepth("missing"))
	drr.removeActiveAt(-1)
	drr.mu.Lock()
	drr.activeList = append(drr.activeList, "ghost")
	drr.mu.Unlock()
	_, deqErr := drr.Dequeue()
	require.NoError(t, deqErr)

	_, err = drr.DequeueBlocking(cctx)
	assert.ErrorIs(t, err, context.Canceled)
	require.NoError(t, drr.Close())
	_, err = drr.DequeueBlocking(context.Background())
	assert.ErrorIs(t, err, ErrQueueClosed)

	// FlowControlManager boundaries
	_, err = NewFlowControlManager(FlowControlConfig{Limiter: TokenBucketConfig{Capacity: 0}})
	require.Error(t, err)

	fcm, err := NewFlowControlManager(FlowControlConfig{
		Limiter: TokenBucketConfig{Capacity: 2, RefillRate: 0},
	})
	require.NoError(t, err)
	failSub := NewFuncSubscriber("f1", func(context.Context, *CallbackEntry) error { return errors.New("notify err") })
	require.NoError(t, fcm.RegisterSubscriber(failSub, 10, 20, 5))
	require.NoError(t, fcm.Submit("f1", &CallbackEntry{JobID: "j1"}, 2))
	assert.ErrorIs(t, fcm.Submit("f1", &CallbackEntry{JobID: "j2"}, 1), ErrCreditExhausted)
	_, err = fcm.DispatchNext(context.Background())
	require.Error(t, err)

	// DispatchNext when subscriber removed from map after enqueue
	require.NoError(t, fcm.drrQueue.Enqueue("orphan", &CallbackEntry{JobID: "o1"}, 1))
	_, err = fcm.DispatchNext(context.Background())
	assert.ErrorIs(t, err, ErrSubscriberNotFound)

	require.NoError(t, fcm.Close())
	assert.ErrorIs(t, fcm.RegisterSubscriber(NewFuncSubscriber("f2", nil), 1, 2, 3), ErrLimiterClosed)
}

func TestBackoffAndQuorumDampener_BoundaryCoverage(t *testing.T) {
	// AdaptiveBackoffCalculator: MinDelay == MaxDelay (delta <= 0)
	calc := NewAdaptiveBackoffCalculator(AdaptiveBackoffConfig{
		MinDelay:   10 * time.Millisecond,
		MaxDelay:   10 * time.Millisecond,
		Multiplier: 2.0,
	})
	assert.Equal(t, 10*time.Millisecond, calc.Calculate(1, 10*time.Millisecond))

	// QuorumDampener: empty topic, Check on Collapse, TopicStats missing, Reset empty, double Start, ctx cancel
	qd := NewQuorumDampener(QuorumDampenerConfig{
		RateLimit:     1,
		BurstCapacity: 1,
		WindowSize:    time.Second,
		Action:        DampingActionCollapse,
	})
	allowed, err := qd.Allow("")
	require.NoError(t, err)
	assert.True(t, allowed)
	assert.ErrorIs(t, qd.Check(""), ErrQuorumDampingActive)
	_, _, _, found := qd.TopicStats("")
	assert.True(t, found)
	_, _, _, found = qd.TopicStats("missing")
	assert.False(t, found)
	qd.Reset("")

	ctx, cancel := context.WithCancel(context.Background())
	qd.Start(ctx)
	qd.Start(ctx) // duplicate start is no-op
	cancel()
	qd.Stop()

	// DampedSubscriber: nil dampener/inner, cancelled ctx, logger rejection, collapse path, ctx cancel inside inner
	dsNil := NewDampedSubscriberWithComponents(nil, nil, nil)
	assert.Equal(t, "damped_nil", dsNil.Name())
	require.NoError(t, dsNil.Notify(context.Background(), &CallbackEntry{}))

	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	assert.ErrorIs(t, dsNil.Notify(cctx, &CallbackEntry{}), context.Canceled)

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	dsReject := NewDampedSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), DampedSubscriberConfig{
		DampenerConfig: QuorumDampenerConfig{RateLimit: 1, BurstCapacity: 1, WindowSize: time.Hour, Action: DampingActionReject},
		Logger:         logger,
	})
	require.NoError(t, dsReject.Notify(context.Background(), &CallbackEntry{JobID: "t1"}))
	assert.ErrorIs(t, dsReject.Notify(context.Background(), &CallbackEntry{JobID: "t1"}), ErrQuorumDampingActive)

	dsCollapse := NewDampedSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error { return nil }), DampedSubscriberConfig{
		DampenerConfig: QuorumDampenerConfig{RateLimit: 1, BurstCapacity: 1, WindowSize: time.Hour, Action: DampingActionCollapse},
	})
	require.NoError(t, dsCollapse.Notify(context.Background(), &CallbackEntry{JobID: "t2"}))
	require.NoError(t, dsCollapse.Notify(context.Background(), &CallbackEntry{JobID: "t2"}))

	ctxInner, cancelInner := context.WithCancel(context.Background())
	dsCancel := NewDampedSubscriber(NewFuncSubscriber("s", func(context.Context, *CallbackEntry) error {
		cancelInner()
		return errors.New("transient")
	}), DampedSubscriberConfig{
		BackoffConfig: AdaptiveBackoffConfig{MinDelay: time.Millisecond, MaxDelay: time.Millisecond, MaxRetries: 3},
	})
	assert.ErrorIs(t, dsCancel.Notify(ctxInner, &CallbackEntry{JobID: "t3"}), context.Canceled)
}

func TestMeshTelemetryAndBackpressure_BoundaryCoverage(t *testing.T) {
	// SlidingWindowBuffer edge cases: tiny window duration, negative epoch timestamp, huge latency
	swb, err := NewSlidingWindowBuffer(time.Nanosecond, 10, nil)
	require.NoError(t, err)
	swb.Record(time.Unix(-10, 0), 1, 1, 0, time.Duration(1<<62))
	swb.bucketDuration = 0
	swb.Record(time.Now(), 1, 0, 0, 0)

	// MeshTelemetryAggregator nil entry, cancelled ctx, nil payload, non-positive capacity
	agg, err := NewMeshTelemetryAggregator(MeshTelemetryConfig{})
	require.NoError(t, err)
	agg.RecordBufferUtilization(1, 0)
	assert.ErrorIs(t, agg.Notify(context.Background(), nil), ErrNilTelemetryEntry)
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, agg.Notify(cctx, &CallbackEntry{}), context.Canceled)
	require.NoError(t, agg.Notify(context.Background(), &CallbackEntry{Payload: nil}))

	// MeshBackpressureThrottler boundaries
	th, err := NewMeshBackpressureThrottler(ThrottlerConfig{
		DefaultPolicy:          BackpressurePolicy(99),
		Aggregator:             agg,
		HighWatermark:          0.8,
		LowWatermark:           0.2,
		AdditiveIncrease:       50,
		MultiplicativeDecrease: 0.1,
	})
	require.NoError(t, err)
	pool, err := th.RegisterPool(SubscriberPoolConfig{
		PoolID:         "p1",
		InitialCredits: 0,
		MinRateLimit:   10,
		MaxRateLimit:   20,
	})
	require.NoError(t, err)
	assert.Equal(t, float64(10), pool.RateLimit())

	// Acquire: cancelled ctx, unknown default policy -> ErrCreditExhausted
	assert.ErrorIs(t, th.Acquire(cctx, "p1", 1), context.Canceled)
	assert.ErrorIs(t, th.Acquire(context.Background(), "p1", 1), ErrCreditExhausted)

	// RecordDrain clamps to min and max rate limits, plus missing pool & Acknowledge missing pool
	require.NoError(t, th.RecordDrain("p1", 1, 9, 10))
	assert.Equal(t, float64(10), pool.RateLimit())
	require.NoError(t, th.RecordDrain("p1", 1, 1, 10))
	assert.Equal(t, float64(20), pool.RateLimit())
	assert.ErrorIs(t, th.RecordDrain("missing", 1, 1, 10), ErrSubscriberNotFound)
	assert.ErrorIs(t, th.Acknowledge("missing", 1, time.Millisecond), ErrSubscriberNotFound)

	// Notify with aggregator vs without aggregator; controller with nil aggregator & nil throttler
	require.NoError(t, th.Notify(context.Background(), &CallbackEntry{Payload: map[string]any{}}))
	thNoAgg, err := NewMeshBackpressureThrottler(ThrottlerConfig{})
	require.NoError(t, err)
	require.NoError(t, thNoAgg.Notify(context.Background(), &CallbackEntry{}))

	ctrlNil := NewMeshTelemetryBackpressureController(nil, nil)
	require.NoError(t, ctrlNil.Notify(context.Background(), &CallbackEntry{}))
	require.NoError(t, ctrlNil.Close())

	// RegisterPool after Close fails
	require.NoError(t, th.Close())
	_, err = th.RegisterPool(SubscriberPoolConfig{PoolID: "p2"})
	assert.ErrorIs(t, err, ErrThrottlerClosed)
}

func TestTerminalSubscriber_BoundaryCoverage(t *testing.T) {
	// Default writer (os.Stderr)
	defSub := NewTerminalProgressSubscriber(TerminalSubscriberConfig{})
	assert.NotNil(t, defSub.writer)

	// Nil receiver Flush & Close
	var nilSub *TerminalProgressSubscriber
	require.NoError(t, nilSub.Flush())
	require.NoError(t, nilSub.Close())

	// Flush across flusherWithErr, flusherWithoutErr, and syncerWithErr (ok + err)
	fe := &flushErrWriter{flushErr: errors.New("flush fail")}
	s1 := NewTerminalProgressSubscriber(TerminalSubscriberConfig{Writer: fe})
	require.Error(t, s1.Flush())

	fn := &flushNoErrWriter{}
	s2 := NewTerminalProgressSubscriber(TerminalSubscriberConfig{Writer: fn})
	require.NoError(t, s2.Flush())
	assert.True(t, fn.flushed)

	se := &syncErrWriter{}
	s3 := NewTerminalProgressSubscriber(TerminalSubscriberConfig{Writer: se})
	require.NoError(t, s3.Flush())
	assert.True(t, se.synced)
	se.syncErr = errors.New("sync fail")
	require.Error(t, s3.Flush())

	// Async blocking enqueue with nil ctx, cancelled ctx, and worker write error
	sAsync := NewTerminalProgressSubscriber(TerminalSubscriberConfig{Writer: boundaryErrWriter{}, BufferSize: 1})
	require.NoError(t, sAsync.Notify(nil, &CallbackEntry{Payload: map[string]any{"status": "ok"}})) //nolint:staticcheck // intentionally testing nil ctx guard
	require.NoError(t, sAsync.Close())

	// Unstarted async channel full + cancelled ctx deterministically hits enqueueAsync ctx.Done
	sBlocked := &TerminalProgressSubscriber{
		cfg:     TerminalSubscriberConfig{BufferSize: 1},
		writer:  &bytes.Buffer{},
		eventCh: make(chan *CallbackEntry, 1),
	}
	sBlocked.eventCh <- &CallbackEntry{Payload: map[string]any{}}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, sBlocked.enqueueAsync(cctx, &CallbackEntry{Payload: map[string]any{}}), context.Canceled)

	// Close failing to write trailing newline in AnsiEnabled mode
	sAnsiErr := &TerminalProgressSubscriber{
		cfg:       TerminalSubscriberConfig{AnsiEnabled: true},
		writer:    boundaryErrWriter{},
		lastHadLF: false,
	}
	require.Error(t, sAnsiErr.Close())

	// Extractor & formatting edge cases
	assert.Equal(t, "", extractCallbackType(nil))
	assert.Equal(t, "", extractCallbackType(map[string]any{"foo": "bar"}))
	_, _, ok := extractSteps(map[string]any{"step": "bad", "total": "bad"})
	assert.False(t, ok)
	assert.True(t, isCompletionEvent(entryFields{status: "completed"}))
	tag, parts := formatCompletionEvent(entryFields{status: "failed", errMsg: "e", message: "extra"})
	assert.Equal(t, "[FAILED]", tag)
	assert.Contains(t, parts, "extra")
	assert.Equal(t, "[STATUS]\n", s2.formatEntry(&CallbackEntry{Payload: map[string]any{}}))
}

func TestSHMIPC_HeaderMmapAndVectorizedBoundaries(t *testing.T) {
	// validateAndParseHeader: wrong version & non-power-of-two capacity with valid checksum
	buf := make([]byte, SHMHeaderSize)
	hdr := SHMHeader{Version: 99, HeaderSize: SHMHeaderSize, SlotCapacity: 8, SlotPayloadSize: 64, SlotSize: 128}
	copy(hdr.Magic[:], SHMMagic)
	writeHeader(buf, &hdr)
	_, err := validateAndParseHeader(buf, 0)
	assert.ErrorIs(t, err, ErrUnsupportedVersion)

	hdr.Version = SHMVersion
	hdr.SlotCapacity = 3 // non power-of-two
	writeHeader(buf, &hdr)
	_, err = validateAndParseHeader(buf, 0)
	assert.ErrorIs(t, err, ErrInvalidCapacity)

	// OpenMemoryMappedRingBuffer parent dir error when parent is a regular file
	blockingFile := filepath.Join(t.TempDir(), "block")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	_, err = OpenMemoryMappedRingBuffer(filepath.Join(blockingFile, "ring.shm"), 8, 64)
	require.Error(t, err)

	// ReadBatch & DrainBatch unmarshal error on corrupt slot bytes
	ring, err := NewInMemoryRingBuffer(4, 64)
	require.NoError(t, err)
	slot, commit, err := ring.Reserve(4)
	require.NoError(t, err)
	copy(slot, []byte("{bad"))
	commit()
	_, err = ring.ReadBatch(2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unmarshal callback entry")

	slot2, commit2, err := ring.Reserve(4)
	require.NoError(t, err)
	copy(slot2, []byte("{bad"))
	commit2()
	assert.Empty(t, ring.DrainBatch(2))

	// Size() when head > tail returns 0
	ring.head.seq.Store(10)
	ring.tail.seq.Store(5)
	assert.Equal(t, uint64(0), ring.Size())

	// VectorizedBatchDispatcher defaults, nil RingBuffer DrainBatch, handler error, ring write error, ctx cancel flush
	dispCtx, dispCancel := context.WithCancel(context.Background())
	closedRing, err := NewInMemoryRingBuffer(4, 64)
	require.NoError(t, err)
	require.NoError(t, closedRing.Close())
	flushedCh := make(chan struct{}, 2)
	vbd, err := NewVectorizedBatchDispatcher(dispCtx, VectorizedBatchConfig{
		BatchCapacity: 1,
		RingBuffer:    closedRing,
		Handler: func(_ context.Context, _ []*CallbackEntry) error {
			select {
			case flushedCh <- struct{}{}:
			default:
			}
			return errors.New("handler boom")
		},
	})
	require.NoError(t, err)
	assert.Equal(t, SubscriberNameVectorizedBatch, vbd.Name())
	require.NoError(t, vbd.Notify(context.Background(), &CallbackEntry{JobID: "v1"}))
	select {
	case <-flushedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for vectorized flush")
	}
	dispCancel()
	require.NoError(t, vbd.Close())

	vbdNoRing, err := NewVectorizedBatchDispatcher(context.Background(), VectorizedBatchConfig{})
	require.NoError(t, err)
	assert.Empty(t, vbdNoRing.DrainBatch(4))
	require.NoError(t, vbdNoRing.Close())
}

func TestWorkStealing_TopologyPoolBalancerBoundaries(t *testing.T) {
	// WorkDeque nil PushBottom / PushTail
	dq := NewWorkDeque()
	dq.PushBottom(nil)
	dq.PushTail(nil)
	assert.Equal(t, 0, dq.Len())

	// TopologyPartitionMap defaults, duplicate AddWorker, SetWorkerCount(0), negative partitions, empty workers
	tpm := NewTopologyPartitionMap(0)
	assert.Equal(t, DefaultWorkStealingPartitions, tpm.NumPartitions())
	tpm.AddWorker(0)
	tpm.SetWorkerCount(0)
	assert.Equal(t, 1, tpm.NumWorkers())
	assert.Equal(t, 0, tpm.WorkerForPartition(-3))
	tpm.AssignPartition(-2, 0)
	tpm.mu.Lock()
	tpm.workers = nil
	tpm.rebalanceLocked()
	tpm.mu.Unlock()
	assert.Equal(t, 0, tpm.WorkerForPartition(1))

	// WorkStealingPool boundaries
	pool := NewWorkStealingPoolWithConfig(WorkStealingConfig{NumWorkers: 0})
	assert.Equal(t, 4, pool.Stats().ActiveWorkers)
	assert.Nil(t, pool.WorkerDeque(-1))
	pool.Rebalance(4) // no-op when equal
	pool.Rebalance(0) // clamps to 1
	_, ok := pool.Steal(0)
	assert.False(t, ok) // nw <= 1
	require.NoError(t, pool.Notify(context.Background(), &CallbackEntry{JobID: "ws-1"}))
	require.NoError(t, pool.Close())
	_, ok = pool.Steal(0)
	assert.False(t, ok)

	// WorkStealingBalancer boundaries
	_, err := NewWorkStealingBalancer([]string{""}, 4, nil)
	require.Error(t, err)
	bal, err := NewWorkStealingBalancer([]string{"n1", "n2"}, 4, nil)
	require.NoError(t, err)
	require.NoError(t, bal.AddNode("n1")) // duplicate no-op
	_, err = bal.RemoveNode("")
	require.Error(t, err)
	_, err = bal.Enqueue("k", nil)
	require.NoError(t, err)
	_, ok = bal.PopLocal("missing", ProcessingOrderLIFO)
	assert.False(t, ok)
	assert.Equal(t, 0, bal.DequeLen("missing"))

	// PartitionedSubscriberPool defaults, Subscriber field dispatch, failure logger, Drain timeout, closed ops
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	subDone := make(chan struct{}, 1)
	psp, err := NewPartitionedSubscriberPool(PartitionedSubscriberConfig{
		Logger: logger,
		Subscriber: NewFuncSubscriber("sub", func(context.Context, *CallbackEntry) error {
			select {
			case subDone <- struct{}{}:
			default:
			}
			return errors.New("sub fail")
		}),
	})
	require.NoError(t, err)
	require.NoError(t, psp.Notify(context.Background(), &CallbackEntry{JobID: "p-1"}))
	select {
	case <-subDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for partition subscriber")
	}
	psp.inFlight.Add(1)
	psp.dispatch(context.Background(), nil)
	require.Error(t, psp.AddPartition(""))

	psp.inFlight.Add(1)
	assert.ErrorIs(t, psp.Drain(newCanceledBoundaryContext()), context.Canceled)
	psp.inFlight.Add(-1)

	require.NoError(t, psp.Close())
	assert.ErrorIs(t, psp.AddPartition("p-new"), ErrSubscriberPoolClosed)
	assert.ErrorIs(t, psp.RemovePartition("partition-0"), ErrSubscriberPoolClosed)

	// Keep goroutinelabels referenced for concurrent helper parity if needed
	_ = goroutinelabels.NewGoroutine
}
