package metrics

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestBuildCacheValidationBaseMetricInstance(t *testing.T) {
	t.Parallel()
	meta := storage.CacheMetricsEncodeMeta{
		WindowStart:           time.Date(2026, 3, 28, 1, 2, 3, 0, time.UTC),
		WindowEnd:             time.Date(2026, 3, 28, 1, 2, 4, 0, time.UTC),
		AsyncStrategyKinds:    2,
		KindValidationMetrics: 3,
		TotalValidationsSum:   99,
	}
	inst, err := BuildCacheValidationBaseMetricInstance("BAS-cachetest", []byte(`{"x":1}`), meta)
	if err != nil {
		t.Fatal(err)
	}
	if inst[objects.FieldKeySource] != MetricSourceCASValidationCache {
		t.Fatalf("source: %v", inst[objects.FieldKeySource])
	}
	ctxMap, _ := inst[objects.FieldKeyContext].(map[string]any)
	if ctxMap == nil {
		t.Fatalf("context map missing or not a map")
	}
	if ctxMap[objects.FieldKeyCasValidationCacheMetricsJSON] != `{"x":1}` {
		t.Fatalf("json: %v", ctxMap[objects.FieldKeyCasValidationCacheMetricsJSON])
	}
	title, _ := inst[objects.FieldKeyTitle].(string)
	if len(title) < 5 {
		t.Fatalf("title: %q", title)
	}
}

func TestCacheValidationMetricTitle_ValidFormat(t *testing.T) {
	t.Parallel()
	title := cacheValidationMetricTitle(1_000_000_000, 1_000_000_000, math.MaxInt64)
	if len(title) < 5 || len(title) > 120 {
		t.Fatalf("expected title length in [5, 120], got len=%d %q", len(title), title)
	}
}

func TestFlushAndPersistCacheValidationMetrics_ErrorPaths(t *testing.T) {
	enableMetricsAndAsync(t)
	logger, logBuf := newTestCaptureLogger()
	store := newBoundaryStorage(nil, nil, nil)

	flushCacheValidationMetricsWith(store, logger, func() ([]byte, storage.CacheMetricsEncodeMeta, error) {
		return nil, storage.CacheMetricsEncodeMeta{}, errors.New("cache encode boom")
	})
	if !strings.Contains(logBuf.String(), "cache encode boom") {
		t.Fatalf("expected encode error log, got %q", logBuf.String())
	}

	now := time.Now().UTC()
	persistCacheValidationMetricsWithID(store, []byte(`{}`), logger, storage.CacheMetricsEncodeMeta{WindowStart: now, WindowEnd: now}, "")
	if len(store.created) != 0 {
		t.Fatalf("expected no persisted metrics for empty metricID, got %d", len(store.created))
	}
	if !strings.Contains(logBuf.String(), "Failed to build CAS cache validation base_metric") {
		t.Fatalf("expected build failure log, got %q", logBuf.String())
	}
}
