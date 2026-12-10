package system

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestSystemTruncateHelpers_UTF8AndBoundsNoPanic(t *testing.T) {
	t.Parallel()

	// truncateSample
	assert.Equal(t, "", truncateSample("hello\nworld", 0))
	assert.Equal(t, "", truncateSample("hello\nworld", -3))
	assert.Equal(t, "語語", truncateSample("語語語語", 2))
	assert.Equal(t, "語語語", truncateSample("語語語語", 3))
	gotSample := truncateSample(strings.Repeat("語", 20)+"\nend", 10)
	assert.True(t, utf8.ValidString(gotSample))
	assert.Equal(t, 10, utf8.RuneCountInString(gotSample))
	assert.True(t, strings.HasSuffix(gotSample, "..."))

	// truncateForLog
	assert.Equal(t, "", truncateForLog("hello", 0))
	assert.Equal(t, "", truncateForLog("hello", -5))
	gotLog := truncateForLog(strings.Repeat("語", 20), 8)
	assert.True(t, utf8.ValidString(gotLog))
	assert.Equal(t, 11, utf8.RuneCountInString(gotLog))
	assert.True(t, strings.HasSuffix(gotLog, "..."))
}
