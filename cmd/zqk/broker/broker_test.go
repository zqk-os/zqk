package broker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runBrokerCmd(t *testing.T, projectRoot string, args ...string) (string, error) {
	t.Helper()
	root := NewBrokerCmd()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	if projectRoot != "" {
		cli.SetContext(root, cli.ContextForProjectRoot(projectRoot))
	}
	root.SetArgs(args)
	err := root.Execute()
	return stdout.String(), err
}

func setupHealthyBrokerProject(t *testing.T) (projectRoot string, srv *pkgbroker.SocketServer, auditLog *pkgbroker.AuditLog, store *guard.CapabilityGrantStore) {
	t.Helper()
	projectRoot = t.TempDir()

	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := guard.Ed25519KeyID(pub)
	signer, err := guard.NewCapabilityGrantSigner(keyID, "ops-approver", priv)
	require.NoError(t, err)

	store, err = guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{keyID: pub})
	require.NoError(t, err)

	_, err = store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "agent-seat-1",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "ci builds",
	}, signer)
	require.NoError(t, err)

	auditLog, err = pkgbroker.NewAuditLog(projectRoot)
	require.NoError(t, err)
	_, err = auditLog.Record(pkgbroker.AuditEntry{
		RequestID:  "BREQ-test-001",
		Principal:  "agent-seat-1",
		Capability: "container.build",
		Operation:  "build",
		Decision:   pkgbroker.DecisionAllowed,
	})
	require.NoError(t, err)

	pb, err := pkgbroker.NewPrivilegedBroker(store, auditLog)
	require.NoError(t, err)

	srv, err = pkgbroker.NewSocketServer(pb, pkgbroker.SocketServerConfig{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(ctx)
	})
	return projectRoot, srv, auditLog, store
}

func TestNewBrokerCmd_Subcommands(t *testing.T) {
	cmd := NewBrokerCmd()
	require.NotNil(t, cmd)
	names := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["doctor"])
}

func TestBrokerDoctor_HealthySocketAndValidAuditChain(t *testing.T) {
	projectRoot, srv, _, _ := setupHealthyBrokerProject(t)

	// Human output check.
	humanOut, err := runBrokerCmd(t, projectRoot, "doctor")
	require.NoError(t, err)
	assert.Contains(t, humanOut, "Broker Doctor: HEALTHY")
	assert.Contains(t, humanOut, srv.SocketPath())
	assert.Contains(t, humanOut, "1 active capability grant(s)")
	assert.Contains(t, humanOut, "hash chain verified")

	// JSON output parity check.
	jsonOut, err := runBrokerCmd(t, projectRoot, "doctor", "--json")
	require.NoError(t, err)
	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, statusHealthy, report.Status)
	assert.Equal(t, srv.SocketPath(), report.Socket.Path)
	assert.True(t, report.Socket.Exists)
	assert.True(t, report.Socket.IsSocket)
	assert.Equal(t, "0600", report.Socket.Mode)
	assert.True(t, report.Socket.PermissionsOK)
	assert.True(t, report.Socket.OwnerMatches)
	assert.Equal(t, reachabilityHealthy, report.Socket.Reachability)
	assert.Equal(t, 1, report.CapabilityGrants.ActiveCount)
	assert.Equal(t, 1, report.CapabilityGrants.TotalCount)
	assert.True(t, report.AuditChain.IntegrityOK)
	assert.Empty(t, report.Failures)
	assert.Empty(t, report.Warnings)
	assert.False(t, strings.Contains(jsonOut, "PRIVATE KEY"))
}

func TestBrokerDoctor_InsecureSocketPermissionsFailClosed(t *testing.T) {
	projectRoot, srv, _, _ := setupHealthyBrokerProject(t)

	// Weaken socket permissions to 0644 (group/world readable -> must fail closed).
	require.NoError(t, fileutil.Chmod(srv.SocketPath(), 0o644))

	jsonOut, err := runBrokerCmd(t, projectRoot, "doctor", "--json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "insecure socket permissions")

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, statusUnhealthy, report.Status)
	assert.Equal(t, "0644", report.Socket.Mode)
	assert.False(t, report.Socket.PermissionsOK)
	assert.Equal(t, reachabilityInsecure, report.Socket.Reachability)
	assert.Equal(t, checkFail, report.Socket.Status)
	assert.NotEmpty(t, report.Failures)
}

func TestBrokerDoctor_TamperedAuditChainFailsClosed(t *testing.T) {
	projectRoot, _, auditLog, _ := setupHealthyBrokerProject(t)

	raw, err := fileutil.ReadFile(auditLog.Path())
	require.NoError(t, err)
	tampered := strings.Replace(string(raw), `"decision":"allowed"`, `"decision":"tampered"`, 1)
	require.NotEqual(t, string(raw), tampered)
	require.NoError(t, fileutil.WriteFile(auditLog.Path(), []byte(tampered), 0o600))

	jsonOut, err := runBrokerCmd(t, projectRoot, "doctor", "--json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "audit chain verification failed")

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, statusUnhealthy, report.Status)
	assert.False(t, report.AuditChain.IntegrityOK)
	assert.Equal(t, checkFail, report.AuditChain.Status)
	assert.NotEmpty(t, report.Failures)
}

func TestBrokerDoctor_MissingSocketDegradedNotListening(t *testing.T) {
	projectRoot := t.TempDir()

	jsonOut, err := runBrokerCmd(t, projectRoot, "doctor", "--json")
	require.NoError(t, err)

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, statusDegraded, report.Status)
	assert.False(t, report.Socket.Exists)
	assert.Equal(t, reachabilityNotListening, report.Socket.Reachability)
	assert.Equal(t, checkWarn, report.Socket.Status)
	assert.True(t, report.AuditChain.IntegrityOK)
	assert.Equal(t, 0, report.CapabilityGrants.ActiveCount)
	assert.NotEmpty(t, report.Warnings)
	assert.Empty(t, report.Failures)
}
