package crud

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestHighlightMatch_EmptyAndUnicodeCaseFoldSafety(t *testing.T) {
	t.Parallel()

	// Empty term or empty text must return text unchanged (never prepend "****").
	assert.Equal(t, "hello world", HighlightMatch("hello world", ""))
	assert.Equal(t, "", HighlightMatch("", "hello"))

	// Standard ASCII case-insensitive match preserves original casing.
	assert.Equal(t, "Hello **World**!", HighlightMatch("Hello World!", "world"))

	// U+0130 ('İ') expands from 2 UTF-8 bytes to 3 bytes under strings.ToLower("İ") == "i\u0307".
	// Previously, slicing text[:idx] / text[idx:idx+len(term)] panicked with slice bounds out of range.
	prefix := strings.Repeat("İ", 30)
	text := prefix + " TargetMatch tail"
	var got string
	assert.NotPanics(t, func() {
		got = HighlightMatch(text, "targetmatch")
	})
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, prefix+" **TargetMatch** tail", got)

	// Multi-byte UTF-8 non-ASCII term match preserves valid UTF-8 boundaries.
	assert.Equal(t, "αβ **ΓΔ** ε", HighlightMatch("αβ ΓΔ ε", "γδ"))
}
