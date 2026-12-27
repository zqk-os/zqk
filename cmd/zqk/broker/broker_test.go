package broker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net"
	"path/filepath"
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

type brokerTestEnv struct {
	projectRoot string
	srv         *pkgbroker.SocketServer
	auditLog    *pkgbroker.AuditLog
	store       *guard.CapabilityGrantStore
}

func runDoctorJSON(t *testing.T, projectRoot string, extraArgs ...string) (DoctorReport, string, error) {
	t.Helper()
	args := append([]string{"doctor", "--json"}, extraArgs...)
	jsonOut, runErr := runBrokerCmd(t, projectRoot, args...)
	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	return report, jsonOut, runErr
}

func setupHealthyBrokerProject(t *testing.T) brokerTestEnv {
	t.Helper()
	projectRoot := t.TempDir()

	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := guard.Ed25519KeyID(pub)
	signer, err := guard.NewCapabilityGrantSigner(keyID, "ops-approver", priv)
	require.NoError(t, err)

	store, err := guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{keyID: pub})
	require.NoError(t, err)

	_, err = store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "agent-seat-1",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "ci builds",
	}, signer)
	require.NoError(t, err)

	auditLog, err := pkgbroker.NewAuditLog(projectRoot)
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

	srv, err := pkgbroker.NewSocketServer(pb, pkgbroker.SocketServerConfig{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if closeErr := srv.Close(ctx); closeErr != nil {
			t.Logf("cleanup close broker socket server: %v", closeErr)
		}
	})
	return brokerTestEnv{
		projectRoot: projectRoot,
		srv:         srv,
		auditLog:    auditLog,
		store:       store,
	}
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

func assertHealthySocketReport(t *testing.T, report DoctorReport, expectedPath string) {
	t.Helper()
	assert.Equal(t, statusHealthy, report.Status)
	assert.Equal(t, expectedPath, report.Socket.Path)
	assert.Equal(t, reachabilityHealthy, report.Socket.Reachability)
}

func TestBrokerDoctor_HealthySocketAndValidAuditChain(t *testing.T) {
	env := setupHealthyBrokerProject(t)

	// Human output check.
	humanOut, err := runBrokerCmd(t, env.projectRoot, "doctor")
	require.NoError(t, err)
	assert.Contains(t, humanOut, "Broker Doctor: HEALTHY")
	assert.Contains(t, humanOut, env.srv.SocketPath())
	assert.Contains(t, humanOut, "1 active capability grant(s)")
	assert.Contains(t, humanOut, "hash chain verified")

	// JSON output parity check.
	report, jsonOut, err := runDoctorJSON(t, env.projectRoot)
	require.NoError(t, err)
	assertHealthySocketReport(t, report, env.srv.SocketPath())
	assert.True(t, report.Socket.Exists)
	assert.True(t, report.Socket.IsSocket)
	assert.Equal(t, "0600", report.Socket.Mode)
	assert.True(t, report.Socket.PermissionsOK)
	assert.True(t, report.Socket.OwnerMatches)
	assert.Equal(t, 1, report.CapabilityGrants.ActiveCount)
	assert.Equal(t, 1, report.CapabilityGrants.TotalCount)
	assert.True(t, report.AuditChain.IntegrityOK)
	assert.Empty(t, report.Failures)
	assert.Empty(t, report.Warnings)
	assert.False(t, strings.Contains(jsonOut, "PRIVATE KEY"))
}

func TestBrokerDoctor_InsecureSocketPermissionsFailClosed(t *testing.T) {
	env := setupHealthyBrokerProject(t)

	// Weaken socket permissions to 0644 (group/world readable -> must fail closed).
	require.NoError(t, fileutil.Chmod(env.srv.SocketPath(), 0o644))

	report, _, err := runDoctorJSON(t, env.projectRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "insecure socket permissions")
	assert.Equal(t, statusUnhealthy, report.Status)
	assert.Equal(t, "0644", report.Socket.Mode)
	assert.False(t, report.Socket.PermissionsOK)
	assert.Equal(t, reachabilityInsecure, report.Socket.Reachability)
	assert.Equal(t, checkFail, report.Socket.Status)
	assert.NotEmpty(t, report.Failures)
}

func TestBrokerDoctor_TamperedAuditChainFailsClosed(t *testing.T) {
	env := setupHealthyBrokerProject(t)

	raw, err := fileutil.ReadFile(env.auditLog.Path())
	require.NoError(t, err)
	tampered := strings.Replace(string(raw), `"decision":"allowed"`, `"decision":"tampered"`, 1)
	require.NotEqual(t, string(raw), tampered)
	require.NoError(t, fileutil.WriteFile(env.auditLog.Path(), []byte(tampered), 0o600))

	report, _, err := runDoctorJSON(t, env.projectRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "audit chain verification failed")
	assert.Equal(t, statusUnhealthy, report.Status)
	assert.False(t, report.AuditChain.IntegrityOK)
	assert.Equal(t, checkFail, report.AuditChain.Status)
	assert.NotEmpty(t, report.Failures)
}

func TestBrokerDoctor_MissingSocketDegradedNotListening(t *testing.T) {
	report, _, err := runDoctorJSON(t, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, statusDegraded, report.Status)
	assert.False(t, report.Socket.Exists)
	assert.Equal(t, reachabilityNotListening, report.Socket.Reachability)
	assert.Equal(t, checkWarn, report.Socket.Status)
	assert.True(t, report.AuditChain.IntegrityOK)
	assert.Equal(t, 0, report.CapabilityGrants.ActiveCount)
	assert.NotEmpty(t, report.Warnings)
	assert.Empty(t, report.Failures)
}

func TestBrokerDoctor_SocketOverrideAndEdgeCases(t *testing.T) {
	t.Run("explicit --socket flag override points to healthy custom socket", func(t *testing.T) {
		env := setupHealthyBrokerProject(t)

		report, _, err := runDoctorJSON(t, env.projectRoot, "--socket", env.srv.SocketPath())
		require.NoError(t, err)
		assertHealthySocketReport(t, report, env.srv.SocketPath())
	})

	t.Run("non-socket regular file fails closed", func(t *testing.T) {
		projectRoot := t.TempDir()
		fakeSock := filepath.Join(projectRoot, "not-a-socket.sock")
		require.NoError(t, fileutil.WriteFile(fakeSock, []byte("plain-file"), 0o600))

		humanOut, err := runBrokerCmd(t, projectRoot, "doctor", "--socket", fakeSock)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is not a Unix domain socket")
		assert.Contains(t, humanOut, "Broker Doctor: UNHEALTHY")
		assert.Contains(t, humanOut, "FAILURE:")
	})

	t.Run("unstatable socket path under regular file fails closed", func(t *testing.T) {
		projectRoot := t.TempDir()
		blocker := filepath.Join(projectRoot, "blocker-file")
		require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), 0o600))
		badPath := filepath.Join(blocker, "broker.sock")

		report, _, err := runDoctorJSON(t, projectRoot, "--socket", badPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unable to stat socket")
		assert.Equal(t, statusUnhealthy, report.Status)
		assert.Equal(t, reachabilityUnreachable, report.Socket.Reachability)
		assert.Equal(t, checkFail, report.Socket.Status)
	})

	t.Run("stale 0600 socket not listening reports degraded warning", func(t *testing.T) {
		projectRoot := t.TempDir()
		// Use a short /tmp dir to stay under the macOS 104-byte Unix socket sun_path limit.
		sockDir, err := fileutil.MkdirTemp("/tmp", "zqkbrk-")
		require.NoError(t, err)
		t.Cleanup(func() {
			if rmErr := fileutil.RemoveAll(sockDir); rmErr != nil {
				t.Logf("cleanup remove temp socket dir %s: %v", sockDir, rmErr)
			}
		})
		staleSock := filepath.Join(sockDir, "stale.sock")

		ln, err := net.Listen("unix", staleSock)
		require.NoError(t, err)
		unixLn, ok := ln.(*net.UnixListener)
		require.True(t, ok)
		unixLn.SetUnlinkOnClose(false)
		require.NoError(t, fileutil.Chmod(staleSock, 0o600))
		require.NoError(t, unixLn.Close())

		report, _, err := runDoctorJSON(t, projectRoot, "--socket", staleSock)
		require.NoError(t, err)
		assert.Equal(t, statusDegraded, report.Status)
		assert.True(t, report.Socket.Exists)
		assert.True(t, report.Socket.IsSocket)
		assert.True(t, report.Socket.PermissionsOK)
		assert.Equal(t, reachabilityNotListening, report.Socket.Reachability)
		assert.Equal(t, checkWarn, report.Socket.Status)
		assert.Contains(t, report.Socket.Detail, "socket present but not listening")
	})

	t.Run("human output renders warnings and n/a mode when socket missing", func(t *testing.T) {
		humanOut, err := runBrokerCmd(t, t.TempDir(), "doctor")
		require.NoError(t, err)
		assert.Contains(t, humanOut, "Broker Doctor: DEGRADED")
		assert.Contains(t, humanOut, "mode=n/a")
		assert.Contains(t, humanOut, "WARNING:")
	})
}

func assertStoreAndAuditFailed(t *testing.T, report DoctorReport) {
	t.Helper()
	assert.Equal(t, statusUnhealthy, report.Status)
	assert.Equal(t, checkFail, report.CapabilityGrants.Status)
	assert.Equal(t, checkFail, report.AuditChain.Status)
}

func TestBrokerDoctor_StoreAndAuditInitFailures(t *testing.T) {
	t.Run("non-directory .zqk fails grant store and audit verification", func(t *testing.T) {
		projectRoot := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(projectRoot, ".zqk"), []byte("not-a-dir"), 0o600))

		report, _, err := runDoctorJSON(t, projectRoot)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "capability grant store error")
		assert.Contains(t, err.Error(), "audit chain verification failed")
		assertStoreAndAuditFailed(t, report)
		assert.False(t, report.AuditChain.IntegrityOK)
		assert.GreaterOrEqual(t, len(report.Failures), 2)
	})

	t.Run("empty project root fails audit log and grant store initialization", func(t *testing.T) {
		report := RunDoctor(context.Background(), "", filepath.Join(t.TempDir(), "missing.sock"))
		assertStoreAndAuditFailed(t, report)
		assert.Contains(t, report.AuditChain.Detail, "audit log initialization failed")
	})
}

func TestBrokerDoctor_CLIRootResolutionAndHelperBoundaries(t *testing.T) {
	t.Run("unknown flag fails parsing", func(t *testing.T) {
		_, err := runBrokerCmd(t, t.TempDir(), "doctor", "--no-such-flag")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown flag")
	})

	t.Run("resolveProjectRoot fallback without cli context", func(t *testing.T) {
		bareDir := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(bareDir, ".zqk"), 0o755))
		t.Chdir(bareDir)

		report, _, err := runDoctorJSON(t, "")
		require.NoError(t, err)
		assert.Equal(t, statusDegraded, report.Status)
	})

	t.Run("printJSON returns error on unmarshalable value", func(t *testing.T) {
		cmd := NewBrokerCmd()
		err := cli.PrintJSON(cmd, make(chan int))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "marshal json")
	})

	t.Run("ownerUIDFromFileInfo handles nil FileInfo", func(t *testing.T) {
		uid, known := ownerUIDFromFileInfo(nil)
		assert.Equal(t, -1, uid)
		assert.False(t, known)
	})
}
