package mcp

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

type mtlsSessionMockStorage struct {
	sessions map[string]map[string]any
	err      error
}

func (m *mtlsSessionMockStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ any) (any, error) {
	return map[string]any{"objects": []map[string]any{}}, nil
}

func (m *mtlsSessionMockStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return nil
}

func (m *mtlsSessionMockStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if m.err != nil {
		return nil, m.err
	}
	if obj, ok := m.sessions[id]; ok {
		return obj, nil
	}
	return nil, errors.New("session not found")
}

func issueExpiredAgentCertFromProjectCA(t *testing.T, store secretstore.Store, root, projectID, accountID, seatID, sessionID string, roles []string) tls.Certificate {
	t.Helper()
	caCert, _, err := pki.LoadProjectCA(root)
	require.NoError(t, err)

	secretKey, err := secretstore.FormatKey(projectID, pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey)
	require.NoError(t, err)
	caKeyPEM, err := store.Get(context.Background(), secretKey)
	require.NoError(t, err)

	block, _ := pem.Decode([]byte(caKeyPEM))
	require.NotNil(t, block)
	caKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(999001),
		Subject: pkix.Name{
			CommonName:         accountID,
			OrganizationalUnit: []string{seatID},
		},
		NotBefore:             now.Add(-2 * time.Hour),
		NotAfter:              now.Add(-1 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		URIs: []*url.URL{
			mustParseTestURI(t, "zqk://account/"+accountID),
			mustParseTestURI(t, "zqk://session/"+sessionID),
			mustParseTestURI(t, "zqk://seat/"+seatID),
		},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	return pair
}

func issueServerCertFromProjectCA(t *testing.T, store secretstore.Store, root, projectID, dir string) (string, string) {
	t.Helper()
	caCert, _, err := pki.LoadProjectCA(root)
	require.NoError(t, err)

	secretKey, err := secretstore.FormatKey(projectID, pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey)
	require.NoError(t, err)
	caKeyPEM, err := store.Get(context.Background(), secretKey)
	require.NoError(t, err)

	block, _ := pem.Decode([]byte(caKeyPEM))
	require.NotNil(t, block)
	caKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	ca := &mtlsTestCA{cert: caCert, key: caKey, serial: 100}
	return ca.issueServerCertFiles(t, dir)
}

func TestMTLS_ProjectCA_AgentCert_And_SessionVerification(t *testing.T) {
	root := t.TempDir()
	projectID := "PRJ-379"
	store := secretstore.NewMemoryStore()

	_, err := pki.InitProjectCA(context.Background(), store, root, projectID)
	require.NoError(t, err)
	_, caPool, err := pki.LoadProjectCA(root)
	require.NoError(t, err)

	seedMTLSAccounts(t, root, []mtlsAccountSpec{
		{
			id:          "ACC-AGENT-379",
			status:      objects.ObjectStatusActive,
			roles:       []string{"viewer"},
			permissions: []string{"read:*", "write:*"},
		},
	})

	serverCertFile, serverKeyFile := issueServerCertFromProjectCA(t, store, root, projectID, t.TempDir())

	sessionStore := &mtlsSessionMockStorage{
		sessions: map[string]map[string]any{
			"SES-ACTIVE-379": {
				objects.FieldKeyID:        "SES-ACTIVE-379",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyAccountID: "ACC-AGENT-379",
			},
			"SES-REVOKED-379": {
				objects.FieldKeyID:        "SES-REVOKED-379",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyRevoked:   true,
				objects.FieldKeyAccountID: "ACC-AGENT-379",
			},
			"SES-INACTIVE-379": {
				objects.FieldKeyID:        "SES-INACTIVE-379",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusCompleted,
				objects.FieldKeyAccountID: "ACC-AGENT-379",
			},
			"SES-WRONG-ACC-379": {
				objects.FieldKeyID:        "SES-WRONG-ACC-379",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyAccountID: "ACC-OTHER",
			},
		},
	}

	s := NewServer()
	s.SetProjectRoot(root)
	s.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	s.SetStorageProvider(sessionStore)
	s.SetExpectedProjectID(projectID)
	cfg := &ServerConfig{}
	cfg.MCPServer.Tools.Profile = ToolProfileFull
	s.SetConfig(cfg)
	require.NoError(t, s.SetToolProfile(ToolProfileFull))
	s.RegisterTool("mtls_session_whoami", "Return authenticated security context and session_id", nil, func(ctx context.Context, _ map[string]any) (any, error) {
		secCtx := s.effectiveSecurityContext(ctx)
		cs := getMCPConnectionState(ctx)
		sessionID := ""
		if cs != nil {
			sessionID = cs.getSessionID()
		}
		return map[string]any{
			"account_id":  secCtx.AccountID,
			"roles":       secCtx.Roles,
			"permissions": secCtx.Permissions,
			"session_id":  sessionID,
		}, nil
	})

	addr := reserveEphemeralLoopbackAddr(t)
	serveErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_mcp_project_ca_mtls", "run hermetic Project CA mTLS server").
		StartSimple(func() {
			serveErrCh <- s.ServeMTLS(addr, serverCertFile, serverKeyFile, pki.ProjectCACertPath(root))
		})
	t.Cleanup(func() {
		s.RequestProcessShutdown("test complete")
		select {
		case err := <-serveErrCh:
			assert.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Errorf("ServeMTLS did not exit cleanly on shutdown")
		}
	})
	probe := dialLoopbackTCP(t, addr)
	require.NoError(t, probe.Close())

	t.Run("operational_valid_project_ca_agent_cert_with_active_session", func(t *testing.T) {
		issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
			ProjectID: projectID,
			AccountID: "ACC-AGENT-379",
			SeatID:    "seat-worker-379",
			SessionID: "SES-ACTIVE-379",
			Roles:     []string{"tpm", "worker"},
		})
		require.NoError(t, err)
		pair, err := tls.X509KeyPair(issued.CertPEM, issued.KeyPEM)
		require.NoError(t, err)

		conn := dialMTLSClient(t, addr, caPool, pair)
		reader := bufio.NewReader(conn)

		initResp := sendJSONRPCRequest(t, conn, reader, 1, "initialize", map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "internode-agent", "version": "1.0"},
		})
		require.Nil(t, initResp["error"], "expected Project CA mTLS initialize to succeed, got: %#v", initResp)

		toolResp := sendJSONRPCRequest(t, conn, reader, 2, "tools/call", map[string]any{
			objects.FieldKeyName: "mtls_session_whoami",
			"arguments":          map[string]any{},
		})
		require.Nil(t, toolResp["error"], "expected mtls_session_whoami to succeed, got: %#v", toolResp)

		raw, err := json.Marshal(toolResp)
		require.NoError(t, err)
		assert.Contains(t, string(raw), "ACC-AGENT-379")
		assert.Contains(t, string(raw), "SES-ACTIVE-379")
		assert.Contains(t, string(raw), "tpm")
		assert.Contains(t, string(raw), "worker")
	})

	t.Run("negative_revoked_inactive_and_wrong_account_sessions_rejected", func(t *testing.T) {
		badSessions := []string{"SES-REVOKED-379", "SES-INACTIVE-379", "SES-MISSING-379", "SES-WRONG-ACC-379"}
		for _, sid := range badSessions {
			t.Run(sid, func(t *testing.T) {
				issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
					ProjectID: projectID,
					AccountID: "ACC-AGENT-379",
					SeatID:    "seat-worker-379",
					SessionID: sid,
					Roles:     []string{"worker"},
				})
				require.NoError(t, err)
				pair, err := tls.X509KeyPair(issued.CertPEM, issued.KeyPEM)
				require.NoError(t, err)

				conn := dialMTLSClient(t, addr, caPool, pair)
				reader := bufio.NewReader(conn)
				resp := sendJSONRPCRequest(t, conn, reader, 1, "initialize", map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{},
					"clientInfo":      map[string]any{"name": "internode-agent", "version": "1.0"},
				})
				assertUnauthenticatedResponse(t, resp)
			})
		}
	})

	t.Run("negative_wrong_project_id_rejected", func(t *testing.T) {
		// Initialize a separate CA or issue cert with wrong project_id in OID:
		// IssueAgentCert looks up CA key by req.ProjectID, so we test unit extraction with wrong expected project ID.
		issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
			ProjectID: projectID,
			AccountID: "ACC-AGENT-379",
			SeatID:    "seat-worker-379",
			SessionID: "SES-ACTIVE-379",
			Roles:     []string{"worker"},
		})
		require.NoError(t, err)

		_, err = extractVerifiedAgentCertClaims(issued.Certificate, root, "PRJ-DIFFERENT")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project_id")
	})

	t.Run("negative_expired_cert_rejected", func(t *testing.T) {
		expiredPair := issueExpiredAgentCertFromProjectCA(t, store, root, projectID, "ACC-AGENT-379", "seat-worker-379", "SES-ACTIVE-379", []string{"worker"})
		tlsCfg := &tls.Config{
			RootCAs:      caPool,
			Certificates: []tls.Certificate{expiredPair},
			ServerName:   "localhost",
			MinVersion:   tls.VersionTLS13,
		}
		conn, dialErr := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", addr, tlsCfg)
		if dialErr == nil {
			defer func() { _ = conn.Close() }()
			require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
			_, writeErr := conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"expired","version":"1.0"}}}` + "\n"))
			buf := make([]byte, 256)
			_, readErr := conn.Read(buf)
			require.True(t, writeErr != nil || readErr != nil, "expected expired client cert to fail TLS verification")
		}
	})

	t.Run("negative_untrusted_ca_rejected", func(t *testing.T) {
		rogueRoot := t.TempDir()
		rogueStore := secretstore.NewMemoryStore()
		_, err := pki.InitProjectCA(context.Background(), rogueStore, rogueRoot, projectID)
		require.NoError(t, err)
		rogueIssued, err := pki.IssueAgentCert(context.Background(), rogueStore, rogueRoot, pki.AgentCertRequest{
			ProjectID: projectID,
			AccountID: "ACC-AGENT-379",
			SeatID:    "seat-worker-379",
			SessionID: "SES-ACTIVE-379",
			Roles:     []string{"admin"},
		})
		require.NoError(t, err)
		roguePair, err := tls.X509KeyPair(rogueIssued.CertPEM, rogueIssued.KeyPEM)
		require.NoError(t, err)

		tlsCfg := &tls.Config{
			RootCAs:      caPool,
			Certificates: []tls.Certificate{roguePair},
			ServerName:   "localhost",
			MinVersion:   tls.VersionTLS13,
		}
		conn, dialErr := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", addr, tlsCfg)
		if dialErr == nil {
			defer func() { _ = conn.Close() }()
			require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
			_, writeErr := conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"rogue","version":"1.0"}}}` + "\n"))
			buf := make([]byte, 256)
			_, readErr := conn.Read(buf)
			require.True(t, writeErr != nil || readErr != nil, "expected untrusted CA client cert to fail TLS verification")
		}
	})
}
