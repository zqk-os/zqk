package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

type mockJoinTransport struct {
	response *federation.HandshakeResponse
	err      error
}

func (m *mockJoinTransport) SendHandshake(ctx context.Context, endpoint string, req federation.HandshakeRequest) (*federation.HandshakeResponse, error) {
	return m.response, m.err
}

func (m *mockJoinTransport) SendHeartbeat(ctx context.Context, endpoint string, kernelID string) error {
	return nil
}

func (m *mockJoinTransport) ExecuteTool(ctx context.Context, endpoint string, toolName string, arguments map[string]any) (json.RawMessage, error) {
	return nil, nil
}

func TestJoinCommand_Registration(t *testing.T) {
	env := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		ForceRemoveRootOnCleanup: true,
		SeedSchemaPlane:          true,
	})
	store := env.FileStorage
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	peerID := "PEER-1"
	peerURL := "http://peer-1.mesh/mcp"

	peerObj := map[string]any{
		objects.FieldKeyKind:         objects.KindRemoteKernel,
		objects.FieldKeyTitle:        "Peer: " + peerID,
		objects.FieldKeyID:           "REM-NEXUS",
		objects.FieldKeyEndpoint:     peerURL,
		objects.FieldKeyPublicKey:    "MOCK-KEY",
		objects.FieldKeyCapabilities: []string{"storage"},
		objects.FieldKeyStatus:       objects.ObjectStatusImplemented,
		objects.FieldKeyTrustLevel:   "verified",
	}

	if err := store.Create(ctx, secCtx, peerObj); err != nil {
		t.Fatalf("Failed to create peer object: %v", err)
	}

	got, err := store.Read(ctx, secCtx, "REM-NEXUS")
	if err != nil {
		t.Fatalf("Failed to get peer object: %v", err)
	}

	if got[objects.FieldKeyTitle] != "Peer: PEER-1" {
		t.Errorf("Expected title 'Peer: PEER-1', got '%v'", got[objects.FieldKeyTitle])
	}
}

func TestJoinCommand_NoArgsReturnsError(t *testing.T) {
	cmd := NewJoinCmd()
	cmd.SetArgs([]string{})
	err := cmd.Execute()
	require.Error(t, err, "join without peer URL must return an error instead of panicking")
	assert.Contains(t, err.Error(), "accepts 1 arg")
}

func setupJoinIsolatedProject(t *testing.T) testkit.IsolatedTempProject {
	t.Helper()
	isolateAppInternalTestHostEnv(t)
	env := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		ForceRemoveRootOnCleanup: true,
		SeedSchemaPlane:          true,
	})
	t.Chdir(env.Root)
	return env
}

func executeJoinWithIsolatedStorage(env testkit.IsolatedTempProject, args ...string) error {
	cmd := NewJoinCmd()
	cmd.SetContext(cli.WithStorageProvider(context.Background(), env.FileStorage))
	cmd.SetArgs(args)
	return cmd.Execute()
}

func TestJoinCommand_ExecutionAttempt(t *testing.T) {
	env := setupJoinIsolatedProject(t)

	err := executeJoinWithIsolatedStorage(env, "http://127.0.0.1:65530/invalid")
	if err == nil {
		t.Error("expected error attempting to join invalid peer URL, got nil")
	}
}

func TestJoinCommand_WithMockTransport_Declined(t *testing.T) {
	env := setupJoinIsolatedProject(t)

	mock := &mockJoinTransport{
		response: &federation.HandshakeResponse{
			Accepted: false,
			Message:  "admission policy rejected handshake",
		},
	}
	federation.SetDefaultTransport(mock)
	defer federation.SetDefaultTransport(nil)

	err := executeJoinWithIsolatedStorage(env, "http://mock-peer.mesh/mcp")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "peer declined handshake")
}

func TestJoinCommand_WithMockTransport_Accepted(t *testing.T) {
	env := setupJoinIsolatedProject(t)

	mock := &mockJoinTransport{
		response: &federation.HandshakeResponse{
			Accepted:  true,
			KernelID:  "KER-REMOTE-999",
			PublicKey: "PUB-KEY-REMOTE",
			Capabilities: []federation.Capability{
				{Kind: "skill", ID: "storage", Name: "Remote Storage"},
			},
		},
	}
	federation.SetDefaultTransport(mock)
	defer federation.SetDefaultTransport(nil)

	// Execute with custom alias
	assert.NoError(t, executeJoinWithIsolatedStorage(env, "http://mock-peer.mesh/mcp", "--alias", "remote-alpha"))

	// Execute again to trigger update path (Upsert) without alias (auto-alias)
	assert.NoError(t, executeJoinWithIsolatedStorage(env, "http://mock-peer.mesh/mcp"))
}

func TestJoinCommand_RealPeerVerification_FailsClosedAndConnectsOverHTTP(t *testing.T) {
	env := setupJoinIsolatedProject(t)
	federation.SetDefaultTransport(nil)

	// 1. Closed port must fail closed (never claim Peer identified / Trust Level: Verified).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	cmd := NewJoinCmd()
	var outBuf strings.Builder
	cmd.SetOut(&outBuf)
	cmd.SetContext(cli.WithStorageProvider(context.Background(), env.FileStorage))
	cmd.SetArgs([]string{"http://" + closedAddr, "--interactive=false"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.NotContains(t, outBuf.String(), "Peer identified")
	assert.NotContains(t, outBuf.String(), "Trust Level: Verified")

	// 2. Real HTTP peer handshake succeeds and stores peer's public key.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/federation/handshake", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(federation.HandshakeResponse{
			Accepted:  true,
			KernelID:  "KER-REAL-PEER-01",
			PublicKey: "PUB-ED25519-REALPEERKEY",
			Capabilities: []federation.Capability{
				{Kind: "skill", ID: "storage", Name: "Object Storage"},
			},
		}))
	}))
	defer srv.Close()

	cmdOK := NewJoinCmd()
	var outOK strings.Builder
	cmdOK.SetOut(&outOK)
	cmdOK.SetContext(cli.WithStorageProvider(context.Background(), env.FileStorage))
	cmdOK.SetArgs([]string{srv.URL, "--interactive=false", "--alias", "realpeer"})
	require.NoError(t, cmdOK.Execute())
	assert.Contains(t, outOK.String(), "Peer identified: KER-REAL-PEER-01")
	assert.Contains(t, outOK.String(), "Trust Level:")

	// Verify local IdentityManager does not use hostname placeholder.
	localPub, pubErr := joinIdentityManagerProvider(env.Root).GetPublicKey()
	require.NoError(t, pubErr)
	hostname, hostErr := os.Hostname()
	require.NoError(t, hostErr)
	if hostname != "" {
		assert.NotContains(t, localPub, strings.ToUpper(strings.ReplaceAll(hostname, ".", "-")))
	}
	assert.True(t, strings.HasPrefix(localPub, "PUB-ED25519-"))
}
