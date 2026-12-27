package strutil

import (
	"fmt"
	"math"
	"testing"
	"time"
)

type durationCase struct {
	d    time.Duration
	want string
}

func checkDurationCases(t *testing.T, name string, format func(time.Duration) string, cases []durationCase) {
	t.Helper()
	for _, tc := range cases {
		if got := format(tc.d); got != tc.want {
			t.Errorf("%s(%v) = %q, want %q", name, tc.d, got, tc.want)
		}
	}
}

func TestDurationPresets(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		format func(time.Duration) string
		cases  []durationCase
	}{
		{"FormatDurationRoundedMs", FormatDurationRoundedMs, []durationCase{
			{0, "0s"}, {250 * time.Millisecond, "250ms"}, {1234567 * time.Microsecond, "1.235s"},
			{90500 * time.Millisecond, "1m30.5s"}, {400 * time.Microsecond, "0s"}, {-1500 * time.Microsecond, "-2ms"},
		}},
		{"FormatDurationRoundedSeconds", FormatDurationRoundedSeconds, []durationCase{
			{0, "0ms"}, {500 * time.Millisecond, "500ms"}, {999999 * time.Microsecond, "999ms"},
			{time.Second, "1s"}, {3500 * time.Millisecond, "4s"}, {65 * time.Second, "1m5s"},
			{3665 * time.Second, "1h1m5s"}, {-250 * time.Millisecond, "-250ms"},
		}},
		{"FormatDurationClock", FormatDurationClock, []durationCase{
			{-time.Second, "0s"}, {0, "0s"}, {15 * time.Second, "15s"}, {59500 * time.Millisecond, "01:00"},
			{150 * time.Second, "02:30"}, {330 * time.Second, "05:30"}, {3723 * time.Second, "01:02:03"},
			{75 * time.Minute, "01:15:00"}, {100 * time.Hour, "100:00:00"},
		}},
		{"FormatDurationDecimal", FormatDurationDecimal, []durationCase{
			{500 * time.Millisecond, "500ms"}, {999999 * time.Microsecond, "999ms"}, {5 * time.Second, "5.0s"},
			{59990 * time.Millisecond, "60.0s"}, {150 * time.Second, "2.5m"}, {2 * time.Hour, "120.0m"},
		}},
		{"FormatDurationAge", FormatDurationAge, []durationCase{
			{10 * time.Second, "10s"}, {45 * time.Second, "45s"}, {59600 * time.Millisecond, "60s"},
			{5 * time.Minute, "5m"}, {30 * time.Minute, "30m"}, {90 * time.Minute, "1.5h"},
			{2 * time.Hour, "2.0h"}, {150 * time.Minute, "2.5h"},
		}},
		{"FormatDurationShort", FormatDurationShort, []durationCase{
			{0, "0s"}, {30 * time.Second, "30s"}, {59500 * time.Millisecond, "60s"}, {5 * time.Minute, "5m"},
			{90 * time.Second, "2m"}, {3 * time.Hour, "3h"}, {23 * time.Hour, "23h"}, {47 * time.Hour, "1d"}, {48 * time.Hour, "2d"},
			{71 * time.Hour, "2d"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkDurationCases(t, tt.name, tt.format, tt.cases)
		})
	}
}

func TestDurationStyle_FormatTierSelection(t *testing.T) {
	t.Parallel()
	bounded := DurationStyle{Tiers: []DurationTier{
		{Below: time.Second, Layout: DurationTruncated, Unit: time.Millisecond, Suffix: "ms"},
		{Below: time.Minute, Layout: DurationRounded, Unit: time.Second, Suffix: "s"},
	}}
	tests := []struct {
		name  string
		style DurationStyle
		cases []durationCase
	}{
		{"zero value uses Duration.String", DurationStyle{}, []durationCase{{1500 * time.Millisecond, "1.5s"}, {0, "0s"}}},
		{"last tier catches unmatched durations", bounded, []durationCase{{999 * time.Millisecond, "999ms"}, {2 * time.Hour, "7200s"}}},
		{"clamp negative", DurationStyle{ClampNegative: true}, []durationCase{{-time.Minute, "0s"}, {time.Minute, "1m0s"}}},
		{"round before tier", DurationStyle{Round: time.Second, Tiers: bounded.Tiers}, []durationCase{{999 * time.Millisecond, "1s"}}},
		{"zero unit means nanoseconds", DurationStyle{Tiers: []DurationTier{{Layout: DurationTruncated, Suffix: "ns"}}}, []durationCase{{time.Microsecond, "1000ns"}}},
		{"go layout without rounding", DurationStyle{Tiers: []DurationTier{{Layout: DurationGo}}}, []durationCase{{1234567 * time.Nanosecond, "1.234567ms"}}},
		{"clock without rounding truncates", DurationStyle{Tiers: []DurationTier{{Layout: DurationClock}}}, []durationCase{{61900 * time.Millisecond, "01:01"}}},
		{"decimal hours", DurationStyle{Tiers: []DurationTier{{Unit: time.Hour, Decimals: 2, Suffix: "h"}}}, []durationCase{{90 * time.Minute, "1.50h"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkDurationCases(t, tt.name, tt.style.Format, tt.cases)
		})
	}
}

func TestDurationStyle_FormatMilliseconds(t *testing.T) {
	t.Parallel()
	whole := DurationStyle{Tiers: []DurationTier{{Layout: DurationRounded, Unit: time.Millisecond, Suffix: "ms"}}}
	tests := []struct {
		name  string
		style DurationStyle
		ms    float64
		want  string
	}{
		{"precision preset sub-millisecond", durationMsPrecision, 0.125, "0.12ms"},
		{"precision preset seconds", durationMsPrecision, 61230, "61.23s"},
		{"precision preset NaN", durationMsPrecision, math.NaN(), "NaNs"},
		{"precision preset negative", durationMsPrecision, -5, "-5.00ms"},
		{"non-decimal layout converts", whole, 12.5, "13ms"},
		{"round converts first", DurationStyle{Round: time.Second, Tiers: whole.Tiers}, 1400, "1000ms"},
		{"clamp negative", DurationStyle{ClampNegative: true, Tiers: durationMsPrecision.Tiers}, -5, "0.00ms"},
		{"zero value uses Duration.String", DurationStyle{}, 1500, "1.5s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.style.FormatMilliseconds(tt.ms); got != tt.want {
				t.Errorf("FormatMilliseconds(%v) = %q, want %q", tt.ms, got, tt.want)
			}
		})
	}
}

// Reference copies of the private formatters the presets replace; the sweep
// below proves each preset reproduces them exactly.
func legacyRoundedSeconds(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return d.Round(time.Second).String()
}

func legacyClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second
	switch {
	case h > 0:
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	case m > 0:
		return fmt.Sprintf("%02d:%02d", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func legacyDecimal(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%.1fm", d.Minutes())
}

func legacyAge(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.0fs", d.Seconds())
	}
	if d < time.Hour {
		return fmt.Sprintf("%.0fm", d.Minutes())
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

func legacyShort(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Round(time.Second)/time.Second))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Round(time.Minute)/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Round(time.Hour)/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func legacyMs(ms float64) string {
	if ms < 1.0 {
		return fmt.Sprintf("%.2fms", ms)
	}
	if ms < 1000.0 {
		return fmt.Sprintf("%.1fms", ms)
	}
	return fmt.Sprintf("%.2fs", ms/1000.0)
}

func durationSweep() []time.Duration {
	steps := []time.Duration{time.Microsecond, 250 * time.Microsecond, 50 * time.Millisecond, 500 * time.Millisecond}
	var out []time.Duration
	for _, step := range steps {
		for i := -40; i <= 400; i++ {
			out = append(out, time.Duration(i)*step)
		}
	}
	for _, base := range []time.Duration{time.Second, time.Minute, time.Hour, Day} {
		for _, off := range []time.Duration{-time.Millisecond, -500 * time.Millisecond, 0, 499 * time.Millisecond, 500 * time.Millisecond} {
			for _, mult := range []time.Duration{1, 2, 59, 60, 61, 1000} {
				out = append(out, base*mult+off)
			}
		}
	}
	return out
}

func TestDurationPresets_MatchLegacyFormatters(t *testing.T) {
	t.Parallel()
	pairs := []struct {
		name   string
		preset func(time.Duration) string
		legacy func(time.Duration) string
	}{
		{"FormatDurationRoundedMs", FormatDurationRoundedMs, func(d time.Duration) string { return d.Round(time.Millisecond).String() }},
		{"FormatDurationRoundedSeconds", FormatDurationRoundedSeconds, legacyRoundedSeconds},
		{"FormatDurationClock", FormatDurationClock, legacyClock},
		{"FormatDurationDecimal", FormatDurationDecimal, legacyDecimal},
		{"FormatDurationAge", FormatDurationAge, legacyAge},
		{"FormatDurationShort", FormatDurationShort, legacyShort},
	}
	sweep := durationSweep()
	for _, p := range pairs {
		for _, d := range sweep {
			if got, want := p.preset(d), p.legacy(d); got != want {
				t.Errorf("%s(%v) = %q, legacy = %q", p.name, d, got, want)
			}
		}
	}
	for _, d := range sweep {
		ms := float64(d) / float64(time.Millisecond)
		if got, want := FormatDurationMs(ms), legacyMs(ms); got != want {
			t.Errorf("FormatDurationMs(%v) = %q, legacy = %q", ms, got, want)
		}
	}
	for _, ms := range []float64{0.999, 0.995, 0.125, 12.34, 999.94, 999.95, math.Inf(1), math.Inf(-1), math.NaN()} {
		if got, want := FormatDurationMs(ms), legacyMs(ms); got != want {
			t.Errorf("FormatDurationMs(%v) = %q, legacy = %q", ms, got, want)
		}
	}
}
