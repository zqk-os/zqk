package app

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/capability"
	"github.com/zqk-os/zqk/cmd/zqk/gate"
)

func TestHonestHelpTexts_GH2780(t *testing.T) {
	t.Run("capability help marks demo entries and documents policy", func(t *testing.T) {
		cmd := capability.NewCapabilityCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--help"})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "demo:safe")
		assert.Contains(t, out, "demo:forbidden")
		assert.Contains(t, out, "demonstration examples")
		assert.Contains(t, out, ".zqk/process/")
	})

	t.Run("gate help accurately describes digest check and reviewer attribution", func(t *testing.T) {
		cmd := gate.NewGateCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--help"})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, "SHA-256")
		assert.Contains(t, out, "--reviewer")
		assert.Contains(t, out, "attribution")
		assert.NotContains(t, out, "zero unauthorized")
	})

	t.Run("auth login help documents session storage and listing", func(t *testing.T) {
		cmd := NewAuthCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"login", "--help"})
		require.NoError(t, cmd.Execute())
		out := buf.String()
		assert.Contains(t, out, ".zqk/state/session")
		assert.Contains(t, out, "zqk_session")
		assert.Contains(t, out, "object list zqk_session")
	})
}
