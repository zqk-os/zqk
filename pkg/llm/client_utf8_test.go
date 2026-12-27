package llm

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestTruncate_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", strutil.TruncateRunesWithSuffix("hello", 0))
	assert.Equal(t, "", strutil.TruncateRunesWithSuffix("hello", -4))

	got := strutil.TruncateRunesWithSuffix(strings.Repeat("語", 20), 8)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 11, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
