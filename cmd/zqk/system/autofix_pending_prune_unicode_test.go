package system

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseMustBeOneOfValues_UnicodeCaseFoldExpansionNoPanic(t *testing.T) {
	t.Parallel()

	// U+0130 ('İ') expands from 2 UTF-8 bytes to 3 bytes under strings.ToLower.
	// Previously, slicing msg[idx+len("must be one of"):] panicked with slice bounds out of range.
	msg := strings.Repeat("İ", 40) + " Must Be One Of: [planned, in_progress, complete]"
	var vals []string
	assert.NotPanics(t, func() {
		vals = parseMustBeOneOfValues(msg)
	})
	assert.Equal(t, []string{"planned", "in_progress", "complete"}, vals)
}
