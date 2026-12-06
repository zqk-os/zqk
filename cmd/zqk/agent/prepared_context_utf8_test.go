package agent

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestCompactDescription_UTF8SafeTruncation(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", compactDescription("   \n\t  ", 10))
	got := compactDescription(strings.Repeat("語", 30), 12)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 15, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
