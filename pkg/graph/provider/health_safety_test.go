package provider

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestDiagnoseHealth_NilSnapshotNaNDivZeroAndDeterministicOrder(t *testing.T) {
	// Nil snapshot must return HealthStateUnknown with UTC timestamp without panicking.
	ind := DiagnoseHealthWithThresholds(nil, HealthThresholds{})
	if ind.Status != HealthStateUnknown {
		t.Fatalf("nil snapshot status = %q, want %q", ind.Status, HealthStateUnknown)
	}
	if ind.Timestamp.Location() != time.UTC {
		t.Fatalf("expected UTC timestamp, got %v", ind.Timestamp.Location())
	}

	// NaN pool utilization must not falsely classify as healthy.
	snapNaN := &MetricsSnapshot{
		Pool: PoolMetrics{UtilizationRate: math.NaN()},
		Transactions: TransactionMetrics{
			TransactionErrors: 2,
			TotalStarted:      0, // Must not divide by zero
		},
		Queries: map[string]QueryMetrics{
			"q_z": {Query: "MATCH (z)", AvgDuration: 5 * time.Second},
			"q_a": {Query: "MATCH (a)", AvgDuration: 5 * time.Second},
		},
	}
	ind2 := DiagnoseHealthWithThresholds(snapNaN, HealthThresholds{})
	if ind2.Status != HealthStateDegraded {
		t.Fatalf("NaN utilization status = %q, want %q", ind2.Status, HealthStateDegraded)
	}

	// Slow query recommendations must be ordered deterministically by map key.
	var slowRecs []string
	for _, r := range ind2.Recommendations {
		if strings.HasPrefix(r, "Slow query detected:") {
			slowRecs = append(slowRecs, r)
		}
	}
	if len(slowRecs) != 2 || !strings.Contains(slowRecs[0], "MATCH (a)") || !strings.Contains(slowRecs[1], "MATCH (z)") {
		t.Fatalf("expected deterministic slow query order [MATCH (a), MATCH (z)], got %v", slowRecs)
	}
}
