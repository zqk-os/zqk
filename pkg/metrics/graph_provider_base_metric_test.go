package metrics

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestBuildGraphProviderMetricsBaseMetricInstance(t *testing.T) {
	t.Parallel()
	meta := GraphProviderPersistMeta{
		WindowStart:     time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		WindowEnd:       time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC),
		OperationKinds:  2,
		QueryKinds:      3,
		TotalOperations: 10,
	}
	inst, err := BuildGraphProviderMetricsBaseMetricInstance("BAS-gptest", []byte(`{"k":1}`), meta)
	if err != nil {
		t.Fatal(err)
	}
	if inst[objects.FieldKeyKind] != "base_metric" {
		t.Fatalf("kind: %v", inst[objects.FieldKeyKind])
	}
	if inst[objects.FieldKeySource] != MetricSourceGraphProvider {
		t.Fatalf("source: %v", inst[objects.FieldKeySource])
	}
	if inst[objects.FieldKeyGraphProviderMetricsJSON] != `{"k":1}` {
		t.Fatalf("json field: %v", inst[objects.FieldKeyGraphProviderMetricsJSON])
	}
	title, _ := inst[objects.FieldKeyTitle].(string)
	if len(title) < 5 {
		t.Fatalf("title length: %d %q", len(title), title)
	}
}

func TestGraphProviderMetricTitle_ValidFormat(t *testing.T) {
	t.Parallel()
	title := graphProviderMetricTitle(1_000_000_000, 1_000_000_000, math.MaxInt64)
	if len(title) < 5 || len(title) > 120 {
		t.Fatalf("expected title length in [5, 120], got len=%d %q", len(title), title)
	}
}

func TestFlushAndPersistGraphProviderMetrics_ErrorPaths(t *testing.T) {
	enableMetricsAndAsync(t)
	logger, logBuf := newTestCaptureLogger()
	store := newBoundaryStorage(nil, nil, nil)

	flushGraphProviderMetricsWith(store, logger, func(provider.MetricsSnapshot) ([]byte, error) {
		return nil, errors.New("graph encode boom")
	})
	if !strings.Contains(logBuf.String(), "graph encode boom") {
		t.Fatalf("expected encode error log, got %q", logBuf.String())
	}

	now := time.Now().UTC()
	persistGraphProviderMetricsWithID(store, []byte(`{}`), logger, GraphProviderPersistMeta{WindowStart: now, WindowEnd: now}, "")
	if len(store.created) != 0 {
		t.Fatalf("expected no persisted metrics for empty metricID, got %d", len(store.created))
	}
	if !strings.Contains(logBuf.String(), "Failed to build graph provider base_metric") {
		t.Fatalf("expected build failure log, got %q", logBuf.String())
	}
}
