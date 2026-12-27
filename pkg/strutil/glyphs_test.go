package strutil_test

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// The glyph values are part of the CLI output contract: changing one changes
// every command that prints it, so each value is pinned byte for byte.
func TestStatusGlyphs_ValuesArePinned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		got   string
		want  string
		bytes []byte
	}{
		{"GlyphSuccess", strutil.GlyphSuccess, "\u2713", []byte{0xe2, 0x9c, 0x93}},
		{"GlyphFailure", strutil.GlyphFailure, "\u2717", []byte{0xe2, 0x9c, 0x97}},
		{"GlyphWarning", strutil.GlyphWarning, "\u26a0\ufe0f", []byte{0xe2, 0x9a, 0xa0, 0xef, 0xb8, 0x8f}},
		{"GlyphWarningText", strutil.GlyphWarningText, "\u26a0", []byte{0xe2, 0x9a, 0xa0}},
		{"GlyphSuccessEmoji", strutil.GlyphSuccessEmoji, "\u2705", []byte{0xe2, 0x9c, 0x85}},
		{"GlyphFailureEmoji", strutil.GlyphFailureEmoji, "\u274c", []byte{0xe2, 0x9d, 0x8c}},
		{"GlyphInfo", strutil.GlyphInfo, "\u2139\ufe0f", []byte{0xe2, 0x84, 0xb9, 0xef, 0xb8, 0x8f}},
		{"GlyphInfoText", strutil.GlyphInfoText, "\u2139", []byte{0xe2, 0x84, 0xb9}},
		{"GlyphPending", strutil.GlyphPending, "\u23f3", []byte{0xe2, 0x8f, 0xb3}},
		{"GlyphStarted", strutil.GlyphStarted, "\u25b6\ufe0f", []byte{0xe2, 0x96, 0xb6, 0xef, 0xb8, 0x8f}},
		{"GlyphArrow", strutil.GlyphArrow, "\u2192", []byte{0xe2, 0x86, 0x92}},
		{"GlyphPassASCII", strutil.GlyphPassASCII, "[PASS]", []byte("[PASS]")},
		{"GlyphFailASCII", strutil.GlyphFailASCII, "[FAIL]", []byte("[FAIL]")},
		{"GlyphSkipASCII", strutil.GlyphSkipASCII, "[SKIP]", []byte("[SKIP]")},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
		if string(tc.bytes) != tc.got {
			t.Errorf("%s bytes = % x, want % x", tc.name, []byte(tc.got), tc.bytes)
		}
	}
}

func TestStatusGlyphs_AreDistinct(t *testing.T) {
	t.Parallel()
	all := []string{
		strutil.GlyphSuccess, strutil.GlyphFailure, strutil.GlyphWarning, strutil.GlyphWarningText,
		strutil.GlyphSuccessEmoji, strutil.GlyphFailureEmoji, strutil.GlyphInfo, strutil.GlyphInfoText, strutil.GlyphPending,
		strutil.GlyphStarted, strutil.GlyphArrow, strutil.GlyphPassASCII, strutil.GlyphFailASCII, strutil.GlyphSkipASCII,
	}
	seen := make(map[string]struct{}, len(all))
	for _, g := range all {
		if _, dup := seen[g]; dup {
			t.Errorf("glyph %q is defined more than once", g)
		}
		seen[g] = struct{}{}
	}
}
