package migration

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestTitleFromBundledSpec_UTF8SafeTruncation(t *testing.T) {
	t.Parallel()

	specDef := map[string]any{
		objects.FieldKeyDescription: strings.Repeat("語", 100),
	}
	got := titleFromBundledSpec(specDef, "goal")
	assert.True(t, utf8.ValidString(got))
	assert.Equal(t, 80, utf8.RuneCountInString(got))
	assert.True(t, strings.HasSuffix(got, "..."))
}
