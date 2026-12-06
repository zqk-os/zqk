package file

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHistogramSnapshot_EstimatedPercentileAllBuckets(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		snap HistogramSnapshot
		want time.Duration
	}{
		{name: "empty", snap: HistogramSnapshot{}, want: 0},
		{name: "under1ms", snap: HistogramSnapshot{TotalSamples: 10, Under1ms: 10}, want: 500 * time.Microsecond},
		{name: "1to5ms", snap: HistogramSnapshot{TotalSamples: 10, Between1And5ms: 10}, want: 3 * time.Millisecond},
		{name: "5to25ms", snap: HistogramSnapshot{TotalSamples: 10, Between5And25ms: 10}, want: 15 * time.Millisecond},
		{name: "25to100ms", snap: HistogramSnapshot{TotalSamples: 10, Between25And100ms: 10}, want: 60 * time.Millisecond},
		{name: "100to500ms", snap: HistogramSnapshot{TotalSamples: 10, Between100And500ms: 10}, want: 300 * time.Millisecond},
		{name: "over500ms", snap: HistogramSnapshot{TotalSamples: 10, Over500ms: 10}, want: 750 * time.Millisecond},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.snap.EstimatedP99(); got != tc.want {
				t.Fatalf("EstimatedP99() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFileLockStrategyMetricsSnapshot_TotalsAndContention(t *testing.T) {
	t.Parallel()

	empty := FileLockStrategyMetricsSnapshot{}
	if empty.GetTotalOperations() != 0 {
		t.Fatalf("expected 0 total ops, got %d", empty.GetTotalOperations())
	}
	if empty.GetContentionRate() != 0 {
		t.Fatalf("expected 0 contention rate, got %f", empty.GetContentionRate())
	}

	snap := FileLockStrategyMetricsSnapshot{
		StrategyAcquisitions: map[string]int64{"auto": 6},
		StrategyFailures:     map[string]int64{"auto": 2},
		StrategyTimeouts:     map[string]int64{"auto": 2},
		ResourceContention:   map[string]int64{"cas": 5},
		ResourceTypeCounts:   map[string]int64{"cas": 3, "wal": 1},
	}
	if got := snap.GetTotalOperations(); got != 10 {
		t.Fatalf("GetTotalOperations() = %d, want 10", got)
	}
	if got := snap.GetContentionRate(); got != 0.5 {
		t.Fatalf("GetContentionRate() = %f, want 0.5", got)
	}
	breakdown := snap.GetResourceTypeBreakdown()
	if breakdown["cas"] != 75.0 || breakdown["wal"] != 25.0 {
		t.Fatalf("unexpected resource breakdown: %+v", breakdown)
	}
}

func TestGenerateLockObservabilityReport_NilDefaultsAndAllWarnings(t *testing.T) {
	t.Parallel()

	// Nil inputs fall back to global singletons without panicking.
	_ = GenerateLockObservabilityReport(nil, nil)

	m := &FileLockMetrics{}
	m.TotalAcquisitions.Store(8)
	m.TotalFailures.Store(2)
	m.TotalTimeouts.Store(2)
	m.TotalContention.Store(6)
	m.TotalWaitTime.Store(int64(20 * time.Second))
	m.MaxWaitTime.Store(int64(6 * time.Second))

	h := NewContentionHistogram()
	h.Record(2 * time.Millisecond)

	report := GenerateLockObservabilityReport(m, h)
	if report.Healthy {
		t.Fatalf("expected unhealthy report when contention >40%% and timeouts >5%%")
	}
	if len(report.Warnings) != 3 {
		t.Fatalf("expected 3 warnings, got %d: %v", len(report.Warnings), report.Warnings)
	}
	joined := strings.Join(report.Warnings, "; ")
	for _, want := range []string{"high lock contention", "excessive maximum lock wait time", "lock timeout failure rate"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected warning containing %q, got %q", want, joined)
		}
	}
}

func TestShardedFileLockStrategy_EdgePaths(t *testing.T) {
	t.Parallel()

	def := NewShardedFileLockStrategy(0, "")
	if def.shardCount != defaultShardCount || def.lockDir == "" {
		t.Fatalf("expected defaults for zero shardCount and empty lockDir, got %+v", def)
	}

	zeroStrat := &ShardedFileLockStrategy{shardCount: 0}
	if got := zeroStrat.ShardForKey("any-key"); got != 0 {
		t.Fatalf("expected shard 0 for zero shardCount, got %d", got)
	}

	called := false
	if err := WithShardedFileLock(nil, "k", time.Second, func() error {
		called = true
		return nil
	}); err != nil || !called {
		t.Fatalf("expected nil strategy to invoke fn directly, called=%v err=%v", called, err)
	}

	// File blocking lockDir creation triggers AcquireShardLock & WithShardedFileLock error path.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	badStrat := NewShardedFileLockStrategy(4, filepath.Join(blocker, "nested"))
	if err := WithShardedFileLock(badStrat, "key-1", time.Second, func() error { return nil }); err == nil {
		t.Fatalf("expected error when lockDir cannot be created")
	}
}
