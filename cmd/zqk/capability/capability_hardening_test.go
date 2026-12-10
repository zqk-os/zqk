package capability

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityAuthorize_RejectsWhitespaceNameAndToleratesNilContext(t *testing.T) {
	t.Parallel()

	cmd := NewCapabilityCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"authorize", "--name", "   \t  "})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--name is required")

	// Direct RunE with nil context and padded valid capability succeeds
	authCmd := newAuthorizeCmd()
	authCmd.SetOut(&buf)
	authCmd.SetErr(&buf)
	require.NoError(t, authCmd.Flags().Set("name", " demo:safe "))
	require.NoError(t, authCmd.Flags().Set("agent-id", " stranger "))
	require.NoError(t, runAuthorize(authCmd, nil))
}
