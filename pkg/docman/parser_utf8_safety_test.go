package docman

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestParserTruncateToMax_UTF8AndSmallMaxLenNoPanic(t *testing.T) {
	t.Parallel()

	p := NewParser()
	assert.Equal(t, "", strutil.TruncateRunes("hello world", 0))
	assert.Equal(t, "", strutil.TruncateRunes("hello world", -2))
	assert.Equal(t, "he", strutil.TruncateRunes("hello world", 2))
	assert.Equal(t, "hel", strutil.TruncateRunes("hello world", 3))

	got := strutil.TruncateRunes(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))

	assert.Equal(t, "First sentence", p.takeFirstSentence("First sentence. Second sentence."))
}
