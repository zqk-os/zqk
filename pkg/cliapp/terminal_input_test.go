package cli

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeTerminalInput_FillsNilFieldsAndPreservesOverrides(t *testing.T) {
	var stdin io.Reader
	var isTTY func() bool
	var readPW func() (string, error)

	NormalizeTerminalInput(&stdin, &isTTY, &readPW)
	assert.Equal(t, os.Stdin, stdin)
	require.NotNil(t, isTTY)
	require.NotNil(t, readPW)

	customReader := strings.NewReader("custom")
	customTTY := func() bool { return true }
	customPW := func() (string, error) { return "pw", nil }

	stdin = customReader
	isTTY = customTTY
	readPW = customPW

	NormalizeTerminalInput(&stdin, &isTTY, &readPW)
	assert.Equal(t, customReader, stdin)
	assert.True(t, isTTY())
	got, err := readPW()
	require.NoError(t, err)
	assert.Equal(t, "pw", got)
}

func TestNormalizeTerminalInput_NilPointersSafe(t *testing.T) {
	assert.NotPanics(t, func() {
		NormalizeTerminalInput(nil, nil, nil)
	})
}
