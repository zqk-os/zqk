package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCreateQuarantinedCommand_LongTextPinned(t *testing.T) {
	cmd := CreateQuarantinedCommand(QuarantinedCommand{
		Name: "forge", Description: "Forge objects", Reason: "backend pending", PlannedFor: "v2.0.0",
	})
	require.Equal(t, "Forge objects\n\n"+
		"\u26a0\ufe0f  This command is not yet implemented.\n\n"+
		"Reason: backend pending\n"+
		"Planned for: v2.0.0\n\n"+
		"See the CLI ontology specification for planned functionality.", cmd.Long)
	require.EqualError(t, cmd.RunE(cmd, nil), "command 'forge' is not yet implemented (planned for v2.0.0)")
}
