package docman

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestParserTruncateToMax_UTF8AndSmallMaxLenNoPanic(t *testing.T) {
	t.Parallel()

	p := NewParser()
	assert.Equal(t, "", p.truncateToMax("hello world", 0))
	assert.Equal(t, "", p.truncateToMax("hello world", -2))
	assert.Equal(t, "he", p.truncateToMax("hello world", 2))
	assert.Equal(t, "hel", p.truncateToMax("hello world", 3))

	got := p.truncateToMax(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))

	assert.Equal(t, "First sentence", p.takeFirstSentence("First sentence. Second sentence."))
}
