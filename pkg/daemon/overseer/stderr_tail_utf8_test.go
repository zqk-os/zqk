package overseer

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestBoundedTailBuffer_TailSummaryUTF8AndSmallMaxCharsNoPanic(t *testing.T) {
	t.Parallel()

	buf := newBoundedTailBuffer(4096)
	_, _ = buf.Write([]byte(strings.Repeat("語", 40) + "\n"))

	assert.Equal(t, "語", buf.TailSummary(1))
	assert.Equal(t, "語語", buf.TailSummary(2))
	assert.Equal(t, "語語語", buf.TailSummary(3))

	got := buf.TailSummary(10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
