package strutil

import "testing"

func TestLevenshteinDistanceUTF8Runes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		s1, s2 string
		want   int
	}{
		{"café", "cafe", 1},
		{"日本語", "日本", 1},
		{"日本", "日本語", 1},
		{"résumé", "resume", 2},
		{"🚀✨", "🚀🔥", 1},
	}
	for _, tc := range tests {
		if got := LevenshteinDistance(tc.s1, tc.s2); got != tc.want {
			t.Errorf("LevenshteinDistance(%q, %q) = %d, want %d", tc.s1, tc.s2, got, tc.want)
		}
	}
}

func TestPrefixedExtractorsIgnoreEmptyPrefix(t *testing.T) {
	t.Parallel()

	lines := []string{"unrelated line", "Key: value"}
	if got := ExtractFirstPrefixedValue(lines, "", "Key:"); got != "value" {
		t.Fatalf("ExtractFirstPrefixedValue() = %q, want %q", got, "value")
	}
	if got := ExtractFirstPrefixedValue(lines, ""); got != "" {
		t.Fatalf("ExtractFirstPrefixedValue(empty only) = %q, want empty", got)
	}
	if got := FindLineWithPrefix(lines, "", "Key:"); got != "Key: value" {
		t.Fatalf("FindLineWithPrefix() = %q, want %q", got, "Key: value")
	}
	if got := FindLineWithPrefix(lines, ""); got != "" {
		t.Fatalf("FindLineWithPrefix(empty only) = %q, want empty", got)
	}
}
