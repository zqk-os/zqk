package strutil

const (
	truncationEllipsis       = "..."
	truncationEllipsisLength = len(truncationEllipsis)
)

// truncateRunes shortens s according to includeEllipsisInLimit.
// When includeEllipsisInLimit is true, the ellipsis counts toward maxLen.
// When it is false, the ellipsis is appended after maxLen runes.
func truncateRunes(s string, maxLen int, includeEllipsisInLimit bool) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if !includeEllipsisInLimit {
		return string(runes[:maxLen]) + truncationEllipsis
	}
	if maxLen <= truncationEllipsisLength {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-truncationEllipsisLength]) + truncationEllipsis
}

// TruncateRunes shortens s to at most maxLen runes. When the string is shortened,
// the ellipsis is included within maxLen. Limits of truncationEllipsisLength runes
// or fewer are cut without an ellipsis so the result never exceeds maxLen.
func TruncateRunes(s string, maxLen int) string {
	return truncateRunes(s, maxLen, true)
}

// TruncateRunesWithSuffix shortens s to maxLen runes and appends an ellipsis after
// those runes when the string is shortened. The ellipsis is not counted in maxLen.
func TruncateRunesWithSuffix(s string, maxLen int) string {
	return truncateRunes(s, maxLen, false)
}
