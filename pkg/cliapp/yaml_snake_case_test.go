package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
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

func TestYAMLFormatHandler_PreservesYAMLTagPriorityDurationAndUntaggedLowercase(t *testing.T) {
	t.Parallel()

	type mixedPayload struct {
		Window      time.Duration `json:"window" yaml:"window"`
		Summary     string        `yaml:"summary"`
		ProjectRoot string
		JSONOnly    string `json:"json_only,omitempty"`
		Omitted     string `json:"omitted,omitempty"`
	}

	in := mixedPayload{
		Window:      7 * 24 * time.Hour,
		Summary:     "healthy",
		ProjectRoot: "/tmp/proj",
		JSONOnly:    "enabled",
	}

	handler := &YAMLFormatHandler{}
	outBytes, err := handler.Format(in)
	require.NoError(t, err)
	out := string(outBytes)

	assert.Contains(t, out, "window: 168h0m0s")
	assert.Contains(t, out, "summary: healthy")
	assert.Contains(t, out, "projectroot: /tmp/proj")
	assert.Contains(t, out, "json_only: enabled")
	assert.NotContains(t, out, "omitted:")

	// Verify round-trip unmarshaling into time.Duration succeeds.
	var decoded mixedPayload
	require.NoError(t, yaml.Unmarshal(outBytes, &decoded))
	assert.Equal(t, in.Window, decoded.Window)
	assert.Equal(t, in.Summary, decoded.Summary)
	assert.Equal(t, in.ProjectRoot, decoded.ProjectRoot)
}
