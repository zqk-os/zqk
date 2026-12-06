package scheduler

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateNotificationDescription_UTF8Safe(t *testing.T) {
	t.Parallel()

	got := truncateNotificationDescription(strings.Repeat("語", 150) + "\nsecond line")
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 103, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
	assert.NotContains(t, got, "second line")
}
