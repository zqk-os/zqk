package pki

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/secretstore"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInitProjectCAAndLoad(t *testing.T) {
	ctx := context.Background()
	projectRoot := t.TempDir()
	projectID := "PRJ-TEST-001"
	store := secretstore.NewMemoryStore()

	caCert, err := InitProjectCA(ctx, store, projectRoot, projectID)
	require.NoError(t, err)
	require.NotNil(t, caCert)
	assert.True(t, caCert.IsCA)
	assert.Equal(t, x509.KeyUsageCertSign|x509.KeyUsageCRLSign, caCert.KeyUsage)

	// Public CA certificate must exist at .zqk/pki/ca.crt
	certPath := ProjectCACertPath(projectRoot)
	_, err = os.Stat(certPath)
	require.NoError(t, err)

	// No private key file should be written under .zqk/pki/
	entries, err := os.ReadDir(filepath.Dir(certPath))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "ca.crt", entries[0].Name())

	// Private key must be stored in SecretStore under pki/project_ca/key
	secretKey, err := secretstore.FormatKey(projectID, SecretNamespacePKI, SecretKeyProjectCAKey)
	require.NoError(t, err)
	keyPEM, err := store.Get(ctx, secretKey)
	require.NoError(t, err)
	assert.Contains(t, keyPEM, "EC PRIVATE KEY")

	loadedCert, pool, err := LoadProjectCA(projectRoot)
	require.NoError(t, err)
	require.NotNil(t, loadedCert)
	require.NotNil(t, pool)
	assert.Equal(t, caCert.SerialNumber, loadedCert.SerialNumber)
}

func TestIssueAndVerifyAgentCert(t *testing.T) {
	ctx := context.Background()
	projectRoot := t.TempDir()
	projectID := "PRJ-TEST-002"
	store := secretstore.NewMemoryStore()

	_, err := InitProjectCA(ctx, store, projectRoot, projectID)
	require.NoError(t, err)

	req := AgentCertRequest{
		ProjectID: projectID,
		AccountID: "ACC-123",
		SeatID:    "seat-worker-1",
		SessionID: "SES-456",
		Roles:     []string{"tpm", "worker", "tpm"},
		TTL:       2 * time.Hour,
	}

	issued, err := IssueAgentCert(ctx, store, projectRoot, req)
	require.NoError(t, err)
	require.NotNil(t, issued)
	require.NotNil(t, issued.Certificate)
	assert.NotEmpty(t, issued.CertPEM)
	assert.NotEmpty(t, issued.KeyPEM)

	// Ensure cert + key form a valid TLS keypair
	_, err = tls.X509KeyPair(issued.CertPEM, issued.KeyPEM)
	require.NoError(t, err)

	// Ensure String()/GoString() redacts private key material
	assert.Contains(t, issued.String(), secretstore.RedactedPlaceholder)
	assert.NotContains(t, issued.String(), "EC PRIVATE KEY")
	assert.NotContains(t, issued.GoString(), "EC PRIVATE KEY")

	// Verify SAN URIs
	var gotURIs []string
	for _, u := range issued.Certificate.URIs {
		gotURIs = append(gotURIs, u.String())
	}
	assert.Equal(t, []string{
		"zqk://account/ACC-123",
		"zqk://session/SES-456",
		"zqk://seat/seat-worker-1",
	}, gotURIs)

	// Verify claims parsing & CA chain verification
	claims, err := ParseAgentCertClaims(issued.Certificate)
	require.NoError(t, err)
	assert.Equal(t, AgentCertClaims{
		ProjectID: projectID,
		AccountID: "ACC-123",
		SeatID:    "seat-worker-1",
		SessionID: "SES-456",
		Roles:     []string{"tpm", "worker"},
	}, claims)

	_, pool, err := LoadProjectCA(projectRoot)
	require.NoError(t, err)

	verifiedClaims, err := VerifyAgentCert(issued.Certificate, pool, time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, claims, verifiedClaims)

	// Expired cert must be rejected
	_, err = VerifyAgentCert(issued.Certificate, pool, time.Now().UTC().Add(3*time.Hour))
	require.ErrorIs(t, err, ErrInvalidAgentCert)

	// Untrusted CA pool must be rejected
	otherRoot := t.TempDir()
	otherStore := secretstore.NewMemoryStore()
	_, err = InitProjectCA(ctx, otherStore, otherRoot, "PRJ-OTHER")
	require.NoError(t, err)
	_, otherPool, err := LoadProjectCA(otherRoot)
	require.NoError(t, err)

	_, err = VerifyAgentCert(issued.Certificate, otherPool, time.Now().UTC())
	require.ErrorIs(t, err, ErrInvalidAgentCert)
}

func TestIssueAgentCert_FailClosedMissingFieldsAndCA(t *testing.T) {
	ctx := context.Background()
	projectRoot := t.TempDir()
	projectID := "PRJ-TEST-003"
	store := secretstore.NewMemoryStore()

	// Missing CA key & cert
	_, err := IssueAgentCert(ctx, store, projectRoot, AgentCertRequest{
		ProjectID: projectID,
		AccountID: "ACC-1",
		SeatID:    "seat-1",
		SessionID: "SES-1",
	})
	require.ErrorIs(t, err, ErrMissingProjectCA)

	_, err = InitProjectCA(ctx, store, projectRoot, projectID)
	require.NoError(t, err)

	// Missing required fields
	cases := []struct {
		name string
		req  AgentCertRequest
	}{
		{
			name: "missing project_id",
			req:  AgentCertRequest{AccountID: "ACC-1", SeatID: "seat-1", SessionID: "SES-1"},
		},
		{
			name: "missing account_id",
			req:  AgentCertRequest{ProjectID: projectID, SeatID: "seat-1", SessionID: "SES-1"},
		},
		{
			name: "missing seat_id",
			req:  AgentCertRequest{ProjectID: projectID, AccountID: "ACC-1", SessionID: "SES-1"},
		},
		{
			name: "missing session_id",
			req:  AgentCertRequest{ProjectID: projectID, AccountID: "ACC-1", SeatID: "seat-1"},
		},
		{
			name: "negative ttl",
			req:  AgentCertRequest{ProjectID: projectID, AccountID: "ACC-1", SeatID: "seat-1", SessionID: "SES-1", TTL: -time.Second},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := IssueAgentCert(ctx, store, projectRoot, tc.req)
			require.ErrorIs(t, err, ErrInvalidCertRequest)
		})
	}

	// Missing CA key in store even when ca.crt exists on disk
	emptyStore := secretstore.NewMemoryStore()
	_, err = IssueAgentCert(ctx, emptyStore, projectRoot, AgentCertRequest{
		ProjectID: projectID,
		AccountID: "ACC-1",
		SeatID:    "seat-1",
		SessionID: "SES-1",
	})
	require.ErrorIs(t, err, ErrMissingProjectCA)
}

func TestParseAgentCertClaims_RejectsMissingOrMismatchedClaims(t *testing.T) {
	_, err := ParseAgentCertClaims(nil)
	require.ErrorIs(t, err, ErrInvalidAgentCert)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	exts, err := buildAgentExtensions("ACC-1", "worker", "SES-1", "PRJ-1", "")
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: "ACC-1"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		URIs: []*url.URL{
			{Scheme: "zqk", Host: "account", Path: "/ACC-DIFFERENT"},
			{Scheme: "zqk", Host: "session", Path: "/SES-1"},
			{Scheme: "zqk", Host: "seat", Path: "/seat-1"},
		},
		ExtraExtensions: exts,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	_, err = ParseAgentCertClaims(cert)
	require.ErrorIs(t, err, ErrInvalidAgentCert)
}

func TestIsCertRevoked(t *testing.T) {
	projectRoot := t.TempDir()

	// Missing revoked.json -> false, nil.
	revoked, err := IsCertRevoked(projectRoot, "SES-1", "12345")
	require.NoError(t, err)
	assert.False(t, revoked)

	// Empty projectRoot -> false, nil.
	revoked, err = IsCertRevoked("", "SES-1", "12345")
	require.NoError(t, err)
	assert.False(t, revoked)

	// Write revoked.json with a session entry and a serial entry.
	revPath := RevocationListPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(revPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(revPath, []byte(`{
  "entries": [
    {"session_id": "SES-REV-1", "revoked_at": "2027-01-01T00:00:00Z"},
    {"serial": "998877", "revoked_at": "2027-01-01T00:00:00Z"}
  ]
}`), paths.FilePerm644))

	revoked, err = IsCertRevoked(projectRoot, "SES-REV-1", "111")
	require.NoError(t, err)
	assert.True(t, revoked)

	revoked, err = IsCertRevoked(projectRoot, "SES-ACTIVE", "998877")
	require.NoError(t, err)
	assert.True(t, revoked)

	revoked, err = IsCertRevoked(projectRoot, "SES-ACTIVE", "111")
	require.NoError(t, err)
	assert.False(t, revoked)

	// Corrupt revoked.json -> fail closed with error.
	require.NoError(t, fileutil.WriteFile(revPath, []byte(`{invalid-json`), paths.FilePerm644))
	_, err = IsCertRevoked(projectRoot, "SES-ACTIVE", "111")
	require.Error(t, err)
}

func TestIssueAndVerifyAgentCert_WithPersonaRef(t *testing.T) {
	ctx := context.Background()
	projectRoot := t.TempDir()
	projectID := "PRJ-PERSONA-001"
	store := secretstore.NewMemoryStore()

	_, err := InitProjectCA(ctx, store, projectRoot, projectID)
	require.NoError(t, err)

	issued, err := IssueAgentCert(ctx, store, projectRoot, AgentCertRequest{
		ProjectID:  projectID,
		AccountID:  "ACC-999",
		SeatID:     "seat-persona-1",
		SessionID:  "SES-999",
		PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		Roles:      []string{"engineer"},
	})
	require.NoError(t, err)

	_, pool, err := LoadProjectCA(projectRoot)
	require.NoError(t, err)
	claims, err := VerifyAgentCert(issued.Certificate, pool, time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", claims.PersonaRef)
	assert.Equal(t, []string{"engineer"}, claims.Roles)

	// Invalid persona_ref rejected on issuance.
	_, err = IssueAgentCert(ctx, store, projectRoot, AgentCertRequest{
		ProjectID:  projectID,
		AccountID:  "ACC-999",
		SeatID:     "seat-persona-1",
		SessionID:  "SES-999",
		PersonaRef: "PER/INVALID",
	})
	require.ErrorIs(t, err, ErrInvalidCertRequest)

	// Mismatched SAN vs OID persona_ref rejected on ParseAgentCertClaims.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	exts, err := buildAgentExtensions("ACC-1", "worker", "SES-1", "PRJ-1", "PER-OID")
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(77),
		Subject:      pkix.Name{CommonName: "ACC-1"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		URIs: []*url.URL{
			{Scheme: "zqk", Host: "account", Path: "/ACC-1"},
			{Scheme: "zqk", Host: "session", Path: "/SES-1"},
			{Scheme: "zqk", Host: "seat", Path: "/seat-1"},
			{Scheme: "zqk", Host: "persona", Path: "/PER-SAN-OTHER"},
		},
		ExtraExtensions: exts,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	_, err = ParseAgentCertClaims(cert)
	require.ErrorIs(t, err, ErrInvalidAgentCert)
}

func TestLoadProjectRevocations_JSONAndX509CRL(t *testing.T) {
	ctx := context.Background()
	projectRoot := t.TempDir()
	projectID := "PRJ-CRL-001"
	store := secretstore.NewMemoryStore()

	caCert, err := InitProjectCA(ctx, store, projectRoot, projectID)
	require.NoError(t, err)

	secretKey, err := secretstore.FormatKey(projectID, SecretNamespacePKI, SecretKeyProjectCAKey)
	require.NoError(t, err)
	caKeyPEM, err := store.Get(ctx, secretKey)
	require.NoError(t, err)
	block, _ := pem.Decode([]byte(caKeyPEM))
	require.NotNil(t, block)
	caKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	// 1. Missing explicit CRL file -> fail closed.
	missingCRL := filepath.Join(t.TempDir(), "missing.crl")
	_, err = LoadProjectRevocations(missingCRL)
	require.Error(t, err)
	_, err = IsCertRevokedWithCRL(projectRoot, missingCRL, "SES-1", "100")
	require.Error(t, err)

	// 2. X.509 PEM CRL revokes serial 424242.
	now := time.Now().UTC()
	crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(1),
		ThisUpdate: now.Add(-time.Minute),
		NextUpdate: now.Add(24 * time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{
			{SerialNumber: big.NewInt(424242), RevocationTime: now},
		},
	}, caCert, caKey)
	require.NoError(t, err)

	crlPEMPath := filepath.Join(t.TempDir(), "ca.crl.pem")
	crlPEM := pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crlDER})
	require.NoError(t, fileutil.WriteFile(crlPEMPath, crlPEM, paths.FilePerm644))

	revoked, err := IsCertRevokedWithCRL(projectRoot, crlPEMPath, "SES-ACTIVE", "424242")
	require.NoError(t, err)
	assert.True(t, revoked)

	revoked, err = IsCertRevokedWithCRL(projectRoot, crlPEMPath, "SES-ACTIVE", "999999")
	require.NoError(t, err)
	assert.False(t, revoked)

	// 3. X.509 DER CRL also supported.
	crlDERPath := filepath.Join(t.TempDir(), "ca.crl.der")
	require.NoError(t, fileutil.WriteFile(crlDERPath, crlDER, paths.FilePerm644))
	revoked, err = IsCertRevokedWithCRL(projectRoot, crlDERPath, "SES-ACTIVE", "424242")
	require.NoError(t, err)
	assert.True(t, revoked)

	// 4. Corrupt CRL file -> fail closed.
	corruptCRL := filepath.Join(t.TempDir(), "corrupt.crl")
	require.NoError(t, fileutil.WriteFile(corruptCRL, []byte("not-a-crl-or-json"), paths.FilePerm644))
	_, err = LoadProjectRevocations(corruptCRL)
	require.Error(t, err)
}
