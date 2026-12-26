package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	hivecap "github.com/zqk-os/zqk/pkg/hive/capability"
)

type failingCapabilityWriter struct{}

func (failingCapabilityWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("simulated capability output write failure")
}

func TestCapabilityAuthorize_FlagBagAndFormatOutputErrorPaths(t *testing.T) {
	t.Parallel()

	// Missing flags on a bare command trigger FlagBag error propagation.
	bareCmd := &cobra.Command{Use: "bare"}
	errBare := runAuthorize(bareCmd, nil)
	require.Error(t, errBare)

	// Denied capability with a failing output writer propagates FormatOutput error.
	denyCmd := NewCapabilityCmd()
	denyCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingCapabilityWriter{}))
	denyCmd.SetOut(failingCapabilityWriter{})
	denyCmd.SetErr(failingCapabilityWriter{})
	denyCmd.SetArgs([]string{"authorize", "--name", "demo:forbidden", "--agent-id", "stranger", "-f", "json"})
	errFmt := denyCmd.Execute()
	require.Error(t, errFmt)
	assert.Contains(t, errFmt.Error(), "simulated capability output write failure")

	// Unknown capability denies by default and emits structured JSON rejection payload.
	var unknownOut bytes.Buffer
	var unknownErr bytes.Buffer
	unknownCmd := NewCapabilityCmd()
	unknownCmd.SilenceUsage = true
	unknownCmd.SilenceErrors = true
	unknownCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &unknownOut))
	unknownCmd.SetOut(&unknownOut)
	unknownCmd.SetErr(&unknownErr)
	unknownCmd.SetArgs([]string{"authorize", "--name", "demo:unknown", "--agent-id", "agent-1", "-f", "json"})
	errUnknown := unknownCmd.Execute()
	require.Error(t, errUnknown)
	require.ErrorIs(t, errUnknown, hivecap.ErrPolicyRejected)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(unknownOut.Bytes(), &payload))
	assert.Equal(t, false, payload["allowed"])
	assert.Equal(t, "demo:unknown", payload["capability"])
	assert.Equal(t, "agent-1", payload["agent_id"])
	assert.Equal(t, true, payload["policy_rejected"])
}

func TestCapabilityHelpers_RegisterMarkRequiredAndJSONListBoundaries(t *testing.T) {
	t.Parallel()

	// Empty and duplicate capability definitions exercise reg.Register error handling.
	reg := hivecap.NewRegistry()
	registerDemoCapabilities(reg, []hivecap.StaticCapability{
		{CapName: "", CapDescription: "invalid blank name"},
		{CapName: "demo:dup", CapDescription: "first"},
		{CapName: "demo:dup", CapDescription: "duplicate"},
	})
	assert.Len(t, reg.List(), 1)

	// Missing flag name exercises MarkFlagRequired error path without panicking.
	markRequiredFlag(&cobra.Command{Use: "bare"}, "nonexistent-flag")

	// Structured JSON output for list and allowed authorize commands.
	var listOut bytes.Buffer
	listCmd := NewCapabilityCmd()
	listCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &listOut))
	listCmd.SetOut(&listOut)
	listCmd.SetErr(&listOut)
	listCmd.SetArgs([]string{"list", "-f", "json"})
	require.NoError(t, listCmd.Execute())

	var listPayload map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &listPayload))
	assert.Equal(t, float64(2), listPayload["count"])
}
