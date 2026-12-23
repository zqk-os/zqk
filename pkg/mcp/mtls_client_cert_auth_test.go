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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type mtlsTestCA struct {
	cert     *x509.Certificate
	key      *ecdsa.PrivateKey
	certPEM  []byte
	certFile string
	pool     *x509.CertPool
	serial   int64
}

type mtlsClientCertSpec struct {
	commonName     string
	uris           []string
	dnsNames       []string
	emailAddresses []string
}

type mtlsAccountSpec struct {
	id          string
	username    string
	email       string
	status      string
	revoked     bool
	roles       []string
	permissions []string
}

func newMTLSTestCA(t *testing.T, dir, cn string) *mtlsTestCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	certFile := filepath.Join(dir, strings.ReplaceAll(strings.ToLower(cn), " ", "_")+"_ca.crt")
	require.NoError(t, fileutil.WriteFile(certFile, certPEM, paths.FilePerm644))

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(certPEM))

	return &mtlsTestCA{
		cert:     cert,
		key:      key,
		certPEM:  certPEM,
		certFile: certFile,
		pool:     pool,
		serial:   10,
	}
}

func (ca *mtlsTestCA) issueServerCertFiles(t *testing.T, dir string) (string, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	ca.serial++
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(ca.serial),
		Subject:      pkix.Name{CommonName: "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)

	certFile := filepath.Join(dir, "server.crt")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NoError(t, fileutil.WriteFile(certFile, certPEM, paths.FilePerm644))

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	keyFile := filepath.Join(dir, "server.key")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	require.NoError(t, fileutil.WriteFile(keyFile, keyPEM, paths.FilePerm600))

	return certFile, keyFile
}

func (ca *mtlsTestCA) issueClientCert(t *testing.T, spec mtlsClientCertSpec) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	var parsedURIs []*url.URL
	for _, rawURI := range spec.uris {
		u, parseErr := url.Parse(rawURI)
		require.NoError(t, parseErr)
		parsedURIs = append(parsedURIs, u)
	}

	ca.serial++
	tmpl := &x509.Certificate{
		SerialNumber:   big.NewInt(ca.serial),
		Subject:        pkix.Name{CommonName: spec.commonName},
		URIs:           parsedURIs,
		DNSNames:       spec.dnsNames,
		EmailAddresses: spec.emailAddresses,
		NotBefore:      time.Now().Add(-1 * time.Hour),
		NotAfter:       time.Now().Add(24 * time.Hour),
		KeyUsage:       x509.KeyUsageDigitalSignature,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	return pair
}

func seedMTLSAccounts(t *testing.T, root string, accounts []mtlsAccountSpec) {
	t.Helper()

	require.NoError(t, paths.LayoutUnder(root).
		Dir(paths.ProcessDir, paths.DirPerm755).
		Dir(paths.ProcessAccountsDir, paths.DirPerm755).
		Err())

	mappings := make(map[string]string, len(accounts))
	for _, acc := range accounts {
		mappings[acc.id] = acc.id
		username := acc.username
		if username == emptyValue {
			username = acc.id
		}
		doc := map[string]any{
			objects.FieldKeyID:            acc.id,
			objects.FieldKeyKind:          "account",
			objects.FieldKeyUsername:      username,
			objects.FieldKeyRoles:         acc.roles,
			objects.FieldKeyPermissions:   acc.permissions,
			objects.FieldKeyStatus:        acc.status,
			objects.FieldKeyRevoked:       acc.revoked,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}
		if acc.email != emptyValue {
			doc[objects.FieldKeyEmail] = acc.email
		}
		rawYAML, err := yaml.Marshal(doc)
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(
			filepath.Join(root, paths.ProcessAccountsDir, acc.id+".yaml"),
			rawYAML,
			paths.FilePerm644,
		))
	}

	idxBytes, err := json.Marshal(map[string]any{"mappings": mappings})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(root, paths.ProcessAccountsDir, ".account.index"),
		idxBytes,
		paths.FilePerm644,
	))
}

func reserveEphemeralLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

func startMTLSTestServer(t *testing.T, root string, ca *mtlsTestCA, serverCertFile, serverKeyFile string) (*Server, string) {
	t.Helper()

	s := NewServer()
	s.SetProjectRoot(root)
	s.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	cfg := &ServerConfig{}
	cfg.MCPServer.Tools.Profile = ToolProfileFull
	s.SetConfig(cfg)
	require.NoError(t, s.SetToolProfile(ToolProfileFull))
	s.RegisterTool("mtls_whoami", "Return authenticated security context identity for verification", nil, func(ctx context.Context, _ map[string]any) (any, error) {
		secCtx := s.effectiveSecurityContext(ctx)
		if secCtx == nil {
			return map[string]any{"account_id": ""}, nil
		}
		return map[string]any{
			"account_id":  secCtx.AccountID,
			"roles":       secCtx.Roles,
			"permissions": secCtx.Permissions,
		}, nil
	})

	addr := reserveEphemeralLoopbackAddr(t)
	serveErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_mcp_mtls_server", "run hermetic MCP mTLS server").
		StartSimple(func() {
			serveErrCh <- s.ServeMTLS(addr, serverCertFile, serverKeyFile, ca.certFile)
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
	return s, addr
}

func dialMTLSClient(t *testing.T, addr string, caPool *x509.CertPool, clientCert tls.Certificate) *tls.Conn {
	t.Helper()

	tlsCfg := &tls.Config{
		RootCAs:      caPool,
		Certificates: []tls.Certificate{clientCert},
		ServerName:   "localhost",
		MinVersion:   tls.VersionTLS13,
	}
	var conn *tls.Conn
	testkit.Eventually(t, 2*time.Second, 10*time.Millisecond, func() bool {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 200 * time.Millisecond}, "tcp", addr, tlsCfg)
		if err != nil {
			return false
		}
		conn = c
		return true
	})
	require.NotNil(t, conn)
	t.Cleanup(func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("close mTLS client conn: %v", err)
		}
	})
	return conn
}

func sendJSONRPCRequest(t *testing.T, conn net.Conn, reader *bufio.Reader, id int, method string, params any) map[string]any {
	t.Helper()

	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	payload, err := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     id,
		objects.FieldKeyMethod: method,
		"params":               params,
	})
	require.NoError(t, err)

	_, err = conn.Write(append(payload, '\n'))
	require.NoError(t, err)

	line, err := reader.ReadBytes('\n')
	require.NoError(t, err)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(line, &resp))
	return resp
}

func assertUnauthenticatedResponse(t *testing.T, resp map[string]any) {
	t.Helper()
	errObj, ok := resp["error"].(map[string]any)
	require.True(t, ok, "expected JSON-RPC error object, got: %#v", resp)
	code, _ := errObj["code"].(float64)
	assert.Equal(t, Unauthenticated, int(code), "expected Unauthenticated (%d), got error: %#v", Unauthenticated, errObj)
}

func mustParseTestURI(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func runMTLSStaticValidIdentitySubtests(t *testing.T) {
	t.Helper()
	validCases := []struct {
		name string
		leaf *x509.Certificate
		want string
	}{
		{
			name: "cn_trimmed",
			leaf: &x509.Certificate{Subject: pkix.Name{CommonName: "  ACC-STATIC-CN  "}},
			want: "ACC-STATIC-CN",
		},
		{
			name: "san_zqk_uri_only",
			leaf: &x509.Certificate{URIs: []*url.URL{mustParseTestURI(t, "zqk://account/ACC-STATIC-URI")}},
			want: "ACC-STATIC-URI",
		},
		{
			name: "san_spiffe_uri_only",
			leaf: &x509.Certificate{URIs: []*url.URL{mustParseTestURI(t, "spiffe://corp.example/ns/ci/account/ACC-STATIC-SPIFFE")}},
			want: "ACC-STATIC-SPIFFE",
		},
		{
			name: "matching_san_uri_and_cn",
			leaf: &x509.Certificate{
				Subject: pkix.Name{CommonName: "ACC-STATIC-MATCH"},
				URIs:    []*url.URL{mustParseTestURI(t, "zqk://account/ACC-STATIC-MATCH")},
			},
			want: "ACC-STATIC-MATCH",
		},
		{
			name: "host_dns_san_ignored_with_account_cn",
			leaf: &x509.Certificate{
				Subject:  pkix.Name{CommonName: "ACC-STATIC-HOST"},
				DNSNames: []string{"worker-01.internal"},
			},
			want: "ACC-STATIC-HOST",
		},
		{
			name: "account_dns_san",
			leaf: &x509.Certificate{DNSNames: []string{"ACC-STATIC-DNS"}},
			want: "ACC-STATIC-DNS",
		},
		{
			name: "email_san_only",
			leaf: &x509.Certificate{EmailAddresses: []string{"worker@example.com"}},
			want: "worker@example.com",
		},
	}

	for _, tc := range validCases {
		t.Run("static_floor_valid_"+tc.name, func(t *testing.T) {
			state := &tls.ConnectionState{
				HandshakeComplete: true,
				VerifiedChains:    [][]*x509.Certificate{{tc.leaf}},
			}
			got, err := extractVerifiedMTLSIdentity(state)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func runMTLSStaticInvalidIdentitySubtests(t *testing.T) {
	t.Helper()
	invalidCases := []struct {
		name        string
		state       *tls.ConnectionState
		errContains string
	}{
		{
			name:        "nil_tls_state",
			state:       nil,
			errContains: "no verified mTLS client certificate",
		},
		{
			name: "incomplete_handshake",
			state: &tls.ConnectionState{
				HandshakeComplete: false,
				VerifiedChains:    [][]*x509.Certificate{{{Subject: pkix.Name{CommonName: "ACC-A"}}}},
			},
			errContains: "no verified mTLS client certificate",
		},
		{
			name: "unverified_peer_cert_empty_verified_chains",
			state: &tls.ConnectionState{
				HandshakeComplete: true,
				PeerCertificates:  []*x509.Certificate{{Subject: pkix.Name{CommonName: "ACC-A"}}},
				VerifiedChains:    nil,
			},
			errContains: "no verified mTLS client certificate",
		},
		{
			name: "conflicting_san_uri_and_cn",
			state: &tls.ConnectionState{
				HandshakeComplete: true,
				VerifiedChains: [][]*x509.Certificate{{
					{
						Subject: pkix.Name{CommonName: "ACC-B"},
						URIs:    []*url.URL{mustParseTestURI(t, "zqk://account/ACC-A")},
					},
				}},
			},
			errContains: "ambiguous",
		},
		{
			name: "conflicting_multiple_san_uris",
			state: &tls.ConnectionState{
				HandshakeComplete: true,
				VerifiedChains: [][]*x509.Certificate{{
					{
						URIs: []*url.URL{
							mustParseTestURI(t, "zqk://account/ACC-A"),
							mustParseTestURI(t, "spiffe://mesh/account/ACC-B"),
						},
					},
				}},
			},
			errContains: "ambiguous",
		},
		{
			name: "conflicting_account_dns_and_cn",
			state: &tls.ConnectionState{
				HandshakeComplete: true,
				VerifiedChains: [][]*x509.Certificate{{
					{
						Subject:  pkix.Name{CommonName: "ACC-B"},
						DNSNames: []string{"ACC-A"},
					},
				}},
			},
			errContains: "ambiguous",
		},
		{
			name: "malformed_zqk_san_uri",
			state: &tls.ConnectionState{
				HandshakeComplete: true,
				VerifiedChains: [][]*x509.Certificate{{
					{URIs: []*url.URL{mustParseTestURI(t, "zqk://account/ACC-A/extra")}},
				}},
			},
			errContains: "malformed",
		},
		{
			name: "empty_identity",
			state: &tls.ConnectionState{
				HandshakeComplete: true,
				VerifiedChains:    [][]*x509.Certificate{{{}}},
			},
			errContains: "no usable account identity",
		},
	}

	for _, tc := range invalidCases {
		t.Run("static_floor_invalid_"+tc.name, func(t *testing.T) {
			got, err := extractVerifiedMTLSIdentity(tc.state)
			require.Error(t, err)
			assert.Empty(t, got)
			assert.Contains(t, err.Error(), tc.errContains)
		})
	}
}

func runMTLSStaticAuthUnitSubtest(t *testing.T) {
	t.Helper()
	t.Run("static_floor_authenticate_from_verified_mtls_unit", func(t *testing.T) {
		root := t.TempDir()
		seedMTLSAccounts(t, root, []mtlsAccountSpec{
			{
				id:          "ACC-UNIT-ACTIVE",
				status:      objects.ObjectStatusActive,
				roles:       []string{"viewer"},
				permissions: []string{"read:*"},
			},
			{
				id:     "ACC-UNIT-SUSPENDED",
				status: "suspended",
				roles:  []string{"viewer"},
			},
		})

		s := NewServer()
		s.SetProjectRoot(root)

		_, _, handled, err := s.authenticateFromVerifiedMTLS(context.Background(), map[string]any{}, InitializeParams{})
		assert.False(t, handled)
		assert.NoError(t, err)

		cs := newMCPConnectionState()
		cs.setTLSConnectionState(&tls.ConnectionState{
			HandshakeComplete: true,
			VerifiedChains:    [][]*x509.Certificate{{{Subject: pkix.Name{CommonName: "ACC-UNIT-ACTIVE"}}}},
		})
		ctx := withMCPConnectionState(context.Background(), cs)
		clientInfo := map[string]any{
			clientInfoRoles:       []any{"admin"},
			clientInfoPermissions: []any{"write:*", "delete:*"},
		}
		authedInfo, accID, handled, err := s.authenticateFromVerifiedMTLS(ctx, clientInfo, InitializeParams{})
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, "ACC-UNIT-ACTIVE", accID)
		assert.Equal(t, []any{"viewer"}, authedInfo[clientInfoRoles])
		assert.Equal(t, []any{"read:*"}, authedInfo[clientInfoPermissions])

		csSuspended := newMCPConnectionState()
		csSuspended.setTLSConnectionState(&tls.ConnectionState{
			HandshakeComplete: true,
			VerifiedChains:    [][]*x509.Certificate{{{Subject: pkix.Name{CommonName: "ACC-UNIT-SUSPENDED"}}}},
		})
		_, _, handled, err = s.authenticateFromVerifiedMTLS(withMCPConnectionState(context.Background(), csSuspended), map[string]any{}, InitializeParams{})
		assert.True(t, handled)
		var rpcErr *JSONRPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, Unauthenticated, rpcErr.Code)
	})
}

func runMTLSOperationalSubtests(t *testing.T, addr string, ca *mtlsTestCA) {
	t.Helper()

	cases := []struct {
		name        string
		certSpec    mtlsClientCertSpec
		caps        map[string]any
		wantAccount string
		wantRole    string
	}{
		{
			name:        "keyless_cn_cert_without_token_or_signing_key",
			certSpec:    mtlsClientCertSpec{commonName: "ACC-MTLS-WORKER", dnsNames: []string{"remote-pod.cluster.local"}},
			caps:        map[string]any{"roles": []string{"admin"}, "permissions": []string{"write:*"}},
			wantAccount: "ACC-MTLS-WORKER",
			wantRole:    "viewer",
		},
		{
			name:        "keyless_zqk_san_uri_cert",
			certSpec:    mtlsClientCertSpec{uris: []string{"zqk://account/ACC-MTLS-URI"}},
			caps:        map[string]any{},
			wantAccount: "ACC-MTLS-URI",
			wantRole:    "developer",
		},
		{
			name:        "keyless_spiffe_san_uri_cert_with_matching_account_id",
			certSpec:    mtlsClientCertSpec{uris: []string{"spiffe://zqk.local/ns/runners/account/ACC-MTLS-SPIFFE"}},
			caps:        map[string]any{"account_id": "ACC-MTLS-SPIFFE"},
			wantAccount: "ACC-MTLS-SPIFFE",
			wantRole:    "viewer",
		},
	}

	for _, tc := range cases {
		t.Run("operational_"+tc.name, func(t *testing.T) {
			cert := ca.issueClientCert(t, tc.certSpec)
			conn := dialMTLSClient(t, addr, ca.pool, cert)
			reader := bufio.NewReader(conn)

			initResp := sendJSONRPCRequest(t, conn, reader, 1, "initialize", map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    tc.caps,
				"clientInfo":      map[string]any{"name": "remote-container-agent", "version": "1.0"},
			})
			require.Nil(t, initResp["error"], "expected mTLS initialize to succeed, got: %#v", initResp)

			toolResp := sendJSONRPCRequest(t, conn, reader, 2, "tools/call", map[string]any{
				objects.FieldKeyName: "mtls_whoami",
				"arguments":          map[string]any{},
			})
			require.Nil(t, toolResp["error"], "expected mtls_whoami tool call to succeed, got: %#v", toolResp)

			rawResp, err := json.Marshal(toolResp)
			require.NoError(t, err)
			assert.Contains(t, string(rawResp), tc.wantAccount)
			assert.Contains(t, string(rawResp), tc.wantRole)
			if tc.wantRole == "viewer" {
				denyResp := sendJSONRPCRequest(t, conn, reader, 3, "tools/call", map[string]any{
					objects.FieldKeyName: GetToolName(observerRegisterToolSuffix),
					"arguments": map[string]any{
						"account_id": "ACC-ESCALATED",
						"roles":      []string{"admin"},
					},
				})
				rawDeny, marshalErr := json.Marshal(denyResp)
				require.NoError(t, marshalErr)
				assert.Contains(t, string(rawDeny), "Permission denied")
			}
		})
	}
}

func runMTLSNegativeCertRejectionSubtests(t *testing.T, addr string, ca *mtlsTestCA) {
	t.Helper()

	t.Run("negative_untrusted_ca_client_cert_rejected", func(t *testing.T) {
		rogueCA := newMTLSTestCA(t, t.TempDir(), "Rogue Untrusted CA")
		rogueCert := rogueCA.issueClientCert(t, mtlsClientCertSpec{commonName: "ACC-MTLS-WORKER"})

		tlsCfg := &tls.Config{
			RootCAs:      ca.pool,
			Certificates: []tls.Certificate{rogueCert},
			ServerName:   "localhost",
			MinVersion:   tls.VersionTLS13,
		}
		conn, dialErr := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", addr, tlsCfg)
		if dialErr == nil {
			defer func() {
				if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) && !isBrokenPipeError(closeErr) {
					t.Errorf("close rogue conn: %v", closeErr)
				}
			}()
			require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
			_, writeErr := conn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"rogue","version":"1.0"}}}` + "\n"))
			buf := make([]byte, 256)
			_, readErr := conn.Read(buf)
			require.True(t, writeErr != nil || readErr != nil, "expected rogue-CA client certificate to fail TLS verification")
		}
	})

	rejectCases := []struct {
		name     string
		certSpec mtlsClientCertSpec
		caps     map[string]any
	}{
		{
			name:     "unknown_account_in_ca_signed_cert",
			certSpec: mtlsClientCertSpec{commonName: "ACC-MTLS-UNKNOWN-999"},
			caps:     map[string]any{},
		},
		{
			name:     "revoked_account_in_ca_signed_cert",
			certSpec: mtlsClientCertSpec{commonName: "ACC-MTLS-REVOKED"},
			caps:     map[string]any{},
		},
		{
			name:     "inactive_account_in_ca_signed_cert",
			certSpec: mtlsClientCertSpec{commonName: "ACC-MTLS-INACTIVE"},
			caps:     map[string]any{},
		},
		{
			name:     "confused_deputy_account_id_mismatch",
			certSpec: mtlsClientCertSpec{commonName: "ACC-MTLS-WORKER"},
			caps:     map[string]any{"account_id": "ACC-MTLS-ADMIN"},
		},
		{
			name:     "confused_deputy_camelCase_accountId_mismatch",
			certSpec: mtlsClientCertSpec{commonName: "ACC-MTLS-WORKER"},
			caps:     map[string]any{"accountId": "ACC-MTLS-ADMIN"},
		},
		{
			name: "conflicting_san_uri_and_cn_in_ca_signed_cert",
			certSpec: mtlsClientCertSpec{
				commonName: "ACC-MTLS-ADMIN",
				uris:       []string{"zqk://account/ACC-MTLS-WORKER"},
			},
			caps: map[string]any{},
		},
	}

	for _, tc := range rejectCases {
		t.Run("negative_"+tc.name, func(t *testing.T) {
			cert := ca.issueClientCert(t, tc.certSpec)
			conn := dialMTLSClient(t, addr, ca.pool, cert)
			reader := bufio.NewReader(conn)

			initResp := sendJSONRPCRequest(t, conn, reader, 1, "initialize", map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    tc.caps,
				"clientInfo":      map[string]any{"name": "remote-client", "version": "1.0"},
			})
			assertUnauthenticatedResponse(t, initResp)

			toolResp := sendJSONRPCRequest(t, conn, reader, 2, "tools/call", map[string]any{
				objects.FieldKeyName: "mtls_whoami",
				"arguments":          map[string]any{},
			})
			assertUnauthenticatedResponse(t, toolResp)
		})
	}
}

func runMTLSNegativeNonMTLSSubtests(t *testing.T, root string, ca *mtlsTestCA, serverCertFile, serverKeyFile string) {
	t.Helper()

	t.Run("negative_plain_tcp_bare_account_id_still_rejected", func(t *testing.T) {
		plainServer := NewServer()
		plainServer.SetProjectRoot(root)
		plainAddr := reserveEphemeralLoopbackAddr(t)
		plainErrCh := make(chan error, 1)
		goroutinelabels.NewGoroutine("test_mcp_plain_tcp_neg", "run plain TCP negative test server").
			StartSimple(func() {
				plainErrCh <- plainServer.ServeTCP(plainAddr)
			})
		t.Cleanup(func() {
			plainServer.RequestProcessShutdown("test complete")
			select {
			case err := <-plainErrCh:
				assert.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Errorf("ServeTCP did not exit cleanly")
			}
		})

		conn := dialLoopbackTCP(t, plainAddr)
		t.Cleanup(func() {
			if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				t.Errorf("close plain TCP conn: %v", closeErr)
			}
		})
		reader := bufio.NewReader(conn)
		initResp := sendJSONRPCRequest(t, conn, reader, 1, "initialize", map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"account_id": "ACC-MTLS-WORKER"},
			"clientInfo":      map[string]any{"name": "plain-tcp-client", "version": "1.0"},
		})
		assertUnauthenticatedResponse(t, initResp)
	})

	t.Run("negative_unilateral_tls_without_client_cert_still_rejected", func(t *testing.T) {
		tlsServer := NewServer()
		tlsServer.SetProjectRoot(root)
		tlsAddr := reserveEphemeralLoopbackAddr(t)
		tlsErrCh := make(chan error, 1)
		goroutinelabels.NewGoroutine("test_mcp_unilateral_tls_neg", "run unilateral TLS negative test server").
			StartSimple(func() {
				tlsErrCh <- tlsServer.ServeTLS(tlsAddr, serverCertFile, serverKeyFile)
			})
		t.Cleanup(func() {
			tlsServer.RequestProcessShutdown("test complete")
			select {
			case err := <-tlsErrCh:
				assert.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Errorf("ServeTLS did not exit cleanly")
			}
		})

		probe := dialLoopbackTCP(t, tlsAddr)
		require.NoError(t, probe.Close())

		tlsCfg := &tls.Config{RootCAs: ca.pool, ServerName: "localhost", MinVersion: tls.VersionTLS13}
		var conn *tls.Conn
		testkit.Eventually(t, 2*time.Second, 10*time.Millisecond, func() bool {
			c, err := tls.DialWithDialer(&net.Dialer{Timeout: 200 * time.Millisecond}, "tcp", tlsAddr, tlsCfg)
			if err != nil {
				return false
			}
			conn = c
			return true
		})
		require.NotNil(t, conn)
		t.Cleanup(func() {
			if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				t.Errorf("close unilateral TLS conn: %v", closeErr)
			}
		})

		reader := bufio.NewReader(conn)
		initResp := sendJSONRPCRequest(t, conn, reader, 1, "initialize", map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"account_id": "ACC-MTLS-WORKER"},
			"clientInfo":      map[string]any{"name": "unilateral-tls-client", "version": "1.0"},
		})
		assertUnauthenticatedResponse(t, initResp)
	})
}

// TestMCPServer_MTLSClientCertAuth verifies the Three-Fold Proof for verified mTLS peer
// certificate authentication on multiClient MCP TCP listeners (GitHub #3153).
func TestMCPServer_MTLSClientCertAuth(t *testing.T) {
	runMTLSStaticValidIdentitySubtests(t)
	runMTLSStaticInvalidIdentitySubtests(t)
	runMTLSStaticAuthUnitSubtest(t)

	root := t.TempDir()
	seedMTLSAccounts(t, root, []mtlsAccountSpec{
		{
			id:          "ACC-MTLS-WORKER",
			status:      objects.ObjectStatusActive,
			roles:       []string{"viewer"},
			permissions: []string{"read:*"},
		},
		{
			id:          "ACC-MTLS-URI",
			status:      objects.ObjectStatusActive,
			roles:       []string{"developer"},
			permissions: []string{"read:*", "write:*"},
		},
		{
			id:          "ACC-MTLS-SPIFFE",
			status:      objects.ObjectStatusActive,
			roles:       []string{"viewer"},
			permissions: []string{"read:*"},
		},
		{
			id:          "ACC-MTLS-ADMIN",
			status:      objects.ObjectStatusActive,
			roles:       []string{"admin"},
			permissions: []string{"read:*", "write:*", "delete:*"},
		},
		{
			id:          "ACC-MTLS-REVOKED",
			status:      objects.ObjectStatusActive,
			revoked:     true,
			roles:       []string{"viewer"},
			permissions: []string{"read:*"},
		},
		{
			id:          "ACC-MTLS-INACTIVE",
			status:      "retired",
			roles:       []string{"viewer"},
			permissions: []string{"read:*"},
		},
	})

	pkiDir := t.TempDir()
	ca := newMTLSTestCA(t, pkiDir, "ZQK MCP mTLS Test CA")
	serverCertFile, serverKeyFile := ca.issueServerCertFiles(t, pkiDir)
	_, addr := startMTLSTestServer(t, root, ca, serverCertFile, serverKeyFile)

	runMTLSOperationalSubtests(t, addr, ca)
	runMTLSNegativeCertRejectionSubtests(t, addr, ca)
	runMTLSNegativeNonMTLSSubtests(t, root, ca, serverCertFile, serverKeyFile)
}
