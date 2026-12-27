package grant

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupGrantTestProject(t *testing.T) (projectRoot, approverKey, protectedRel string) {
	t.Helper()
	projectRoot = t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), 0o755))

	protectedRel = ".cursor/hooks.json"
	absProtected := filepath.Join(projectRoot, filepath.FromSlash(protectedRel))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(absProtected), 0o755))
	require.NoError(t, fileutil.WriteFile(absProtected, []byte(`{"version":1}`), 0o644))

	keyDir := t.TempDir()
	approverKey = filepath.Join(keyDir, "approver.priv")
	_, pubHex, err := guard.GenerateExternalKeyPair(approverKey)
	require.NoError(t, err)
	require.NoError(t, guard.SaveApproversConfig(projectRoot, []guard.ApproverBinding{
		{
			AccountID: "ACC-APPROVER",
			Roles:     []string{"approver"},
			PublicKey: pubHex,
		},
	}))
	return projectRoot, approverKey, protectedRel
}

func runGrantCmd(t *testing.T, projectRoot string, args ...string) (string, error) {
	t.Helper()
	root := NewGrantCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	if projectRoot != "" {
		cli.SetContext(root, cli.ContextForProjectRoot(projectRoot))
	}
	root.SetArgs(args)
	err := root.Execute()
	return buf.String(), err
}

func TestNewGrantCmd_Subcommands(t *testing.T) {
	cmd := NewGrantCmd()
	require.NotNil(t, cmd)
	names := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["issue"])
	assert.True(t, names["list"])
	assert.True(t, names["revoke"])
}

func TestResolveProjectRoot(t *testing.T) {
	t.Run("from CLI context", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		cli.SetContext(cmd, cli.ContextForProjectRoot("  /tmp/example-root  "))
		got, err := resolveProjectRoot(cmd)
		require.NoError(t, err)
		assert.Equal(t, "/tmp/example-root", got)
	})

	t.Run("fallback to empty returns error outside project", func(t *testing.T) {
		emptyDir := t.TempDir()
		t.Chdir(emptyDir)
		t.Setenv("HOME", emptyDir)
		t.Setenv("XDG_CONFIG_HOME", emptyDir)
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		cmd := &cobra.Command{Use: "test"}
		cli.SetContext(cmd, cli.ContextForProjectRoot(""))
		_, err := resolveProjectRoot(cmd)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")
	})

	t.Run("fallback resolves project from cwd", func(t *testing.T) {
		projDir := t.TempDir()
		homeDir := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(projDir, ".zqk"), 0o755))
		t.Chdir(projDir)
		t.Setenv("HOME", homeDir)
		t.Setenv("XDG_CONFIG_HOME", homeDir)
		t.Setenv(zqkenv.ProjectRoot().Name(), "")
		cmd := &cobra.Command{Use: "test"}
		cli.SetContext(cmd, cli.ContextForProjectRoot(""))
		got, err := resolveProjectRoot(cmd)
		require.NoError(t, err)
		assert.NotEmpty(t, got)
	})
}

func TestGrantCLI_IssueListRevokeLifecycle(t *testing.T) {
	projectRoot, approverKey, protectedRel := setupGrantTestProject(t)

	// 1. Empty list before any grants are issued.
	out, err := runGrantCmd(t, projectRoot, "list")
	require.NoError(t, err)
	assert.Contains(t, out, "No write grants found.")

	// 2. Invalid --expires-in values fail cleanly before processor init.
	for _, bad := range []string{"not-a-duration", "-10m", "0s"} {
		_, err = runGrantCmd(t, projectRoot, "issue",
			"--paths", protectedRel,
			"--to-account", "ACC-DEV",
			"--to-session", "ZQK-001",
			"--expires-in", bad,
			"--reason", "test",
			"--key", approverKey,
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid --expires-in duration")
	}

	// 3. Unregistered approver key (different project root) fails cleanly.
	otherRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(otherRoot, ".zqk", "process"), 0o755))
	_, err = runGrantCmd(t, otherRoot, "issue",
		"--paths", protectedRel,
		"--to-account", "ACC-DEV",
		"--to-session", "ZQK-001",
		"--one-time",
		"--reason", "test",
		"--key", approverKey,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unregistered approver key")

	// 4. Issue grant with text output, expiry, and requires.
	out, err = runGrantCmd(t, projectRoot, "issue",
		"--paths", protectedRel,
		"--to-account", "ACC-DEV",
		"--to-session", "ZQK-001",
		"--expires-in", "15m",
		"--requires", "make test",
		"--reason", "Update hook config",
		"--key", approverKey,
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Write grant issued:")
	assert.Contains(t, out, "Account:    ACC-DEV")
	assert.Contains(t, out, "Session:    ZQK-001")
	assert.Contains(t, out, "Expires At:")
	assert.Contains(t, out, "Requires:   make test")
	assert.Contains(t, out, "Issued By:  ACC-APPROVER")

	// 5. Issue a second one-time grant with --json output.
	out, err = runGrantCmd(t, projectRoot, "issue",
		"--paths", protectedRel,
		"--to-account", "ACC-DEV",
		"--to-session", "ZQK-002",
		"--one-time",
		"--reason", "One-time edit",
		"--key", approverKey,
		"--json",
	)
	require.NoError(t, err)
	var issued guard.WriteGrant
	require.NoError(t, json.Unmarshal([]byte(out), &issued))
	assert.Equal(t, "ACC-DEV", issued.AccountID)
	assert.Equal(t, "ZQK-002", issued.SessionID)
	assert.True(t, issued.OneTime)

	// 6. Issue error from guard.IssueGrant (missing --reason).
	_, err = runGrantCmd(t, projectRoot, "issue",
		"--paths", protectedRel,
		"--to-account", "ACC-DEV",
		"--to-session", "ZQK-003",
		"--one-time",
		"--key", approverKey,
	)
	require.Error(t, err)

	// 7. List grants (text, status filter, and JSON).
	out, err = runGrantCmd(t, projectRoot, "list")
	require.NoError(t, err)
	assert.Contains(t, out, issued.ID)
	assert.Contains(t, out, "[active]")

	out, err = runGrantCmd(t, projectRoot, "list", "--status", "revoked")
	require.NoError(t, err)
	assert.Contains(t, out, "No write grants found.")

	out, err = runGrantCmd(t, projectRoot, "list", "--status", "active", "--json")
	require.NoError(t, err)
	var listed []*guard.WriteGrant
	require.NoError(t, json.Unmarshal([]byte(out), &listed))
	assert.Len(t, listed, 2)

	// 8. Revoke grant (text output with default SystemAccountID, then JSON output with explicit actor).
	t.Setenv(zqkenv.AccountID().Name(), "")
	out, err = runGrantCmd(t, projectRoot, "revoke", issued.ID, "--reason", "no longer needed")
	require.NoError(t, err)
	assert.Contains(t, out, "Write grant revoked: "+issued.ID)
	assert.Contains(t, out, "status=revoked")

	// Revoke the first grant with --json and explicit actor.
	var firstID string
	for _, g := range listed {
		if g.ID != issued.ID {
			firstID = g.ID
			break
		}
	}
	require.NotEmpty(t, firstID)
	t.Setenv(zqkenv.AccountID().Name(), "ACC-SECOPS")
	out, err = runGrantCmd(t, projectRoot, "revoke", firstID, "--reason", "audit", "--json")
	require.NoError(t, err)
	var revoked guard.WriteGrant
	require.NoError(t, json.Unmarshal([]byte(out), &revoked))
	assert.Equal(t, firstID, revoked.ID)
	assert.Equal(t, guard.GrantStatusRevoked, revoked.Status)
	assert.Equal(t, "ACC-SECOPS", revoked.RevokedBy)

	// 9. Revoking a non-existent grant returns an error.
	_, err = runGrantCmd(t, projectRoot, "revoke", "GRT-DOES-NOT-EXIST")
	require.Error(t, err)
}

func TestGrantCLI_ListAndRevokeWithoutProjectRoot(t *testing.T) {
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	t.Setenv("HOME", emptyDir)
	t.Setenv("XDG_CONFIG_HOME", emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	runEmptyCtx := func(args ...string) error {
		root := NewGrantCmd()
		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetErr(&buf)
		cli.SetContext(root, cli.ContextForProjectRoot(""))
		root.SetArgs(args)
		return root.Execute()
	}

	err := runEmptyCtx("list")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	err = runEmptyCtx("revoke", "GRT-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func TestGrantCLI_ListReadError(t *testing.T) {
	root := t.TempDir()
	// Make grants dir a regular file so guard.ListGrants returns a read error.
	grantsPath := guard.GrantsDir(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(grantsPath), 0o755))
	require.NoError(t, fileutil.WriteFile(grantsPath, []byte("not-a-dir"), 0o644))

	_, err := runGrantCmd(t, root, "list")
	require.Error(t, err)
}

func TestPrintJSON_MarshalError(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	err := cli.PrintJSON(cmd, make(chan int))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal json")
}
