package metrics

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingBytesWriter struct {
	failAfter int
	written   int
	err       error
}

func (f *failingBytesWriter) Write(p []byte) (int, error) {
	if f.written+len(p) > f.failAfter {
		return 0, f.err
	}
	f.written += len(p)
	return len(p), nil
}

type channelNotifyStorage struct {
	*boundaryStorageProvider
	once   sync.Once
	called chan struct{}
}

func (c *channelNotifyStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	err := c.boundaryStorageProvider.Create(ctx, secCtx, obj)
	c.once.Do(func() { close(c.called) })
	return err
}

func fillRegistryWithNonSystemSamplers(t *testing.T, sr *SamplerRegistry, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		cfg := &SamplerConfig{
			Enabled:         true,
			BatchSize:       10,
			MaxBatchSize:    20,
			FlushInterval:   0,
			GroupByObjectID: false,
			ObjectKind:      fmt.Sprintf("kind_%d", i),
			FieldName:       "score",
			MetricType:      MetricTypeScalar,
		}
		if err := sr.RegisterSampler(cfg); err != nil {
			t.Fatalf("RegisterSampler %d: %v", i, err)
		}
	}
}

func TestSamplerRegistryNilEntriesCapacityAndStopErrors(t *testing.T) {
	enableMetricsAndAsync(t)
	failStore := newBoundaryStorage(errors.New("stop flush boom"), nil, nil)
	sr := NewSamplerRegistry(failStore)
	defer func() {
		if stopErr := sr.StopAll(); stopErr != nil {
			t.Errorf("StopAll cleanup: %v", stopErr)
		}
	}()

	// Register a real sampler, alias another key to it, and inject a nil map entry to exercise nil/dedup guards.
	cfg := &SamplerConfig{
		Enabled:       true,
		BatchSize:     10,
		MaxBatchSize:  20,
		FlushInterval: 0,
		ObjectKind:    "backlog_item",
		FieldName:     "effort",
		MetricType:    MetricTypeScalar,
	}
	if err := sr.RegisterSampler(cfg); err != nil {
		t.Fatalf("RegisterSampler: %v", err)
	}
	realSampler := sr.GetSampler("backlog_item", "effort", MetricTypeScalar)
	if _, err := realSampler.Sample(map[string]any{"kind": "backlog_item", "object_id": "BLI-1"}); err != nil {
		t.Fatalf("Sample: %v", err)
	}

	sr.mu.Lock()
	sr.samplers["nil_slot:scalar_metric"] = nil
	sr.samplers["alias_slot:scalar_metric"] = realSampler
	sr.mu.Unlock()

	if got := sr.distinctSamplerCountLocked(); got != 1 {
		t.Fatalf("expected 1 distinct non-nil sampler, got %d", got)
	}
	if got := len(sr.distinctNonNilSamplersLocked()); got != 1 {
		t.Fatalf("expected 1 distinct non-nil sampler slice entry, got %d", got)
	}
	stats := sr.GetStats()
	if stats["distinct_sampler_count"] != 1 {
		t.Fatalf("unexpected stats distinct_sampler_count: %+v", stats)
	}

	// Remove alias first, then unregister primary so Stop() triggers flush error warning branch.
	if err := sr.UnregisterSampler("alias_slot", "", MetricTypeScalar); err != nil {
		t.Fatalf("UnregisterSampler alias: %v", err)
	}
	if err := sr.UnregisterSampler("backlog_item", "effort", MetricTypeScalar); err != nil {
		t.Fatalf("UnregisterSampler primary: %v", err)
	}
	// StopAll skips nil entry cleanly.
	if err := sr.StopAll(); err != nil {
		t.Fatalf("StopAll with nil entry failed: %v", err)
	}

	// At maxSamplers with only non-system samplers, registering a system sampler fails via fallback error.
	capReg := NewSamplerRegistry(&storage.NoopObjectStorage{})
	defer func() {
		if stopErr := capReg.StopAll(); stopErr != nil {
			t.Errorf("capReg StopAll cleanup: %v", stopErr)
		}
	}()
	fillRegistryWithNonSystemSamplers(t, capReg, maxSamplers)

	sysCfg := &SamplerConfig{
		Enabled:       true,
		BatchSize:     10,
		MaxBatchSize:  20,
		FlushInterval: 0,
		ObjectKind:    "goal",
		FieldName:     "",
		MetricType:    MetricTypeSystem,
	}
	if err := capReg.RegisterSampler(sysCfg); err == nil {
		t.Fatal("expected capacity error when registering system sampler with no system alias")
	}

	// Inject nil under fallbackSamplerKey to exercise fallback resolution guard.
	capReg.mu.Lock()
	capReg.samplers[fallbackSamplerKey] = nil
	capReg.mu.Unlock()
	if _, err := capReg.getOrCreateFallbackSystemSampler(); err == nil || !strings.Contains(err.Error(), "resolution failed") {
		t.Fatalf("expected fallback resolution error, got %v", err)
	}
}

func TestSamplerFlushSuccessExcludedKindAndTickerLoop(t *testing.T) {
	// 1. createMetricObject short-circuits when metrics recording is disabled (before enableMetricsAndAsync).
	okStore := newBoundaryStorage(nil, nil, nil)
	s, err := NewSampler(&SamplerConfig{
		Enabled:         true,
		BatchSize:       1,
		MaxBatchSize:    5,
		FlushInterval:   0,
		GroupByObjectID: false,
		ObjectKind:      "backlog_item",
		MetricType:      MetricTypeScalar,
	}, okStore, NewScalarMetricAggregator(okStore))
	if err != nil {
		t.Fatalf("NewSampler: %v", err)
	}
	defer func() {
		if stopErr := s.Stop(); stopErr != nil {
			t.Errorf("sampler Stop cleanup: %v", stopErr)
		}
	}()

	id, err := s.createMetricObject(context.Background(), &AggregationConfig{ObjectKind: objects.KindBacklogItem}, map[string]any{}, 1)
	if err != nil || id != "" {
		t.Fatalf("expected empty id and nil err when recording disabled, got (%q, %v)", id, err)
	}

	enableMetricsAndAsync(t)

	// 2. Sample reaching BatchSize flushes cleanly and returns (true, nil).
	flushed, err := s.Sample(map[string]any{"kind": "backlog_item", "event_type": "create", "severity": "info"})
	if err != nil || !flushed {
		t.Fatalf("expected (true, nil) on full batch flush, got (%v, %v)", flushed, err)
	}

	// 3. Deterministic flushTickerLoop verification via channel barrier (zero time.Sleep).
	notifyStore := &channelNotifyStorage{
		boundaryStorageProvider: newBoundaryStorage(errors.New("ticker flush boom"), nil, nil),
		called:                  make(chan struct{}),
	}
	tickSampler, err := NewSampler(&SamplerConfig{
		Enabled:         true,
		BatchSize:       10,
		MaxBatchSize:    20,
		FlushInterval:   2 * time.Millisecond,
		GroupByObjectID: false,
		ObjectKind:      "backlog_item",
		MetricType:      MetricTypeScalar,
	}, notifyStore, NewScalarMetricAggregator(notifyStore))
	if err != nil {
		t.Fatalf("NewSampler ticker: %v", err)
	}
	if _, err := tickSampler.Sample(map[string]any{"kind": "backlog_item", "object_id": "BLI-TICK"}); err != nil {
		t.Fatalf("Sample ticker: %v", err)
	}
	select {
	case <-notifyStore.called:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for flushTickerLoop to invoke FlushAll")
	}
	if stopErr := tickSampler.Stop(); stopErr != nil {
		t.Logf("tickSampler Stop returned expected flush error: %v", stopErr)
	}
}

func TestTimeSeriesWriterAndReaderBoundaryErrors(t *testing.T) {
	base := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	// 1. Negative dt clamping + writeVarint and writeZigZagVarint write errors + closeChunk/rotateChunk flush error.
	// Note: bufio.NewWriterSize clamps minimum buffer size to 16 bytes, so pre-fill buffer to force flush on write.
	boom := errors.New("write boom")
	wVarintFail := &TimeSeriesWriter{
		cfg:         TimeSeriesConfig{ChunkDuration: time.Hour, Dir: t.TempDir(), Series: "s1"},
		curStart:    base,
		baseUnix:    base.Unix(),
		initialized: true,
		w:           bufio.NewWriterSize(&failingBytesWriter{failAfter: 0, err: boom}, 16),
	}
	if _, fillErr := wVarintFail.w.Write(make([]byte, 16)); fillErr != nil {
		t.Fatalf("prefill varint buffer: %v", fillErr)
	}
	if err := wVarintFail.Append(TimeSeriesPoint{Ts: base.Add(-10 * time.Second), Value: 5}); !errors.Is(err, boom) {
		t.Fatalf("expected writeVarint error, got %v", err)
	}

	wZigZagFail := &TimeSeriesWriter{
		cfg:         TimeSeriesConfig{ChunkDuration: time.Hour, Dir: t.TempDir(), Series: "s2"},
		curStart:    base,
		baseUnix:    base.Unix(),
		initialized: true,
		w:           bufio.NewWriterSize(&failingBytesWriter{failAfter: 0, err: boom}, 16),
	}
	if _, fillErr := wZigZagFail.w.Write(make([]byte, 15)); fillErr != nil {
		t.Fatalf("prefill zigzag buffer: %v", fillErr)
	}
	if err := wZigZagFail.Append(TimeSeriesPoint{Ts: base.Add(1 * time.Second), Value: 99999}); !errors.Is(err, boom) {
		t.Fatalf("expected writeZigZagVarint error, got %v", err)
	}

	wFlushFail := &TimeSeriesWriter{
		cfg:         TimeSeriesConfig{ChunkDuration: time.Hour, Dir: t.TempDir(), Series: "s3"},
		curStart:    base,
		baseUnix:    base.Unix(),
		initialized: true,
		w:           bufio.NewWriterSize(&failingBytesWriter{failAfter: 0, err: boom}, 64),
	}
	if _, wErr := wFlushFail.w.Write([]byte{1, 2}); wErr != nil {
		t.Fatalf("buffer write: %v", wErr)
	}
	if err := wFlushFail.Append(TimeSeriesPoint{Ts: base.Add(2 * time.Hour), Value: 1}); !errors.Is(err, boom) {
		t.Fatalf("expected rotateChunk/closeChunk flush error, got %v", err)
	}

	// 2. Corrupt uvarint overflow in existing chunk causes startChunk/recoverChunkBaseline error.
	dir := t.TempDir()
	chunkName := fmt.Sprintf("%s_%s.chunk", sanitizeSeriesName("corrupt_uvarint"), base.Format("20060102T1504"))
	corruptBytes := append([]byte{0x00}, make([]byte, 12)...)
	for i := 1; i < len(corruptBytes); i++ {
		corruptBytes[i] = 0x80
	}
	if err := fileutil.WriteFile(filepath.Join(dir, chunkName), corruptBytes, 0o600); err != nil {
		t.Fatalf("WriteFile corrupt chunk: %v", err)
	}
	wCorrupt, err := NewTimeSeriesWriter(TimeSeriesConfig{ChunkDuration: time.Hour, Dir: dir, Series: "corrupt_uvarint"})
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter: %v", err)
	}
	if err := wCorrupt.Append(TimeSeriesPoint{Ts: base.Add(time.Minute), Value: 1}); err == nil {
		t.Fatal("expected error from corrupt uvarint chunk recovery")
	}

	// 3. rotateChunk fails when target next chunk path is a directory (root-safe EISDIR).
	rotDir := t.TempDir()
	wRot, err := NewTimeSeriesWriter(TimeSeriesConfig{ChunkDuration: time.Hour, Dir: rotDir, Series: "rot_series"})
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter rot: %v", err)
	}
	if err := wRot.Append(TimeSeriesPoint{Ts: base.Add(time.Minute), Value: 10}); err != nil {
		t.Fatalf("Append initial: %v", err)
	}
	nextChunk := filepath.Join(rotDir, fmt.Sprintf("%s_%s.chunk", sanitizeSeriesName("rot_series"), base.Add(time.Hour).Format("20060102T1504")))
	if err := fileutil.EnsureDir(nextChunk); err != nil {
		t.Fatalf("EnsureDir nextChunk: %v", err)
	}
	if err := wRot.Append(TimeSeriesPoint{Ts: base.Add(time.Hour + time.Minute), Value: 20}); err == nil {
		t.Fatal("expected rotateChunk/startChunk OpenFile error when chunk path is a directory")
	}
	if closeErr := wRot.Close(); closeErr != nil {
		t.Logf("wRot Close cleanup: %v", closeErr)
	}
}

func TestTimeSeriesQueryRollupAndFeedErrorBoundaries(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	cfg := TimeSeriesConfig{ChunkDuration: time.Hour, Dir: dir, Series: "qseries"}

	w, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("NewTimeSeriesWriter: %v", err)
	}
	points := []TimeSeriesPoint{
		{Ts: base.Add(1 * time.Minute), Value: 100},
		{Ts: base.Add(10 * time.Minute), Value: 50},
		{Ts: base.Add(30 * time.Minute), Value: 75},
		{Ts: base.Add(65 * time.Minute), Value: 25},
	}
	for _, p := range points {
		if err := w.Append(p); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Rollup exercises p.Value < ac.min (100 -> 50) and out-of-window skipping in readChunk.
	res, err := Rollup(context.Background(), cfg, base.Add(5*time.Minute), base.Add(20*time.Minute), time.Hour)
	if err != nil || len(res.Buckets) != 1 || res.Buckets[0].Min != 50 {
		t.Fatalf("expected single bucket with min=50, got res=%+v err=%v", res, err)
	}
	resAll, err := Rollup(context.Background(), cfg, base, base.Add(40*time.Minute), time.Hour)
	if err != nil || len(resAll.Buckets) != 1 || resAll.Buckets[0].Min != 50 {
		t.Fatalf("expected descending min update to 50, got res=%+v err=%v", resAll, err)
	}

	// Mid-loop context cancellation between chunk 1 and chunk 2.
	ctx, cancel := context.WithCancel(context.Background())
	if err := QueryRangePoints(ctx, cfg, base, base.Add(2*time.Hour), func(TimeSeriesPoint) error {
		cancel()
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled mid-query, got %v", err)
	}

	// Chunk disappearing mid-query is skipped cleanly.
	chunk2Path := filepath.Join(dir, fmt.Sprintf("%s_%s.chunk", sanitizeSeriesName(cfg.Series), base.Add(time.Hour).Format("20060102T1504")))
	removed := false
	if err := QueryRangePoints(context.Background(), cfg, base, base.Add(2*time.Hour), func(TimeSeriesPoint) error {
		if !removed {
			removed = true
			return fileutil.Remove(chunk2Path)
		}
		return nil
	}); err != nil {
		t.Fatalf("expected disappeared chunk to be ignored, got %v", err)
	}

	// Non-NotExist Stat error and ReadDir error via regular file path.
	regFile := filepath.Join(dir, "not_a_dir")
	if err := fileutil.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	badCfg := TimeSeriesConfig{ChunkDuration: time.Hour, Dir: regFile, Series: "qseries"}
	if err := QueryRangePoints(context.Background(), badCfg, base, base.Add(time.Hour), func(TimeSeriesPoint) error { return nil }); err == nil {
		t.Fatal("expected error when Dir is a file")
	}
	if _, err := Rollup(context.Background(), badCfg, base, base.Add(time.Hour), time.Hour); err == nil {
		t.Fatal("expected Rollup error when Dir is a file")
	}
	feed, err := NewAmbientFeed(context.Background(), badCfg, 5, time.Hour)
	if err != nil {
		t.Fatalf("NewAmbientFeed: %v", err)
	}
	if _, err := feed.Next(); err == nil {
		t.Fatal("expected AmbientFeed.Next error when Dir is a file")
	}
	if _, err := ListSeries(filepath.Join(regFile, "child")); err == nil {
		t.Fatal("expected ListSeries non-NotExist stat error under file path")
	}
	if _, err := findSeriesChunks(TimeSeriesConfig{ChunkDuration: time.Hour, Dir: filepath.Join(regFile, "child"), Series: "s"}); err == nil {
		t.Fatal("expected findSeriesChunks non-NotExist stat error under file path")
	}
}

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("marshal boom")
}

func TestPipelineAggregatorsAndDiscoveryEdgePaths(t *testing.T) {
	enableMetricsAndAsync(t)
	ctx := context.Background()

	// 1. MetricPipeline.Sample with target_kind fallback and capacity error on pipeline sampler.
	mp := NewMetricPipeline(&storage.NoopObjectStorage{})
	defer func() {
		if stopErr := mp.GetSamplerRegistry().StopAll(); stopErr != nil {
			t.Errorf("mp StopAll cleanup: %v", stopErr)
		}
	}()
	fillRegistryWithNonSystemSamplers(t, mp.GetSamplerRegistry(), maxSamplers)
	if _, err := mp.Sample(map[string]any{"target_kind": "backlog_item"}); err == nil {
		t.Fatal("expected Sample error when sampler registry is at capacity without system alias")
	}

	// 2. DiscoverMetricFields with scalar_metric and readable field traits.
	specDir := t.TempDir()
	specYAML := "schema_version: 2.0.0\nkind: metric_probe\ntraits:\n  - base_metric_enabled_group\nfields:\n  score_field:\n    type: integer\n    traits:\n      - scalar_metric\n  readable_field:\n    type: string\n    traits:\n      - readable\n"
	if err := fileutil.WriteFile(filepath.Join(specDir, "metric_probe.yaml"), []byte(specYAML), 0o600); err != nil {
		t.Fatalf("WriteFile spec: %v", err)
	}
	mp.specLoader = objects.NewSpecLoader(specDir)
	fields, err := mp.DiscoverMetricFields("metric_probe")
	if err != nil || len(fields) == 0 {
		t.Fatalf("expected discovered metric fields, got fields=%+v err=%v", fields, err)
	}

	// 3. Aggregators skip missing fields and out-of-window status history objects.
	now := time.Now().UTC()
	aggStore := newBoundaryStorage(nil, nil, []map[string]any{
		{"id": "OBJ-1", "created_at": now.Format(time.RFC3339)},
		{"id": "OBJ-2", "created_at": now.Add(-48 * time.Hour).Format(time.RFC3339), "status_history": []any{"open"}},
	})
	aggCfg := &AggregationConfig{
		ObjectKind:  "backlog_item",
		FieldName:   "tags",
		WindowStart: now.Add(-time.Hour),
		WindowEnd:   now.Add(time.Hour),
	}
	if _, err := NewListMetricAggregator(aggStore).Aggregate(ctx, aggCfg); err != nil {
		t.Fatalf("ListMetricAggregator: %v", err)
	}
	if _, err := NewOrderedListMetricAggregator(aggStore).Aggregate(ctx, aggCfg); err != nil {
		t.Fatalf("OrderedListMetricAggregator: %v", err)
	}
	aggCfg.FieldName = "status_history"
	if _, err := NewStatusHistoryMetricAggregator(aggStore).Aggregate(ctx, aggCfg); err != nil {
		t.Fatalf("StatusHistoryMetricAggregator: %v", err)
	}
}

func TestProfileLoaderConfigAndFactoryAsyncEdgePaths(t *testing.T) {
	enableMetricsAndAsync(t)
	ctx := context.Background()

	// 1. ProfileLoader ReadFile error when profile path is a directory.
	profDir := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(profDir, "dir_profile.yaml")); err != nil {
		t.Fatalf("EnsureDir profile: %v", err)
	}
	if _, err := NewProfileLoader(profDir).LoadProfile("dir_profile"); err == nil {
		t.Fatal("expected error loading directory as profile file")
	}

	// 5. applyLegacySamplerConfigs & applySamplerProfile RegisterSampler error paths.
	reg := NewSamplerRegistry(&storage.NoopObjectStorage{})
	defer func() {
		if stopErr := reg.StopAll(); stopErr != nil {
			t.Errorf("reg StopAll cleanup: %v", stopErr)
		}
	}()
	var badLegacy SamplerConfigFile
	if err := yaml.Unmarshal([]byte("samplers:\n  - object_kind: backlog_item\n    metric_type: scalar_metric\n    batch_size: 50\n    max_batch_size: 10\n"), &badLegacy); err != nil {
		t.Fatalf("yaml.Unmarshal badLegacy: %v", err)
	}
	if err := applyLegacySamplerConfigs(reg, &badLegacy, time.Minute); err == nil {
		t.Fatal("expected applyLegacySamplerConfigs validation error")
	}
	badProf := &SamplerProfile{
		Name: "bad",
		ResolvedSpec: map[string]any{
			"batch_size": 50, "max_batch_size": 10,
			"metric_type": MetricTypeScalar, "applies_to": []any{"backlog_item"},
		},
	}
	if err := applySamplerProfile(reg, badProf, &SamplerConfigFile{}, time.Minute); err == nil {
		t.Fatal("expected applySamplerProfile validation error")
	}
	if err := applyInlineProfileEntry(reg, NewProfileLoader(profDir), &SamplerConfigFile{}, time.Minute, "bad_inline", map[string]any{
		"bad": failingYAMLMarshaler{},
	}); err == nil {
		t.Fatal("expected applyInlineProfileEntry marshal error")
	}

	// 6. MetricFactory.CreateMetricFromInstanceAsync error callback path (channel-synchronized).
	failFactory := NewMetricFactory(newBoundaryStorage(errors.New("async create boom"), nil, nil))
	errCh := make(chan error, 1)
	failFactory.CreateMetricFromInstanceAsync(ctx, map[string]any{objects.FieldKeyKind: "backlog_item"}, func(_ string, cbErr error) {
		errCh <- cbErr
	})
	select {
	case cbErr := <-errCh:
		if cbErr == nil || !strings.Contains(cbErr.Error(), "async create boom") {
			t.Fatalf("expected async create boom callback error, got %v", cbErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async callback")
	}
}
