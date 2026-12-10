package scheduler

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFirstLineAndBuildBatchMetricErrorRecord_UTF8AndNilSafety(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", firstLine("hello\nworld", 0))
	assert.Equal(t, "", firstLine("hello\nworld", -5))

	gotLine := firstLine(strings.Repeat("語", 20)+"\nsecond", 8)
	assert.True(t, utf8.ValidString(gotLine))
	assert.Equal(t, 11, utf8.RuneCountInString(gotLine))
	assert.True(t, strings.HasSuffix(gotLine, "..."))

	// Nil createErr must not panic.
	recNil := buildBatchMetricErrorRecord("MET-1", "batch-1", "2026-01-01T00:00:00Z", nil)
	assert.Contains(t, recNil[objects.FieldKeyTitle], "unknown error")

	// Multi-byte UTF-8 error message truncates cleanly on rune boundaries.
	recUTF8 := buildBatchMetricErrorRecord("MET-2", "batch-2", "2026-01-01T00:00:00Z", errors.New(strings.Repeat("語", 300)))
	title, _ := recUTF8[objects.FieldKeyTitle].(string)
	assert.True(t, utf8.ValidString(title))
	assert.Equal(t, maxErrorTitleLength, utf8.RuneCountInString(title))
	assert.True(t, strings.HasSuffix(title, "..."))
}
