package mcp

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
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func generateTestECDSAKey383(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return key
}

func issueTestMTLSBundle383(t *testing.T, dir string) (caFile, srvCert, srvKey, cliCert, cliKey string) {
	t.Helper()
	caKey := generateTestECDSAKey383(t)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "zqk-plan383-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	caFile = filepath.Join(dir, "ca.crt")
	require.NoError(t, fileutil.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), paths.FilePerm644))

	writePair := func(prefix string, tmpl *x509.Certificate) (string, string) {
		k := generateTestECDSAKey383(t)
		der, cErr := x509.CreateCertificate(rand.Reader, tmpl, caCert, &k.PublicKey, caKey)
		require.NoError(t, cErr)
		kDER, kErr := x509.MarshalECPrivateKey(k)
		require.NoError(t, kErr)
		cPath := filepath.Join(dir, prefix+".crt")
		kPath := filepath.Join(dir, prefix+".key")
		require.NoError(t, fileutil.WriteFile(cPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), paths.FilePerm644))
		require.NoError(t, fileutil.WriteFile(kPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kDER}), paths.FilePerm600))
		return cPath, kPath
	}

	srvCert, srvKey = writePair("server", &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	cliCert, cliKey = writePair("client", &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "ACC-PLAN383-CLIENT"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	return caFile, srvCert, srvKey, cliCert, cliKey
}

func seedMTLSClientAccount383(t *testing.T, root, accountID string) {
	t.Helper()
	require.NoError(t, paths.LayoutUnder(root).
		Dir(paths.ProcessDir, paths.DirPerm755).
		Dir(paths.ProcessAccountsDir, paths.DirPerm755).
		Err())
	doc := map[string]any{
		objects.FieldKeyID:            accountID,
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      accountID,
		objects.FieldKeyRoles:         []string{"developer"},
		objects.FieldKeyPermissions:   []string{"read:*", "write:*"},
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyRevoked:       false,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	rawYAML, err := yaml.Marshal(doc)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, accountID+".yaml"), rawYAML, paths.FilePerm644))
	idxBytes, err := json.Marshal(map[string]any{"mappings": map[string]string{accountID: accountID}})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, ".account.index"), idxBytes, paths.FilePerm644))
}

func TestMCPDaemon_FlagsAndSpecParity(t *testing.T) {
	cmd := NewDaemonCmd()
	for _, flagName := range []string{"tcp", "port", "tls-cert", "tls-key", "tls-ca"} {
		require.NotNil(t, cmd.Flags().Lookup(flagName), "mcp daemon missing --%s", flagName)
	}
	helpText := cmd.Long + "\n" + cmd.Example
	assert.Contains(t, helpText, "ZQK_MCP_TLS_CERT")
	assert.Contains(t, helpText, "ZQK_MCP_TLS_KEY")
	assert.Contains(t, helpText, "ZQK_MCP_TLS_CA")
}

func TestMCPDaemon_MTLSFromEnvVars(t *testing.T) {
	tempDir, cleanup := setupMCPTestProject(t)
	defer cleanup()

	seedMTLSClientAccount383(t, tempDir, "ACC-PLAN383-CLIENT")
	certDir := t.TempDir()
	caFile, srvCert, srvKey, cliCert, cliKey := issueTestMTLSBundle383(t, certDir)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	freeAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	t.Setenv(zqkenv.MCPTLSCert().Key, srvCert)
	t.Setenv(zqkenv.MCPTLSKey().Key, srvKey)
	t.Setenv(zqkenv.MCPTLSCA().Key, caFile)

	cmd := NewDaemonCmd()
	cmd.SetArgs([]string{"--tcp", freeAddr})
	setMCPCLIContext(t, cmd, tempDir, nil)

	errCh := make(chan error, 1)
	goroutinelabels.StartNamedGoroutine("mcp_daemon_mtls_env", "run daemon with mTLS env", func() {
		errCh <- cmd.Execute()
	})

	// Wait until mTLS listener accepts a verified mTLS client connection.
	clientTLS := mcp.ClientTLSOptions{CertFile: cliCert, KeyFile: cliKey, CAFile: caFile}
	testkit.Eventually(t, 5*time.Second, 25*time.Millisecond, func() bool {
		conn, dErr := mcp.DialTCP(context.Background(), freeAddr, clientTLS)
		if dErr != nil {
			return false
		}
		if cErr := conn.Close(); cErr != nil {
			t.Logf("mTLS probe conn close: %v", cErr)
		}
		return true
	})

	// Plaintext TCP dial must fail TLS handshake (proving daemon is NOT speaking plaintext).
	plainConn, pErr := net.DialTimeout("tcp", freeAddr, time.Second)
	require.NoError(t, pErr)
	if _, wErr := plainConn.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n")); wErr != nil {
		t.Logf("plaintext write failed as expected during TLS handshake rejection: %v", wErr)
	}
	require.NoError(t, plainConn.SetReadDeadline(time.Now().Add(500*time.Millisecond)))
	buf := make([]byte, 64)
	n, rErr := plainConn.Read(buf)
	assert.Error(t, rErr)
	if cErr := plainConn.Close(); cErr != nil {
		t.Logf("plaintext conn close: %v", cErr)
	}
	assert.NotContains(t, string(buf[:n]), `"jsonrpc"`)

	// Unauthenticated TLS client without client cert must also fail handshake.
	noCertConn, ncErr := tls.Dial("tcp", freeAddr, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
	if ncErr == nil {
		require.NoError(t, noCertConn.SetReadDeadline(time.Now().Add(500*time.Millisecond)))
		_, rErr := noCertConn.Read(buf)
		if cErr := noCertConn.Close(); cErr != nil {
			t.Logf("unauthenticated TLS conn close: %v", cErr)
		}
		assert.Error(t, rErr)
	}

	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))
	select {
	case dErr := <-errCh:
		require.NoError(t, dErr)
	case <-time.After(3 * time.Second):
		t.Fatal("mTLS daemon did not exit after SIGTERM")
	}
}

func TestHelperMCPDaemonBindErrSubprocess(t *testing.T) {
	if os.Getenv("ZQK_TEST_DAEMON_BIND_ERR_SUBPROCESS") != "1" {
		return
	}
	addr := os.Getenv("ZQK_TEST_DAEMON_BIND_ADDR")
	root := os.Getenv("ZQK_TEST_DAEMON_ROOT")
	cmd := NewDaemonCmd()
	cmd.SetArgs([]string{"--tcp", addr})
	setMCPCLIContext(t, cmd, root, nil)
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func TestMCPDaemon_BindErrorDiagnosticsToStderr(t *testing.T) {
	tempDir, cleanup := setupMCPTestProject(t)
	defer cleanup()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, ln.Close())
	}()
	occupiedAddr := ln.Addr().String()

	exe, err := os.Executable()
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sub := testkit.ManagedCommand(t, ctx, exe, "-test.run=^TestHelperMCPDaemonBindErrSubprocess$")
	sub.Env = append(os.Environ(),
		"ZQK_TEST_DAEMON_BIND_ERR_SUBPROCESS=1",
		"ZQK_TEST_DAEMON_BIND_ADDR="+occupiedAddr,
		"ZQK_TEST_DAEMON_ROOT="+tempDir,
	)
	var stdout, stderr bytes.Buffer
	sub.Stdout = &stdout
	sub.Stderr = &stderr

	runErr := sub.Run()
	require.Error(t, runErr, "expected non-zero exit on port collision")
	errOutput := stderr.String()
	assert.Contains(t, errOutput, occupiedAddr, "stderr must name the colliding address")
	assert.True(t, strings.Contains(errOutput, "address already in use") || strings.Contains(errOutput, "bind"),
		"stderr must surface bind error, got: %q", errOutput)
}

func TestMCPDaemon_PartialOrInvalidTLSEnvFailsClosed(t *testing.T) {
	tempDir, cleanup := setupMCPTestProject(t)
	defer cleanup()

	certDir := t.TempDir()
	caFile, srvCert, srvKey, _, _ := issueTestMTLSBundle383(t, certDir)
	badFile := filepath.Join(certDir, "not-a-pem.txt")
	require.NoError(t, fileutil.WriteFile(badFile, []byte("not pem"), paths.FilePerm600))

	cases := []struct {
		name string
		cert string
		key  string
		ca   string
		want string
	}{
		{name: "cert only", cert: srvCert, want: "both --tls-cert and --tls-key are required"},
		{name: "key only", key: srvKey, want: "both --tls-cert and --tls-key are required"},
		{name: "ca without cert/key", ca: caFile, want: "--tls-ca requires both --tls-cert and --tls-key"},
		{name: "invalid cert/key", cert: badFile, key: srvKey, want: "invalid TLS certificate/key pair"},
		{name: "invalid ca", cert: srvCert, key: srvKey, ca: badFile, want: "failed to parse TLS CA certificate"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(zqkenv.MCPTLSCert().Key, tc.cert)
			t.Setenv(zqkenv.MCPTLSKey().Key, tc.key)
			t.Setenv(zqkenv.MCPTLSCA().Key, tc.ca)

			cmd := NewDaemonCmd()
			cmd.SetArgs([]string{"--tcp", "127.0.0.1:0"})
			setMCPCLIContext(t, cmd, tempDir, nil)
			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
