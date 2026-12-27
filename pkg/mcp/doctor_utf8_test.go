package mcp

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateDoctorLine_UTF8AndNonPositiveMaxNoPanic(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", doctorLineTruncation.Apply("hello\nworld", 0))
	assert.Equal(t, "", doctorLineTruncation.Apply("hello\nworld", -5))

	got := doctorLineTruncation.Apply(strings.Repeat("語", 20)+"\nnext", 10)
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 13, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
