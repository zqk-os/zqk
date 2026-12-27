package object

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestTruncateString_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", strutil.TruncateRunes("hello", 0))
	assert.Equal(t, "", strutil.TruncateRunes("hello", -3))
	assert.Equal(t, "語語", strutil.TruncateRunes("語語語語", 2))
	assert.Equal(t, "語語語", strutil.TruncateRunes("語語語語", 3))

	got := strutil.TruncateRunes(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
