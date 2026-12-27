package strutil

import (
	"fmt"
	"time"
)

// DurationLayout selects how a DurationTier renders a duration.
type DurationLayout int

const (
	// DurationDecimal renders the value in Unit with Decimals fraction digits, as
	// fmt "%.Nf" would, followed by Suffix. For Unit set to time.Second,
	// time.Minute or time.Hour the value equals d.Seconds(), d.Minutes() or d.Hours().
	DurationDecimal DurationLayout = iota
	// DurationRounded renders whole Units rounded half away from zero (as
	// time.Duration.Round does), followed by Suffix.
	DurationRounded
	// DurationTruncated renders whole Units truncated toward zero, followed by Suffix.
	DurationTruncated
	// DurationGo renders time.Duration.String after rounding to Unit. A zero Unit
	// skips rounding. Suffix is ignored.
	DurationGo
	// DurationClock renders zero-padded "MM:SS" below one hour and "HH:MM:SS" from
	// one hour, after rounding to Unit. Intended for non-negative durations; Suffix
	// is ignored.
	DurationClock
)

// Day is twenty-four hours, the unit used for day-granularity duration tiers.
const Day = 24 * time.Hour

// DurationTier renders the durations that fall below Below.
type DurationTier struct {
	// Below is the exclusive upper bound of the tier. Zero matches every duration.
	Below time.Duration
	// Layout selects the rendering.
	Layout DurationLayout
	// Unit is the quantity the value is expressed in. Zero means time.Nanosecond,
	// except for DurationGo and DurationClock, where zero means "do not round".
	Unit time.Duration
	// Decimals is the number of fraction digits for DurationDecimal.
	Decimals int
	// Suffix is appended after the value, e.g. "ms", "s" or "h".
	Suffix string
}

// DurationStyle describes how a duration is formatted for display. A duration is
// optionally clamped and rounded, then rendered by the first tier whose Below
// exceeds it (or whose Below is zero); when no tier matches, the last tier is used.
// The zero value renders time.Duration.String.
//
// Example:
//
//	age := strutil.DurationStyle{Tiers: []strutil.DurationTier{
//		{Below: time.Minute, Layout: strutil.DurationRounded, Unit: time.Second, Suffix: "s"},
//		{Layout: strutil.DurationRounded, Unit: time.Minute, Suffix: "m"},
//	}}.Format(d)
type DurationStyle struct {
	// ClampNegative renders negative durations as zero.
	ClampNegative bool
	// Round rounds the duration to this multiple before a tier is chosen. Zero skips rounding.
	Round time.Duration
	// Tiers are tried in order.
	Tiers []DurationTier
}

// Format renders d according to the style.
func (s DurationStyle) Format(d time.Duration) string {
	if s.ClampNegative && d < 0 {
		d = 0
	}
	d = d.Round(s.Round)
	tier, ok := s.tierFor(func(below time.Duration) bool { return d < below })
	if !ok {
		return d.String()
	}
	return tier.render(d)
}

// FormatMilliseconds renders a fractional millisecond quantity according to the
// style. DurationDecimal tiers use ms directly, so no precision is lost to
// nanosecond conversion; other layouts, and styles with Round set, format the
// nearest time.Duration.
func (s DurationStyle) FormatMilliseconds(ms float64) string {
	if s.Round != 0 {
		return s.Format(millisecondsToDuration(ms))
	}
	if s.ClampNegative && ms < 0 {
		ms = 0
	}
	tier, ok := s.tierFor(func(below time.Duration) bool { return ms < durationInUnit(below, time.Millisecond) })
	if !ok {
		return millisecondsToDuration(ms).String()
	}
	if tier.Layout != DurationDecimal {
		return tier.render(millisecondsToDuration(ms))
	}
	return formatDecimal(ms/durationInUnit(tier.unit(), time.Millisecond), tier.Decimals, tier.Suffix)
}

func (s DurationStyle) tierFor(below func(time.Duration) bool) (DurationTier, bool) {
	if len(s.Tiers) == 0 {
		return DurationTier{}, false
	}
	for _, tier := range s.Tiers {
		if tier.Below == 0 || below(tier.Below) {
			return tier, true
		}
	}
	return s.Tiers[len(s.Tiers)-1], true
}

func (t DurationTier) unit() time.Duration {
	if t.Unit <= 0 {
		return time.Nanosecond
	}
	return t.Unit
}

func (t DurationTier) render(d time.Duration) string {
	switch t.Layout {
	case DurationRounded:
		return formatWhole(int64(d.Round(t.unit())/t.unit()), t.Suffix)
	case DurationTruncated:
		return formatWhole(int64(d/t.unit()), t.Suffix)
	case DurationGo:
		return d.Round(t.Unit).String()
	case DurationClock:
		return formatClock(d.Round(t.Unit))
	default:
		unit := t.unit()
		whole, rest := d/unit, d%unit
		return formatDecimal(float64(whole)+float64(rest)/float64(unit), t.Decimals, t.Suffix)
	}
}

const (
	decimalLayout = "%.*f%s"
	wholeLayout   = "%d%s"
	clockMinutes  = "%02d:%02d"
	clockHours    = "%02d:%02d:%02d"
)

func formatDecimal(value float64, decimals int, suffix string) string {
	return fmt.Sprintf(decimalLayout, decimals, value, suffix)
}

func formatWhole(value int64, suffix string) string {
	return fmt.Sprintf(wholeLayout, value, suffix)
}

func formatClock(d time.Duration) string {
	h := d / time.Hour
	m := (d % time.Hour) / time.Minute
	sec := (d % time.Minute) / time.Second
	if h > 0 {
		return fmt.Sprintf(clockHours, h, m, sec)
	}
	return fmt.Sprintf(clockMinutes, m, sec)
}

func durationInUnit(d, unit time.Duration) float64 {
	return float64(d) / float64(unit)
}

func millisecondsToDuration(ms float64) time.Duration {
	return time.Duration(ms * float64(time.Millisecond))
}

const (
	suffixMilliseconds = "ms"
	suffixSeconds      = "s"
	suffixMinutes      = "m"
	suffixHours        = "h"
	suffixDays         = "d"

	oneDecimal  = 1
	twoDecimals = 2
)

var (
	durationMsPrecision = DurationStyle{Tiers: []DurationTier{
		{Below: time.Millisecond, Unit: time.Millisecond, Decimals: twoDecimals, Suffix: suffixMilliseconds},
		{Below: time.Second, Unit: time.Millisecond, Decimals: oneDecimal, Suffix: suffixMilliseconds},
		{Unit: time.Second, Decimals: twoDecimals, Suffix: suffixSeconds},
	}}
	durationRoundedMs           = DurationStyle{Tiers: []DurationTier{{Layout: DurationGo, Unit: time.Millisecond}}}
	durationMsThenRoundedSecond = DurationStyle{Tiers: []DurationTier{
		{Below: time.Second, Layout: DurationTruncated, Unit: time.Millisecond, Suffix: suffixMilliseconds},
		{Layout: DurationGo, Unit: time.Second},
	}}
	durationClock = DurationStyle{ClampNegative: true, Round: time.Second, Tiers: []DurationTier{
		{Below: time.Minute, Layout: DurationTruncated, Unit: time.Second, Suffix: suffixSeconds},
		{Layout: DurationClock},
	}}
	durationDecimal = DurationStyle{Tiers: []DurationTier{
		{Below: time.Second, Layout: DurationTruncated, Unit: time.Millisecond, Suffix: suffixMilliseconds},
		{Below: time.Minute, Unit: time.Second, Decimals: oneDecimal, Suffix: suffixSeconds},
		{Unit: time.Minute, Decimals: oneDecimal, Suffix: suffixMinutes},
	}}
	durationAge = DurationStyle{Tiers: []DurationTier{
		{Below: time.Minute, Unit: time.Second, Suffix: suffixSeconds},
		{Below: time.Hour, Unit: time.Minute, Suffix: suffixMinutes},
		{Unit: time.Hour, Decimals: oneDecimal, Suffix: suffixHours},
	}}
	durationShort = DurationStyle{Tiers: []DurationTier{
		{Below: time.Minute, Layout: DurationRounded, Unit: time.Second, Suffix: suffixSeconds},
		{Below: time.Hour, Layout: DurationRounded, Unit: time.Minute, Suffix: suffixMinutes},
		{Below: Day, Layout: DurationRounded, Unit: time.Hour, Suffix: suffixHours},
		{Layout: DurationTruncated, Unit: Day, Suffix: suffixDays},
	}}
)

// FormatDurationMs formats a fractional millisecond quantity with latency precision:
// below 1ms with two decimals ("0.12ms"), below 1s with one decimal ("12.3ms"),
// otherwise as seconds with two decimals ("1.23s").
func FormatDurationMs(ms float64) string {
	return durationMsPrecision.FormatMilliseconds(ms)
}

// FormatDurationRoundedMs formats d as time.Duration.String after rounding to the
// millisecond ("1.235s", "1m30.5s", "250ms").
func FormatDurationRoundedMs(d time.Duration) string {
	return durationRoundedMs.Format(d)
}

// FormatDurationRoundedSeconds formats durations below 1s as whole truncated
// milliseconds ("269ms") and longer ones as time.Duration.String after rounding to
// the second ("4s", "1m30s", "1h1m5s").
func FormatDurationRoundedSeconds(d time.Duration) string {
	return durationMsThenRoundedSecond.Format(d)
}

// FormatDurationClock formats d as a compact clock after clamping negatives to
// zero and rounding to the second: whole seconds below one minute ("45s"), then
// "MM:SS" ("02:30") and from one hour "HH:MM:SS" ("01:15:00").
func FormatDurationClock(d time.Duration) string {
	return durationClock.Format(d)
}

// FormatDurationDecimal formats durations below 1s as whole truncated milliseconds
// ("500ms"), below 1m as seconds with one decimal ("5.0s"), otherwise as minutes
// with one decimal ("2.5m").
func FormatDurationDecimal(d time.Duration) string {
	return durationDecimal.Format(d)
}

// FormatDurationAge formats an elapsed age with the largest fitting unit: below 1m
// as whole seconds ("45s"), below 1h as whole minutes ("30m"), otherwise as hours
// with one decimal ("1.5h"). Whole values round as fmt "%.0f" does.
func FormatDurationAge(d time.Duration) string {
	return durationAge.Format(d)
}

// FormatDurationShort formats d as a single whole unit: seconds below 1m ("30s"),
// minutes below 1h ("5m") and hours below one Day ("3h"), each rounded half away
// from zero, then whole days truncated ("2d").
func FormatDurationShort(d time.Duration) string {
	return durationShort.Format(d)
}
