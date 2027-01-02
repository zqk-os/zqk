package httpapi

import (
	"bytes"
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
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type httpapiMockSessionStorage struct {
	sessions map[string]map[string]any
}

func (m *httpapiMockSessionStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ any) (any, error) {
	return map[string]any{"objects": []map[string]any{}}, nil
}

func (m *httpapiMockSessionStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return nil
}

func (m *httpapiMockSessionStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := m.sessions[id]; ok {
		return obj, nil
	}
	return nil, errors.New("session not found")
}

func newHTTPAPIServerTLSConfig(t *testing.T, base *tls.Config, store secretstore.Store, root, projectID string) *tls.Config {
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
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(5001),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	srvPair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	cloned := base.Clone()
	cloned.Certificates = []tls.Certificate{srvPair}
	return cloned
}

func TestHTTPAPI_ProjectCA_MTLS_And_SessionVerification(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	projectID := "PRJ-HTTPAPI-379"
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
		FeedID:        "AGF-http-mtls",
	}))

	// Fail closed when EnableProjectCAMTLS is true but .zqk/pki/ca.crt does not exist.
	_, err := New(Config{
		ProjectRoot:         root,
		EnableProjectCAMTLS: true,
		SkipMCPProbe:        true,
	})
	require.Error(t, err)

	store := secretstore.NewMemoryStore()
	_, err = pki.InitProjectCA(context.Background(), store, root, projectID)
	require.NoError(t, err)
	_, caPool, err := pki.LoadProjectCA(root)
	require.NoError(t, err)

	sessionStore := &httpapiMockSessionStorage{
		sessions: map[string]map[string]any{
			"SES-HTTP-ACTIVE": {
				objects.FieldKeyID:        "SES-HTTP-ACTIVE",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyAccountID: "ACC-HTTP-1",
			},
			"SES-HTTP-REVOKED": {
				objects.FieldKeyID:        "SES-HTTP-REVOKED",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyRevokedAt: "2027-01-01T00:00:00Z",
				objects.FieldKeyAccountID: "ACC-HTTP-1",
			},
			"SES-HTTP-INACTIVE": {
				objects.FieldKeyID:        "SES-HTTP-INACTIVE",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    objects.ObjectStatusCompleted,
				objects.FieldKeyAccountID: "ACC-HTTP-1",
			},
		},
	}

	var capturedClaims pki.AgentCertClaims
	var hasCapturedClaims bool
	srv, err := New(Config{
		ProjectRoot:         root,
		EnableProjectCAMTLS: true,
		RequireClientCert:   true,
		ExpectedProjectID:   projectID,
		StorageProvider:     sessionStore,
		DisableRateLimit:    true,
		SkipMCPProbe:        true,
	})
	require.NoError(t, err)

	// Wrap handler to inspect propagated mTLS claims on authenticated requests.
	wrappedHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.Handler().ServeHTTP(w, r)
	})
	srv.mux.HandleFunc("/v1/test/claims", srv.withAuth(func(w http.ResponseWriter, r *http.Request) {
		capturedClaims, hasCapturedClaims = RequestMTLSClaims(r)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	ts := httptest.NewUnstartedServer(wrappedHandler)
	ts.TLS = newHTTPAPIServerTLSConfig(t, srv.HTTPServer().TLSConfig, store, root, projectID)
	ts.StartTLS()
	t.Cleanup(ts.Close)

	newMTLSClient := func(cert tls.Certificate) *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:      caPool,
					Certificates: []tls.Certificate{cert},
					MinVersion:   tls.VersionTLS13,
				},
			},
		}
	}

	t.Run("operational_valid_project_ca_cert_authenticates_and_propagates_claims", func(t *testing.T) {
		issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
			ProjectID: projectID,
			AccountID: "ACC-HTTP-1",
			SeatID:    "worker-mtls-1",
			SessionID: "SES-HTTP-ACTIVE",
			Roles:     []string{"tpm", "worker"},
		})
		require.NoError(t, err)
		pair, err := tls.X509KeyPair(issued.CertPEM, issued.KeyPEM)
		require.NoError(t, err)
		client := newMTLSClient(pair)

		resp, err := client.Get(ts.URL + "/v1/test/claims")
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.True(t, hasCapturedClaims)
		assert.Equal(t, "ACC-HTTP-1", capturedClaims.AccountID)
		assert.Equal(t, "SES-HTTP-ACTIVE", capturedClaims.SessionID)
		assert.Equal(t, projectID, capturedClaims.ProjectID)
		assert.Equal(t, "worker-mtls-1", capturedClaims.SeatID)
		assert.Equal(t, []string{"tpm", "worker"}, capturedClaims.Roles)

		steerBody, err := json.Marshal(map[string]any{
			"message":  "internode mTLS steer",
			"agent_id": "worker-mtls-1",
		})
		require.NoError(t, err)
		steerResp, err := client.Post(ts.URL+pathFeedSteer, "application/json", bytes.NewReader(steerBody))
		require.NoError(t, err)
		_ = steerResp.Body.Close()
		require.Equal(t, http.StatusOK, steerResp.StatusCode)

		// Seat-bound mTLS cert cannot impersonate another agent_id.
		impersonateBody, err := json.Marshal(map[string]any{
			"message":  "spoofed",
			"agent_id": "other-seat",
		})
		require.NoError(t, err)
		impResp, err := client.Post(ts.URL+pathFeedSteer, "application/json", bytes.NewReader(impersonateBody))
		require.NoError(t, err)
		_ = impResp.Body.Close()
		assert.Equal(t, http.StatusForbidden, impResp.StatusCode)
	})

	t.Run("negative_revoked_and_inactive_sessions_rejected", func(t *testing.T) {
		for _, sid := range []string{"SES-HTTP-REVOKED", "SES-HTTP-INACTIVE", "SES-HTTP-MISSING"} {
			issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
				ProjectID: projectID,
				AccountID: "ACC-HTTP-1",
				SeatID:    "worker-mtls-1",
				SessionID: sid,
				Roles:     []string{"worker"},
			})
			require.NoError(t, err)
			pair, err := tls.X509KeyPair(issued.CertPEM, issued.KeyPEM)
			require.NoError(t, err)
			client := newMTLSClient(pair)

			resp, err := client.Get(ts.URL + pathFeedPending + "?agent_id=worker-mtls-1")
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "session %s must be rejected", sid)
		}
	})

	t.Run("negative_untrusted_ca_and_no_client_cert_rejected", func(t *testing.T) {
		rogueRoot := t.TempDir()
		rogueStore := secretstore.NewMemoryStore()
		_, err := pki.InitProjectCA(context.Background(), rogueStore, rogueRoot, projectID)
		require.NoError(t, err)
		rogueIssued, err := pki.IssueAgentCert(context.Background(), rogueStore, rogueRoot, pki.AgentCertRequest{
			ProjectID: projectID,
			AccountID: "ACC-HTTP-1",
			SeatID:    "worker-mtls-1",
			SessionID: "SES-HTTP-ACTIVE",
			Roles:     []string{"worker"},
		})
		require.NoError(t, err)
		roguePair, err := tls.X509KeyPair(rogueIssued.CertPEM, rogueIssued.KeyPEM)
		require.NoError(t, err)

		resp, err := newMTLSClient(roguePair).Get(ts.URL + pathFeedPending + "?agent_id=worker-mtls-1")
		if err == nil {
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		}

		noCertClient := &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    caPool,
					MinVersion: tls.VersionTLS13,
				},
			},
		}
		noCertResp, err := noCertClient.Get(ts.URL + pathFeedPending + "?agent_id=worker-mtls-1")
		if err == nil {
			_ = noCertResp.Body.Close()
			assert.Equal(t, http.StatusUnauthorized, noCertResp.StatusCode)
		}
	})

	t.Run("negative_wrong_project_id_and_expired_cert_rejected", func(t *testing.T) {
		issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
			ProjectID: projectID,
			AccountID: "ACC-HTTP-1",
			SeatID:    "worker-mtls-1",
			SessionID: "SES-HTTP-ACTIVE",
			Roles:     []string{"worker"},
		})
		require.NoError(t, err)

		wrongProjSrv, err := New(Config{
			ProjectRoot:         root,
			EnableProjectCAMTLS: true,
			RequireClientCert:   true,
			ExpectedProjectID:   "PRJ-OTHER",
			StorageProvider:     sessionStore,
			DisableRateLimit:    true,
			SkipMCPProbe:        true,
		})
		require.NoError(t, err)
		req := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=worker-mtls-1", nil)
		req.TLS = &tls.ConnectionState{
			HandshakeComplete: true,
			VerifiedChains:    [][]*x509.Certificate{{issued.Certificate}},
		}
		rr := httptest.NewRecorder()
		wrongProjSrv.Handler().ServeHTTP(rr, req)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)

		expiredLeaf := &x509.Certificate{
			NotBefore: time.Now().Add(-2 * time.Hour),
			NotAfter:  time.Now().Add(-1 * time.Hour),
			URIs:      []*url.URL{{Scheme: "zqk", Host: "account", Path: "/ACC-HTTP-1"}},
		}
		reqExp := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=worker-mtls-1", nil)
		reqExp.TLS = &tls.ConnectionState{
			HandshakeComplete: true,
			VerifiedChains:    [][]*x509.Certificate{{expiredLeaf}},
		}
		rrExp := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rrExp, reqExp)
		assert.Equal(t, http.StatusUnauthorized, rrExp.Code)
	})

	t.Run("extended_claims_persona_account_and_required_roles", func(t *testing.T) {
		issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
			ProjectID:  projectID,
			AccountID:  "ACC-HTTP-1",
			SeatID:     "worker-mtls-1",
			SessionID:  "SES-HTTP-ACTIVE",
			PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
			Roles:      []string{"engineer", "worker"},
		})
		require.NoError(t, err)
		pair, err := tls.X509KeyPair(issued.CertPEM, issued.KeyPEM)
		require.NoError(t, err)

		strictSrv, err := New(Config{
			ProjectRoot:         root,
			EnableProjectCAMTLS: true,
			RequireClientCert:   true,
			ExpectedProjectID:   projectID,
			ExpectedAccountID:   "ACC-HTTP-1",
			ExpectedPersonaRef:  "PER-COMMUNITY-SOFTWARE-ENGINEER",
			RequiredRoles:       []string{"engineer"},
			StorageProvider:     sessionStore,
			DisableRateLimit:    true,
			SkipMCPProbe:        true,
		})
		require.NoError(t, err)

		strictTS := httptest.NewUnstartedServer(strictSrv.Handler())
		strictTS.TLS = newHTTPAPIServerTLSConfig(t, strictSrv.HTTPServer().TLSConfig, store, root, projectID)
		strictTS.StartTLS()
		t.Cleanup(strictTS.Close)

		client := newMTLSClient(pair)
		pendingResp, err := client.Get(strictTS.URL + pathFeedPending + "?agent_id=worker-mtls-1&persona_ref=PER-COMMUNITY-SOFTWARE-ENGINEER")
		require.NoError(t, err)
		_ = pendingResp.Body.Close()
		assert.Equal(t, http.StatusOK, pendingResp.StatusCode)

		// Mismatched persona_ref in pending query is rejected with 403 Forbidden.
		badPendingResp, err := client.Get(strictTS.URL + pathFeedPending + "?agent_id=worker-mtls-1&persona_ref=PER-OTHER")
		require.NoError(t, err)
		_ = badPendingResp.Body.Close()
		assert.Equal(t, http.StatusForbidden, badPendingResp.StatusCode)

		// Mismatched persona_ref in ack payload is rejected with 403 Forbidden.
		spoofPersonaBody, err := json.Marshal(map[string]any{
			"in_reply_to": "AFE-EXT-1",
			"agent_id":    "worker-mtls-1",
			"persona_ref": "PER-OTHER",
			"summary":     "spoof",
		})
		require.NoError(t, err)
		spoofResp, err := client.Post(strictTS.URL+pathFeedAck, "application/json", bytes.NewReader(spoofPersonaBody))
		require.NoError(t, err)
		_ = spoofResp.Body.Close()
		assert.Equal(t, http.StatusForbidden, spoofResp.StatusCode)

		// Missing required role is rejected with 403 Forbidden.
		roleSrv, err := New(Config{
			ProjectRoot:         root,
			EnableProjectCAMTLS: true,
			RequireClientCert:   true,
			ExpectedProjectID:   projectID,
			RequiredRoles:       []string{"admin"},
			StorageProvider:     sessionStore,
			DisableRateLimit:    true,
			SkipMCPProbe:        true,
		})
		require.NoError(t, err)
		reqRole := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=worker-mtls-1", nil)
		reqRole.TLS = &tls.ConnectionState{
			HandshakeComplete: true,
			VerifiedChains:    [][]*x509.Certificate{{issued.Certificate}},
		}
		rrRole := httptest.NewRecorder()
		roleSrv.Handler().ServeHTTP(rrRole, reqRole)
		assert.Equal(t, http.StatusForbidden, rrRole.Code)

		// Mismatched ExpectedAccountID is rejected with 401 Unauthorized.
		accSrv, err := New(Config{
			ProjectRoot:         root,
			EnableProjectCAMTLS: true,
			RequireClientCert:   true,
			ExpectedAccountID:   "ACC-OTHER",
			StorageProvider:     sessionStore,
			DisableRateLimit:    true,
			SkipMCPProbe:        true,
		})
		require.NoError(t, err)
		rrAcc := httptest.NewRecorder()
		accSrv.Handler().ServeHTTP(rrAcc, reqRole)
		assert.Equal(t, http.StatusUnauthorized, rrAcc.Code)

		// Mismatched ExpectedPersonaRef is rejected with 401 Unauthorized.
		perSrv, err := New(Config{
			ProjectRoot:         root,
			EnableProjectCAMTLS: true,
			RequireClientCert:   true,
			ExpectedPersonaRef:  "PER-OTHER",
			StorageProvider:     sessionStore,
			DisableRateLimit:    true,
			SkipMCPProbe:        true,
		})
		require.NoError(t, err)
		rrPer := httptest.NewRecorder()
		perSrv.Handler().ServeHTTP(rrPer, reqRole)
		assert.Equal(t, http.StatusUnauthorized, rrPer.Code)
	})
}

func TestMTLSAuth_ProjectCACRLRevocation(t *testing.T) {
	root := t.TempDir()
	projectID := "PRJ-MTLS-CRL-001"
	accountID := "ACC-CRL-001"
	sessionID := "SES-CRL-001"

	store := secretstore.NewMemoryStore()
	caCert, err := pki.InitProjectCA(context.Background(), store, root, projectID)
	require.NoError(t, err)

	issued, err := pki.IssueAgentCert(context.Background(), store, root, pki.AgentCertRequest{
		ProjectID: projectID,
		AccountID: accountID,
		SeatID:    "worker-crl-1",
		SessionID: sessionID,
		Roles:     []string{"agent"},
		TTL:       2 * time.Hour,
	})
	require.NoError(t, err)

	secretKey, err := secretstore.FormatKey(projectID, pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey)
	require.NoError(t, err)
	caKeyPEM, err := store.Get(context.Background(), secretKey)
	require.NoError(t, err)
	block, _ := pem.Decode([]byte(caKeyPEM))
	require.NotNil(t, block)
	caKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	// Missing explicit CRL file fails closed at server creation.
	_, err = New(Config{
		ProjectRoot:         root,
		EnableProjectCAMTLS: true,
		RequireClientCert:   true,
		ProjectCACRLFile:    filepath.Join(t.TempDir(), "missing.crl"),
		DisableRateLimit:    true,
		SkipMCPProbe:        true,
	})
	require.Error(t, err)

	// Write empty PEM CRL initially -> request succeeds.
	crlPath := filepath.Join(t.TempDir(), "project.crl.pem")
	now := time.Now().UTC()
	emptyCRL, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(1),
		ThisUpdate: now.Add(-time.Minute),
		NextUpdate: now.Add(24 * time.Hour),
	}, caCert, caKey)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(crlPath, pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: emptyCRL}), paths.FilePerm644))

	srv, err := New(Config{
		ProjectRoot:         root,
		EnableProjectCAMTLS: true,
		RequireClientCert:   true,
		ProjectCACRLFile:    crlPath,
		DisableRateLimit:    true,
		SkipMCPProbe:        true,
	})
	require.NoError(t, err)

	req := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=worker-crl-1", nil)
	req.TLS = &tls.ConnectionState{
		HandshakeComplete: true,
		VerifiedChains:    [][]*x509.Certificate{{issued.Certificate}},
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	// Revoke the leaf serial in the CRL -> rejected with 401 before expiry.
	revokedCRL, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(2),
		ThisUpdate: now.Add(-time.Minute),
		NextUpdate: now.Add(24 * time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{
			{SerialNumber: issued.Certificate.SerialNumber, RevocationTime: now},
		},
	}, caCert, caKey)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(crlPath, pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: revokedCRL}), paths.FilePerm644))

	rrRevoked := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrRevoked, req)
	assert.Equal(t, http.StatusUnauthorized, rrRevoked.Code)
}
