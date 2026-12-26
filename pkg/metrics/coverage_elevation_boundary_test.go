package metrics

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type boundaryStorageProvider struct {
	mockStorageWithError
	createErr error
	skipSetID bool
	created   []map[string]any
}

func newBoundaryStorage(createErr, listErr error, listObjs []map[string]any) *boundaryStorageProvider {
	return &boundaryStorageProvider{
		mockStorageWithError: mockStorageWithError{
			ObjectStorageProvider: &storage.NoopObjectStorage{},
			listErr:               listErr,
			objs:                  listObjs,
		},
		createErr: createErr,
	}
}

func (b *boundaryStorageProvider) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if b.createErr != nil {
		return b.createErr
	}
	if !b.skipSetID {
		if _, ok := obj[objects.FieldKeyID]; !ok {
			obj[objects.FieldKeyID] = "BAS-boundary-mock"
		}
	} else {
		delete(obj, objects.FieldKeyID)
	}
	b.created = append(b.created, obj)
	return nil
}

func enableMetricsAndAsync(t *testing.T) {
	t.Helper()
	metricsrecording.EnterAllowRecording()
	metricsrecording.EnterAllowAsyncAuditMetricsEvents()
	t.Cleanup(func() {
		metricsrecording.LeaveAllowAsyncAuditMetricsEvents()
		metricsrecording.LeaveAllowRecording()
	})
}

func newTestCaptureLogger() (logging.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return logging.NewLogger(&buf, logging.DebugLevel, logging.NewTextFormatter(pkgctx.NewSystemContext())), &buf
}

func TestFlushAndPersistAsyncBaseMetrics_Boundaries(t *testing.T) {
	enableMetricsAndAsync(t)
	logger, logBuf := newTestCaptureLogger()

	okStore := newBoundaryStorage(nil, nil, nil)
	failStore := newBoundaryStorage(errors.New("persist boom"), nil, nil)

	FlushCacheValidationMetricsToStorage(nil, logger)
	FlushCacheValidationMetricsToStorage(okStore, nil)
	FlushCacheValidationMetricsToStorage(failStore, logger)

	FlushGraphProviderMetricsToStorage(nil, logger)
	FlushGraphProviderMetricsToStorage(okStore, nil)
	FlushGraphProviderMetricsToStorage(failStore, logger)

	vm := validation.NewValidationMetrics()
	vm.EndTime = time.Now().UTC()
	PersistAsyncValidationMetricsToStorageAsync(nil, vm, "op-nil-sp", logger)
	PersistAsyncValidationMetricsToStorageAsync(okStore, nil, "op-nil-vm", logger)
	PersistAsyncValidationMetricsToStorageAsync(okStore, vm, strings.Repeat("op", 40), logger)
	PersistAsyncValidationMetricsToStorageAsync(failStore, vm, "op-fail", logger)

	if len(okStore.created) < 3 {
		t.Fatalf("expected at least 3 persisted base_metrics, got %d", len(okStore.created))
	}
	if !strings.Contains(logBuf.String(), "persist boom") {
		t.Fatalf("expected failure log output, got %q", logBuf.String())
	}

	oversized := bytes.Repeat([]byte("x"), maxCacheValidationMetricsJSONLen+64)
	now := time.Now().UTC()
	if _, err := BuildCacheValidationBaseMetricInstance("", oversized, storage.CacheMetricsEncodeMeta{WindowStart: now, WindowEnd: now}); err == nil {
		t.Fatalf("expected error for empty cache metric ID")
	}
	cacheInst, err := BuildCacheValidationBaseMetricInstance("BAS-trunc-1", oversized, storage.CacheMetricsEncodeMeta{WindowStart: now, WindowEnd: now})
	if err != nil {
		t.Fatalf("build truncated cache metric: %v", err)
	}
	ctxMap := cacheInst[objects.FieldKeyContext].(map[string]any)
	if !strings.HasSuffix(ctxMap[objects.FieldKeyCasValidationCacheMetricsJSON].(string), "...(truncated)") {
		t.Fatalf("expected cache metrics JSON truncation suffix")
	}

	if _, err := BuildGraphProviderMetricsBaseMetricInstance("", oversized, GraphProviderPersistMeta{WindowStart: now, WindowEnd: now}); err == nil {
		t.Fatalf("expected error for empty graph metric ID")
	}
	graphInst, err := BuildGraphProviderMetricsBaseMetricInstance("BAS-trunc-2", oversized, GraphProviderPersistMeta{WindowStart: now, WindowEnd: now})
	if err != nil {
		t.Fatalf("build truncated graph metric: %v", err)
	}
	if !strings.HasSuffix(graphInst[objects.FieldKeyGraphProviderMetricsJSON].(string), "...(truncated)") {
		t.Fatalf("expected graph provider JSON truncation suffix")
	}

	valInst, err := BuildAsyncValidationBaseMetricInstance(vm, strings.Repeat("a", 70), "BAS-trunc-3", oversized)
	if err != nil {
		t.Fatalf("build truncated validation metric: %v", err)
	}
	vCtx := valInst[objects.FieldKeyContext].(map[string]any)
	if !strings.HasSuffix(vCtx[objects.FieldKeyValidationMetricsJSON].(string), "...(truncated)") {
		t.Fatalf("expected validation JSON truncation suffix")
	}
	if truncateTag("abcdef", 0) != "" || truncateTag("abcdef", 2) != "ab" || truncateTag("abcdef", 5) != "ab..." {
		t.Fatalf("unexpected truncateTag boundary results")
	}
}

func TestPersistAsync_DisabledRecordingEarlyReturn(t *testing.T) {
	store := newBoundaryStorage(nil, nil, nil)
	now := time.Now().UTC()
	PersistCacheValidationMetricsJSONAsync(nil, []byte("{}"), nil, storage.CacheMetricsEncodeMeta{WindowStart: now, WindowEnd: now})
	PersistCacheValidationMetricsJSONAsync(store, []byte("{}"), nil, storage.CacheMetricsEncodeMeta{WindowStart: now, WindowEnd: now})
	PersistGraphProviderMetricsJSONAsync(nil, []byte("{}"), nil, GraphProviderPersistMeta{WindowStart: now, WindowEnd: now})
	PersistGraphProviderMetricsJSONAsync(store, []byte("{}"), nil, GraphProviderPersistMeta{WindowStart: now, WindowEnd: now})
	PersistAsyncValidationMetricsToStorageAsync(store, validation.NewValidationMetrics(), "op-disabled", nil)
	if len(store.created) != 0 {
		t.Fatalf("expected zero writes when recording is disabled, got %d", len(store.created))
	}
}

func TestConfigLoader_ProfileRefsInlineAndNormalization(t *testing.T) {
	profileDir := t.TempDir()
	parentYAML := "name: parent_prof\nnamespace_id: " + paths.MetricsNamespaceID + "\nspec:\n  enabled: true\n  batch_size: 5\n  max_batch_size: 20\n  flush_interval: 1m\n  metric_type: system_metric\n  applies_to:\n    - backlog_item\n    - skipped_kind\n"
	badFlushYAML := "name: bad_flush\nnamespace_id: " + paths.MetricsNamespaceID + "\nspec:\n  flush_interval: not-a-duration\n  applies_to:\n    - goal\n"
	if err := fileutil.WriteStandardFile(filepath.Join(profileDir, "parent_prof.yaml"), []byte(parentYAML)); err != nil {
		t.Fatalf("write parent profile: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(profileDir, "bad_flush.yaml"), []byte(badFlushYAML)); err != nil {
		t.Fatalf("write bad flush profile: %v", err)
	}

	loader := NewProfileLoader(profileDir)
	reg := NewSamplerRegistry(&storage.NoopObjectStorage{})
	t.Cleanup(func() {
		if err := reg.StopAll(); err != nil {
			t.Logf("stop registry: %v", err)
		}
	})

	baseCfg := &SamplerConfigFile{OptOut: []string{"skipped_kind"}}
	baseCfg.Defaults.Enabled = true
	baseCfg.Defaults.BatchSize = 10
	baseCfg.Defaults.MaxBatchSize = 50
	baseCfg.Defaults.FlushInterval = "2m"

	baseCfg.ProfileRefs = []string{"parent_prof"}
	if err := applyProfileRefs(reg, loader, baseCfg, time.Minute); err != nil {
		t.Fatalf("apply valid profile ref: %v", err)
	}
	baseCfg.ProfileRefs = []string{"missing_prof"}
	if err := applyProfileRefs(reg, loader, baseCfg, time.Minute); err == nil {
		t.Fatalf("expected error for missing profile ref")
	}
	baseCfg.ProfileRefs = []string{"bad_flush"}
	if err := applyProfileRefs(reg, loader, baseCfg, time.Minute); err == nil {
		t.Fatalf("expected error for profile with invalid flush interval")
	}

	// Inline profile extending parent_prof with legacy namespace suffix.
	inlineExtends := map[string]any{
		"name":         "child_inline",
		"namespace_id": "legacy:kernel:metrics",
		"extends":      "parent_prof",
		"spec": map[string]any{
			"applies_to": []any{"requirement"},
		},
	}
	if err := applyInlineProfileEntry(reg, loader, baseCfg, time.Minute, "child_inline", inlineExtends); err != nil {
		t.Fatalf("apply extending inline profile: %v", err)
	}
	// Inline profile with invalid namespace, missing parent, bad spec, and parse error.
	badCases := []map[string]any{
		{"name": "bad_ns", "namespace_id": "wrong:ns"},
		{"name": "bad_parent", "extends": "no_such_parent"},
		{"name": "bad_spec", "spec": map[string]any{"flush_interval": "bogus", "applies_to": []any{"goal"}}},
		{"name": "bad_type", "extends": []string{"not-a-string"}},
	}
	for i, data := range badCases {
		if err := applyInlineProfileEntry(reg, loader, baseCfg, time.Minute, "bad", data); err == nil {
			t.Fatalf("expected error for invalid inline profile case %d", i)
		}
	}

	// Default and empty applies_to profiles are accepted no-ops.
	for _, spec := range []map[string]any{
		{"is_default": true},
		{"is_default": false},
	} {
		if err := applySamplerProfile(reg, &SamplerProfile{Name: "noop", ResolvedSpec: spec}, baseCfg, time.Minute); err != nil {
			t.Fatalf("expected noop profile to succeed: %v", err)
		}
	}
}

func TestMetricObjectAndPipelineSingleton_Boundaries(t *testing.T) {
	enableMetricsAndAsync(t)
	now := time.Now().UTC()
	aggCfg := &AggregationConfig{
		ObjectKind:  objects.KindBacklogItem,
		FieldName:   "status",
		MetricType:  MetricTypeScalar,
		WindowStart: now.Add(-time.Minute),
		WindowEnd:   now,
	}

	okStore := newBoundaryStorage(nil, nil, nil)
	metricID, err := CreateSyncMetricObject(context.Background(), okStore, aggCfg, "Sync Metric OK", nil, map[string]any{"count": 1}, 1)
	if err != nil || metricID == "" {
		t.Fatalf("expected sync metric ID, got id=%q err=%v", metricID, err)
	}

	failStore := newBoundaryStorage(errors.New("create sync fail"), nil, nil)
	if _, err := CreateSyncMetricObject(context.Background(), failStore, aggCfg, "Sync Metric Fail", nil, map[string]any{"count": 1}, 1); err == nil {
		t.Fatalf("expected CreateSyncMetricObject to return storage error")
	}

	if _, err := FinishAggregation(context.Background(), aggCfg, map[string]any{}, 1, func(context.Context, *AggregationConfig, map[string]any, int) (string, error) {
		return "", errors.New("factory fail")
	}); err == nil {
		t.Fatalf("expected FinishAggregation to wrap create error")
	}

	ResetMetricPipelineSingletonsForTest()
	t.Cleanup(ResetMetricPipelineSingletonsForTest)

	if mpEmpty := MetricPipelineForProject(okStore, "   "); mpEmpty == nil {
		t.Fatalf("expected non-nil pipeline for empty project root")
	}

	root := t.TempDir()
	badCfgPath := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, paths.SamplerConfigFile)
	if err := fileutil.EnsureDir(filepath.Dir(badCfgPath)); err != nil {
		t.Fatalf("mkdir sampler config dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(badCfgPath, []byte("defaults:\n  flush_interval: [not-valid\n")); err != nil {
		t.Fatalf("write invalid sampler yaml: %v", err)
	}
	mp1 := MetricPipelineForProject(okStore, root)
	mp2 := MetricPipelineForProject(okStore, root)
	if mp1 == nil || mp1 != mp2 {
		t.Fatalf("expected cached MetricPipeline singleton for project root")
	}

	metricPipelineSingletonMu.Lock()
	metricPipelineByRoot["nil-entry"] = nil
	metricPipelineSingletonMu.Unlock()
	ResetMetricPipelineSingletonsForTest()
}

func TestAIMetrics_BoundaryPaths(t *testing.T) {
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	errStore := newBoundaryStorage(nil, errors.New("list failed"), nil)
	if ok, err := hasCommitDataAvailable(ctx, errStore, secCtx); err == nil || ok {
		t.Fatalf("expected list error from hasCommitDataAvailable, got ok=%v err=%v", ok, err)
	}
	emptyStore := newBoundaryStorage(nil, nil, nil)
	if ok, err := hasCommitDataAvailable(ctx, emptyStore, secCtx); err != nil || ok {
		t.Fatalf("expected false for empty code_reference list, got ok=%v err=%v", ok, err)
	}
	nonEmptyStore := newBoundaryStorage(nil, nil, []map[string]any{{objects.FieldKeyID: "CR-1"}})
	if ok, err := hasCommitDataAvailable(ctx, nonEmptyStore, secCtx); err != nil || !ok {
		t.Fatalf("expected true for non-empty code_reference list, got ok=%v err=%v", ok, err)
	}

	for _, tc := range []struct {
		last7, last30 int
		want          string
	}{
		{last7: 5, last30: 12, want: "increasing"},
		{last7: 0, last30: 12, want: "decreasing"},
		{last7: 2, last30: 10, want: "stable"},
	} {
		if got := determineCommitPattern(tc.last7, tc.last30); got != tc.want {
			t.Fatalf("determineCommitPattern(%d,%d) = %q, want %q", tc.last7, tc.last30, got, tc.want)
		}
	}

	cm := &CommitMetrics{Authors: []string{}}
	now := time.Now().UTC()
	accumulateCommitReference(cm, map[string]any{}, map[string]bool{}, map[string]bool{}, now.AddDate(0, 0, -30), now.AddDate(0, 0, -7))
	if cm.TotalCommits != 0 {
		t.Fatalf("expected empty commit_hash to be ignored")
	}

	objs := []map[string]any{
		{objects.FieldKeyFilePath: "other.go", objects.FieldKeyCommitDate: now.Format(time.RFC3339), objects.FieldKeyCommitHash: "h1"},
		{objects.FieldKeyFilePath: "target.go", objects.FieldKeyCommitDate: "", objects.FieldKeyCommitHash: "h1"},
		{objects.FieldKeyFilePath: "target.go", objects.FieldKeyCommitDate: "bad-date", objects.FieldKeyCommitHash: "h1"},
	}
	if fileHasRecentCommit(objs, "target.go", map[string]bool{"h1": true}, now.Add(-time.Hour)) {
		t.Fatalf("expected false when target file lacks valid recent commit date")
	}
}

func TestTimeSeries_FlushRecoveryAndQueryBoundaries(t *testing.T) {
	var nilWriter *TimeSeriesWriter
	if err := nilWriter.Append(TimeSeriesPoint{Ts: time.Now().UTC(), Value: 1}); err == nil {
		t.Fatalf("expected error appending to nil writer")
	}
	if err := nilWriter.Flush(); err != nil {
		t.Fatalf("expected nil Flush on nil writer, got %v", err)
	}
	if err := nilWriter.Close(); err != nil {
		t.Fatalf("expected nil Close on nil writer, got %v", err)
	}

	dir := t.TempDir()
	cfg := TimeSeriesConfig{ChunkDuration: time.Hour, Dir: dir, Series: "object_volume/audit_event"}
	w, err := NewTimeSeriesWriter(cfg)
	if err != nil {
		t.Fatalf("new timeseries writer: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("flush before init: %v", err)
	}

	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	if err := w.Append(TimeSeriesPoint{Ts: t0.Add(5 * time.Minute), Value: 10}); err != nil {
		t.Fatalf("append first point: %v", err)
	}
	if err := w.Append(TimeSeriesPoint{Ts: t0.Add(-10 * time.Second), Value: 12}); err != nil {
		t.Fatalf("append earlier timestamp within/before base: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("flush initialized writer: %v", err)
	}
	if err := w.Append(TimeSeriesPoint{Ts: t0.Add(2 * time.Hour), Value: 20}); err != nil {
		t.Fatalf("append rotated chunk point: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	if err := w.Append(TimeSeriesPoint{Ts: t0.Add(3 * time.Hour), Value: 30}); err == nil {
		t.Fatalf("expected error appending to closed writer")
	}

	// Corrupt partial tail recovery: append incomplete varint continuation byte.
	chunkPath := filepath.Join(dir, "object_volume_audit_event_20260501T1000.chunk")
	raw, err := fileutil.ReadFile(chunkPath)
	if err != nil {
		t.Fatalf("read chunk: %v", err)
	}
	if err := fileutil.WriteStandardFile(chunkPath, append(raw, 0x80)); err != nil {
		t.Fatalf("append partial tail byte: %v", err)
	}
	if baseline, err := recoverChunkBaseline(chunkPath); err != nil || baseline != 10 {
		t.Fatalf("expected baseline=10 after partial tail truncation, got baseline=%d err=%v", baseline, err)
	}

	// Corrupt overflow varint triggers scanChunkFrames error.
	badChunk := filepath.Join(dir, "corrupt_20260501T1000.chunk")
	if err := fileutil.WriteStandardFile(badChunk, bytes.Repeat([]byte{0x80}, 12)); err != nil {
		t.Fatalf("write corrupt chunk: %v", err)
	}
	if _, _, _, err := scanChunkFrames(badChunk, nil); err == nil {
		t.Fatalf("expected varint overflow error on corrupt chunk")
	}

	// Query, Rollup, and ListSeries boundary paths.
	if err := fileutil.EnsureDir(filepath.Join(dir, "nested_subdir")); err != nil {
		t.Fatalf("mkdir nested_subdir: %v", err)
	}
	for _, extra := range []string{"ignore.txt", "nounderscore.chunk", "object_volume_audit_event_badts.chunk", "plain_20260501T1000.chunk"} {
		if err := fileutil.WriteStandardFile(filepath.Join(dir, extra), []byte{}); err != nil {
			t.Fatalf("write %s: %v", extra, err)
		}
	}
	series, err := ListSeries(dir)
	if err != nil || len(series) < 2 {
		t.Fatalf("expected discovered series, got %v err=%v", series, err)
	}
	if missing, err := ListSeries(filepath.Join(dir, "nonexistent")); err != nil || missing != nil {
		t.Fatalf("expected nil series for missing dir, got %v err=%v", missing, err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := QueryRangePoints(nilContext, cfg, time.Time{}, time.Time{}, nil); err == nil {
		t.Fatalf("expected error for nil callback")
	}
	if err := QueryRangePoints(canceledCtx, cfg, t0, t0.Add(3*time.Hour), func(TimeSeriesPoint) error { return nil }); err == nil {
		t.Fatalf("expected error for canceled context")
	}
	if _, err := Rollup(nilContext, cfg, t0, t0.Add(3*time.Hour), 0); err == nil {
		t.Fatalf("expected error for non-positive rollup step")
	}
	if _, err := Rollup(canceledCtx, cfg, t0, t0.Add(3*time.Hour), time.Minute); err == nil {
		t.Fatalf("expected error for canceled rollup context")
	}
	res, err := Rollup(nilContext, TimeSeriesConfig{Dir: dir, Series: cfg.Series}, time.Time{}, time.Time{}, time.Hour)
	if err != nil || len(res.Buckets) == 0 {
		t.Fatalf("expected rollup buckets with default chunk duration, got %+v err=%v", res, err)
	}
}

func TestSamplerAndRegistry_FallbackAndImmediateBoundaries(t *testing.T) {
	enableMetricsAndAsync(t)
	failStore := newBoundaryStorage(errors.New("sampler store fail"), nil, nil)

	disabledCfg := DefaultSamplerConfig()
	disabledCfg.Enabled = false
	disabledCfg.ObjectKind = objects.KindBacklogItem
	disabledCfg.MetricType = MetricTypeSystem
	disabledSampler, err := NewSampler(disabledCfg, newBoundaryStorage(nil, nil, nil), nil)
	if err != nil {
		t.Fatalf("create disabled sampler: %v", err)
	}
	t.Cleanup(func() {
		if err := disabledSampler.Stop(); err != nil {
			t.Logf("stop disabled sampler: %v", err)
		}
	})
	if created, err := disabledSampler.Sample(map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}); err != nil || !created {
		t.Fatalf("expected immediate metric creation when sampling disabled, got created=%v err=%v", created, err)
	}

	failCfg := DefaultSamplerConfig()
	failCfg.BatchSize = 10
	failCfg.MaxBatchSize = 20
	failCfg.ObjectKind = objects.KindBacklogItem
	failCfg.MetricType = MetricTypeSystem
	failSampler, err := NewSampler(failCfg, failStore, nil)
	if err != nil {
		t.Fatalf("create failing sampler: %v", err)
	}
	if err := failSampler.flushBatch("does-not-exist"); err != nil {
		t.Fatalf("expected nil error flushing nonexistent batch, got %v", err)
	}
	if _, err := failSampler.Sample(map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}); err != nil {
		t.Fatalf("buffer event in failing sampler: %v", err)
	}
	if err := failSampler.Stop(); err == nil {
		t.Fatalf("expected Stop/FlushAll to surface storage create error")
	}

	// Hit maxSamplers cap to exercise getOrCreateFallbackSystemSampler aliasing/reuse.
	reg := NewSamplerRegistry(&storage.NoopObjectStorage{})
	t.Cleanup(func() {
		if err := reg.StopAll(); err != nil {
			t.Logf("stop capped registry: %v", err)
		}
	})
	for i := 0; i < maxSamplers; i++ {
		kind := "cap_kind_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i/26))
		if _, err := reg.GetOrCreateSampler(kind, "", MetricTypeSystem); err != nil {
			t.Fatalf("register sampler %d: %v", i, err)
		}
	}
	fb1, err := reg.GetOrCreateSampler("overflow_system_kind_1", "", MetricTypeSystem)
	if err != nil || fb1 == nil {
		t.Fatalf("expected fallback system sampler at cap, got %v err=%v", fb1, err)
	}
	fb2, err := reg.GetOrCreateSampler("overflow_system_kind_2", "", MetricTypeSystem)
	if err != nil || fb2 != fb1 {
		t.Fatalf("expected reused fallback system sampler, got %v vs %v err=%v", fb1, fb2, err)
	}
	if err := reg.UnregisterSampler("never_registered", "", MetricTypeSystem); err != nil {
		t.Fatalf("unregister missing sampler should succeed: %v", err)
	}
}

func TestSamplerRegistry_FallbackCreateCapacityAndLoaderBoundaries(t *testing.T) {
	enableMetricsAndAsync(t)

	// Empty registry creates fallback system sampler from scratch.
	freshReg := NewSamplerRegistry(&storage.NoopObjectStorage{})
	t.Cleanup(func() {
		if err := freshReg.StopAll(); err != nil {
			t.Logf("stop fresh registry: %v", err)
		}
	})
	createdFB, err := freshReg.getOrCreateFallbackSystemSampler()
	if err != nil || createdFB == nil {
		t.Fatalf("expected fresh fallback system sampler, got %v err=%v", createdFB, err)
	}
	if stats := freshReg.GetStats(); stats["sampler_count"] == 0 {
		t.Fatalf("expected non-zero sampler_count in stats, got %+v", stats)
	}

	// Registry filled with non-system samplers fails closed on fallback alias and RegisterSampler at cap.
	nonSysReg := NewSamplerRegistry(&storage.NoopObjectStorage{})
	t.Cleanup(func() {
		if err := nonSysReg.StopAll(); err != nil {
			t.Logf("stop non-system registry: %v", err)
		}
	})
	for i := 0; i < maxSamplers; i++ {
		kind := "ns_kind_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i/26))
		if _, err := nonSysReg.GetOrCreateSampler(kind, "status", MetricTypeScalar); err != nil {
			t.Fatalf("create non-system sampler %d: %v", i, err)
		}
	}
	if _, err := nonSysReg.GetOrCreateSampler("sys_over_cap", "", MetricTypeSystem); err == nil {
		t.Fatalf("expected error when no system sampler exists to alias at cap")
	}
	extraCfg := DefaultSamplerConfig()
	extraCfg.ObjectKind = "extra_non_sys"
	extraCfg.FieldName = "score"
	extraCfg.MetricType = MetricTypeScalar
	if err := nonSysReg.RegisterSampler(extraCfg); err == nil {
		t.Fatalf("expected capacity error registering non-system sampler at cap")
	}

	// Replace existing failing sampler and FlushAll error propagation.
	failStore := newBoundaryStorage(errors.New("flush fail"), nil, nil)
	errReg := NewSamplerRegistry(failStore)
	t.Cleanup(func() {
		if err := errReg.StopAll(); err != nil {
			t.Logf("stop err registry: %v", err)
		}
	})
	repCfg := DefaultSamplerConfig()
	repCfg.ObjectKind = objects.KindBacklogItem
	repCfg.MetricType = MetricTypeSystem
	if err := errReg.RegisterSampler(repCfg); err != nil {
		t.Fatalf("register initial sampler: %v", err)
	}
	s := errReg.GetSampler(objects.KindBacklogItem, "", MetricTypeSystem)
	if _, err := s.Sample(map[string]any{objects.FieldKeyTargetKind: objects.KindBacklogItem}); err != nil {
		t.Fatalf("sample via target_kind: %v", err)
	}
	if err := errReg.FlushAll(); err == nil {
		t.Fatalf("expected FlushAll to report failing storage")
	}
	if _, err := s.Sample(map[string]any{}); err != nil {
		t.Fatalf("sample via default config ObjectKind: %v", err)
	}
	if err := errReg.RegisterSampler(repCfg); err != nil {
		t.Fatalf("replace existing sampler should succeed even if old Stop fails: %v", err)
	}

	// Sampler validation and empty-batch flush boundaries.
	badSamplerCfgs := []*SamplerConfig{
		{BatchSize: 0, MaxBatchSize: 10, FlushInterval: time.Second},
		{BatchSize: 10, MaxBatchSize: 5, FlushInterval: time.Second},
		{BatchSize: 5, MaxBatchSize: 10, FlushInterval: -time.Second},
	}
	for i, cfg := range badSamplerCfgs {
		if _, err := NewSampler(cfg, failStore, nil); err == nil {
			t.Fatalf("expected validation error for bad sampler config %d", i)
		}
	}
	s.batches["empty_batch"] = &SamplerBatch{}
	if err := s.flushBatch("empty_batch"); err != nil {
		t.Fatalf("expected nil flushing empty batch, got %v", err)
	}
}

func TestProfileLoaderAndTimeSeriesError_Boundaries(t *testing.T) {
	profDir := t.TempDir()
	files := map[string]string{
		"cyc_a.yaml":  "name: cyc_a\nnamespace_id: " + paths.MetricsNamespaceID + "\nextends: cyc_b\n",
		"cyc_b.yaml":  "name: cyc_b\nnamespace_id: " + paths.MetricsNamespaceID + "\nextends: cyc_a\n",
		"bad_ns.yaml": "name: bad_ns\nnamespace_id: wrong:ns\n",
		"leg_ns.yaml": "name: leg_ns\nnamespace_id: legacy:kernel:metrics\nspec:\n  enabled: true\n",
		"bad.yaml":    "name: [broken\n",
	}
	for name, body := range files {
		if err := fileutil.WriteStandardFile(filepath.Join(profDir, name), []byte(body)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	var nilLoader *ProfileLoader
	if _, err := nilLoader.LoadProfile("any"); err == nil {
		t.Fatalf("expected error on nil ProfileLoader")
	}
	loader := NewProfileLoader(profDir)
	for _, badName := range []string{"../escape", "missing_prof", "cyc_a", "bad_ns", "bad"} {
		if _, err := loader.LoadProfile(badName); err == nil {
			t.Fatalf("expected error loading profile %q", badName)
		}
	}
	if prof, err := loader.LoadProfile("leg_ns"); err != nil || prof.NamespaceID != paths.MetricsNamespaceID {
		t.Fatalf("expected normalized legacy profile, got %+v err=%v", prof, err)
	}

	// TimeSeries startChunk failure & ux partial tail truncation.
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "not-a-dir")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	badTS, err := NewTimeSeriesWriter(TimeSeriesConfig{ChunkDuration: time.Hour, Dir: blocker, Series: "s1"})
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	if err := badTS.Append(TimeSeriesPoint{Ts: time.Now().UTC(), Value: 1}); err == nil {
		t.Fatalf("expected startChunk error when dir is a file")
	}
	uxPartial := filepath.Join(tmp, "ux_partial.chunk")
	if err := fileutil.WriteStandardFile(uxPartial, []byte{0x00, 0x80}); err != nil {
		t.Fatalf("write ux partial chunk: %v", err)
	}
	if _, _, partial, err := scanChunkFrames(uxPartial, nil); err != nil || !partial {
		t.Fatalf("expected partialTail=true on truncated ux varint, got partial=%v err=%v", partial, err)
	}
}

func TestPipelineDiscoverFactoryAndSamplerDisabled_Boundaries(t *testing.T) {
	specDir := t.TempDir()
	specYAML := "schema_version: 2.0.0\nkind: boundary_metric\ntraits:\n  - base_metric_enabled_group\nfields:\n  score:\n    type: integer\n    traits:\n      - scalar_metric\n  label:\n    type: string\n    traits:\n      - readable\n  malformed_field: not_a_map\n"
	if err := fileutil.WriteStandardFile(filepath.Join(specDir, "boundary_metric.yaml"), []byte(specYAML)); err != nil {
		t.Fatalf("write boundary spec: %v", err)
	}

	okStore := newBoundaryStorage(nil, nil, nil)
	mp := NewMetricPipeline(okStore)
	t.Cleanup(func() {
		if reg := mp.GetSamplerRegistry(); reg != nil {
			if err := reg.StopAll(); err != nil {
				t.Logf("stop pipeline registry: %v", err)
			}
		}
	})
	mp.specLoader = objects.NewSpecLoader(specDir)
	fields, err := mp.DiscoverMetricFields("boundary_metric")
	if err != nil || len(fields) < 1 {
		t.Fatalf("expected >= 1 discovered metric field, got %+v err=%v", fields, err)
	}
	// Disabled recording early-returns in Sampler.Sample, createMetricImmediately, and MetricFactory.CreateMetric.
	disabledRecSampler, err := NewSampler(DefaultSamplerConfig(), okStore, nil)
	if err != nil {
		t.Fatalf("new disabled-recording sampler: %v", err)
	}
	t.Cleanup(func() {
		if stopErr := disabledRecSampler.Stop(); stopErr != nil {
			t.Logf("stop disabled-recording sampler: %v", stopErr)
		}
	})
	if flushed, sampleErr := disabledRecSampler.Sample(map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}); sampleErr != nil || flushed {
		t.Fatalf("expected no-op Sample when recording disabled, got flushed=%v err=%v", flushed, sampleErr)
	}
	if created, immErr := disabledRecSampler.createMetricImmediately(map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}); immErr != nil || created {
		t.Fatalf("expected no-op createMetricImmediately when recording disabled, got created=%v err=%v", created, immErr)
	}
	if id, createErr := NewMetricFactory(okStore).CreateMetric(context.Background(), &MetricCreationRequest{Kind: objects.KindBaseMetric}); createErr != nil || id != "" {
		t.Fatalf("expected no-op CreateMetric when recording disabled, got id=%q err=%v", id, createErr)
	}

	// InitializeSamplerConfig with nil registry and invalid apply config.
	badApplyRoot := t.TempDir()
	cfgPath := filepath.Join(badApplyRoot, paths.ProjectDataDir, paths.MetricsDir, paths.SamplerConfigFile)
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("mkdir metrics dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(cfgPath, []byte("defaults:\n  flush_interval: not-a-duration\n")); err != nil {
		t.Fatalf("write bad apply config: %v", err)
	}
	mp.SetSamplerRegistry(nil)
	if err := mp.InitializeSamplerConfig(badApplyRoot); err == nil {
		t.Fatalf("expected apply error for invalid flush_interval in InitializeSamplerConfig")
	}

	// MetricFactory unknown-kind schema fallback and missing ID after Create.
	enableMetricsAndAsync(t)
	factory := NewMetricFactory(okStore)
	if id, err := factory.CreateMetric(context.Background(), &MetricCreationRequest{Kind: "unsupported_metric_kind_xyz", Title: "x"}); err != nil || id == "" {
		t.Fatalf("expected fallback schema version metric creation, got id=%q err=%v", id, err)
	}
	noIDStore := newBoundaryStorage(nil, nil, nil)
	noIDStore.skipSetID = true
	noIDFactory := NewMetricFactory(noIDStore)
	if _, err := noIDFactory.CreateMetric(context.Background(), &MetricCreationRequest{
		Kind:       objects.KindBaseMetric,
		Title:      "Missing ID Metric",
		MetricType: MetricTypeSystem,
		Source:     MetricSourcePipeline,
	}); err == nil {
		t.Fatalf("expected missing metric ID error when storage Create does not populate id")
	}

	// Sampler batch-size auto-flush error + batch inspection methods.
	failCfg := DefaultSamplerConfig()
	failCfg.BatchSize = 1
	failCfg.MaxBatchSize = 5
	failCfg.ObjectKind = objects.KindBacklogItem
	failCfg.MetricType = MetricTypeSystem
	s, err := NewSampler(failCfg, newBoundaryStorage(errors.New("auto-flush fail"), nil, nil), nil)
	if err != nil {
		t.Fatalf("create auto-flush sampler: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Stop(); err != nil {
			t.Logf("stop auto-flush sampler: %v", err)
		}
	})
	if _, err := s.Sample(map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}); err == nil {
		t.Fatalf("expected auto-flush batch error on BatchSize=1 with failing store")
	}
	if s.GetBatchCount() < 0 || s.GetTotalPendingEvents() < 0 {
		t.Fatalf("expected non-negative sampler batch counters")
	}
}
