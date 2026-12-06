package interceptor

import (
	"strings"
	"testing"
	"time"
)

func TestInterceptorEdgeCoverage_NudgeSinceWindowAndLabels(t *testing.T) {
	t.Parallel()

	// FormatSteeringNudge: empty and rewritten command branches.
	emptyNudge := FormatSteeringNudge("   ")
	if !strings.Contains(emptyNudge, "zqk grep") && !strings.Contains(emptyNudge, "grep") {
		t.Fatalf("unexpected empty nudge: %q", emptyNudge)
	}
	rewrittenNudge := FormatSteeringNudge("zqk grep foo pkg/")
	if !strings.Contains(rewrittenNudge, "GH-1220") || !strings.Contains(rewrittenNudge, "zqk grep foo pkg/") {
		t.Fatalf("unexpected rewritten nudge: %q", rewrittenNudge)
	}

	// ParseSinceWindow: empty, valid days, invalid days, valid duration, non-positive duration, RFC3339, invalid.
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if ts, err := ParseSinceWindow("   ", now); err != nil || !ts.IsZero() {
		t.Fatalf("expected zero time for empty input, got (%v, %v)", ts, err)
	}
	if ts, err := ParseSinceWindow("7d", now); err != nil || !ts.Equal(now.Add(-7*24*time.Hour)) {
		t.Fatalf("expected now-7d, got (%v, %v)", ts, err)
	}
	for _, bad := range []string{"0d", "-3d", "xd", "0h", "-5m", "not-a-time"} {
		if _, err := ParseSinceWindow(bad, now); err == nil {
			t.Fatalf("expected ParseSinceWindow error for %q", bad)
		}
	}
	if ts, err := ParseSinceWindow("2h", now); err != nil || !ts.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("expected now-2h, got (%v, %v)", ts, err)
	}
	if ts, err := ParseSinceWindow("2026-12-01T00:00:00Z", now); err != nil || ts.Year() != 2026 || ts.Day() != 1 {
		t.Fatalf("expected parsed RFC3339 timestamp, got (%v, %v)", ts, err)
	}

	// formatSteeringWindowLabel: <=0, 24h, multi-day, hours, sub-hour.
	labelCases := map[time.Duration]string{
		0:                "all",
		-time.Second:     "all",
		24 * time.Hour:   "24h",
		72 * time.Hour:   "3d",
		6 * time.Hour:    "6h",
		90 * time.Minute: "1h30m0s",
	}
	for d, want := range labelCases {
		if got := formatSteeringWindowLabel(d); got != want {
			t.Fatalf("formatSteeringWindowLabel(%v) = %q, want %q", d, got, want)
		}
	}

	// RecordComplianceEvent with blank projectRoot is a no-op; EvaluateComplianceSteering blank returns nil.
	if err := RecordComplianceEvent("   ", ComplianceEvent{}); err != nil {
		t.Fatalf("expected nil error for blank projectRoot, got %v", err)
	}
	if sig := EvaluateComplianceSteering("   ", 0, 0); sig != nil {
		t.Fatalf("expected nil steering signal for blank projectRoot, got %+v", sig)
	}
	if got := normalizeComplianceToolName("   "); got != unknownComplianceToolName {
		t.Fatalf("expected %q, got %q", unknownComplianceToolName, got)
	}
	var counts map[string]int
	incrementToolCount(&counts, "rg", 0)
	if counts != nil {
		t.Fatalf("expected nil map when delta <= 0")
	}
}
