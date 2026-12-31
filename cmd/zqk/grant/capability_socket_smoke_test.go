package grant

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// smokeAdapter is a vendor-neutral stand-in so the local broker socket can
// authorize a grant created by the operator CLI.
type smokeAdapter struct{}

func (smokeAdapter) Capability() string { return "docker.build" }

func (smokeAdapter) ValidateConstraints(broker.BrokerRequest, map[string]any) error { return nil }

func (smokeAdapter) Execute(context.Context, broker.BrokerRequest, guard.CapabilityGrant) (broker.AdapterOutput, error) {
	return broker.AdapterOutput{ExitCode: 0, Stdout: "smoke-ok"}, nil
}

func TestGrantCLI_HelpMentionsCapabilityVerbsAndSocket(t *testing.T) {
	out, err := runGrantCmd(t, "", "--help")
	require.NoError(t, err)
	for _, verb := range []string{"request", "approve", "revoke", "list"} {
		assert.Contains(t, out, verb)
	}
	assert.Contains(t, out, "Unix socket")

	sock := broker.ResolveBrokerSocketPath("/tmp/zqk-grant-help")
	assert.LessOrEqual(t, len(sock), paths.MaxUnixSocketPathBytes)
	assert.Equal(t, broker.BrokerSocketBasename, filepath.Base(sock))
}

func TestGrantCLI_SocketSmokeApproveExecuteRevoke(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), paths.DirPerm755))
	pub, pemPath, _, _ := setupEd25519KeyFiles(t)
	keyID := guard.Ed25519KeyID(pub)
	registerTrustedApproverKey(t, projectRoot, "smoke", pub)

	store, err := guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{keyID: pub})
	require.NoError(t, err)
	auditLog, err := broker.NewAuditLog(projectRoot)
	require.NoError(t, err)
	brk, err := broker.NewPrivilegedBroker(store, auditLog)
	require.NoError(t, err)
	require.NoError(t, brk.RegisterAdapter(smokeAdapter{}))

	srv, err := broker.NewSocketServer(brk, broker.SocketServerConfig{ProjectRoot: projectRoot})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	assert.LessOrEqual(t, len(srv.SocketPath()), paths.MaxUnixSocketPathBytes)
	assert.Equal(t, broker.BrokerSocketBasename, filepath.Base(srv.SocketPath()))

	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")
	out, err := runGrantCmd(t, projectRoot, "approve",
		"--capability", "docker.build",
		"--account", "ACC-DEV",
		"--lifetime", "standing",
		"--reason", "socket smoke",
		"--key", pemPath,
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Capability grant approved: CGR-")

	client := broker.NewSocketClient(srv.SocketPath())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := client.Execute(ctx, broker.BrokerRequest{
		RequestID:  "BREQ-SMOKE-ALLOW",
		Capability: "docker.build",
		Operation:  "build",
		Principal:  "ACC-DEV",
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 0, res.ExitCode)
	assert.Equal(t, "smoke-ok", res.Stdout)

	pemBytes, err := fileutil.ReadFile(pemPath)
	require.NoError(t, err)
	auditBytes, err := fileutil.ReadFile(auditLog.Path())
	require.NoError(t, err)
	assert.NotContains(t, string(auditBytes), string(pemBytes))

	listOut, err := runGrantCmd(t, projectRoot, "list", "--capability", "--status", "active", "--json")
	require.NoError(t, err)
	var items []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(listOut), &items))
	require.Len(t, items, 1)

	revokeOut, err := runGrantCmd(t, projectRoot, "revoke", items[0].ID, "--reason", "smoke done")
	require.NoError(t, err)
	assert.Contains(t, revokeOut, "Capability grant revoked: "+items[0].ID)

	_, err = client.Execute(ctx, broker.BrokerRequest{
		RequestID:  "BREQ-SMOKE-REVOKE",
		Capability: "docker.build",
		Operation:  "build",
		Principal:  "ACC-DEV",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")
}
