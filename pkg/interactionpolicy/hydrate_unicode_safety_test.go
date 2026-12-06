package interactionpolicy

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestDriveFromPolicyBody_UnicodeCaseFoldExpansionNoPanic(t *testing.T) {
	t.Parallel()

	// U+0130 ('İ') is 2 bytes in UTF-8, while strings.ToLower("İ") is "i\u0307" (3 bytes).
	// Previously, slicing body[idx:] or rest[:cut] using offsets from strings.ToLower panicked
	// with slice bounds out of range or split multi-byte runes.
	prefix := strings.Repeat("İ", 40)
	body := prefix + "\n## Response\n" + strings.Repeat("İ", 25) + " Keep advancing\n**Parent:** POL-ROOT\n"

	var drive string
	assert.NotPanics(t, func() {
		drive = DriveFromPolicyBody(body)
	})
	assert.True(t, utf8.ValidString(drive))
	assert.Contains(t, drive, "Keep advancing")
	assert.NotContains(t, drive, "POL-ROOT")
}

func TestIndexFoldASCII(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, indexFoldASCII("## RESPONSE\nok", "## response"))
	assert.Equal(t, 3, indexFoldASCII("abc\n## ReSpOnSe\nok", "\n## response"))
	assert.Equal(t, -1, indexFoldASCII("short", "longerneedle"))
	assert.Equal(t, 0, indexFoldASCII("anything", ""))
}
