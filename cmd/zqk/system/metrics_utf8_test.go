package system

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncate_UTF8AndSmallMaxLenNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", truncate("hello", 0))
	assert.Equal(t, "", truncate("hello", -4))
	assert.Equal(t, "語語", truncate("語語語語", 2))
	assert.Equal(t, "語語語", truncate("語語語語", 3))

	got := truncate(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
