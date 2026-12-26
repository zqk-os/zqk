package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testErrEndpointFmt     = "expected endpoint error, got nil"
	testRingCapacity       = 2
	testRingTotalItems     = 3
	testGCTickInterval     = 2 * time.Millisecond
	testGCTimeout          = 40 * time.Millisecond
	testGCFileAge          = 2 * time.Hour
	testGCMaxAge           = time.Minute
	testSampleTraceparent  = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-00"
	testNegativePercentVal = -5.5
)

func TestTelemetryBoundary_CollectorExportAndPostDiagnostics(t *testing.T) {
	t.Run("ExportToFile fails when target is an existing directory", func(t *testing.T) {
		dir := t.TempDir()
		err := ExportToFile(dir, []MetricEvent{{EventName: "test.ev"}})
		require.Error(t, err)
	})

	t.Run("postDiagnosticEvents rejects opted-out state and invalid endpoints", func(t *testing.T) {
		SetOptIn(false)
		t.Cleanup(func() { SetOptIn(false) })

		events := []MetricEvent{{EventName: "test.ev"}}
		err := postDiagnosticEvents(context.Background(), nil, "https://example.com/collect", events)
		require.ErrorIs(t, err, ErrTelemetryOptedOut)

		SetOptIn(true)
		badURLs := []string{"://malformed", "ftp://example.com/collect", "http:///missing-host"}
		for _, rawURL := range badURLs {
			postErr := postDiagnosticEvents(context.Background(), nil, rawURL, events)
			require.Error(t, postErr, testErrEndpointFmt)
		}
	})

	t.Run("AsyncExport posts events to healthy endpoint and handles non-2xx or closed server", func(t *testing.T) {
		SetOptIn(true)
		t.Cleanup(func() { SetOptIn(false) })

		var received int
		var mu sync.Mutex
		srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			received++
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		}))
		defer srvOK.Close()

		c := NewDiagnosticMetricsCollector(WithCollectorEndpoint(srvOK.URL))
		defer c.Close()
		_, err := c.RecordEvent("async.http.ok", map[string]any{"k": "v"})
		require.NoError(t, err)

		var wg sync.WaitGroup
		wg.Add(1)
		var gotErr error
		var gotEvents []MetricEvent
		c.AsyncExport(context.Background(), func(evs []MetricEvent, exportErr error) {
			defer wg.Done()
			gotEvents = evs
			gotErr = exportErr
		})
		wg.Wait()

		require.NoError(t, gotErr)
		assert.Len(t, gotEvents, 1)
		mu.Lock()
		assert.Equal(t, 1, received)
		mu.Unlock()

		// Non-2xx status path
		srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srvErr.Close()

		var nilCtx context.Context
		postErr := postDiagnosticEvents(nilCtx, nil, srvErr.URL, gotEvents)
		require.Error(t, postErr)
		assert.Contains(t, postErr.Error(), "500")

		// Closed server network error path
		srvClosed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srvClosed.Close()
		netErr := postDiagnosticEvents(context.Background(), nil, srvClosed.URL, gotEvents)
		require.Error(t, netErr)
	})
}

func TestTelemetryBoundary_CompactionAndDaemonGC(t *testing.T) {
	t.Run("CompactOldSegments skips empty roots and missing directories", func(t *testing.T) {
		missingDir := filepath.Join(t.TempDir(), "does-not-exist")
		count, err := CompactOldSegments([]string{"", "   ", missingDir}, time.Hour)
		require.NoError(t, err)
		assert.Equal(t, 0, count)

		_, badAgeErr := CompactOldSegments([]string{missingDir}, 0)
		require.Error(t, badAgeErr)
	})

	t.Run("RunBackgroundGC covers compaction error and removed-files branches", func(t *testing.T) {
		d := NewDaemon(nil)

		// Error branch when maxAge <= 0
		ctxErr, cancelErr := context.WithTimeout(context.Background(), testGCTimeout)
		defer cancelErr()
		d.RunBackgroundGC(ctxErr, []string{t.TempDir()}, 0, testGCTickInterval)
		assert.GreaterOrEqual(t, d.gcTicks.Load(), int64(1))

		// Removed files branch with an old .jsonl file
		dir := t.TempDir()
		oldSeg := filepath.Join(dir, "seg.jsonl")
		require.NoError(t, fileutil.WriteFile(oldSeg, []byte("line\n"), paths.FilePerm644))
		oldTime := time.Now().Add(-testGCFileAge)
		require.NoError(t, fileutil.Chtimes(oldSeg, oldTime, oldTime))

		ctxOK, cancelOK := context.WithTimeout(context.Background(), testGCTimeout)
		defer cancelOK()
		d.RunBackgroundGC(ctxOK, []string{dir}, testGCMaxAge, testGCTickInterval)

		_, statErr := fileutil.Stat(oldSeg)
		assert.True(t, fileutil.IsNotExist(statErr))
	})
}

func TestTelemetryBoundary_HooksAndManagerGuards(t *testing.T) {
	t.Run("nil InMemoryHook and nil Manager are safe no-ops", func(t *testing.T) {
		var nilHook *InMemoryHook
		ctx := context.Background()
		nilHook.OnSpanEnd(ctx, nil)
		nilHook.RecordMetric(ctx, "m", 1.0, nil)
		assert.Nil(t, nilHook.GetRecentSpans())
		assert.Nil(t, nilHook.GetRecentMetrics())
		nilHook.Clear()

		var nilMgr *Manager
		assert.Nil(t, nilMgr.GetHooks())
		nilMgr.RegisterHook(NewInMemoryHook(testRingCapacity))

		mgr := NewManager()
		mgr.RegisterHook(nil)
		assert.Empty(t, mgr.GetHooks())
	})

	t.Run("InMemoryHook handles zero capacity, invalid span context, and ring wrap-around", func(t *testing.T) {
		zeroHook := &InMemoryHook{}
		zeroHook.RecordMetric(context.Background(), "m.zero", 2.0, map[string]string{"a": "b"})
		assert.Len(t, zeroHook.GetRecentMetrics(), 1)

		var nilCtx context.Context
		ctxWithSpan := zeroHook.OnSpanStart(nilCtx, "op.nilctx", nil)
		zeroHook.OnSpanEnd(ctxWithSpan, nil)
		assert.Len(t, zeroHook.GetRecentSpans(), 1)

		// Missing / invalid spanKey in OnSpanEnd
		zeroHook.OnSpanEnd(nilCtx, nil)
		zeroHook.OnSpanEnd(context.Background(), nil)
		zeroHook.OnSpanEnd(context.WithValue(context.Background(), spanKey{}, "invalid-type"), nil)
		assert.Len(t, zeroHook.GetRecentSpans(), 1)

		// Ring buffer overflow wrap-around
		ring := NewInMemoryHook(testRingCapacity)
		for i := 0; i < testRingTotalItems; i++ {
			sCtx := ring.OnSpanStart(context.Background(), "op", nil)
			ring.OnSpanEnd(sCtx, nil)
			ring.RecordMetric(context.Background(), "metric", float64(i), nil)
		}
		assert.Len(t, ring.GetRecentSpans(), testRingCapacity)
		assert.Len(t, ring.GetRecentMetrics(), testRingCapacity)

		ring.Clear()
		assert.Empty(t, ring.GetRecentSpans())
		assert.Empty(t, ring.GetRecentMetrics())
	})
}

func TestTelemetryBoundary_MemoryCapAndTracerAndAggregator(t *testing.T) {
	t.Run("MemoryCap nil receiver, default limit, invalid PID, and OOMSafeStreamer", func(t *testing.T) {
		var nilCap *MemoryCap
		assert.False(t, nilCap.IsExceeded())
		assert.Equal(t, int64(0), nilCap.GetUsage().LimitBytes)
		nilCap.simulateAtCap()

		defCap := NewMemoryCap(0, false)
		defer defCap.Close()
		assert.Equal(t, int64(DefaultRSSLimitBytes), defCap.limit)

		_, err := defCap.rssForPID(-1)
		require.Error(t, err)

		zeroLimitCap := &MemoryCap{limit: 0}
		assert.Equal(t, 1.0, zeroLimitCap.percentUsed(10))
		assert.Equal(t, 5.5, absF64(testNegativePercentVal))

		assert.False(t, SourceKind(99).IsValid())
		assert.Equal(t, "unknown", SourceUnknown.String())

		// HasOOOCurred when cap is exceeded directly
		defCap.simulateAtCap()
		streamer := NewOOMSafeStreamer(defCap)
		assert.True(t, streamer.HasOOOCurred())
		assert.False(t, NewOOMSafeStreamer(nil).HasOOOCurred())
	})

	t.Run("ThroughputAggregator nil receiver, cancelled context, nil maps, and tie-break", func(t *testing.T) {
		var nilAgg *ThroughputAggregator
		require.Error(t, nilAgg.RecordWorkerSample(context.Background(), "w", 1))
		assert.Nil(t, nilAgg.Workers())
		nilAgg.Reset()

		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		agg := NewThroughputAggregator(WithWindow(0), WithIdleThreshold(0), WithClock(nil), nil)
		require.ErrorIs(t, agg.RecordWorkerSample(cancelledCtx, "w", 1), context.Canceled)

		// Zero-value struct initializes nil maps and uses time.Now
		zeroAgg := &ThroughputAggregator{window: time.Second}
		require.NoError(t, zeroAgg.RecordWorkerSample(context.Background(), "worker-b", 10))
		require.NoError(t, zeroAgg.RecordWorkerSample(context.Background(), "worker-a", 10))
		assert.Equal(t, 2, zeroAgg.Snapshot().ActiveWorkers)
		details := zeroAgg.WorkerDetails()
		require.Len(t, details, 2)
		assert.Equal(t, "worker-a", details[0].WorkerID)
		assert.Equal(t, "worker-b", details[1].WorkerID)
	})

	t.Run("Tracer unsampled traceparent and empty hex check", func(t *testing.T) {
		assert.False(t, isValidLowerHexNonZero(""))
		tc, err := ParseTraceparent(testSampleTraceparent)
		require.NoError(t, err)
		assert.False(t, tc.Sampled)
		assert.Equal(t, testSampleTraceparent, tc.FormatTraceparent())

		spanCtx, span := StartSpan(WithTraceContext(context.Background(), tc), "child.op")
		span.SetTag("env", "test")
		span.End()
		extracted := GetTraceContext(spanCtx)
		assert.Equal(t, tc.TraceID, extracted.TraceID)
		assert.Equal(t, tc.SpanID, extracted.ParentSpanID)
	})

	t.Run("DefaultTracker nil logger on RecordPersonaSkillInvocation", func(t *testing.T) {
		tr := NewTracker(nil)
		tr.RecordPersonaSkillInvocation(context.Background(), "per", "skill", time.Millisecond, false)
		hist := tr.GetIPCHistograms()
		assert.NotEmpty(t, hist)
		assert.Empty(t, tr.GetGhostDriftHistograms())
	})
}
