package grep

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGrepOptions_NoIgnoreAndHiddenFlags(t *testing.T) {
	t.Parallel()

	cmdDefault := NewGrepCmd()
	require.NoError(t, cmdDefault.ParseFlags(nil))
	optsDefault, _, _, err := parseGrepOptions(cmdDefault, []string{"needle"})
	require.NoError(t, err)
	assert.False(t, optsDefault.NoIgnore)
	assert.False(t, optsDefault.IncludeHidden)

	cmdAll := NewGrepCmd()
	require.NoError(t, cmdAll.ParseFlags([]string{"--no-ignore", "--hidden"}))
	optsAll, _, _, err := parseGrepOptions(cmdAll, []string{"needle"})
	require.NoError(t, err)
	assert.True(t, optsAll.NoIgnore)
	assert.True(t, optsAll.IncludeHidden)
}
