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
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestGate_StageValidationErrors(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	emptyFile := filepath.Join(proj.Root, "empty.json")
	require.NoError(t, fileutil.WriteStandardFile(emptyFile, nil))

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "empty type",
			args:    []string{"stage", "--type", "", "--target", "sys", "--payload", emptyFile},
			wantErr: "--type is required",
		},
		{
			name:    "empty target",
			args:    []string{"stage", "--type", "mut", "--target", "", "--payload", emptyFile},
			wantErr: "--target is required",
		},
		{
			name:    "empty payload path",
			args:    []string{"stage", "--type", "mut", "--target", "sys", "--payload", ""},
			wantErr: "--payload file path is required",
		},
		{
			name:    "missing payload file",
			args:    []string{"stage", "--type", "mut", "--target", "sys", "--payload", filepath.Join(proj.Root, "does-not-exist.json")},
			wantErr: "failed to read payload file",
		},
		{
			name:    "empty payload file",
			args:    []string{"stage", "--type", "mut", "--target", "sys", "--payload", emptyFile},
			wantErr: "payload file cannot be empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executeGate(t, proj.Root, tc.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestGate_ReviewApproveRejectList_FormatsAndEdgeBranches(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	// Empty list text output.
	emptyOut, err := executeGate(t, proj.Root, "list")
	require.NoError(t, err)
	assert.Contains(t, emptyOut, "No approval requests found.")

	// Stage a request with a >1000-byte payload to exercise preview truncation and default created-by fallback.
	largePayload := []byte(strings.Repeat("x", 1105))
	largeFile := filepath.Join(proj.Root, "large_payload.txt")
	require.NoError(t, fileutil.WriteStandardFile(largeFile, largePayload))

	stageOut, err := executeGate(t, proj.Root, "stage", "--type", "bulk_patch", "--target", "kernel", "--payload", largeFile, "--json")
	require.NoError(t, err, "stage large payload failed: %s", stageOut)
	var staged gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(stageOut), &staged))
	require.NotEmpty(t, staged.ID)

	// List in JSON, YAML, and Markdown formats.
	listJSON, err := executeGate(t, proj.Root, "list", "--json")
	require.NoError(t, err)
	var listItems []gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(listJSON), &listItems))
	assert.NotEmpty(t, listItems)

	listYAML, err := executeGate(t, proj.Root, "list", "--format", "yaml")
	require.NoError(t, err)
	var listYAMLItems []gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(listYAML), &listYAMLItems))
	assert.NotEmpty(t, listYAMLItems)

	listMD, err := executeGate(t, proj.Root, "list", "--format", "markdown")
	require.NoError(t, err)
	assert.Contains(t, listMD, staged.ID)

	// Review in JSON, YAML, and truncated text formats.
	revJSON, err := executeGate(t, proj.Root, "review", staged.ID, "--json")
	require.NoError(t, err)
	var revObj gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(revJSON), &revObj))
	assert.Equal(t, staged.ID, revObj.ID)

	revYAML, err := executeGate(t, proj.Root, "review", staged.ID, "--format", "yaml")
	require.NoError(t, err)
	var revYAMLObj gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(revYAML), &revYAMLObj))
	assert.Equal(t, staged.ID, revYAMLObj.ID)

	revText, err := executeGate(t, proj.Root, "review", staged.ID)
	require.NoError(t, err)
	assert.Contains(t, revText, "... [truncated, total length 1105 bytes]")

	// Reject in plain text and then review the rejected item to exercise Reviewer/ReviewedAt/Reason lines.
	rejText, err := executeGate(t, proj.Root, "reject", staged.ID, "--reviewer", "sec-alice", "--reason", "Payload exceeds limit")
	require.NoError(t, err)
	assert.Contains(t, rejText, "Approval request rejected and recorded to audit ledger.")
	assert.Contains(t, rejText, "Payload exceeds limit")

	revRejected, err := executeGate(t, proj.Root, "review", staged.ID)
	require.NoError(t, err)
	assert.Contains(t, revRejected, "Reviewer:")
	assert.Contains(t, revRejected, "sec-alice")
	assert.Contains(t, revRejected, "Reviewed At:")
	assert.Contains(t, revRejected, "Reason:")
	assert.Contains(t, revRejected, "Payload exceeds limit")

	// Stage a second request to exercise approve --json and a third for approve --format yaml.
	smallFile := filepath.Join(proj.Root, "small.json")
	require.NoError(t, fileutil.WriteStandardFile(smallFile, []byte(`{"ok":true}`)))

	out2, err := executeGate(t, proj.Root, "stage", "--type", "cfg", "--target", "svc-a", "--payload", smallFile, "--json")
	require.NoError(t, err)
	var req2 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out2), &req2))

	approverKey := setupTestApproverKey(t, proj.Root, "ACC-LEAD-1", []string{"approver"})
	appJSON, err := executeGate(t, proj.Root, "approve", req2.ID, "--key", approverKey, "--json")
	require.NoError(t, err)
	var appObj gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(appJSON), &appObj))
	assert.Equal(t, gate.StatusApproved, appObj.Status)

	out3, err := executeGate(t, proj.Root, "stage", "--type", "cfg", "--target", "svc-b", "--payload", smallFile, "--json")
	require.NoError(t, err)
	var req3 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out3), &req3))

	appYAML, err := executeGate(t, proj.Root, "approve", req3.ID, "--key", approverKey, "--format", "yaml")
	require.NoError(t, err)
	var appYAMLObj gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(appYAML), &appYAMLObj))
	assert.Equal(t, gate.StatusApproved, appYAMLObj.Status)

	// Stage a fourth request to exercise reject --format yaml.
	out4, err := executeGate(t, proj.Root, "stage", "--type", "cfg", "--target", "svc-c", "--payload", smallFile, "--json")
	require.NoError(t, err)
	var req4 gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(out4), &req4))

	rejYAML, err := executeGate(t, proj.Root, "reject", req4.ID, "--reviewer", "lead-3", "--reason", "no-go", "--format", "yaml")
	require.NoError(t, err)
	var rejYAMLObj gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(rejYAML), &rejYAMLObj))
	assert.Equal(t, gate.StatusRejected, rejYAMLObj.Status)
}

func TestGate_CommandValidationAndHelperErrors(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	// Missing key / unknown reviewer flag / non-approver role / missing approval ID errors.
	_, err := executeGate(t, proj.Root, "approve", "APR-DOES-NOT-EXIST")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "external approver key")

	_, err = executeGate(t, proj.Root, "approve", "APR-DOES-NOT-EXIST", "--reviewer", "alice")
	require.Error(t, err)

	_, err = executeGate(t, proj.Root, "reject", "APR-DOES-NOT-EXIST", "--reviewer", "alice", "--reason", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--reason is required")

	_, err = executeGate(t, proj.Root, "reject", "APR-DOES-NOT-EXIST", "--reviewer", "", "--reason", "bad")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--reviewer is required")

	_, err = executeGate(t, proj.Root, "reject", "APR-DOES-NOT-EXIST", "--reviewer", "alice", "--reason", "bad")
	require.Error(t, err)

	_, err = executeGate(t, proj.Root, "review", "APR-DOES-NOT-EXIST")
	require.Error(t, err)

	// Helper error branches: resolveGateFormat without format flag, printGateJSON marshal failure.
	bareCmd := &cobra.Command{Use: "bare"}
	var out bytes.Buffer
	bareCmd.SetOut(&out)
	assert.Equal(t, "", resolveGateFormat(bareCmd, false))
	assert.Equal(t, "json", resolveGateFormat(bareCmd, true))

	err = printGateJSON(bareCmd, make(chan int))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to format json")
}
