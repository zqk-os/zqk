package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestYAMLFormatHandler_UsesJSONSnakeCaseKeys(t *testing.T) {
	t.Parallel()

	type samplePayload struct {
		DesiredState string `json:"desired_state"`
		FromAgentID  string `json:"from_agent_id"`
		NestedInfo   struct {
			WorkItemRef string `json:"work_item_ref"`
		} `json:"nested_info"`
	}

	payload := samplePayload{
		DesiredState: "running",
		FromAgentID:  "agent-alpha",
	}
	payload.NestedInfo.WorkItemRef = "BLI-2773"

	handler := &YAMLFormatHandler{}
	outBytes, err := handler.Format(payload)
	require.NoError(t, err)
	out := string(outBytes)

	assert.Contains(t, out, "desired_state: running")
	assert.Contains(t, out, "from_agent_id: agent-alpha")
	assert.Contains(t, out, "work_item_ref: BLI-2773")
	assert.NotContains(t, out, "desiredstate:")
	assert.NotContains(t, out, "fromagentid:")
	assert.NotContains(t, out, "workitemref:")
}
