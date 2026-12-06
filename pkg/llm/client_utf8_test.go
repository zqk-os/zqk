package llm

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncate_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", truncate("hello", 0))
	assert.Equal(t, "", truncate("hello", -4))

	got := truncate(strings.Repeat("語", 20), 8)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 11, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
