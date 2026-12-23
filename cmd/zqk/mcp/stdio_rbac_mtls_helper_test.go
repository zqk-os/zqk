package mcp

import (
	"bufio"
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
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type rbacTestMTLSBundle struct {
	caFile     string
	serverCert string
	serverKey  string
	clientCert tls.Certificate
	caPool     *x509.CertPool
}

func generateRBACTestMTLSBundle(t *testing.T, dir, accountID string) rbacTestMTLSBundle {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RBAC Test CA"},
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
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caFile := filepath.Join(dir, "ca.crt")
	require.NoError(t, fileutil.WriteFile(caFile, caPEM, paths.FilePerm644))
	caPool := x509.NewCertPool()
	require.True(t, caPool.AppendCertsFromPEM(caPEM))

	srvCert, srvKey := writeSignedMTLSLeaf(t, dir, "server", caCert, caKey, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	uri, err := url.Parse("zqk://account/" + accountID)
	require.NoError(t, err)
	cliCertPath, cliKeyPath := writeSignedMTLSLeaf(t, dir, "client", caCert, caKey, &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: accountID},
		URIs:         []*url.URL{uri},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	clientCert, err := tls.LoadX509KeyPair(cliCertPath, cliKeyPath)
	require.NoError(t, err)
	return rbacTestMTLSBundle{
		caFile:     caFile,
		serverCert: srvCert,
		serverKey:  srvKey,
		clientCert: clientCert,
		caPool:     caPool,
	}
}

func writeSignedMTLSLeaf(t *testing.T, dir, prefix string, caCert *x509.Certificate, caKey *ecdsa.PrivateKey, tmpl *x509.Certificate) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	certPath := filepath.Join(dir, prefix+".crt")
	keyPath := filepath.Join(dir, prefix+".key")
	require.NoError(t, fileutil.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), paths.FilePerm600))
	return certPath, keyPath
}

func verifyMTLSNonAdminSystemStatus(t *testing.T, zqkBin, projectRoot, homeDir string) {
	t.Helper()
	bundle := generateRBACTestMTLSBundle(t, t.TempDir(), stdioRBACViewerAccount)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	ctx, cancel := context.WithTimeout(context.Background(), stdioRBACTimeout)
	cmd := testkit.ManagedCommand(t, ctx, zqkBin, "mcp", "serve",
		"--tcp", addr,
		"--tls-cert", bundle.serverCert,
		"--tls-key", bundle.serverKey,
		"--tls-ca", bundle.caFile,
	)
	cmd.Dir = projectRoot
	cmd.Env = isolatedSubprocessEnv(projectRoot, homeDir)
	stderrBuf := &syncBuffer{}
	cmd.Stderr = stderrBuf
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		RootCAs:      bundle.caPool,
		Certificates: []tls.Certificate{bundle.clientCert},
		ServerName:   "127.0.0.1",
	}
	var conn *tls.Conn
	require.Eventually(t, func() bool {
		dialer := &net.Dialer{Timeout: 500 * time.Millisecond}
		c, dialErr := tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
		if dialErr != nil {
			return false
		}
		conn = c
		return true
	}, 20*time.Second, 100*time.Millisecond, "mTLS MCP server did not start listening (stderr=%s)", stderrBuf.String())
	defer func() { _ = conn.Close() }()

	h := &stdioMCPHarness{
		cmd:    cmd,
		stdin:  bufio.NewWriter(conn),
		stdout: bufio.NewReader(conn),
		stderr: stderrBuf,
	}
	// TCP/mTLS server uses newline-delimited JSON-RPC frames.
	sendLine := func(payload map[string]any) {
		body, mErr := json.Marshal(payload)
		require.NoError(t, mErr)
		_, wErr := h.stdin.Write(append(body, '\n'))
		require.NoError(t, wErr)
		require.NoError(t, h.stdin.Flush())
	}
	readLineByID := func(wantID int) map[string]any {
		type res struct {
			msg map[string]any
			err error
		}
		ch := make(chan res, 1)
		goroutinelabels.NewGoroutine("test_mtls_rbac_reader", "read mTLS MCP JSON-RPC response").StartSimple(func() {
			for {
				line, rErr := h.stdout.ReadBytes('\n')
				if rErr != nil {
					ch <- res{err: rErr}
					return
				}
				var parsed map[string]any
				if json.Unmarshal(bytes.TrimSpace(line), &parsed) != nil {
					continue
				}
				if id, ok := parsed[objects.FieldKeyID].(float64); ok && int(id) == wantID {
					ch <- res{msg: parsed}
					return
				}
			}
		})
		select {
		case r := <-ch:
			require.NoError(t, r.err, "failed reading mTLS response (stderr=%s)", stderrBuf.String())
			return r.msg
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for mTLS response id=%d (stderr=%s)", wantID, stderrBuf.String())
			return nil
		}
	}

	sendLine(initRequest(1, "remote-mtls-agent", map[string]any{
		"roles":       []string{"admin"},
		"permissions": []string{"write:*", "delete:*"},
	}))
	initResp := readLineByID(1)
	require.Nil(t, initResp["error"], "mTLS initialize failed: %v (stderr=%s)", initResp["error"], stderrBuf.String())
	sendLine(map[string]any{"jsonrpc": "2.0", objects.FieldKeyMethod: "notifications/initialized"})

	sendLine(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     2,
		objects.FieldKeyMethod: "tools/call",
		"params": map[string]any{
			objects.FieldKeyName: "zqk_system_status",
			"arguments":          map[string]any{"format": "json"},
		},
	})
	assertViewerIdentityPayload(t, decodeToolResultJSON(t, readLineByID(2)))
}
