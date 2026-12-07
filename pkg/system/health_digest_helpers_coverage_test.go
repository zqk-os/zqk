package system

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestHealthDigestHelpers_WindowAndNumericExtraction(t *testing.T) {
	fixed := time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)
	if got := resolveDigestNow(func() time.Time { return fixed }); !got.Equal(fixed) {
		t.Fatalf("expected custom clock %v, got %v", fixed, got)
	}
	if got := resolveDigestNow(nil); got.IsZero() {
		t.Fatalf("expected non-zero time when nowFn is nil")
	}

	windowCases := []struct {
		dur  time.Duration
		want string
	}{
		{0, "24h"},
		{-time.Hour, "24h"},
		{24 * time.Hour, "24h"},
		{72 * time.Hour, "3d"},
		{6 * time.Hour, "6h"},
		{90 * time.Minute, "1h30m0s"},
	}
	for _, tc := range windowCases {
		if got := formatDigestWindowLabel(tc.dur); got != tc.want {
			t.Errorf("formatDigestWindowLabel(%v) = %q, want %q", tc.dur, got, tc.want)
		}
	}

	floatCases := []struct {
		m    map[string]any
		want float64
		ok   bool
	}{
		{map[string]any{"a": float64(1.5)}, 1.5, true},
		{map[string]any{"a": float32(2.5)}, 2.5, true},
		{map[string]any{"a": int(7)}, 7, true},
		{map[string]any{"a": int64(9)}, 9, true},
		{map[string]any{"a": json.Number("4.25")}, 4.25, true},
		{map[string]any{"a": json.Number("not-a-float")}, 0, false},
		{map[string]any{"b": "str"}, 0, false},
	}
	for _, tc := range floatCases {
		got, ok := digestFirstFloat(tc.m, "a")
		if ok != tc.ok || got != tc.want {
			t.Errorf("digestFirstFloat(%v) = (%v, %v), want (%v, %v)", tc.m, got, ok, tc.want, tc.ok)
		}
	}

	intCases := []struct {
		m    map[string]any
		want int
	}{
		{map[string]any{"a": float64(11)}, 11},
		{map[string]any{"a": int(12)}, 12},
		{map[string]any{"a": int64(13)}, 13},
		{map[string]any{"a": json.Number("14")}, 14},
		{map[string]any{"a": json.Number("bad")}, 0},
		{map[string]any{}, 0},
	}
	for _, tc := range intCases {
		if got := digestFirstInt(tc.m, "a"); got != tc.want {
			t.Errorf("digestFirstInt(%v) = %d, want %d", tc.m, got, tc.want)
		}
	}
}

func TestHealthDigestHelpers_AlignmentAndEvaluation(t *testing.T) {
	if got := extractAlignmentScore(map[string]any{"alignment": map[string]any{"alignment_score": 88.5}}); got != 88.5 {
		t.Fatalf("expected nested alignment score 88.5, got %v", got)
	}
	if got := extractAlignmentScore(map[string]any{}); got != 0 {
		t.Fatalf("expected 0 for missing alignment score, got %v", got)
	}

	fallback := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	tsStr := "2026-12-05T15:30:00Z"
	if got := extractAlignmentMeasuredTime(map[string]any{"generated_at": tsStr}, fallback); got.Format(time.RFC3339) != tsStr {
		t.Fatalf("expected parsed generated_at %s, got %s", tsStr, got.Format(time.RFC3339))
	}
	if got := extractAlignmentMeasuredTime(map[string]any{"measured_at": "invalid"}, fallback); !got.Equal(fallback) {
		t.Fatalf("expected fallback %v, got %v", fallback, got)
	}

	// Attention-level signals across alignment, search ROI, and LLM error rate.
	dAttention := &HealthDigest{
		WindowLabel: "24h",
		Alignment: AlignmentDigest{
			Available: true,
			Stale:     true,
			Age:       2 * time.Hour,
			Score:     DefaultAlignmentAttentionMinScore - 5,
			GapsCount: 3,
		},
		SearchROI: SearchROIDigest{
			Available:         true,
			TotalInvocations:  10,
			CompliantCount:    2,
			NonCompliantCount: 8,
			ComplianceRatePct: DefaultSearchComplianceAttentionPct - 10,
		},
		LLMSpend: LLMSpendDigest{
			Available:    true,
			TotalRuns:    10,
			ErrorRuns:    6,
			ErrorRatePct: DefaultLLMErrorRateAttentionPct + 10,
		},
	}
	status, warnings := evaluateDigestHealth(dAttention, nil)
	if status != HealthStatusAttention || len(warnings) < 4 {
		t.Fatalf("expected attention status with >=4 warnings, got status=%q warnings=%v", status, warnings)
	}

	// Degraded-level signals across alignment, search ROI, and LLM error rate (>=2 escalates to attention).
	dDegraded := &HealthDigest{
		WindowLabel: "24h",
		Alignment: AlignmentDigest{
			Available: true,
			Score:     DefaultAlignmentHealthyMinScore - 1,
			GapsCount: 1,
		},
		SearchROI: SearchROIDigest{
			Available:         true,
			TotalInvocations:  10,
			CompliantCount:    8,
			NonCompliantCount: 2,
			ComplianceRatePct: DefaultSearchComplianceMinPct - 1,
		},
		LLMSpend: LLMSpendDigest{
			Available:    true,
			TotalRuns:    10,
			ErrorRuns:    1,
			ErrorRatePct: DefaultLLMErrorRateWarnPct + 1,
		},
	}
	status, warnings = evaluateDigestHealth(dDegraded, nil)
	if status != HealthStatusAttention || len(warnings) < 3 {
		t.Fatalf("expected escalated attention status with >=3 warnings, got status=%q warnings=%v", status, warnings)
	}

	// Unavailable sections also degrade cleanly.
	status, _ = evaluateDigestHealth(&HealthDigest{WindowLabel: "24h"}, nil)
	if status != HealthStatusDegraded {
		t.Fatalf("expected degraded when all sections unavailable, got %q", status)
	}
}

func TestSaturatingMulUint64_Boundaries(t *testing.T) {
	if got := saturatingMulUint64(0, 100); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
	if got := saturatingMulUint64(100, 0); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
	if got := saturatingMulUint64(64, 4096); got != 262144 {
		t.Fatalf("expected 262144, got %d", got)
	}
	if got := saturatingMulUint64(math.MaxUint64, 2); got != math.MaxUint64 {
		t.Fatalf("expected MaxUint64 saturation, got %d", got)
	}
}
