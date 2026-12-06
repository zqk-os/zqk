package telemetry

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func TestDaemonDriftAndTracer_SafetyGuards(t *testing.T) {
	t.Run("Daemon nil receiver and non-positive RunBackgroundGC interval do not panic", func(t *testing.T) {
		var nilDaemon *Daemon
		if err := nilDaemon.Aggregate(context.Background()); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(nilDaemon.GetSummary()) != 0 {
			t.Fatal("expected empty summary for nil Daemon")
		}
		nilDaemon.RunBackgroundGC(context.Background(), nil, time.Hour, time.Second)

		d := NewDaemon(nil)
		d.RunBackgroundGC(context.Background(), nil, time.Hour, 0)
		d.RunBackgroundGC(context.Background(), nil, time.Hour, -time.Second)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := d.Aggregate(ctx); err == nil {
			t.Fatal("expected cancelled context error in Aggregate")
		}
	})

	t.Run("DriftDetector rejects nil receiver and NaN/Inf values", func(t *testing.T) {
		var nilDet *DriftDetector
		if err := nilDet.CheckDrift(context.Background(), "j1", 1, "m", 10, 20); err == nil {
			t.Fatal("expected error for nil DriftDetector")
		}
		det := NewDriftDetector(nil, nil)
		if err := det.CheckDrift(context.Background(), "j1", 1, "m", 10, math.NaN()); err == nil {
			t.Fatal("expected error for NaN current value")
		}
		if err := det.CheckDrift(context.Background(), "j1", 1, "m", math.Inf(1), 10); err == nil {
			t.Fatal("expected error for Inf baseline value")
		}
	})

	t.Run("Tracer handles nil ctx/span and validates W3C traceparent hex and non-zero IDs", func(t *testing.T) {
		//nolint:staticcheck // intentionally testing nil context safety
		tc := GetTraceContext(nil)
		if tc.TraceID == "" || tc.SpanID == "" {
			t.Fatal("expected valid generated trace context for nil ctx")
		}
		//nolint:staticcheck // intentionally testing nil context safety
		ctx := WithTraceContext(nil, tc)
		if got := GetTraceContext(ctx); got.TraceID != tc.TraceID {
			t.Fatalf("expected round-tripped trace ID %q, got %q", tc.TraceID, got.TraceID)
		}

		badHeaders := []string{
			"00-" + strings.Repeat("0", 32) + "-" + strings.Repeat("a", 16) + "-01",
			"00-" + strings.Repeat("a", 32) + "-" + strings.Repeat("0", 16) + "-01",
			"00-" + strings.Repeat("Z", 32) + "-" + strings.Repeat("a", 16) + "-01",
			"00-" + strings.Repeat("a", 32) + "-" + strings.Repeat("a", 16) + "-zz",
		}
		for _, h := range badHeaders {
			if _, err := ParseTraceparent(h); err == nil {
				t.Fatalf("expected ParseTraceparent to reject %q", h)
			}
		}

		var nilSpan *Span
		nilSpan.SetTag("k", "v")
		nilSpan.End()

		zeroSpan := &Span{}
		zeroSpan.SetTag("k", "v")
		zeroSpan.End()
		if zeroSpan.EndTime.Location() != time.UTC {
			t.Fatalf("expected UTC EndTime, got %v", zeroSpan.EndTime.Location())
		}
	})
}
