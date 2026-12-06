package agent

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateUsagePreview_UTF8Safe(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "-", truncateUsagePreview("   ", 10))
	assert.Equal(t, "語語", truncateUsagePreview("語語語語", 2))

	got := truncateUsagePreview(strings.Repeat("語", 20), 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 10, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
