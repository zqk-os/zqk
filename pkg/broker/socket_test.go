package broker

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type socketTestAdapter struct {
	capability string
	execCount  atomic.Int64
	execFn     func(ctx context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error)
}

func (a *socketTestAdapter) Capability() string {
	return a.capability
}

func (a *socketTestAdapter) ValidateConstraints(_ BrokerRequest, _ map[string]any) error {
	return nil
}

func (a *socketTestAdapter) Execute(ctx context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error) {
	a.execCount.Add(1)
	if a.execFn != nil {
		return a.execFn(ctx, req, grant)
	}
	return AdapterOutput{
		ExitCode: 0,
		Stdout:   fmt.Sprintf("ok:%s:%s", req.Capability, req.Operation),
	}, nil
}

func setupSocketTestBroker(t *testing.T) (string, *PrivilegedBroker, *guard.CapabilityGrantStore, *guard.CapabilityGrantSigner, *socketTestAdapter) {
	t.Helper()
	projectRoot := t.TempDir()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := guard.Ed25519KeyID(pub)
	signer, err := guard.NewCapabilityGrantSigner(keyID, "ACC-APPROVER", priv)
	require.NoError(t, err)

	store, err := guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{keyID: pub})
	require.NoError(t, err)
	auditLog, err := NewAuditLog(projectRoot)
	require.NoError(t, err)

	brk, err := NewPrivilegedBroker(store, auditLog)
	require.NoError(t, err)

	adapter := &socketTestAdapter{capability: "docker.build"}
	require.NoError(t, brk.RegisterAdapter(adapter))
	return projectRoot, brk, store, signer, adapter
}

func TestResolveBrokerSocketPath(t *testing.T) {
	shortRoot := "/tmp/zqk-short"
	shortPath := ResolveBrokerSocketPath(shortRoot)
	assert.Equal(t, filepath.Join(shortRoot, paths.ProjectDataDir, "run", BrokerSocketBasename), shortPath)

	deepRoot := filepath.Join(
		"/tmp",
		strings.Repeat("nested-broker-project-root-", 5),
		"workspace",
	)
	deepPath := ResolveBrokerSocketPath(deepRoot)
	assert.LessOrEqual(t, len(deepPath), paths.MaxUnixSocketPathBytes)
	assert.Equal(t, BrokerSocketBasename, filepath.Base(deepPath))
	assert.True(t, paths.IsShortRuntimeSocketPath(deepPath))
}

func TestSocketServer_PingAndAuthorizedExecute(t *testing.T) {
	defer goleak.VerifyNone(t)

	projectRoot, brk, store, signer, adapter := setupSocketTestBroker(t)

	grant, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "docker.build",
		Principal:  "ACC-DEV",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "socket round-trip test",
	}, signer)
	require.NoError(t, err)

	srv, err := NewSocketServer(brk, SocketServerConfig{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	// Verify socket permissions are owner-only (0600).
	info, err := fileutil.Stat(srv.SocketPath())
	require.NoError(t, err)
	assert.Equal(t, fileutil.FileMode(paths.FilePerm600), info.Mode().Perm())

	client := NewSocketClient(srv.SocketPath())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, client.Ping(ctx))

	res, err := client.Execute(ctx, BrokerRequest{
		RequestID:  "BREQ-SOCK-OK-1",
		Capability: "docker.build",
		Operation:  "build-image",
		Principal:  "ACC-DEV",
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, "BREQ-SOCK-OK-1", res.RequestID)
	assert.Equal(t, grant.ID, res.GrantID)
	assert.Equal(t, 0, res.ExitCode)
	assert.Equal(t, "ok:docker.build:build-image", res.Stdout)
	assert.Equal(t, int64(1), adapter.execCount.Load())

	entries, err := brk.AuditLog().Query(AuditQueryFilter{RequestID: "BREQ-SOCK-OK-1"})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, DecisionAllowed, entries[0].Decision)
	require.NoError(t, brk.AuditLog().VerifyChain())
}

func TestSocketServer_DenyByDefaultUngrantedExecute(t *testing.T) {
	defer goleak.VerifyNone(t)

	projectRoot, brk, _, _, adapter := setupSocketTestBroker(t)

	srv, err := NewSocketServer(brk, SocketServerConfig{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	client := NewSocketClient(srv.SocketPath())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := client.Execute(ctx, BrokerRequest{
		RequestID:  "BREQ-SOCK-DENY-1",
		Capability: "docker.build",
		Operation:  "build-image",
		Principal:  "ACC-UNGRANTED",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "capability denied")
	require.NotNil(t, res)
	assert.Equal(t, "BREQ-SOCK-DENY-1", res.RequestID)
	assert.Equal(t, int64(0), adapter.execCount.Load())

	entries, err := brk.AuditLog().Query(AuditQueryFilter{RequestID: "BREQ-SOCK-DENY-1"})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, DecisionDeniedNoGrant, entries[0].Decision)
	require.NoError(t, brk.AuditLog().VerifyChain())
}

func TestSocketServer_PeerIdentityMismatchFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)

	projectRoot, brk, store, signer, adapter := setupSocketTestBroker(t)

	// Even with a valid standing grant, a peer UID mismatch must be rejected BEFORE adapter execution.
	_, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "docker.build",
		Principal:  "ACC-DEV",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "valid grant should not bypass peer check",
	}, signer)
	require.NoError(t, err)

	srv, err := NewSocketServer(brk, SocketServerConfig{
		ProjectRoot: projectRoot,
		PeerVerifier: func(_ net.Conn) error {
			return &PeerIdentityError{ExpectedUID: 501, ActualUID: 9999}
		},
	})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	client := NewSocketClient(srv.SocketPath())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = client.Ping(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "peer uid 9999 does not match server uid 501")

	_, err = client.Execute(ctx, BrokerRequest{
		RequestID:  "BREQ-SOCK-PEER-1",
		Capability: "docker.build",
		Operation:  "build-image",
		Principal:  "ACC-DEV",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "peer uid 9999 does not match server uid 501")
	assert.Equal(t, int64(0), adapter.execCount.Load())

	entries, err := brk.AuditLog().Query(AuditQueryFilter{Decision: DecisionDeniedPeerIdentity})
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	require.NoError(t, brk.AuditLog().VerifyChain())
}

func TestSocketServer_OversizedPayloadAndMalformedJSON(t *testing.T) {
	defer goleak.VerifyNone(t)

	projectRoot, brk, _, _, adapter := setupSocketTestBroker(t)

	srv, err := NewSocketServer(brk, SocketServerConfig{
		ProjectRoot:     projectRoot,
		MaxRequestBytes: 256,
	})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	sendRaw := func(payload string) SocketResponse {
		t.Helper()
		conn, dialErr := net.DialTimeout("unix", srv.SocketPath(), 2*time.Second)
		require.NoError(t, dialErr)
		defer func() { _ = conn.Close() }()
		require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
		_, writeErr := conn.Write([]byte(payload))
		require.NoError(t, writeErr)

		raw, tooLarge, readErr := readBoundedLine(conn, DefaultMaxSocketResponseBytes)
		require.NoError(t, readErr)
		require.False(t, tooLarge)
		var resp SocketResponse
		require.NoError(t, json.Unmarshal(raw, &resp))
		return resp
	}

	t.Run("oversized payload rejected", func(t *testing.T) {
		oversized := `{"action":"ping","pad":"` + strings.Repeat("A", 512) + `"}` + "\n"
		resp := sendRaw(oversized)
		assert.False(t, resp.OK)
		assert.Equal(t, socketErrorCodePayloadTooLarge, resp.ErrorCode)
	})

	t.Run("malformed JSON rejected", func(t *testing.T) {
		resp := sendRaw("{not valid json\n")
		assert.False(t, resp.OK)
		assert.Equal(t, socketErrorCodeInvalidRequest, resp.ErrorCode)
	})

	t.Run("unknown action rejected", func(t *testing.T) {
		resp := sendRaw(`{"action":"delete_everything"}` + "\n")
		assert.False(t, resp.OK)
		assert.Equal(t, socketErrorCodeUnknownAction, resp.ErrorCode)
	})

	t.Run("execute missing request rejected", func(t *testing.T) {
		resp := sendRaw(`{"action":"execute"}` + "\n")
		assert.False(t, resp.OK)
		assert.Equal(t, socketErrorCodeInvalidRequest, resp.ErrorCode)
	})

	assert.Equal(t, int64(0), adapter.execCount.Load())
}

func TestSocketServer_ConcurrentMultiClient(t *testing.T) {
	defer goleak.VerifyNone(t)

	projectRoot, brk, store, signer, adapter := setupSocketTestBroker(t)

	_, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "docker.build",
		Principal:  "ACC-DEV",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "concurrent socket test",
	}, signer)
	require.NoError(t, err)

	srv, err := NewSocketServer(brk, SocketServerConfig{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for i := 0; i < workers; i++ {
		workerID := i
		goroutinelabels.NewGoroutine("test_broker_socket_client", fmt.Sprintf("concurrent broker socket client %d", workerID)).
			WithWaitGroup(&wg).
			StartSimple(func() {
				client := NewSocketClient(srv.SocketPath())
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				res, execErr := client.Execute(ctx, BrokerRequest{
					RequestID:  fmt.Sprintf("BREQ-CONC-%d", workerID),
					Capability: "docker.build",
					Operation:  fmt.Sprintf("op-%d", workerID),
					Principal:  "ACC-DEV",
				})
				if execErr != nil {
					errCh <- execErr
					return
				}
				expected := fmt.Sprintf("ok:docker.build:op-%d", workerID)
				if res.Stdout != expected {
					errCh <- fmt.Errorf("worker %d: got stdout %q, want %q", workerID, res.Stdout, expected)
				}
			})
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	assert.Equal(t, int64(workers), adapter.execCount.Load())
	entries, err := brk.AuditLog().Query(AuditQueryFilter{Decision: DecisionAllowed})
	require.NoError(t, err)
	assert.Len(t, entries, workers)
	require.NoError(t, brk.AuditLog().VerifyChain())
}

func TestSocketServer_RedactsCredentialsFromResultAndAudit(t *testing.T) {
	defer goleak.VerifyNone(t)

	// Split so source never contains a contiguous access-key id or PEM header.
	accessKey := "AK" + "IA" + "IOSFODNN7EXAMPLE"
	pemBlock := "-----" + "BEGIN " + "PRIVATE " + "KEY-----" + "\nMIIBVwIB\n" + "-----" + "END " + "PRIVATE " + "KEY-----"

	projectRoot, brk, store, signer, adapter := setupSocketTestBroker(t)
	adapter.execFn = func(_ context.Context, req BrokerRequest, _ guard.CapabilityGrant) (AdapterOutput, error) {
		note, _ := req.Arguments["note"].(string)
		return AdapterOutput{ExitCode: 0, Stdout: "built " + note}, nil
	}

	_, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability: "docker.build",
		Principal:  "ACC-DEV",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "redaction socket test",
	}, signer)
	require.NoError(t, err)

	srv, err := NewSocketServer(brk, SocketServerConfig{ProjectRoot: projectRoot})
	require.NoError(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, srv.Close(ctx))
	}()

	client := NewSocketClient(srv.SocketPath())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	note := accessKey + "\n" + pemBlock
	res, err := client.Execute(ctx, BrokerRequest{
		RequestID:  "BREQ-SOCK-REDACT-1",
		Capability: "docker.build",
		Operation:  "build-image",
		Principal:  "ACC-DEV",
		Arguments:  map[string]any{"note": note},
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.NotContains(t, res.Stdout, accessKey)
	assert.NotContains(t, res.Stdout, "PRIVATE KEY")
	assert.Contains(t, res.Stdout, RedactedPlaceholder)

	auditBytes, err := fileutil.ReadFile(brk.AuditLog().Path())
	require.NoError(t, err)
	auditText := string(auditBytes)
	assert.NotContains(t, auditText, accessKey)
	assert.NotContains(t, auditText, "PRIVATE KEY")
	assert.Contains(t, auditText, RedactedPlaceholder)
}

func TestSocketServer_CloseRemovesSocketFile(t *testing.T) {
	defer goleak.VerifyNone(t)

	projectRoot, brk, _, _, _ := setupSocketTestBroker(t)

	srv, err := NewSocketServer(brk, SocketServerConfig{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)

	sockPath := srv.SocketPath()
	_, err = fileutil.Stat(sockPath)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, srv.Close(ctx))
	// Idempotent second Close must succeed cleanly.
	require.NoError(t, srv.Close(ctx))

	_, err = fileutil.Stat(sockPath)
	assert.True(t, fileutil.IsNotExist(err), "expected socket file %s to be removed on Close", sockPath)
}
