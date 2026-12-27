package system

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestSystemTruncateHelpers_UTF8AndBoundsNoPanic(t *testing.T) {
	t.Parallel()

	// truncateSample
	assert.Equal(t, "", llmSampleTruncation.Apply("hello\nworld", 0))
	assert.Equal(t, "", llmSampleTruncation.Apply("hello\nworld", -3))
	assert.Equal(t, "語語", llmSampleTruncation.Apply("語語語語", 2))
	assert.Equal(t, "語語語", llmSampleTruncation.Apply("語語語語", 3))
	gotSample := llmSampleTruncation.Apply(strings.Repeat("語", 20)+"\nend", 10)
	assert.True(t, utf8.ValidString(gotSample))
	assert.Equal(t, 10, utf8.RuneCountInString(gotSample))
	assert.True(t, strings.HasSuffix(gotSample, "..."))

	// truncateForLog
	assert.Equal(t, "", strutil.TruncateRunesWithSuffix("hello", 0))
	assert.Equal(t, "", strutil.TruncateRunesWithSuffix("hello", -5))
	gotLog := strutil.TruncateRunesWithSuffix(strings.Repeat("語", 20), 8)
	assert.True(t, utf8.ValidString(gotLog))
	assert.Equal(t, 11, utf8.RuneCountInString(gotLog))
	assert.True(t, strings.HasSuffix(gotLog, "..."))
}
