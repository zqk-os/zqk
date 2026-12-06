package object

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateString_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", truncateString("hello", 0))
	assert.Equal(t, "", truncateString("hello", -3))
	assert.Equal(t, "語語", truncateString("語語語語", 2))
	assert.Equal(t, "語語語", truncateString("語語語語", 3))

	got := truncateString(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
