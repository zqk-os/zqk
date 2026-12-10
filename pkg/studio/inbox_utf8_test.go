package studio

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateText_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", truncateText("hello world", 0))
	assert.Equal(t, "", truncateText("hello world", -5))

	got := truncateText(strings.Repeat("語", 20), 8)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 11, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
