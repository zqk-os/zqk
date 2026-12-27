package strutil

import (
	"testing"
	"unicode/utf8"
)

type truncationCase struct {
	name  string
	style Truncation
	in    string
	limit int
	want  string
}

func runTruncationCases(t *testing.T, cases []truncationCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.style.Apply(tc.in, tc.limit)
			if got != tc.want {
				t.Errorf("%+v.Apply(%q, %d) = %q, want %q", tc.style, tc.in, tc.limit, got, tc.want)
			}
			if utf8.ValidString(tc.in) && !utf8.ValidString(got) {
				t.Errorf("%+v.Apply(%q, %d) produced invalid UTF-8: %x", tc.style, tc.in, tc.limit, got)
			}
		})
	}
}

func TestTruncation_ApplyRunes(t *testing.T) {
	t.Parallel()
	runTruncationCases(t, []truncationCase{
		{"zero value cuts plainly", Truncation{}, "abcdef", 3, "abc"},
		{"zero value keeps short text", Truncation{}, "abc", 3, "abc"},
		{"zero limit returns empty", Truncation{}, "abc", 0, ""},
		{"negative limit returns empty", Truncation{}, "abc", -2, ""},
		{"keep when unlimited", Truncation{KeepWhenUnlimited: true}, "abc", 0, "abc"},
		{"empty input", Truncation{Marker: Ellipsis}, "", 3, ""},
		{"marker appended after limit", Truncation{Marker: Ellipsis}, "abcdef", 3, "abc…"},
		{"marker appended to unicode", Truncation{Marker: Ellipsis}, "日本語のテキスト", 2, "日本…"},
		{"marker within limit", Truncation{Marker: EllipsisASCII, MarkerWithinLimit: true}, "abcdefgh", 6, "abc..."},
		{"limit equal to marker cuts plainly", Truncation{Marker: EllipsisASCII, MarkerWithinLimit: true}, "abcdef", 3, "abc"},
		{"single-rune marker within limit", Truncation{Marker: Ellipsis, MarkerWithinLimit: true}, "abcdef", 4, "abc…"},
		{"single-rune marker limit one cuts plainly", Truncation{Marker: Ellipsis, MarkerWithinLimit: true}, "abcdef", 1, "a"},
		{"multi-rune custom marker within limit", Truncation{Marker: " [more]", MarkerWithinLimit: true}, "abcdefghijkl", 10, "abc [more]"},
		{"emoji counted by rune", Truncation{Marker: EllipsisASCII, MarkerWithinLimit: true}, "😀😁😂😃😄", 4, "😀..."},
		{"empty marker within limit cuts plainly", Truncation{MarkerWithinLimit: true}, "abcdef", 2, "ab"},
	})
}

func TestTruncation_ApplyBytes(t *testing.T) {
	t.Parallel()
	runTruncationCases(t, []truncationCase{
		{"ascii cut", Truncation{Bytes: true}, "abcdef", 4, "abcd"},
		{"short text kept", Truncation{Bytes: true}, "abc", 3, "abc"},
		{"zero limit returns empty", Truncation{Bytes: true}, "abc", 0, ""},
		{"keep when unlimited", Truncation{Bytes: true, KeepWhenUnlimited: true}, "abc", -1, "abc"},
		{"does not split a rune", Truncation{Bytes: true}, "a日本", 3, "a"},
		{"keeps whole runes that fit", Truncation{Bytes: true}, "a日本", 4, "a日"},
		{"limit inside first rune returns empty", Truncation{Bytes: true}, "日本", 2, ""},
		{"marker appended after bytes", Truncation{Bytes: true, Marker: EllipsisASCII}, "abcdef", 2, "ab..."},
		{"marker within bytes", Truncation{Bytes: true, Marker: EllipsisASCII, MarkerWithinLimit: true}, "abcdefgh", 5, "ab..."},
		{"multibyte marker measured in bytes", Truncation{Bytes: true, Marker: Ellipsis, MarkerWithinLimit: true}, "abcdefgh", 5, "ab…"},
	})
}

func TestTruncation_ApplyNormalisation(t *testing.T) {
	t.Parallel()
	runTruncationCases(t, []truncationCase{
		{"trim before measuring", Truncation{TrimSpace: true}, "  abc  ", 3, "abc"},
		{"trim keeps text when unlimited", Truncation{TrimSpace: true, KeepWhenUnlimited: true}, "  abc ", 0, "abc"},
		{"single line replaces newlines", Truncation{SingleLine: true}, "a\nb\nc", 10, "a b c"},
		{"single line then trim", Truncation{SingleLine: true, TrimSpace: true}, "\nabc\n", 10, "abc"},
		{"single line then truncate", Truncation{SingleLine: true, Marker: Ellipsis}, "ab\ncd", 3, "ab …"},
		{"carriage return kept", Truncation{SingleLine: true}, "a\r\nb", 10, "a\r b"},
	})
}

func TestNamedTruncations(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		apply func(string, int) string
		in    string
		limit int
		want  string
	}{
		{"TruncateRunesWithEllipsis appends ellipsis", TruncateRunesWithEllipsis, "abcdef", 4, "abcd…"},
		{"TruncateRunesWithEllipsis keeps short text", TruncateRunesWithEllipsis, "abc", 4, "abc"},
		{"TruncateRunesWithEllipsis zero limit", TruncateRunesWithEllipsis, "abc", 0, ""},
		{"CutRunes cuts unicode", CutRunes, "日本語", 2, "日本"},
		{"CutRunes zero limit", CutRunes, "abc", 0, ""},
		{"CutUTF8Bytes keeps rune boundary", CutUTF8Bytes, "aé", 2, "a"},
		{"CutUTF8Bytes zero limit", CutUTF8Bytes, "abc", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.apply(tt.in, tt.limit); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTruncation_InvalidUTF8MatchesRuneConversion(t *testing.T) {
	t.Parallel()
	in := "ab\xffcd"
	if got, want := CutRunes(in, 3), string([]rune(in)[:3]); got != want {
		t.Fatalf("CutRunes(%q, 3) = %q, want %q", in, got, want)
	}
}
