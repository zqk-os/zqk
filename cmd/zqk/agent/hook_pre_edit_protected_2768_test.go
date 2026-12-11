package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPreEditHook_ProtectedPaths_FailClosedAndWriteGrants2768(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, paths.ProcessSubdir)))

	hookRel := ".cursor/hooks.json"
	hookAbs := filepath.Join(root, filepath.FromSlash(hookRel))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(hookAbs)))
	require.NoError(t, fileutil.WriteStandardFile(hookAbs, []byte(`{"hooks":[]}`)))

	t.Setenv(zqkenv.AccountID().Name(), "ACC-AGENT-01")

	// 1. No grant: Edit to .cursor/hooks.json is denied with path, account, session, and remediation.
	editPayload, err := json.Marshal(claudeCodeHookInput{
		SessionID:     "ZQK-SESS-1",
		HookEventName: "PreToolUse",
		ToolName:      "Edit",
		ToolInput:     map[string]any{"file_path": hookRel},
		Cwd:           root,
	})
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(editPayload), &out))
	var denyResp claudeCodePreEditDenyOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &denyResp))
	assert.Equal(t, "deny", denyResp.HookSpecificOutput.PermissionDecision)
	assert.Contains(t, denyResp.HookSpecificOutput.PermissionDecisionReason, hookRel)
	assert.Contains(t, denyResp.HookSpecificOutput.PermissionDecisionReason, "ACC-AGENT-01")
	assert.Contains(t, denyResp.HookSpecificOutput.PermissionDecisionReason, "ZQK-SESS-1")
	assert.Contains(t, denyResp.HookSpecificOutput.PermissionDecisionReason, "zqk grant issue")

	// 2. Shell tool mutating protected path is denied; read-only shell tool is allowed silently.
	bashMutate, err := json.Marshal(claudeCodeHookInput{
		SessionID:     "ZQK-SESS-1",
		HookEventName: "PreToolUse",
		ToolName:      "Bash",
		ToolInput:     map[string]any{"command": "echo '{}' > .cursor/hooks.json"},
		Cwd:           root,
	})
	require.NoError(t, err)
	out.Reset()
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(bashMutate), &out))
	require.NoError(t, json.Unmarshal(out.Bytes(), &denyResp))
	assert.Equal(t, "deny", denyResp.HookSpecificOutput.PermissionDecision)

	bashReadOnly, err := json.Marshal(claudeCodeHookInput{
		SessionID:     "ZQK-SESS-1",
		HookEventName: "PreToolUse",
		ToolName:      "Bash",
		ToolInput:     map[string]any{"command": "cat .cursor/hooks.json"},
		Cwd:           root,
	})
	require.NoError(t, err)
	out.Reset()
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(bashReadOnly), &out))
	assert.Empty(t, out.String(), "read-only shell command must pass through silently")

	// 3. Issue a one-time signed write grant with external approver key.
	extKeyDir := t.TempDir()
	approverKey := filepath.Join(extKeyDir, "approver.priv")
	_, pubHex, err := guard.GenerateExternalKeyPair(approverKey)
	require.NoError(t, err)
	require.NoError(t, guard.SaveApproversConfig(root, []guard.ApproverBinding{
		{AccountID: "ACC-APPROVER", Roles: []string{"approver"}, PublicKey: pubHex},
	}))

	_, err = guard.IssueGrant(context.Background(), nil, root, guard.IssueGrantRequest{
		Paths:     []string{hookRel},
		AccountID: "ACC-AGENT-01",
		SessionID: "ZQK-SESS-1",
		OneTime:   true,
		Reason:    "Allow single hook update",
		KeyPath:   approverKey,
	})
	require.NoError(t, err)

	// 4. First Edit succeeds silently (allowed), spending the one-time grant.
	out.Reset()
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(editPayload), &out))
	assert.Empty(t, out.String(), "first edit with valid one-time grant must be allowed")

	// 5. Second Edit is denied because one-time grant is now spent.
	out.Reset()
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(editPayload), &out))
	require.NoError(t, json.Unmarshal(out.Bytes(), &denyResp))
	assert.Equal(t, "deny", denyResp.HookSpecificOutput.PermissionDecision)
	assert.Contains(t, denyResp.HookSpecificOutput.PermissionDecisionReason, "already spent")

	// 6. Fail-closed when protected_paths.yaml is corrupted.
	cfgPath := guard.ProtectedPathsConfigPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(":::corrupt:::[")))
	normalEdit, err := json.Marshal(claudeCodeHookInput{
		SessionID:     "ZQK-SESS-1",
		HookEventName: "PreToolUse",
		ToolName:      "Edit",
		ToolInput:     map[string]any{"file_path": "pkg/normal.go"},
		Cwd:           root,
	})
	require.NoError(t, err)
	out.Reset()
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", bytes.NewReader(normalEdit), &out))
	require.NoError(t, json.Unmarshal(out.Bytes(), &denyResp))
	assert.Equal(t, "deny", denyResp.HookSpecificOutput.PermissionDecision)
	assert.Contains(t, denyResp.HookSpecificOutput.PermissionDecisionReason, "fail-closed")
}
