package strutil

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// SortedMapKeys returns the keys of m in ascending order.
// An empty map returns nil when nilWhenEmpty is true, and an empty non-nil slice otherwise.
func SortedMapKeys[K cmp.Ordered, V any](m map[K]V, nilWhenEmpty bool) []K {
	if len(m) == 0 && nilWhenEmpty {
		return nil
	}
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// SortedStringKeys returns string keys of m sorted with sort.Strings.
func SortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// DedupeStrings removes duplicate strings while preserving first-seen order.
// Inputs with at most one element are returned unchanged.
func DedupeStrings(items []string) []string {
	if len(items) <= 1 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// AppendUniqueTrimmed appends id to out when the trimmed id is non-empty and unseen.
// It returns the updated slice and whether id was appended.
func AppendUniqueTrimmed(out []string, seen map[string]struct{}, id string) ([]string, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return out, false
	}
	if _, ok := seen[id]; ok {
		return out, false
	}
	seen[id] = struct{}{}
	return append(out, id), true
}

// FlattenNewlines replaces CRLF, LF, and CR with spaces.
func FlattenNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

// EnsureV1Suffix trims surrounding whitespace and trailing slashes, then appends /v1
// unless the URL is empty or already contains the /v1 path segment.
func EnsureV1Suffix(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return u
	}
	if strings.HasSuffix(u, "/v1") || strings.Contains(u, "/v1/") {
		return u
	}
	return u + "/v1"
}

// IsHexDigits reports whether every rune in s is a hexadecimal digit.
// An empty string returns true.
func IsHexDigits(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// ContainsTraversalSegment reports whether any slash-separated segment of raw is "..".
// Backslashes are treated as separators.
func ContainsTraversalSegment(raw string) bool {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

const (
	durationMillisecondThreshold = 1.0
	durationSecondThreshold      = 1000.0
	millisecondsPerSecond        = 1000.0
)

// FormatDurationMs formats a millisecond duration using the shared display precision.
func FormatDurationMs(ms float64) string {
	if ms < durationMillisecondThreshold {
		return formatMilliseconds(ms, "%.2fms")
	}
	if ms < durationSecondThreshold {
		return formatMilliseconds(ms, "%.1fms")
	}
	return formatMilliseconds(ms/millisecondsPerSecond, "%.2fs")
}

func formatMilliseconds(value float64, layout string) string {
	return fmt.Sprintf(layout, value)
}

// UniqueTrimmedCollector accumulates trimmed, non-empty, unique strings in first-seen order.
type UniqueTrimmedCollector struct {
	seen map[string]struct{}
	out  []string
}

// NewUniqueTrimmedCollector creates a collector with an optional capacity hint.
func NewUniqueTrimmedCollector(capacity int) *UniqueTrimmedCollector {
	return &UniqueTrimmedCollector{seen: make(map[string]struct{}, capacity)}
}

// Add records id when its trimmed form is non-empty and has not been recorded.
// It returns the normalized id and whether it was newly added.
func (c *UniqueTrimmedCollector) Add(id string) (string, bool) {
	var added bool
	c.out, added = AppendUniqueTrimmed(c.out, c.seen, id)
	return strings.TrimSpace(id), added
}

// Values returns the collected strings.
func (c *UniqueTrimmedCollector) Values() []string {
	return c.out
}

// SplitCommaFilterValues splits comma-separated values, trims whitespace, drops empty
// segments, and removes duplicates while preserving order.
// caseInsensitive compares duplicates after converting them to upper case.
func SplitCommaFilterValues(raw []string, caseInsensitive bool) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			key := trimmed
			if caseInsensitive {
				key = strings.ToUpper(trimmed)
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

// BoolFromAny interprets a boolean or a string accepted by strconv.ParseBool.
// Missing, nil, and unsupported values return false.
func BoolFromAny(v any, ok bool) bool {
	if !ok || v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		return err == nil && b
	default:
		return false
	}
}

// CloneBytes returns a copy of src, preserving nil.
func CloneBytes(src []byte) []byte {
	if src == nil {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}

// CloneStrings returns a copy of src, preserving nil.
func CloneStrings(src []string) []string {
	if src == nil {
		return nil
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}
