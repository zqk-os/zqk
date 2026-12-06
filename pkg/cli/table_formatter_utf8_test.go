package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateString_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", TruncateString("hello", 0))
	assert.Equal(t, "", TruncateString("hello", -3))
	assert.Equal(t, "語語", TruncateString("語語語語", 2))
	assert.Equal(t, "語語語", TruncateString("語語語語", 3))

	got := TruncateString(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
