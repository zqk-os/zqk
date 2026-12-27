package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/gate"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func executeGate(t *testing.T, projectRoot string, args ...string) (string, error) {
	t.Helper()
	cmd := NewGateCmd()
	cmd.PersistentFlags().StringP("format", "f", "", "Output format")
	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	cmd.SetContext(ctx)
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cliCtx := &cli.Context{
		Context: &clictx.Context{
			ProjectRoot: projectRoot,
			Profile:     "debug",
		},
	}
	cli.SetContext(cmd, cliCtx)
	for _, sub := range cmd.Commands() {
		cli.SetContext(sub, cliCtx)
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestNewGateCmd_Structure(t *testing.T) {
	cmd := NewGateCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "gate", cmd.Use)

	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}

	assert.True(t, subcommands["stage"], "missing stage subcommand")
	assert.True(t, subcommands["review"], "missing review subcommand")
	assert.True(t, subcommands["approve"], "missing approve subcommand")
	assert.True(t, subcommands["reject"], "missing reject subcommand")
	assert.True(t, subcommands["list"], "missing list subcommand")
}

func setupTestApproverKey(t *testing.T, projectRoot, accountID string, roles []string) string {
	t.Helper()
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "approver.priv")
	_, pubHex, err := guard.GenerateExternalKeyPair(keyPath)
	require.NoError(t, err)
	require.NoError(t, guard.SaveApproversConfig(projectRoot, []guard.ApproverBinding{
		{
			AccountID: accountID,
			Roles:     roles,
			PublicKey: pubHex,
		},
	}))
	return keyPath
}

func TestGate_EndToEndLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	// Create a payload file using fileutil
	payloadFile := filepath.Join(proj.Root, "mutation_payload.json")
	payloadContent := []byte(`{"action": "grant_permission", "role": "admin"}`)
	err := fileutil.WriteStandardFile(payloadFile, payloadContent)
	require.NoError(t, err)

	// 1. Stage approval request
	out, err := executeGate(t, proj.Root, "stage", "--type", "security_grant", "--target", "iam-service", "--payload", payloadFile, "--created-by", "dev-alice")
	require.NoError(t, err, "stage failed: %s", out)
	assert.Contains(t, out, "Approval request staged successfully")
	assert.Contains(t, out, "APR-")

	// Extract approval ID from output
	var approvalID string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "ID:") {
			parts := strings.Split(line, ":")
			if len(parts) >= 2 {
				approvalID = strings.TrimSpace(parts[1])
				break
			}
		}
	}
	require.NotEmpty(t, approvalID, "approval ID should be found in output: %s", out)

	// 2. Immediately list staged approval request (must include draft-plane staged APR-* before approve, GH-1250)
	stagedListOut, err := executeGate(t, proj.Root, "list")
	require.NoError(t, err, "list immediately after stage failed: %s", stagedListOut)
	assert.Contains(t, stagedListOut, approvalID)
	assert.Contains(t, stagedListOut, "staged")

	stagedFilteredOut, err := executeGate(t, proj.Root, "list", "--status", "staged")
	require.NoError(t, err, "list --status staged failed: %s", stagedFilteredOut)
	assert.Contains(t, stagedFilteredOut, approvalID)

	approvedEmptyOut, err := executeGate(t, proj.Root, "list", "--status", "approved")
	require.NoError(t, err, "list --status approved failed: %s", approvedEmptyOut)
	assert.NotContains(t, approvedEmptyOut, approvalID)

	// 3. Review staged approval request
	reviewOut, err := executeGate(t, proj.Root, "review", approvalID)
	require.NoError(t, err, "review failed: %s", reviewOut)
	assert.Contains(t, reviewOut, approvalID)
	assert.Contains(t, reviewOut, "security_grant")
	assert.Contains(t, reviewOut, "iam-service")
	assert.Contains(t, reviewOut, "grant_permission")

	// Verify gate verification fails while staged
	verified, err := gate.VerifyApproval(context.Background(), proj.FileStorage, approvalID, payloadContent)
	assert.Error(t, err)
	assert.False(t, verified)

	// 3. Approve request with authenticated external approver key
	approverKey := setupTestApproverKey(t, proj.Root, "ACC-SECURITY-LEAD", []string{"approver"})
	approveOut, err := executeGate(t, proj.Root, "approve", approvalID, "--key", approverKey)
	require.NoError(t, err, "approve failed: %s", approveOut)
	assert.Contains(t, approveOut, "Approval successfully granted")
	assert.Contains(t, approveOut, "ACC-SECURITY-LEAD")

	// 4. Verify gate verification passes now that it is approved
	verified, err = gate.VerifyApproval(context.Background(), proj.FileStorage, approvalID, payloadContent)
	require.NoError(t, err)
	assert.True(t, verified)

	// 5. Verify gate verification fails if payload is tampered
	verified, err = gate.VerifyApproval(context.Background(), proj.FileStorage, approvalID, []byte(`{"action": "malicious"}`))
	assert.Error(t, err)
	assert.False(t, verified)

	// 6. Test list command
	listOut, err := executeGate(t, proj.Root, "list")
	require.NoError(t, err, "list failed: %s", listOut)
	assert.Contains(t, listOut, approvalID)
}

func TestGate_RejectLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	payloadFile := filepath.Join(proj.Root, "bad_payload.json")
	payloadContent := []byte(`{"delete_all": true}`)
	err := fileutil.WriteStandardFile(payloadFile, payloadContent)
	require.NoError(t, err)

	// Stage
	out, err := executeGate(t, proj.Root, "stage", "--type", "drop_db", "--target", "db-cluster", "--payload", payloadFile, "--json")
	require.NoError(t, err, "stage failed: %s", out)
	assert.Contains(t, out, "APR-")

	var staged gate.ApprovalRequest
	err = json.Unmarshal([]byte(out), &staged)
	require.NoError(t, err)

	// Reject
	rejectOut, err := executeGate(t, proj.Root, "reject", staged.ID, "--reviewer", "operator-bob", "--reason", "Destructive operations prohibited", "--json")
	require.NoError(t, err, "reject failed: %s", rejectOut)
	assert.Contains(t, rejectOut, "rejected")

	// Review should show rejected status and reason
	reviewOut, err := executeGate(t, proj.Root, "review", staged.ID)
	require.NoError(t, err)
	assert.Contains(t, reviewOut, "rejected")
	assert.Contains(t, reviewOut, "Destructive operations prohibited")

	// Approve must fail on already rejected request
	approverKey := setupTestApproverKey(t, proj.Root, "ACC-CHARLIE", []string{"approver"})
	approveOut, err := executeGate(t, proj.Root, "approve", staged.ID, "--key", approverKey)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot approve rejected request")
	_ = approveOut
}

func TestGateCommands_YAMLFormatParity(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	payloadFile := filepath.Join(proj.Root, "yaml-payload.json")
	require.NoError(t, fileutil.WriteStandardFile(payloadFile, []byte(`{"action":"yaml-test"}`)))

	// Stage two requests: one to approve, one to reject
	stageApproveOut, err := executeGate(t, proj.Root, "stage", "--type", "mutation", "--target", "policy-a", "--payload", payloadFile, "--json")
	require.NoError(t, err, "stage approve target failed: %s", stageApproveOut)
	var reqA gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(stageApproveOut), &reqA))

	stageRejectOut, err := executeGate(t, proj.Root, "stage", "--type", "mutation", "--target", "policy-b", "--payload", payloadFile, "--json")
	require.NoError(t, err, "stage reject target failed: %s", stageRejectOut)
	var reqB gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(stageRejectOut), &reqB))

	// 1. list -f yaml
	listYAML, err := executeGate(t, proj.Root, "list", "-f", "yaml")
	require.NoError(t, err, "list -f yaml failed: %s", listYAML)
	var listed []gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(listYAML), &listed), "invalid YAML from gate list: %s", listYAML)
	require.GreaterOrEqual(t, len(listed), 2)

	// 2. review -f yaml
	reviewYAML, err := executeGate(t, proj.Root, "review", reqA.ID, "-f", "yaml")
	require.NoError(t, err, "review -f yaml failed: %s", reviewYAML)
	var reviewed gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(reviewYAML), &reviewed), "invalid YAML from gate review: %s", reviewYAML)
	assert.Equal(t, reqA.ID, reviewed.ID)
	assert.Equal(t, gate.StatusStaged, reviewed.Status)

	// 3. approve -f yaml
	approverKey := setupTestApproverKey(t, proj.Root, "ACC-ALICE", []string{"approver"})
	approveYAML, err := executeGate(t, proj.Root, "approve", reqA.ID, "--key", approverKey, "-f", "yaml")
	require.NoError(t, err, "approve -f yaml failed: %s", approveYAML)
	var approved gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(approveYAML), &approved), "invalid YAML from gate approve: %s", approveYAML)
	assert.Equal(t, reqA.ID, approved.ID)
	assert.Equal(t, gate.StatusApproved, approved.Status)
	assert.Equal(t, "ACC-ALICE", approved.Reviewer)

	// 4. reject -f yml (alias)
	rejectYAML, err := executeGate(t, proj.Root, "reject", reqB.ID, "--reviewer", "operator-bob", "--reason", "Audit hold", "-f", "yml")
	require.NoError(t, err, "reject -f yml failed: %s", rejectYAML)
	var rejected gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(rejectYAML), &rejected), "invalid YAML from gate reject: %s", rejectYAML)
	assert.Equal(t, reqB.ID, rejected.ID)
	assert.Equal(t, gate.StatusRejected, rejected.Status)
	assert.Equal(t, "Audit hold", rejected.Reason)

	// 5. stage -f yaml and -f json
	payloadPath := filepath.Join(proj.Root, "stage_yaml_payload.json")
	require.NoError(t, fileutil.WriteFile(payloadPath, []byte(`{"op":"verify_yaml"}`), 0o600))

	stageYAML, err := executeGate(t, proj.Root, "stage", "--type", "mutation", "--target", "yaml-target", "--payload", payloadPath, "-f", "yaml")
	require.NoError(t, err, "stage -f yaml failed: %s", stageYAML)
	var stagedYAML gate.ApprovalRequest
	require.NoError(t, yaml.Unmarshal([]byte(stageYAML), &stagedYAML), "invalid YAML from gate stage: %s", stageYAML)
	assert.Equal(t, "mutation", stagedYAML.Type)
	assert.Equal(t, "yaml-target", stagedYAML.Target)
	assert.Equal(t, gate.StatusStaged, stagedYAML.Status)
	assert.NotEmpty(t, stagedYAML.PayloadHash)

	stageJSON, err := executeGate(t, proj.Root, "stage", "--type", "mutation", "--target", "json-target", "--payload", payloadPath, "-f", "json")
	require.NoError(t, err, "stage -f json failed: %s", stageJSON)
	var stagedJSON gate.ApprovalRequest
	require.NoError(t, json.Unmarshal([]byte(stageJSON), &stagedJSON), "invalid JSON from gate stage: %s", stageJSON)
	assert.Equal(t, "json-target", stagedJSON.Target)
	assert.Equal(t, gate.StatusStaged, stagedJSON.Status)
}

func TestFormatApprovalsTable_PinsLayout(t *testing.T) {
	list := []*gate.ApprovalRequest{
		{ID: "APR-0001", Type: "merge", Target: "pr-12", Status: "staged", CreatedAt: "2026-12-27T10:00:00Z"},
		{ID: "APR-1798352992935376000-overflow", Type: "promote-object", Target: "BLI-1798352992935376000", Status: "approved", CreatedAt: ""},
		{ID: "APR-0003"},
	}

	want := strings.Join([]string{
		"ID                        TYPE          TARGET            STATUS      CREATED_AT          \n",
		"APR-0001                  merge         pr-12             staged      2026-12-27T10:00:00Z\n",
		"APR-1798352992935376000-overflow  promote-object  BLI-1798352992935376000  approved                        \n",
		"APR-0003                                                                                  \n",
	}, "")
	assert.Equal(t, want, formatApprovalsTable(list))
}
