package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestFileMetricsStore_DeltaHotPathInvariant verifies that
// RecordCommandExecution appends delta records without rewriting command_metrics.json
// on every invocation, while preserving secret redaction and the 256-series <other> cap.
func TestFileMetricsStore_DeltaHotPathInvariant(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "command_metrics.json")

	// Seed an existing baseline snapshot so we can prove it is NOT rewritten on hot-path appends.
	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}
	if err := store.Save(); err != nil {
		t.Fatalf("initial Save: %v", err)
	}
	baselineBytesBefore, err := fileutil.ReadFile(metricsPath)
	if err != nil {
		t.Fatalf("ReadFile baseline: %v", err)
	}
	baselineInfoBefore, err := fileutil.Stat(metricsPath)
	if err != nil {
		t.Fatalf("Stat baseline: %v", err)
	}

	awsKey := "AKIA" + "IOSFODNN7EXAMPLE"
	now := time.Now().UTC()
	for i := 0; i < 5; i++ {
		if err := store.RecordCommandExecution(&CommandMetric{
			Command:        fmt.Sprintf("zqk new --token %s", awsKey),
			NormalizedCmd:  fmt.Sprintf("zqk hotpath %d %s", i, awsKey),
			Duration:       time.Duration(i+1) * 10 * time.Millisecond,
			Timestamp:      now.Add(time.Duration(i) * time.Millisecond),
			Success:        true,
			MaxMemoryBytes: uint64((i + 1) * 1024),
		}); err != nil {
			t.Fatalf("RecordCommandExecution(%d): %v", i, err)
		}
	}

	// Aggregate snapshot MUST remain untouched while below compaction threshold.
	baselineBytesAfter, err := fileutil.ReadFile(metricsPath)
	if err != nil {
		t.Fatalf("ReadFile baseline after appends: %v", err)
	}
	baselineInfoAfter, err := fileutil.Stat(metricsPath)
	if err != nil {
		t.Fatalf("Stat baseline after appends: %v", err)
	}
	if string(baselineBytesAfter) != string(baselineBytesBefore) || !baselineInfoAfter.ModTime().Equal(baselineInfoBefore.ModTime()) {
		t.Fatalf("command_metrics.json was unexpectedly rewritten during hot-path appends")
	}

	// Delta log MUST exist, contain 5 JSONL lines, and leak zero secrets.
	deltaRaw, err := fileutil.ReadFile(store.deltaLogPath())
	if err != nil {
		t.Fatalf("ReadFile delta log: %v", err)
	}
	if strings.Contains(string(deltaRaw), awsKey) {
		t.Fatalf("delta log leaked secret key:\n%s", string(deltaRaw))
	}
	lines := strings.Split(strings.TrimSpace(string(deltaRaw)), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 delta lines, got %d", len(lines))
	}

	// Verify 256-series cardinality cap with <other> overflow across append, replay, and compaction.
	capDir := t.TempDir()
	capPath := filepath.Join(capDir, "command_metrics.json")
	capStore, err := NewFileMetricsStore(capPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore capStore: %v", err)
	}
	capStore.deltaMaxRecords = 512
	capStore.deltaMaxBytes = 4 * 1024 * 1024

	for i := 0; i < 270; i++ {
		if err := capStore.RecordCommandExecution(&CommandMetric{
			Command:       "zqk",
			NormalizedCmd: fmt.Sprintf("zqk cmd-%03d", i),
			Duration:      5 * time.Millisecond,
			Timestamp:     now.Add(time.Duration(i) * time.Millisecond),
			Success:       true,
		}); err != nil {
			t.Fatalf("RecordCommandExecution(%d): %v", i, err)
		}
	}

	assertCardinalityCap := func(label string, m map[string]*CommandMetrics) {
		t.Helper()
		if len(m) != maxCommandMetricSeries {
			t.Fatalf("%s: expected %d series, got %d", label, maxCommandMetricSeries, len(m))
		}
		other, ok := m[overflowCommandMetricSeries]
		if !ok || other == nil {
			t.Fatalf("%s: expected %q overflow bucket to exist", label, overflowCommandMetricSeries)
		}
		// 255 distinct series (0..254) + 15 overflow entries (255..269) folded into <other>.
		if other.InvocationCount != 15 {
			t.Fatalf("%s: expected <other> invocation_count=15, got %d", label, other.InvocationCount)
		}
	}

	inMem, err := capStore.GetAllMetrics()
	if err != nil {
		t.Fatalf("GetAllMetrics inMem: %v", err)
	}
	assertCardinalityCap("in-memory", inMem)

	replayedStore, err := NewFileMetricsStore(capPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore replay: %v", err)
	}
	replayed, err := replayedStore.GetAllMetrics()
	if err != nil {
		t.Fatalf("GetAllMetrics replay: %v", err)
	}
	assertCardinalityCap("replayed", replayed)

	if err := replayedStore.Save(); err != nil {
		t.Fatalf("Save compaction: %v", err)
	}
	if fileutil.Exists(replayedStore.deltaLogPath()) {
		t.Fatalf("expected delta log to be cleared after compaction")
	}
	compactedStore, err := NewFileMetricsStore(capPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore compacted: %v", err)
	}
	compacted, err := compactedStore.GetAllMetrics()
	if err != nil {
		t.Fatalf("GetAllMetrics compacted: %v", err)
	}
	assertCardinalityCap("compacted", compacted)
}

// TestFileMetricsStore_DeltaReplayCompactionAndRollover verifies
// cross-instance delta replay, bounded automatic compaction at record/byte thresholds,
// RollDay compaction, and TimeoutHook baseline queries.
func TestFileMetricsStore_DeltaReplayCompactionAndRollover(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "command_metrics.json")
	chunksDir := filepath.Join(dir, "command_metrics")

	writerA, err := NewFileMetricsStoreWithConfig(metricsPath, chunksDir, 14)
	if err != nil {
		t.Fatalf("NewFileMetricsStoreWithConfig writerA: %v", err)
	}
	writerA.deltaMaxRecords = 4

	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if err := writerA.RecordCommandExecution(&CommandMetric{
			Command:        "zqk",
			NormalizedCmd:  "zqk workflow whats-next",
			Duration:       time.Duration(100+i*10) * time.Millisecond,
			Timestamp:      now.Add(time.Duration(i) * time.Millisecond),
			Success:        true,
			MaxMemoryBytes: 4096,
		}); err != nil {
			t.Fatalf("writerA RecordCommandExecution(%d): %v", i, err)
		}
	}

	// Before hitting threshold (3 < 4): delta log exists, snapshot does not exist yet.
	if !fileutil.Exists(writerA.deltaLogPath()) {
		t.Fatalf("expected delta log to exist before compaction threshold")
	}
	if fileutil.Exists(metricsPath) {
		t.Fatalf("expected aggregate snapshot to not be written before compaction threshold")
	}

	// Separate reader instance MUST replay deltas transparently and power TimeoutHook queries.
	readerB, err := NewFileMetricsStoreWithConfig(metricsPath, chunksDir, 14)
	if err != nil {
		t.Fatalf("NewFileMetricsStoreWithConfig readerB: %v", err)
	}
	gotB, err := readerB.GetCommandMetrics("zqk workflow whats-next")
	if err != nil || gotB == nil {
		t.Fatalf("readerB GetCommandMetrics = (%v, %v), want non-nil", gotB, err)
	}
	if gotB.InvocationCount != 3 || gotB.SuccessCount != 3 || gotB.FastestDuration != 100*time.Millisecond || gotB.SlowestDuration != 120*time.Millisecond {
		t.Fatalf("unexpected replayed metrics on readerB: %+v", gotB)
	}

	hook := NewTimeoutHook()
	hook.SetMetricsStore(readerB)
	if baseline := hook.getBaselineDuration("zqk workflow whats-next"); baseline <= 0 {
		t.Fatalf("expected positive TimeoutHook baseline duration from replayed delta log, got %v", baseline)
	}

	// 4th write on readerB (which loaded 3 pending deltas) MUST trigger automatic compaction!
	readerB.deltaMaxRecords = 4
	if err := readerB.RecordCommandExecution(&CommandMetric{
		Command:        "zqk",
		NormalizedCmd:  "zqk workflow whats-next",
		Duration:       130 * time.Millisecond,
		Timestamp:      now.Add(3 * time.Millisecond),
		Success:        false,
		TimedOut:       true,
		MaxMemoryBytes: 8192,
	}); err != nil {
		t.Fatalf("readerB 4th RecordCommandExecution: %v", err)
	}

	if !fileutil.Exists(metricsPath) {
		t.Fatalf("expected aggregate snapshot %s after automatic compaction", metricsPath)
	}
	if fileutil.Exists(readerB.deltaLogPath()) {
		t.Fatalf("expected delta log to be removed after automatic compaction")
	}

	// Append 1 more delta after compaction, then RollDay MUST include both compacted + uncompacted metrics.
	if err := readerB.RecordCommandExecution(&CommandMetric{
		Command:       "zqk",
		NormalizedCmd: "zqk system check",
		Duration:      250 * time.Millisecond,
		Timestamp:     now.Add(4 * time.Millisecond),
		Success:       true,
	}); err != nil {
		t.Fatalf("post-compaction RecordCommandExecution: %v", err)
	}
	if !fileutil.Exists(readerB.deltaLogPath()) {
		t.Fatalf("expected delta log to exist after post-compaction append")
	}

	rollDate := "2026-12-20"
	if err := readerB.RollDay(rollDate); err != nil {
		t.Fatalf("RollDay(%s): %v", rollDate, err)
	}
	if fileutil.Exists(readerB.deltaLogPath()) {
		t.Fatalf("expected delta log to be cleared by RollDay")
	}

	rolled, err := readerB.GetMetricsForDate(rollDate)
	if err != nil {
		t.Fatalf("GetMetricsForDate(%s): %v", rollDate, err)
	}
	if rolled["zqk workflow whats-next"] == nil || rolled["zqk workflow whats-next"].InvocationCount != 4 || rolled["zqk workflow whats-next"].TimeoutCount != 1 {
		t.Fatalf("unexpected rolled whats-next metrics: %+v", rolled["zqk workflow whats-next"])
	}
	if rolled["zqk system check"] == nil || rolled["zqk system check"].InvocationCount != 1 {
		t.Fatalf("unexpected rolled system check metrics: %+v", rolled["zqk system check"])
	}
}

// TestFileMetricsStore_DeltaByteThresholdCompaction verifies byte-bounded automatic compaction.
func TestFileMetricsStore_DeltaByteThresholdCompaction(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "command_metrics.json")
	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}
	store.deltaMaxRecords = 1000
	store.deltaMaxBytes = 256

	now := time.Now().UTC()
	for i := 0; i < 6; i++ {
		if err := store.RecordCommandExecution(&CommandMetric{
			Command:       "zqk",
			NormalizedCmd: "zqk byte-threshold-command",
			Duration:      10 * time.Millisecond,
			Timestamp:     now.Add(time.Duration(i) * time.Millisecond),
			Success:       true,
		}); err != nil {
			t.Fatalf("RecordCommandExecution(%d): %v", i, err)
		}
	}

	if !fileutil.Exists(metricsPath) {
		t.Fatalf("expected byte-threshold compaction to materialize %s", metricsPath)
	}
	reloaded, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("reload NewFileMetricsStore: %v", err)
	}
	got, err := reloaded.GetCommandMetrics("zqk byte-threshold-command")
	if err != nil || got == nil || got.InvocationCount != 6 {
		t.Fatalf("expected 6 invocations after byte-threshold compaction, got (%+v, %v)", got, err)
	}
}

// TestFileMetricsStore_ConcurrentMultiInstanceRaceStress verifies zero races and zero lost
// updates under concurrent writes, compactions, and reloads across separate store instances.
func TestFileMetricsStore_ConcurrentMultiInstanceRaceStress(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "command_metrics.json")

	const workers = 6
	const perWorker = 20

	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		workerIdx := w
		goroutinelabels.NewGoroutine("test_metrics_delta_race", "concurrent delta writer stress test").StartSimple(func() {
			defer wg.Done()
			store, err := NewFileMetricsStore(metricsPath)
			if err != nil {
				errCh <- err
				return
			}
			store.deltaMaxRecords = 12
			for i := 0; i < perWorker; i++ {
				if err := store.RecordCommandExecution(&CommandMetric{
					Command:       "zqk",
					NormalizedCmd: fmt.Sprintf("zqk stress-cmd-%d", workerIdx%3),
					Duration:      time.Duration(i+1) * time.Millisecond,
					Timestamp:     time.Now().UTC(),
					Success:       i%4 != 0,
					TimedOut:      i%10 == 0,
				}); err != nil {
					errCh <- err
					return
				}
				if i%7 == 0 {
					if _, err := store.GetAllMetrics(); err != nil {
						errCh <- err
						return
					}
				}
			}
			store.WaitForFlushes()
		})
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent worker error: %v", err)
	}

	finalStore, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("final NewFileMetricsStore: %v", err)
	}
	all, err := finalStore.GetAllMetrics()
	if err != nil {
		t.Fatalf("final GetAllMetrics: %v", err)
	}
	var total int
	for _, m := range all {
		total += m.InvocationCount
	}
	want := workers * perWorker
	if total != want {
		t.Fatalf("total invocations across concurrent writers = %d, want %d (metrics=%+v)", total, want, all)
	}
}

// TestFileMetricsStore_NegativeBoundaries verifies that
// nil inputs fail closed, legacy JSON-only files load transparently, and truncated/corrupt
// delta log lines are skipped safely without losing baseline or valid delta records.
func TestFileMetricsStore_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Nil receiver / nil metric / empty path fail closed without panics.
	var nilStore *FileMetricsStore
	if err := nilStore.Load(); err == nil {
		t.Fatal("nilStore.Load() = nil, want error")
	}
	if err := nilStore.RecordCommandExecution(&CommandMetric{Command: "zqk", NormalizedCmd: "zqk"}); err == nil {
		t.Fatal("nilStore.RecordCommandExecution() = nil, want error")
	}
	if nilStore.WindowDate() != "" {
		t.Fatalf("nilStore.WindowDate() = %q, want empty", nilStore.WindowDate())
	}
	nilStore.WaitForFlushes()

	emptyPathStore := &FileMetricsStore{}
	if err := emptyPathStore.Load(); err == nil {
		t.Fatal("emptyPathStore.Load() = nil, want error")
	}
	if err := emptyPathStore.Save(); err == nil {
		t.Fatal("emptyPathStore.Save() = nil, want error")
	}
	if err := emptyPathStore.RollDay("2026-12-20"); err == nil {
		t.Fatal("emptyPathStore.RollDay() = nil, want error")
	}
	if err := emptyPathStore.RecordCommandExecution(&CommandMetric{Command: "zqk", NormalizedCmd: "zqk"}); err == nil {
		t.Fatal("emptyPathStore.RecordCommandExecution() = nil, want error")
	}

	// 2. Legacy JSON-only command_metrics.json (no delta log) loads transparently.
	today := time.Now().UTC().Format("2006-01-02")
	legacyDir := t.TempDir()
	legacyPath := filepath.Join(legacyDir, "command_metrics.json")
	legacyPayload := struct {
		Metrics    map[string]*CommandMetrics `json:"metrics"`
		Updated    time.Time                  `json:"updated"`
		WindowDate string                     `json:"window_date"`
	}{
		Metrics: map[string]*CommandMetrics{
			"zqk legacy cmd": {
				Command:         "zqk",
				NormalizedCmd:   "zqk legacy cmd",
				InvocationCount: 7,
				SuccessCount:    7,
				FastestDuration: 20 * time.Millisecond,
				SlowestDuration: 80 * time.Millisecond,
				AvgDuration:     40 * time.Millisecond,
			},
		},
		Updated:    time.Now().UTC(),
		WindowDate: today,
	}
	legacyJSON, err := json.MarshalIndent(legacyPayload, "", "  ")
	if err != nil {
		t.Fatalf("marshal legacy payload: %v", err)
	}
	if err := fileutil.WriteFile(legacyPath, legacyJSON, paths.FilePerm600); err != nil {
		t.Fatalf("write legacy payload: %v", err)
	}

	legacyStore, err := NewFileMetricsStore(legacyPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore legacy: %v", err)
	}
	legacyMetric, err := legacyStore.GetCommandMetrics("zqk legacy cmd")
	if err != nil || legacyMetric == nil || legacyMetric.InvocationCount != 7 {
		t.Fatalf("legacy metric = (%+v, %v), want invocation_count=7", legacyMetric, err)
	}

	// 3. Baseline + corrupt/truncated/empty delta lines + valid delta lines:
	// corrupt lines MUST be skipped without losing baseline or subsequent valid lines.
	now := time.Now().UTC()
	valid1, _ := json.Marshal(commandMetricDelta{
		Command:       "zqk",
		NormalizedCmd: "zqk legacy cmd",
		Duration:      30 * time.Millisecond,
		Success:       true,
		Timestamp:     now,
	})
	valid2, _ := json.Marshal(commandMetricDelta{
		Command:       "zqk",
		NormalizedCmd: "zqk after-corrupt",
		Duration:      55 * time.Millisecond,
		Success:       true,
		Timestamp:     now.Add(time.Millisecond),
	})
	mixedDeltaLog := strings.Join([]string{
		"",
		string(valid1),
		`{"c":"zqk","n":"zqk truncated-mid-write`,
		`not valid json at all`,
		`{}`,
		`null`,
		string(valid2),
		`{"c":"zqk","n":"trailing-partial-no-newline"`,
	}, "\n")
	if err := fileutil.WriteFile(legacyStore.deltaLogPath(), []byte(mixedDeltaLog), paths.FilePerm600); err != nil {
		t.Fatalf("write mixed delta log: %v", err)
	}

	recoveredStore, err := NewFileMetricsStore(legacyPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore with corrupt delta lines: %v", err)
	}
	gotLegacy, err := recoveredStore.GetCommandMetrics("zqk legacy cmd")
	if err != nil || gotLegacy == nil || gotLegacy.InvocationCount != 8 {
		t.Fatalf("baseline + valid1 metric = (%+v, %v), want invocation_count=8", gotLegacy, err)
	}
	gotAfterCorrupt, err := recoveredStore.GetCommandMetrics("zqk after-corrupt")
	if err != nil || gotAfterCorrupt == nil || gotAfterCorrupt.InvocationCount != 1 {
		t.Fatalf("valid2 after corrupt lines = (%+v, %v), want invocation_count=1", gotAfterCorrupt, err)
	}

	// Compacting after corrupt lines MUST persist clean snapshot and remove corrupt delta log.
	if err := recoveredStore.Save(); err != nil {
		t.Fatalf("Save after corrupt recovery: %v", err)
	}
	if fileutil.Exists(recoveredStore.deltaLogPath()) {
		t.Fatalf("expected corrupt delta log to be removed after Save compaction")
	}
	postCompact, err := NewFileMetricsStore(legacyPath)
	if err != nil {
		t.Fatalf("reload after Save compaction: %v", err)
	}
	if m, err := postCompact.GetCommandMetrics("zqk legacy cmd"); err != nil || m == nil || m.InvocationCount != 8 {
		t.Fatalf("post-compaction legacy metric = (%+v, %v), want 8", m, err)
	}
	if m, err := postCompact.GetCommandMetrics("zqk after-corrupt"); err != nil || m == nil || m.InvocationCount != 1 {
		t.Fatalf("post-compaction after-corrupt metric = (%+v, %v), want 1", m, err)
	}
}

func TestMetricsStoreHasPersistedData(t *testing.T) {
	t.Parallel()

	// Empty and whitespace-only paths report false and empty delta path.
	for _, raw := range []string{"", "   ", "\t\n"} {
		if got := MetricsDeltaLogPath(raw); got != "" {
			t.Fatalf("MetricsDeltaLogPath(%q) = %q, want empty", raw, got)
		}
		if MetricsStoreHasPersistedData(raw) {
			t.Fatalf("MetricsStoreHasPersistedData(%q) = true, want false", raw)
		}
	}

	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "command_metrics.json")
	deltaPath := MetricsDeltaLogPath(metricsPath)
	if deltaPath != metricsPath+deltaLogSuffix {
		t.Fatalf("MetricsDeltaLogPath(%q) = %q, want %q", metricsPath, deltaPath, metricsPath+deltaLogSuffix)
	}

	// Neither baseline nor delta log exists yet.
	if MetricsStoreHasPersistedData(metricsPath) {
		t.Fatalf("expected MetricsStoreHasPersistedData = false when neither file exists")
	}

	// Delta-only state (before compaction threshold).
	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}
	if err := store.RecordCommandExecution(&CommandMetric{
		Command:       "zqk",
		NormalizedCmd: "zqk reports roi",
		Duration:      15 * time.Millisecond,
		Timestamp:     time.Now().UTC(),
		Success:       true,
	}); err != nil {
		t.Fatalf("RecordCommandExecution delta-only: %v", err)
	}
	if fileutil.Exists(metricsPath) {
		t.Fatalf("expected baseline %s not to exist yet in delta-only state", metricsPath)
	}
	if !fileutil.Exists(deltaPath) {
		t.Fatalf("expected delta log %s to exist", deltaPath)
	}
	if !MetricsStoreHasPersistedData(metricsPath) {
		t.Fatalf("expected MetricsStoreHasPersistedData = true for delta-only store")
	}

	// Baseline-only state (after compaction removes delta log).
	if err := store.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !fileutil.Exists(metricsPath) || fileutil.Exists(deltaPath) {
		t.Fatalf("expected baseline-only state after Save (baseline=%v, delta=%v)", fileutil.Exists(metricsPath), fileutil.Exists(deltaPath))
	}
	if !MetricsStoreHasPersistedData(metricsPath) {
		t.Fatalf("expected MetricsStoreHasPersistedData = true for baseline-only store")
	}

	// Both baseline and delta log exist.
	if err := store.RecordCommandExecution(&CommandMetric{
		Command:       "zqk",
		NormalizedCmd: "zqk reports roi",
		Duration:      20 * time.Millisecond,
		Timestamp:     time.Now().UTC(),
		Success:       true,
	}); err != nil {
		t.Fatalf("RecordCommandExecution both-files: %v", err)
	}
	if !fileutil.Exists(metricsPath) || !fileutil.Exists(deltaPath) {
		t.Fatalf("expected both baseline and delta files to exist")
	}
	if !MetricsStoreHasPersistedData(metricsPath) {
		t.Fatalf("expected MetricsStoreHasPersistedData = true when both files exist")
	}
}

// BenchmarkRecordCommandExecution_DeltaVsFullRewrite measures append-only delta writes
// (with default bounded compaction) against per-invocation full-file reload+rewrite on a
// populated 200-series command_metrics.json store.
func BenchmarkRecordCommandExecution_DeltaVsFullRewrite(b *testing.B) {
	seedStore := func(b *testing.B) (*FileMetricsStore, string) {
		b.Helper()
		dir := b.TempDir()
		metricsPath := filepath.Join(dir, "command_metrics.json")
		store, err := NewFileMetricsStore(metricsPath)
		if err != nil {
			b.Fatalf("NewFileMetricsStore: %v", err)
		}
		now := time.Now().UTC()
		seed := make(map[string]*CommandMetrics, 200)
		for i := 0; i < 200; i++ {
			key := fmt.Sprintf("zqk bench seed-%03d", i)
			seed[key] = &CommandMetrics{
				Command:          "zqk",
				NormalizedCmd:    key,
				InvocationCount:  10,
				SuccessCount:     9,
				FailureCount:     1,
				BaselineDuration: 50 * time.Millisecond,
				FastestDuration:  20 * time.Millisecond,
				SlowestDuration:  120 * time.Millisecond,
				AvgDuration:      50 * time.Millisecond,
				FirstSeen:        now.Add(-time.Hour),
				LastSeen:         now,
				ErrorRate:        10.0,
				AvgMemoryBytes:   16384,
				MaxMemoryBytes:   32768,
			}
		}
		if err := store.saveMetrics(seed, now.Format("2006-01-02")); err != nil {
			b.Fatalf("seed saveMetrics: %v", err)
		}
		if err := store.Load(); err != nil {
			b.Fatalf("seed Load: %v", err)
		}
		return store, metricsPath
	}

	b.Run("AppendDeltaLog", func(b *testing.B) {
		store, _ := seedStore(b)
		now := time.Now().UTC()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := store.RecordCommandExecution(&CommandMetric{
				Command:       "zqk",
				NormalizedCmd: "zqk bench seed-000",
				Duration:      42 * time.Millisecond,
				Timestamp:     now,
				Success:       true,
			}); err != nil {
				b.Fatalf("RecordCommandExecution: %v", err)
			}
		}
	})

	b.Run("FullFileRewrite", func(b *testing.B) {
		store, _ := seedStore(b)
		now := time.Now().UTC()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			handle, err := store.acquireMetricsFileLock()
			if err != nil {
				b.Fatalf("acquireMetricsFileLock: %v", err)
			}
			state, err := store.loadStateFromDiskUnlocked(now.Format("2006-01-02"))
			if err != nil {
				releaseMetricsFileLock(handle)
				b.Fatalf("loadStateFromDiskUnlocked: %v", err)
			}
			applyDeltaToMetrics(state.metrics, commandMetricDelta{
				Command:       "zqk",
				NormalizedCmd: "zqk bench seed-000",
				Duration:      42 * time.Millisecond,
				Timestamp:     now,
				Success:       true,
			})
			if err := store.saveMetrics(state.metrics, state.windowDate); err != nil {
				releaseMetricsFileLock(handle)
				b.Fatalf("saveMetrics: %v", err)
			}
			releaseMetricsFileLock(handle)
		}
	})
}
