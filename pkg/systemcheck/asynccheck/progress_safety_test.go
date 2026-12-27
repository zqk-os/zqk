package asynccheck

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestProgressSafety_NaNInfAndOverflowGuards(t *testing.T) {
	// FormatProgressSummary must never render NaN, Inf, or negative percentages/rates.
	for _, pct := range []float64{math.NaN(), math.Inf(-1), -25.0} {
		s := FormatProgressSummary(pct, 0, 10, 0, math.NaN(), "scan", 1, 1, -5*time.Second)
		if strings.Contains(s, "NaN") || strings.Contains(s, "Inf") || strings.Contains(s, "-") && !strings.Contains(s, " - 0s") {
			t.Fatalf("unexpected non-finite or negative formatting: %q", s)
		}
	}
	infSummary := FormatProgressSummary(math.Inf(1), 10, 10, 0, math.Inf(1), "", 1, 1, time.Second)
	if !strings.Contains(infSummary, "100.0%") || strings.Contains(infSummary, "Inf") {
		t.Fatalf("unexpected +Inf formatting: %q", infSummary)
	}

	// CalculateRemainingTime must guard NaN, ±Inf, and int64 overflow.
	if d := CalculateRemainingTime(100, 10, math.NaN()); d != 0 {
		t.Fatalf("NaN rate = %v, want 0", d)
	}
	if d := CalculateRemainingTime(100, 10, math.Inf(1)); d != 0 {
		t.Fatalf("+Inf rate = %v, want 0", d)
	}
	if d := CalculateRemainingTime(100, 10, 1e-30); d != time.Duration(math.MaxInt64) {
		t.Fatalf("tiny rate overflow = %v, want MaxInt64", d)
	}

	// strutil.FormatDurationClock clamps negative durations to 0s.
	if got := strutil.FormatDurationClock(-10 * time.Second); got != "0s" {
		t.Fatalf("strutil.FormatDurationClock(-10s) = %q, want 0s", got)
	}

	// calculatePercent clamps negative progress to 0.0.
	if got := calculatePercent(-5, 10); got != 0.0 {
		t.Fatalf("calculatePercent(-5, 10) = %v, want 0.0", got)
	}
}
