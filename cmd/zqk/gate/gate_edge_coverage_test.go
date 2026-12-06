package gate

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/gate"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestGateHelpers_EdgePaths(t *testing.T) {
	t.Parallel()

	bare := &cobra.Command{Use: "bare"}
	assert.Equal(t, "json", resolveGateFormat(bare, true))
	assert.Equal(t, "", resolveGateFormat(bare, false))

	var buf bytes.Buffer
	bare.SetOut(&buf)
	assert.Error(t, printGateJSON(bare, make(chan int)))
}

func TestGateStage_ErrorAndEmptyPayloadPaths(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	t.Run("missing_payload_file", func(t *testing.T) {
		_, err := executeGate(t, proj.Root, "stage", "--type", "mut", "--target", "sys", "--payload", filepath.Join(proj.Root, "nope.json"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read payload file")
	})

	t.Run("empty_payload_file", func(t *testing.T) {
		emptyFile := filepath.Join(proj.Root, "empty.json")
		require.NoError(t, fileutil.WriteStandardFile(emptyFile, []byte{}))
		_, err := executeGate(t, proj.Root, "stage", "--type", "mut", "--target", "sys", "--payload", emptyFile)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "payload file cannot be empty")
	})

	t.Run("empty_list_text", func(t *testing.T) {
		out, err := executeGate(t, proj.Root, "list")
		require.NoError(t, err)
		assert.Contains(t, out, "No approval requests found")
	})
}

func TestGateReviewApproveRejectList_FormatsAndTruncation(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	largePayload := filepath.Join(proj.Root, "large.json")
	content := []byte(`{"blob":"` + strings.Repeat("A", 1200) + `"}`)
	require.NoError(t, fileutil.WriteStandardFile(largePayload, content))

	// Stage without --created-by (exercises default creator resolution)
	out, err := executeGate(t, proj.Root, "stage", "--type", "large_mut", "--target", "kernel", "--payload", largePayload, "--json")
	require.NoError(t, err, "stage failed: %s", out)
	var staged1 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out), &staged1))

	// Review >1000 byte payload -> exercises truncation preview
	revText, err := executeGate(t, proj.Root, "review", staged1.ID)
	require.NoError(t, err)
	assert.Contains(t, revText, "... [truncated")

	// Review JSON and YAML
	revJSON, err := executeGate(t, proj.Root, "review", staged1.ID, "--json")
	require.NoError(t, err)
	assert.Contains(t, revJSON, staged1.ID)

	revYAML, err := executeGate(t, proj.Root, "review", staged1.ID, "-f", "yaml")
	require.NoError(t, err)
	var parsedRev gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(revYAML), &parsedRev))
	assert.Equal(t, staged1.ID, parsedRev.ID)

	// Review nonexistent ID
	_, err = executeGate(t, proj.Root, "review", "APR-DOES-NOT-EXIST")
	require.Error(t, err)

	// List JSON, YAML, Markdown
	listJSON, err := executeGate(t, proj.Root, "list", "--json")
	require.NoError(t, err)
	assert.Contains(t, listJSON, staged1.ID)

	listYAML, err := executeGate(t, proj.Root, "list", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, listYAML, staged1.ID)

	listMD, err := executeGate(t, proj.Root, "list", "-f", "md")
	require.NoError(t, err)
	assert.Contains(t, listMD, staged1.ID)

	// Approve in JSON
	appJSON, err := executeGate(t, proj.Root, "approve", staged1.ID, "--reviewer", "lead-a", "--json")
	require.NoError(t, err)
	assert.Contains(t, appJSON, "approved")

	// Stage second item for YAML approve + review after approval
	out2, err := executeGate(t, proj.Root, "stage", "--type", "small_mut", "--target", "kernel", "--payload", largePayload, "--json")
	require.NoError(t, err)
	var staged2 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out2), &staged2))

	appYAML, err := executeGate(t, proj.Root, "approve", staged2.ID, "--reviewer", "lead-b", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, appYAML, "approved")

	// Stage third item for text reject + review showing Reviewer/ReviewedAt/Reason
	out3, err := executeGate(t, proj.Root, "stage", "--type", "rej_mut", "--target", "kernel", "--payload", largePayload, "--json")
	require.NoError(t, err)
	var staged3 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out3), &staged3))

	rejText, err := executeGate(t, proj.Root, "reject", staged3.ID, "--reviewer", "lead-c", "--reason", "policy mismatch")
	require.NoError(t, err)
	assert.Contains(t, rejText, "Approval request rejected")
	assert.Contains(t, rejText, "policy mismatch")

	revAfterRej, err := executeGate(t, proj.Root, "review", staged3.ID)
	require.NoError(t, err)
	assert.Contains(t, revAfterRej, "Reviewer:")
	assert.Contains(t, revAfterRej, "Reviewed At:")
	assert.Contains(t, revAfterRej, "Reason:")

	// Stage fourth item for YAML reject
	out4, err := executeGate(t, proj.Root, "stage", "--type", "rej_yaml", "--target", "kernel", "--payload", largePayload, "--json")
	require.NoError(t, err)
	var staged4 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out4), &staged4))

	rejYAML, err := executeGate(t, proj.Root, "reject", staged4.ID, "--reviewer", "lead-d", "--reason", "yaml reject", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, rejYAML, "rejected")

	// Empty reviewer / reason validation errors
	_, err = executeGate(t, proj.Root, "approve", staged1.ID, "--reviewer", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--reviewer is required")

	_, err = executeGate(t, proj.Root, "reject", staged1.ID, "--reviewer", "lead-e", "--reason", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--reason is required")
}
