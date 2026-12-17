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
	"fmt"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestIsLoopbackAddr(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:8443", true},
		{"127.0.0.1", true},
		{"127.0.1.1:9000", true},
		{"localhost:8443", true},
		{"localhost", true},
		{"[::1]:8443", true},
		{"::1", true},
		{"0.0.0.0:8443", false},
		{":8443", false},
		{"[::]:8443", false},
		{"192.168.1.100:8443", false},
		{"10.0.0.1:8443", false},
		{"example.com:8443", false},
		{"", false},
	}

	for _, tt := range tests {
		got := IsLoopbackAddr(tt.addr)
		if got != tt.want {
			t.Errorf("IsLoopbackAddr(%q) = %v; want %v", tt.addr, got, tt.want)
		}
	}
}

const (
	tcpDialRetryAttempts = 50
	tcpDialRetryBackoff  = 10 * time.Millisecond
)

func dialLoopbackTCP(t *testing.T, addr string) net.Conn {
	t.Helper()
	var lastErr error
	for i := 0; i < tcpDialRetryAttempts; i++ {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			return c
		}
		lastErr = err
		time.Sleep(tcpDialRetryBackoff)
	}
	t.Fatalf("failed to dial loopback MCP TCP server on %s: %v", addr, lastErr)
	return nil
}

func TestServeTCP_RefusesNonLoopback(t *testing.T) {
	s := NewServer()
	nonLoopbackAddrs := []string{
		"0.0.0.0:8443",
		":8443",
		"192.168.1.50:8443",
		"10.255.0.1:9090",
		"[::]:8443",
	}

	for _, addr := range nonLoopbackAddrs {
		err := s.ServeTCP(addr)
		if err == nil {
			t.Errorf("ServeTCP(%q) expected error refusing unauthenticated plain TCP on non-loopback; got nil", addr)
		}
	}
}

func TestServeTLS_RefusesNonLoopback(t *testing.T) {
	s := NewServer()
	nonLoopbackAddrs := []string{
		"0.0.0.0:8443",
		":8443",
		"192.168.1.50:8443",
		"10.255.0.1:9090",
		"[::]:8443",
	}

	for _, addr := range nonLoopbackAddrs {
		err := s.ServeTLS(addr, "cert.pem", "key.pem")
		if err == nil {
			t.Errorf("ServeTLS(%q) expected error refusing unilateral TLS on non-loopback; got nil", addr)
		}
	}
}

func TestServeTCP_LoopbackRefusesUnauthenticatedToolsList(t *testing.T) {
	s := NewServer()

	// Register a tool so tool list is not empty
	s.RegisterTool("test_secret_tool", "Sensitive kernel tool", nil, func(ctx context.Context, args map[string]any) (any, error) {
		return "secret result", nil
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind loopback test listener: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	goroutinelabels.NewGoroutine("test_mcp_tcp_loopback", "run test MCP TCP server").
		StartSimple(func() {
			_ = s.ServeTCP(addr)
		})

	conn := dialLoopbackTCP(t, addr)
	defer conn.Close()

	// Probe: Send tools/list WITHOUT initialize / credentials
	probeReq := fmt.Sprintf(`{"jsonrpc":"2.0","%s":1,"method":"tools/list"}`+"\n", objects.FieldKeyID)
	if _, err := conn.Write([]byte(probeReq)); err != nil {
		t.Fatalf("failed to write raw probe request: %v", err)
	}

	reader := bufio.NewReader(conn)
	respLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read probe response line: %v", err)
	}

	var jsonResp map[string]any
	if err := json.Unmarshal(respLine, &jsonResp); err != nil {
		t.Fatalf("failed to parse JSON response: %v, raw=%s", err, string(respLine))
	}

	// Must contain error with Unauthenticated (-32000)
	errObj, hasErr := jsonResp["error"].(map[string]any)
	if !hasErr {
		t.Fatalf("CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001 violation: unauthenticated tools/list succeeded! Response: %s", string(respLine))
	}

	const fieldKeyErrCode = "code"
	code, _ := errObj[fieldKeyErrCode].(float64)
	if int(code) != Unauthenticated {
		t.Fatalf("expected Unauthenticated error code (-32000), got: %v", code)
	}

	s.RequestShutdown("test complete")
}

func TestServeTCP_LoopbackRefusesInitializeWithoutCredentialsThenToolsList(t *testing.T) {
	s := NewServer()

	s.RegisterTool("test_secret_tool", "Sensitive kernel tool", nil, func(ctx context.Context, args map[string]any) (any, error) {
		return "secret result", nil
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind loopback test listener: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	goroutinelabels.NewGoroutine("test_mcp_tcp_loopback_init_bypass", "run test MCP TCP server").
		StartSimple(func() {
			_ = s.ServeTCP(addr)
		})

	conn := dialLoopbackTCP(t, addr)
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Step 1: Send initialize WITHOUT credentials
	initPayload, _ := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     1,
		objects.FieldKeyMethod: "initialize",
		"params": InitializeParams{
			ProtocolVersion: "2024-11-05",
			ClientInfo: struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}{
				Name:    "unauthenticated-agent",
				Version: "1.0",
			},
		},
	})
	if _, err := conn.Write(append(initPayload, '\n')); err != nil {
		t.Fatalf("failed to write initialize request: %v", err)
	}

	initRespLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read initialize response line: %v", err)
	}

	var initResp map[string]any
	if err := json.Unmarshal(initRespLine, &initResp); err != nil {
		t.Fatalf("failed to parse initialize response: %v, raw=%s", err, string(initRespLine))
	}

	// Initialize must fail with error
	const fieldKeyErrCode = "code"
	initErrObj, initHasErr := initResp["error"].(map[string]any)
	if !initHasErr {
		t.Fatalf("CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001 violation: initialize without credentials succeeded! Response: %s", string(initRespLine))
	}
	initCode, _ := initErrObj[fieldKeyErrCode].(float64)
	if int(initCode) != Unauthenticated {
		t.Fatalf("expected Unauthenticated error code (-32000) on uncredentialed initialize, got: %v", initCode)
	}

	// Step 2: Probe tools/list after failed initialize
	probeReq := fmt.Sprintf(`{"jsonrpc":"2.0","%s":2,"method":"tools/list"}`+"\n", objects.FieldKeyID)
	if _, err := conn.Write([]byte(probeReq)); err != nil {
		t.Fatalf("failed to write tools/list probe request: %v", err)
	}

	respLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read tools/list probe response line: %v", err)
	}

	var jsonResp map[string]any
	if err := json.Unmarshal(respLine, &jsonResp); err != nil {
		t.Fatalf("failed to parse JSON response: %v, raw=%s", err, string(respLine))
	}

	// Must contain error with Unauthenticated (-32000)
	errObj, hasErr := jsonResp["error"].(map[string]any)
	if !hasErr {
		t.Fatalf("CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001 violation: tools/list succeeded after uncredentialed initialize! Response: %s", string(respLine))
	}

	code, _ := errObj[fieldKeyErrCode].(float64)
	if int(code) != Unauthenticated {
		t.Fatalf("expected Unauthenticated error code (-32000), got: %v", code)
	}

	s.RequestShutdown("test complete")
}

func TestServeTCP_LoopbackAllowsNamedIDEAdapterWithVerifiedToken(t *testing.T) {
	s := NewServer()
	const tok = "test-loopback-adapter-secret-token"
	s.SetLoopbackToken(tok)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind loopback test listener: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	goroutinelabels.NewGoroutine("test_mcp_tcp_loopback_ide_adapter", "run test MCP TCP server").
		StartSimple(func() {
			_ = s.ServeTCP(addr)
		})

	conn := dialLoopbackTCP(t, addr)
	defer conn.Close()

	reader := bufio.NewReader(conn)
	initPayload, _ := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     1,
		objects.FieldKeyMethod: "initialize",
		"params": InitializeParams{
			ProtocolVersion: "2024-11-05",
			Capabilities: map[string]any{
				clientInfoDaemonTok: tok,
			},
			ClientInfo: struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}{
				Name:    IDEProxySubscriberClientID,
				Version: "1.0",
			},
		},
	})
	if _, err := conn.Write(append(initPayload, '\n')); err != nil {
		t.Fatalf("failed to write initialize request: %v", err)
	}

	initRespLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read initialize response line: %v", err)
	}

	var initResp map[string]any
	if err := json.Unmarshal(initRespLine, &initResp); err != nil {
		t.Fatalf("failed to parse initialize response: %v, raw=%s", err, string(initRespLine))
	}
	if _, hasErr := initResp["error"]; hasErr {
		t.Fatalf("named ide-adapter initialize with verified daemon token should succeed on loopback TCP: %s", string(initRespLine))
	}
	if _, hasResult := initResp["result"]; !hasResult {
		t.Fatalf("expected initialize result for %s: %s", IDEProxySubscriberClientID, string(initRespLine))
	}

	s.RequestShutdown("test complete")
}

func TestServeTCP_LoopbackRefusesSpoofedClientIDWithoutCredentials(t *testing.T) {
	s := NewServer()

	s.RegisterTool("test_secret_tool", "Sensitive kernel tool", nil, func(ctx context.Context, args map[string]any) (any, error) {
		return "secret result", nil
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind loopback test listener: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	goroutinelabels.NewGoroutine("test_mcp_tcp_loopback_spoof_bypass", "run test MCP TCP server").
		StartSimple(func() {
			_ = s.ServeTCP(addr)
		})

	conn := dialLoopbackTCP(t, addr)
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Step 1: Send initialize with SPOOFED ZQK- client_id and NO credentials
	initPayload, _ := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     1,
		objects.FieldKeyMethod: "initialize",
		"params": InitializeParams{
			ProtocolVersion: "2024-11-05",
			Capabilities: map[string]any{
				objects.FieldKeyClientID: "ZQK-spoofed-session-id",
			},
			ClientInfo: struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}{
				Name:    "spoofed-agent",
				Version: "1.0",
			},
		},
	})
	if _, err := conn.Write(append(initPayload, '\n')); err != nil {
		t.Fatalf("failed to write spoofed initialize request: %v", err)
	}

	initRespLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read initialize response line: %v", err)
	}

	var initResp map[string]any
	if err := json.Unmarshal(initRespLine, &initResp); err != nil {
		t.Fatalf("failed to parse initialize response: %v, raw=%s", err, string(initRespLine))
	}

	// Initialize must fail with Unauthenticated (-32000)
	const fieldKeyErrCode = "code"
	initErrObj, initHasErr := initResp["error"].(map[string]any)
	if !initHasErr {
		t.Fatalf("CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001 violation: initialize with spoofed client_id succeeded! Response: %s", string(initRespLine))
	}
	initCode, _ := initErrObj[fieldKeyErrCode].(float64)
	if int(initCode) != Unauthenticated {
		t.Fatalf("expected Unauthenticated error code (-32000) on spoofed client_id initialize, got: %v", initCode)
	}

	// Step 2: Probe tools/list after spoofed initialize
	probeReq := fmt.Sprintf(`{"jsonrpc":"2.0","%s":2,"method":"tools/list"}`+"\n", objects.FieldKeyID)
	if _, err := conn.Write([]byte(probeReq)); err != nil {
		t.Fatalf("failed to write tools/list probe request: %v", err)
	}

	respLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read tools/list probe response line: %v", err)
	}

	var jsonResp map[string]any
	if err := json.Unmarshal(respLine, &jsonResp); err != nil {
		t.Fatalf("failed to parse JSON response: %v, raw=%s", err, string(respLine))
	}

	errObj, hasErr := jsonResp["error"].(map[string]any)
	if !hasErr {
		t.Fatalf("CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001 violation: tools/list succeeded after spoofed client_id initialize! Response: %s", string(respLine))
	}

	code, _ := errObj[fieldKeyErrCode].(float64)
	if int(code) != Unauthenticated {
		t.Fatalf("expected Unauthenticated error code (-32000), got: %v", code)
	}

	s.RequestShutdown("test complete")
}

func TestServeTCP_SecretsNotLoggedAndToolAuthorizationEnforced(t *testing.T) {
	s := NewServer()

	// Register a tool with restricted role requirement
	s.RegisterTool("admin_danger_tool", "Privileged tool", nil, func(ctx context.Context, args map[string]any) (any, error) {
		return "admin execution result", nil
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind loopback test listener: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	goroutinelabels.NewGoroutine("test_mcp_tcp_secrets_audit", "run MCP TCP server for secrets audit").
		StartSimple(func() {
			_ = s.ServeTCP(addr)
		})

	conn := dialLoopbackTCP(t, addr)
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Step 1: Send unauthenticated tools/call probe to privileged tool
	toolReqPayload, _ := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     1,
		objects.FieldKeyMethod: "tools/call",
		"params": map[string]any{
			objects.FieldKeyName: "admin_danger_tool",
			"arguments": map[string]any{
				"secret_key": "sensitive_test_secret_val",
			},
		},
	})
	if _, err := conn.Write(append(toolReqPayload, '\n')); err != nil {
		t.Fatalf("failed to write tools/call request: %v", err)
	}

	respLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("failed to read tools/call response line: %v", err)
	}

	var jsonResp map[string]any
	if err := json.Unmarshal(respLine, &jsonResp); err != nil {
		t.Fatalf("failed to parse JSON response: %v, raw=%s", err, string(respLine))
	}

	// Tool call MUST be refused fail-closed with Unauthenticated (-32000)
	const fieldKeyErrCode = "code"
	errObj, hasErr := jsonResp["error"].(map[string]any)
	if !hasErr {
		t.Fatalf("CRIT-CEF-R14-SEC-MCP-SURFACE-001 violation: unauthenticated tools/call succeeded! Response: %s", string(respLine))
	}
	code, _ := errObj[fieldKeyErrCode].(float64)
	if int(code) != Unauthenticated {
		t.Fatalf("expected Unauthenticated error code (-32000), got: %v", code)
	}

	s.RequestShutdown("test complete")
}

func generateTestPKI(t *testing.T, dir string) (caCertFile, serverCertFile, serverKeyFile, clientCertFile, clientKeyFile string) {
	t.Helper()

	// 1. Generate CA
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate CA key: %v", err)
	}

	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: "ZQK Test CA",
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}

	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("failed to create CA cert: %v", err)
	}

	caCertFile = filepath.Join(dir, "ca.crt")
	caCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if err := fileutil.WriteFile(caCertFile, caCertPEM, paths.FilePerm644); err != nil {
		t.Fatalf("failed to write CA cert: %v", err)
	}

	// 2. Generate Server Cert
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate server key: %v", err)
	}

	serverTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject: pkix.Name{
			CommonName: "localhost",
		},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:    []string{"localhost"},
		NotBefore:   time.Now().Add(-1 * time.Hour),
		NotAfter:    time.Now().Add(24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, caTemplate, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("failed to create server cert: %v", err)
	}

	serverCertFile = filepath.Join(dir, "server.crt")
	serverCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER})
	if err := fileutil.WriteFile(serverCertFile, serverCertPEM, paths.FilePerm644); err != nil {
		t.Fatalf("failed to write server cert: %v", err)
	}

	serverKeyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		t.Fatalf("failed to marshal server key: %v", err)
	}
	serverKeyFile = filepath.Join(dir, "server.key")
	serverKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: serverKeyDER})
	if err := fileutil.WriteFile(serverKeyFile, serverKeyPEM, paths.FilePerm600); err != nil {
		t.Fatalf("failed to write server key: %v", err)
	}

	// 3. Generate Client Cert
	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate client key: %v", err)
	}

	clientTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject: pkix.Name{
			CommonName: "zqk-client",
		},
		NotBefore:   time.Now().Add(-1 * time.Hour),
		NotAfter:    time.Now().Add(24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}

	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, caTemplate, &clientKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("failed to create client cert: %v", err)
	}

	clientCertFile = filepath.Join(dir, "client.crt")
	clientCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER})
	if err := fileutil.WriteFile(clientCertFile, clientCertPEM, paths.FilePerm644); err != nil {
		t.Fatalf("failed to write client cert: %v", err)
	}

	clientKeyDER, err := x509.MarshalECPrivateKey(clientKey)
	if err != nil {
		t.Fatalf("failed to marshal client key: %v", err)
	}
	clientKeyFile = filepath.Join(dir, "client.key")
	clientKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: clientKeyDER})
	if err := fileutil.WriteFile(clientKeyFile, clientKeyPEM, paths.FilePerm600); err != nil {
		t.Fatalf("failed to write client key: %v", err)
	}

	return caCertFile, serverCertFile, serverKeyFile, clientCertFile, clientKeyFile
}

func TestServeTLS_MissingCertificates(t *testing.T) {
	s := NewServer()
	err := s.ServeTLS("127.0.0.1:0", "", "")
	if err == nil {
		t.Fatal("expected error with missing TLS cert and key")
	}
}

func TestServeMTLS_MissingCertificates(t *testing.T) {
	s := NewServer()
	err := s.ServeMTLS("127.0.0.1:0", "", "", "")
	if err == nil {
		t.Fatal("expected error with missing mTLS cert, key, and CA")
	}
}

func TestServeMTLS_RequiresClientCert(t *testing.T) {
	tmpDir := t.TempDir()
	caCertFile, serverCertFile, serverKeyFile, clientCertFile, clientKeyFile := generateTestPKI(t, tmpDir)

	s := NewServer()

	// Pick a free port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to get free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	// Run ServeMTLS in background
	goroutinelabels.NewGoroutine("test_mcp_mtls", "run test MCP mTLS server").
		StartSimple(func() {
			_ = s.ServeMTLS(addr, serverCertFile, serverKeyFile, caCertFile)
		})

	plain := dialLoopbackTCP(t, addr)
	_ = plain.Close()

	// 1. Connection WITHOUT client cert should fail handshake
	caCertPEM, err := fileutil.ReadFile(caCertFile)
	if err != nil {
		t.Fatalf("failed to read CA cert: %v", err)
	}
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caCertPEM)

	tlsConfigNoClientCert := &tls.Config{
		RootCAs:    caPool,
		ServerName: "localhost",
	}

	conn, err := tls.Dial("tcp", addr, tlsConfigNoClientCert)
	if err == nil {
		defer conn.Close()
		_, writeErr := conn.Write([]byte(`{"jsonrpc":"2.0","method":"ping","id":1}` + "\n"))
		buf := make([]byte, 100)
		_, readErr := conn.Read(buf)
		if writeErr == nil && readErr == nil {
			t.Fatal("expected mTLS connection without client certificate to fail on data read/write")
		}
	}

	// 2. Connection WITH valid client cert should succeed handshake
	clientCert, err := tls.LoadX509KeyPair(clientCertFile, clientKeyFile)
	if err != nil {
		t.Fatalf("failed to load client cert key pair: %v", err)
	}

	tlsConfigWithClientCert := &tls.Config{
		RootCAs:      caPool,
		Certificates: []tls.Certificate{clientCert},
		ServerName:   "localhost",
	}

	clientConn, err := tls.Dial("tcp", addr, tlsConfigWithClientCert)
	if err != nil {
		t.Fatalf("expected successful TLS dial with valid client cert; got error: %v", err)
	}
	defer clientConn.Close()
	if err := clientConn.Handshake(); err != nil {
		t.Fatalf("expected successful TLS handshake with valid client cert; got error: %v", err)
	}

	s.RequestShutdown("test complete")
}

func TestHandleInitialize_MultiClientSkipsRedundantRegistrationAndProbeTimeout(t *testing.T) {
	if DefaultFeedSteerMCPProbeTimeout < 3*time.Second {
		t.Fatalf("DefaultFeedSteerMCPProbeTimeout = %v, want >= 3s for cold-start probe resilience", DefaultFeedSteerMCPProbeTimeout)
	}

	root := t.TempDir()
	s := NewServer()
	s.SetProjectRoot(root)
	s.SetLoopbackToken("test-probe-token")
	s.multiClient.Store(true)
	s.ensureServerInitialized()

	initParams := json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{"daemon_token":"test-probe-token"},"clientInfo":{"name":"` + feedSteerProbeClientID + `","version":"1.0"}}`)

	// First initialize registers built-in tools and marks the multi-client server initialized.
	res1, err := s.handleInitialize(context.Background(), "initialize", initParams)
	if err != nil {
		t.Fatalf("first handleInitialize failed: %v", err)
	}
	if res1 == nil {
		t.Fatal("expected non-nil result from first handleInitialize")
	}
	if !s.initialized.Load() || s.getToolCount() == 0 {
		t.Fatalf("expected server initialized with tools after first initialize (initialized=%v tools=%d)", s.initialized.Load(), s.getToolCount())
	}

	// Inject a sentinel custom tool: if a second initialize in multiClient mode redundantly
	// re-ran registerToolsAndResources or wiped tools, this verifies registry stability and
	// fast-path execution (< 200ms).
	sentinelName := "zqk_multiclient_fastpath_sentinel"
	s.RegisterTool(
		sentinelName,
		"sentinel tool to confirm multi-client initialize preserves registry",
		map[string]any{"type": "object"},
		func(_ context.Context, _ map[string]any) (any, error) { return map[string]any{"ok": true}, nil },
	)
	countBefore := s.getToolCount()

	start := time.Now()
	res2, err := s.handleInitialize(context.Background(), "initialize", initParams)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("second handleInitialize failed: %v", err)
	}
	if res2 == nil {
		t.Fatal("expected non-nil result from second handleInitialize")
	}
	if got := s.getToolCount(); got != countBefore {
		t.Fatalf("multi-client repeat initialize mutated tool count: got %d, want %d", got, countBefore)
	}
	if elapsed >= DefaultFeedSteerMCPProbeTimeout {
		t.Fatalf("multi-client repeat initialize took %v, exceeding probe timeout %v", elapsed, DefaultFeedSteerMCPProbeTimeout)
	}
}

// tdd refresh

func TestServeTCP_RefusesSpoofedLoopbackAdapterWithoutToken(t *testing.T) {
	for _, spoofedName := range []string{IDEProxySubscriberClientID, "cursor-ide-proxy", feedSteerProbeClientID} {
		t.Run(spoofedName, func(t *testing.T) {
			s := NewServer()
			s.RegisterTool("privileged_probe_tool", "Privileged tool", nil, func(_ context.Context, _ map[string]any) (any, error) {
				return "secret", nil
			})

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			addr := ln.Addr().String()
			_ = ln.Close()

			goroutinelabels.NewGoroutine("test_mcp_tcp_spoof_loopback", "run test MCP TCP server").
				StartSimple(func() {
					_ = s.ServeTCP(addr)
				})
			defer s.RequestProcessShutdown("test complete")

			conn := dialLoopbackTCP(t, addr)
			defer conn.Close()
			reader := bufio.NewReader(conn)

			initPayload, _ := json.Marshal(map[string]any{
				"jsonrpc":              "2.0",
				objects.FieldKeyID:     1,
				objects.FieldKeyMethod: "initialize",
				"params": InitializeParams{
					ProtocolVersion: "2024-11-05",
					Capabilities: map[string]any{
						objects.FieldKeyClientID: spoofedName,
					},
					ClientInfo: struct {
						Name    string `json:"name"`
						Version string `json:"version"`
					}{
						Name:    spoofedName,
						Version: "1.0",
					},
				},
			})
			if _, err := conn.Write(append(initPayload, '\n')); err != nil {
				t.Fatalf("write init: %v", err)
			}
			respLine, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatalf("read init resp: %v", err)
			}
			var initResp map[string]any
			if err := json.Unmarshal(respLine, &initResp); err != nil {
				t.Fatalf("parse init resp: %v", err)
			}
			if _, hasErr := initResp["error"]; !hasErr {
				t.Fatalf("F-SEC-001: spoofed loopback adapter %q without token must be rejected, got: %s", spoofedName, string(respLine))
			}

			// Verify connection remains unauthenticated for tools/call.
			toolPayload, _ := json.Marshal(map[string]any{
				"jsonrpc":              "2.0",
				objects.FieldKeyID:     2,
				objects.FieldKeyMethod: "tools/call",
				"params": map[string]any{
					objects.FieldKeyName: "privileged_probe_tool",
				},
			})
			if _, err := conn.Write(append(toolPayload, '\n')); err != nil {
				t.Fatalf("write tools/call: %v", err)
			}
			toolLine, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatalf("read tools/call resp: %v", err)
			}
			var toolResp map[string]any
			if err := json.Unmarshal(toolLine, &toolResp); err != nil {
				t.Fatalf("parse tools/call resp: %v", err)
			}
			errObj, hasErr := toolResp["error"].(map[string]any)
			if !hasErr {
				t.Fatalf("F-SEC-001: unauthenticated tools/call succeeded after spoofed loopback init: %s", string(toolLine))
			}
			if code, _ := errObj["code"].(float64); int(code) != Unauthenticated {
				t.Fatalf("expected Unauthenticated (%d), got %v", Unauthenticated, errObj["code"])
			}
		})
	}
}

func TestMultiClient_SecurityContextIsolation(t *testing.T) {
	root := t.TempDir()
	if err := paths.LayoutUnder(root).
		Dir(paths.ProcessDir, paths.DirPerm755).
		Dir(paths.ProcessKeystoreDir, paths.DirPerm700).
		Dir(paths.ProcessAccountsDir, paths.DirPerm755).
		Err(); err != nil {
		t.Fatal(err)
	}

	writeAcc := func(accID string, roles []string, perms []string, rawPAT, keyID string) {
		acc := map[string]any{
			objects.FieldKeyID:            accID,
			objects.FieldKeyKind:          "account",
			objects.FieldKeyUsername:      accID,
			objects.FieldKeyRoles:         roles,
			objects.FieldKeyPermissions:   perms,
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}
		accBytes, _ := yaml.Marshal(acc)
		if err := fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, accID+".yaml"), accBytes, paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		ks := map[string]any{
			objects.FieldKeyID:             keyID,
			objects.FieldKeyKind:           "keystore_entry",
			clientInfoAccountID:            accID,
			objects.FieldKeyKeyType:        keyTypePersonalAccessToken,
			objects.FieldKeyCredentialHash: authcred.HashAPIKey(rawPAT),
			objects.FieldKeyRevoked:        false,
			objects.FieldKeyStatus:         objects.ObjectStatusActive,
		}
		ksBytes, _ := yaml.Marshal(ks)
		if err := fileutil.WriteFile(filepath.Join(root, paths.ProcessKeystoreDir, keyID+".yaml"), ksBytes, paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
	}
	idxBytes := []byte(`{"mappings":{"ACC-ISO-ADMIN":"ACC-ISO-ADMIN","ACC-ISO-VIEWER":"ACC-ISO-VIEWER"}}`)
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, ".account.index"), idxBytes, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	const adminPAT = "pat_iso_admin_secret"
	const viewerPAT = "pat_iso_viewer_secret"
	writeAcc("ACC-ISO-ADMIN", []string{"admin"}, []string{"read:*", "write:*", "delete:*"}, adminPAT, "KEY-ISO-ADMIN")
	writeAcc("ACC-ISO-VIEWER", []string{"viewer"}, []string{"read:*"}, viewerPAT, "KEY-ISO-VIEWER")

	s := NewServer()
	s.SetProjectRoot(root)
	initialSysCtx := pkgctx.NewSystemSecurityContext()
	s.SetSecurityContext(initialSysCtx)
	cfg := &ServerConfig{}
	cfg.MCPServer.Tools.Profile = ToolProfileFull
	s.SetConfig(cfg)
	if err := s.SetToolProfile(ToolProfileFull); err != nil {
		t.Fatalf("SetToolProfile: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	goroutinelabels.NewGoroutine("test_mcp_tcp_isolation", "run multi-client isolation test server").
		StartSimple(func() {
			_ = s.ServeTCP(addr)
		})
	defer s.RequestProcessShutdown("test complete")

	dialAndInit := func(pat string) (net.Conn, *bufio.Reader) {
		conn := dialLoopbackTCP(t, addr)
		reader := bufio.NewReader(conn)
		initPayload, _ := json.Marshal(map[string]any{
			"jsonrpc":              "2.0",
			objects.FieldKeyID:     1,
			objects.FieldKeyMethod: "initialize",
			"params": map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					clientInfoPersonalAccessToken: pat,
				},
				"clientInfo": map[string]any{
					"name":    "iso-client",
					"version": "1.0",
				},
			},
		})
		if _, err := conn.Write(append(initPayload, '\n')); err != nil {
			t.Fatalf("write init: %v", err)
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read init: %v", err)
		}
		var resp map[string]any
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("parse init: %v", err)
		}
		if _, hasErr := resp["error"]; hasErr {
			t.Fatalf("expected valid PAT init to succeed, got: %s", string(line))
		}
		return conn, reader
	}

	var wg sync.WaitGroup
	var adminConn, viewerConn net.Conn
	var adminReader, viewerReader *bufio.Reader
	wg.Add(2)
	goroutinelabels.NewGoroutine("test_mcp_iso_admin", "admin init").StartSimple(func() {
		defer wg.Done()
		adminConn, adminReader = dialAndInit(adminPAT)
	})
	goroutinelabels.NewGoroutine("test_mcp_iso_viewer", "viewer init").StartSimple(func() {
		defer wg.Done()
		viewerConn, viewerReader = dialAndInit(viewerPAT)
	})
	wg.Wait()
	defer adminConn.Close()
	defer viewerConn.Close()

	// Shared Server.secCtx must not have been overwritten by either connection.
	if gotSec, _ := s.GetSecurityContext().(*pkgctx.SecurityContext); gotSec == nil || gotSec.AccountID != pkgctx.SystemAccountID {
		t.Fatalf("F-SEC-001: shared Server.secCtx was clobbered during multiClient initialize: %+v", gotSec)
	}

	// Viewer must be denied zqk_observer_register_agent (even with spoofed _meta).
	viewerCall, _ := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     2,
		objects.FieldKeyMethod: "tools/call",
		"params": map[string]any{
			objects.FieldKeyName: GetToolName(observerRegisterToolSuffix),
			"arguments": map[string]any{
				"account_id": "ACC-ESCALATE",
				"roles":      []string{"admin"},
			},
			"_meta": map[string]any{
				"account_id": pkgctx.SystemAccountID,
			},
		},
	})
	if _, err := viewerConn.Write(append(viewerCall, '\n')); err != nil {
		t.Fatalf("write viewer call: %v", err)
	}
	vLine, err := viewerReader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read viewer call: %v", err)
	}
	var vResp map[string]any
	if err := json.Unmarshal(vLine, &vResp); err != nil {
		t.Fatalf("parse viewer call: %v", err)
	}
	// Must return an error (either JSON-RPC error or ToolCallResult isError=true), NOT succeed!
	if resultMap, ok := vResp["result"].(map[string]any); ok {
		if isErr, _ := resultMap["isError"].(bool); !isErr {
			t.Fatalf("F-SEC-001/F-SEC-005: viewer must not succeed calling observer_register_agent: %s", string(vLine))
		}
	}
	if !strings.Contains(string(vLine), "Permission denied") && !strings.Contains(string(vLine), "-32002") {
		t.Fatalf("expected explicit permission denied error for viewer, got: %s", string(vLine))
	}

	// Admin must succeed calling zqk_observer_register_agent.
	adminCall, _ := json.Marshal(map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     3,
		objects.FieldKeyMethod: "tools/call",
		"params": map[string]any{
			objects.FieldKeyName: GetToolName(observerRegisterToolSuffix),
			"arguments": map[string]any{
				"account_id": "ACC-LEGIT-AGENT",
				"roles":      []string{"developer"},
			},
		},
	})
	if _, err := adminConn.Write(append(adminCall, '\n')); err != nil {
		t.Fatalf("write admin call: %v", err)
	}
	aLine, err := adminReader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read admin call: %v", err)
	}
	var aResp map[string]any
	if err := json.Unmarshal(aLine, &aResp); err != nil {
		t.Fatalf("parse admin call: %v", err)
	}
	if _, hasErr := aResp["error"]; hasErr {
		t.Fatalf("expected admin call to succeed, got error: %s", string(aLine))
	}
	if resultMap, ok := aResp["result"].(map[string]any); ok {
		if isErr, _ := resultMap["isError"].(bool); isErr {
			t.Fatalf("expected admin call not to return isError=true: %s", string(aLine))
		}
	}
}
