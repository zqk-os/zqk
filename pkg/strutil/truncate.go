package strutil

import (
	"strings"
	"unicode/utf8"
)

const (
	// EllipsisASCII is the three-dot marker used by TruncateRunes and TruncateRunesWithSuffix.
	EllipsisASCII = "..."
	// Ellipsis is the single-rune horizontal ellipsis marker.
	Ellipsis = "…"
)

// Truncation describes how text is shortened to a limit. The zero value cuts the
// text to limit runes without a marker and returns "" for limits of zero or less.
//
// Example:
//
//	summary := strutil.Truncation{Marker: strutil.Ellipsis, TrimSpace: true}.Apply(raw, 80)
type Truncation struct {
	// Marker is appended when the text is shortened.
	Marker string
	// MarkerWithinLimit counts the marker toward the limit. Limits no wider than
	// the marker cut the text without a marker, so results never exceed the limit.
	MarkerWithinLimit bool
	// Bytes measures the limit in UTF-8 bytes instead of runes, never splitting a rune.
	Bytes bool
	// KeepWhenUnlimited returns the (normalised) text unchanged for limits of zero or less.
	KeepWhenUnlimited bool
	// SingleLine replaces each "\n" with a space before measuring.
	SingleLine bool
	// TrimSpace trims surrounding whitespace before measuring, after SingleLine.
	TrimSpace bool
}

// Apply shortens s to limit according to the truncation style.
func (t Truncation) Apply(s string, limit int) string {
	s = t.normalise(s)
	if limit <= 0 {
		return t.unlimited(s)
	}
	if t.size(s) <= limit {
		return s
	}
	if !t.MarkerWithinLimit {
		return t.cut(s, limit) + t.Marker
	}
	markerSize := t.size(t.Marker)
	if limit <= markerSize {
		return t.cut(s, limit)
	}
	return t.cut(s, limit-markerSize) + t.Marker
}

func (t Truncation) normalise(s string) string {
	if t.SingleLine {
		s = strings.ReplaceAll(s, "\n", " ")
	}
	if t.TrimSpace {
		s = strings.TrimSpace(s)
	}
	return s
}

func (t Truncation) unlimited(s string) string {
	if t.KeepWhenUnlimited {
		return s
	}
	return emptyString
}

func (t Truncation) size(s string) int {
	if t.Bytes {
		return len(s)
	}
	return utf8.RuneCountInString(s)
}

// cut keeps the first n units of s; callers guarantee size(s) > n.
func (t Truncation) cut(s string, n int) string {
	if t.Bytes {
		return cutAtRuneStart(s, n)
	}
	return string([]rune(s)[:n])
}

func cutAtRuneStart(s string, n int) string {
	end := n
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

var (
	runesWithinASCIIEllipsis = Truncation{Marker: EllipsisASCII, MarkerWithinLimit: true}
	runesThenASCIIEllipsis   = Truncation{Marker: EllipsisASCII}
	runesThenEllipsis        = Truncation{Marker: Ellipsis}
	plainRunes               = Truncation{}
	plainUTF8Bytes           = Truncation{Bytes: true}
)

// TruncateRunes shortens s to at most maxLen runes. When the string is shortened,
// the ellipsis is included within maxLen. Limits of len(EllipsisASCII) runes
// or fewer are cut without an ellipsis so the result never exceeds maxLen.
func TruncateRunes(s string, maxLen int) string {
	return runesWithinASCIIEllipsis.Apply(s, maxLen)
}

// TruncateRunesWithSuffix shortens s to maxLen runes and appends an ellipsis after
// those runes when the string is shortened. The ellipsis is not counted in maxLen.
func TruncateRunesWithSuffix(s string, maxLen int) string {
	return runesThenASCIIEllipsis.Apply(s, maxLen)
}

// TruncateRunesWithEllipsis shortens s to maxLen runes and appends Ellipsis ("…")
// when the string is shortened. Limits of zero or less return "".
func TruncateRunesWithEllipsis(s string, maxLen int) string {
	return runesThenEllipsis.Apply(s, maxLen)
}

// CutRunes keeps at most maxLen runes of s without a marker. Limits of zero or less return "".
func CutRunes(s string, maxLen int) string {
	return plainRunes.Apply(s, maxLen)
}

// CutUTF8Bytes keeps at most maxBytes bytes of s without splitting a rune.
// Limits of zero or less return "".
func CutUTF8Bytes(s string, maxBytes int) string {
	return plainUTF8Bytes.Apply(s, maxBytes)
}
