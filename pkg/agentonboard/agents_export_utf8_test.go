package agentonboard

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestConciseSummaryLine_UTF8SafeTruncation(t *testing.T) {
	t.Parallel()

	// 200 multi-byte runes (600 bytes) with no spaces previously sliced mid-rune at byte 180.
	got := conciseSummaryLine(strings.Repeat("語", 200))
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 183, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))

	// With spaces inside a multi-byte string.
	spaced := strings.Repeat("日本語 ", 60)
	gotSpaced := conciseSummaryLine(spaced)
	assert.True(t, utf8.ValidString(gotSpaced))
	assert.True(t, strings.HasSuffix(gotSpaced, "..."))
}
