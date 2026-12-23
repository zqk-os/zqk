package feed

import (
	"bytes"
	stdctx "context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type feedMTLSTestCA struct {
	cert     *x509.Certificate
	key      *ecdsa.PrivateKey
	certFile string
	serial   int64
}

type syncTraceBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncTraceBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncTraceBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newFeedMTLSTestCA(t *testing.T, dir, cn string) *feedMTLSTestCA {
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

	caFile := filepath.Join(dir, strings.ReplaceAll(strings.ToLower(cn), " ", "_")+"_ca.crt")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NoError(t, fileutil.WriteFile(caFile, caPEM, paths.FilePerm644))
	return &feedMTLSTestCA{cert: cert, key: key, certFile: caFile, serial: 10}
}

func (ca *feedMTLSTestCA) issueServerCertFiles(t *testing.T, dir string) (string, string) {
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
	return ca.writeLeafKeyPair(t, dir, "server", tmpl, key)
}

func (ca *feedMTLSTestCA) issueClientCertFiles(t *testing.T, dir, prefix, commonName, sanURI string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	var uris []*url.URL
	if sanURI != "" {
		u, parseErr := url.Parse(sanURI)
		require.NoError(t, parseErr)
		uris = append(uris, u)
	}
	ca.serial++
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(ca.serial),
		Subject:      pkix.Name{CommonName: commonName},
		URIs:         uris,
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	return ca.writeLeafKeyPair(t, dir, prefix, tmpl, key)
}

func (ca *feedMTLSTestCA) writeLeafKeyPair(t *testing.T, dir, prefix string, tmpl *x509.Certificate, key *ecdsa.PrivateKey) (string, string) {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)
	certFile := filepath.Join(dir, prefix+".crt")
	keyFile := filepath.Join(dir, prefix+".key")
	require.NoError(t, fileutil.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), paths.FilePerm644))
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), paths.FilePerm600))
	return certFile, keyFile
}

func seedFeedMTLSAccounts(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, paths.LayoutUnder(root).
		Dir(paths.ProcessDir, paths.DirPerm755).
		Dir(paths.ProcessAccountsDir, paths.DirPerm755).
		Err())

	accounts := []struct {
		id      string
		status  string
		revoked bool
	}{
		{id: "ACC-REMOTE-WATCH", status: objects.ObjectStatusActive, revoked: false},
		{id: "ACC-CONTAINER-WAKE", status: objects.ObjectStatusActive, revoked: false},
		{id: "ACC-REVOKED-CLIENT", status: objects.ObjectStatusActive, revoked: true},
	}
	mappings := make(map[string]string, len(accounts))
	for _, acc := range accounts {
		mappings[acc.id] = acc.id
		doc := map[string]any{
			objects.FieldKeyID:            acc.id,
			objects.FieldKeyKind:          "account",
			objects.FieldKeyUsername:      acc.id,
			objects.FieldKeyRoles:         []string{"developer"},
			objects.FieldKeyPermissions:   []string{"read:*", "write:*"},
			objects.FieldKeyStatus:        acc.status,
			objects.FieldKeyRevoked:       acc.revoked,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}
		rawYAML, err := yaml.Marshal(doc)
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, acc.id+".yaml"), rawYAML, paths.FilePerm644))
	}
	idxBytes, err := json.Marshal(map[string]any{"mappings": mappings})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProcessAccountsDir, ".account.index"), idxBytes, paths.FilePerm644))
}

func startFeedMTLSServer(t *testing.T, root string, ca *feedMTLSTestCA, certDir string) (*mcp.Server, string, *syncTraceBuffer) {
	t.Helper()
	serverCert, serverKey := ca.issueServerCertFiles(t, certDir)
	srv := mcp.NewServer()
	srv.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: root})
	srv.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	traceBuf := &syncTraceBuffer{}
	srv.SetTraceWriter(traceBuf)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	serveErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_feed_remote_mtls_server", "run in-process MCP mTLS daemon").
		StartSimple(func() {
			serveErrCh <- srv.ServeMTLS(addr, serverCert, serverKey, ca.certFile)
		})

	t.Cleanup(func() {
		srv.RequestProcessShutdown("test complete")
		select {
		case sErr := <-serveErrCh:
			assert.NoError(t, sErr)
		case <-time.After(3 * time.Second):
			t.Errorf("ServeMTLS did not exit cleanly")
		}
	})

	testkit.Eventually(t, 2*time.Second, 10*time.Millisecond, func() bool {
		c, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	// Re-bind trace writer after ServeMTLS completes ensureServerInitialized().
	srv.SetTraceWriter(traceBuf)
	return srv, addr, traceBuf
}

func feedMTLSRepoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
}

func assertSpecBuilderFlagParity(t *testing.T, specPath string, cmd *cobra.Command) {
	t.Helper()
	raw, err := fileutil.ReadFile(specPath)
	require.NoError(t, err)
	var spec struct {
		Description string `yaml:"description"`
		Flags       []struct {
			Name        string `yaml:"name"`
			Description string `yaml:"description"`
		} `yaml:"flags"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &spec))
	for _, f := range spec.Flags {
		got := cmd.Flags().Lookup(f.Name)
		require.NotNil(t, got, "command %s missing spec flag --%s (%s)", cmd.Name(), f.Name, specPath)
		assert.Equal(t, f.Description, got.Usage, "flag --%s description drift vs %s", f.Name, specPath)
	}
}

func runStaticFloorRemoteMTLS3167(t *testing.T) {
	t.Helper()
	repoRoot := feedMTLSRepoRoot(t)
	cases := []struct {
		name     string
		specRel  string
		buildCmd func() *cobra.Command
	}{
		{"feed_wake", ".zqk/cli/specs/feed/wake_command.yaml", NewWakeCmd},
		{"agent_feed_wake", ".zqk/cli/specs/agent/feed/wake_command.yaml", bldr_cli_cmd_v1.NewAgentFeedWakeCommandBuilder},
		{"feed_watch", ".zqk/cli/specs/feed/watch_command.yaml", NewWatchCmd},
		{"agent_feed_watch", ".zqk/cli/specs/agent/feed/watch_command.yaml", bldr_cli_cmd_v1.NewAgentFeedWatchCommandBuilder},
		{"legacy_watch_builder", ".zqk/cli/specs/feed/watch_command.yaml", bldr_cli_cmd_v1.NewWatchCommandBuilder},
	}
	requiredFlags := []string{"tcp", "tls-cert", "tls-key", "tls-ca"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.buildCmd()
			for _, flagName := range requiredFlags {
				f := cmd.Flags().Lookup(flagName)
				require.NotNil(t, f, "%s missing --%s", tc.name, flagName)
			}
			assertSpecBuilderFlagParity(t, filepath.Join(repoRoot, tc.specRel), cmd)
			helpText := cmd.Long + "\n" + cmd.Example
			assert.Contains(t, helpText, "ZQK_MCP_TCP")
			assert.Contains(t, helpText, "ZQK_MCP_TLS_CERT")
			assert.Contains(t, helpText, "host.docker.internal:8443")
		})
	}
}

func assertFeedWakeDeliveredAndAcked(t *testing.T, tempDir, out string) {
	t.Helper()
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), "raw output: %s", out)
	subs, _ := parsed["mcp_subscribers"].(float64)
	assert.GreaterOrEqual(t, int(subs), 1, "expected mcp_subscribers >= 1, got: %#v", parsed)
	eventID, _ := parsed["event_id"].(string)
	require.NotEmpty(t, eventID)

	testkit.Eventually(t, 3*time.Second, 20*time.Millisecond, func() bool {
		snap, sErr := agentfeed.LoadCorrespondence(tempDir, agentfeed.Seat{
			AgentID:    "SEAT-WATCH-MTLS",
			PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		}, 100)
		if sErr != nil {
			return false
		}
		for _, unacked := range snap.InboxUnacked {
			if unacked.EventID == eventID {
				return false
			}
		}
		return true
	})
}

func runOperationalRemoteMTLS3167(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, addr string, ca *feedMTLSTestCA, certDir string, traceBuf *syncTraceBuffer) {
	t.Helper()
	watchCert, watchKey := ca.issueClientCertFiles(t, certDir, "watch_client", "ACC-REMOTE-WATCH", "")
	wakeCert, wakeKey := ca.issueClientCertFiles(t, certDir, "wake_client", "ACC-CONTAINER-WAKE", "zqk://account/ACC-CONTAINER-WAKE")

	// Confirm no local loopback daemon token file exists.
	assert.Empty(t, mcp.ReadLoopbackDaemonToken(tempDir))

	watchCtx, watchCancel := stdctx.WithCancel(stdctx.Background())
	watchDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_feed_watch_mtls", "run live feed watch over mTLS").
		StartSimple(func() {
			_, wErr := executeFeedCommandWithContext(
				t, watchCtx, tempDir, provider,
				"watch",
				"--tcp", addr,
				"--tls-cert", watchCert,
				"--tls-key", watchKey,
				"--tls-ca", ca.certFile,
				"--agent-id", "SEAT-WATCH-MTLS",
				"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
				"--auto-ack",
			)
			watchDone <- wErr
		})
	t.Cleanup(func() {
		watchCancel()
		select {
		case wErr := <-watchDone:
			assert.NoError(t, wErr)
		case <-time.After(3 * time.Second):
			t.Errorf("feed watch did not exit on context cancel")
		}
	})

	wakeTLS := mcp.ClientTLSOptions{CertFile: wakeCert, KeyFile: wakeKey, CAFile: ca.certFile}
	testkit.Eventually(t, 3*time.Second, 20*time.Millisecond, func() bool {
		subs, qErr := queryMCPSubscriberCountWithTLS(stdctx.Background(), addr, wakeTLS, "", logging.GetLoggerFromProfile("test"))
		return qErr == nil && subs >= 1
	})

	// 1. Invoke feed wake using explicit CLI flags over mTLS.
	outFlags, err := executeFeedCommand(
		t, tempDir, provider,
		"wake",
		"--tcp", addr,
		"--tls-cert", wakeCert,
		"--tls-key", wakeKey,
		"--tls-ca", ca.certFile,
		"--agent-id", "SEAT-CONTAINER-WAKE",
		"--to-agent-id", "SEAT-WATCH-MTLS",
		"--await-peer-ack",
		"--message", "ATTN remote watch: wake over mTLS flags",
		"--format", "json",
	)
	require.NoError(t, err)
	assertFeedWakeDeliveredAndAcked(t, tempDir, outFlags)

	// 2. Invoke feed wake using ZQK_MCP_* environment variables only (no --tcp/--tls-* flags).
	t.Setenv(zqkenv.MCPTCP().Key, addr)
	t.Setenv(zqkenv.MCPTLSCert().Key, wakeCert)
	t.Setenv(zqkenv.MCPTLSKey().Key, wakeKey)
	t.Setenv(zqkenv.MCPTLSCA().Key, ca.certFile)

	outEnv, err := executeFeedCommand(
		t, tempDir, provider,
		"wake",
		"--agent-id", "SEAT-CONTAINER-WAKE",
		"--to-agent-id", "SEAT-WATCH-MTLS",
		"--await-peer-ack",
		"--message", "ATTN remote watch: wake over mTLS env vars",
		"--format", "json",
	)
	require.NoError(t, err)
	assertFeedWakeDeliveredAndAcked(t, tempDir, outEnv)

	// Verify daemon authenticated BOTH listener and sender strictly from verified mTLS client certs.
	traceOutput := traceBuf.String()
	assert.Contains(t, traceOutput, "Authenticated mTLS client certificate: account_id=ACC-REMOTE-WATCH")
	assert.Contains(t, traceOutput, "Authenticated mTLS client certificate: account_id=ACC-CONTAINER-WAKE")
}

func runNegativeBoundaryRemoteMTLS3167(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, addr string, ca *feedMTLSTestCA, certDir string) {
	t.Helper()
	t.Run("negative_non_loopback_without_tls_fails_closed", func(t *testing.T) {
		_, err := executeFeedCommand(t, tempDir, provider, "wake", "--tcp", "10.20.30.40:8443", "--message", "no tls")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tls-cert")

		_, err = executeFeedCommand(t, tempDir, provider, "watch", "--tcp", "10.20.30.40:8443", "--agent-id", "SEAT-NEG")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tls-cert")
	})

	t.Run("negative_partial_and_corrupt_tls_flags_fail_closed", func(t *testing.T) {
		badPEM := filepath.Join(certDir, "corrupt_ca.crt")
		require.NoError(t, fileutil.WriteFile(badPEM, []byte("not-a-pem"), paths.FilePerm644))

		_, err := executeFeedCommand(t, tempDir, provider, "wake", "--tcp", addr, "--tls-cert", badPEM, "--message", "partial")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tls-key")

		_, err = executeFeedCommand(t, tempDir, provider, "watch", "--tcp", addr, "--tls-cert", badPEM, "--agent-id", "SEAT-NEG")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tls-key")

		_, err = executeFeedCommand(t, tempDir, provider, "wake", "--tcp", addr, "--tls-ca", badPEM, "--message", "bad ca")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no valid PEM")

		_, err = executeFeedCommand(t, tempDir, provider, "watch", "--tcp", addr, "--tls-ca", filepath.Join(certDir, "missing.crt"), "--agent-id", "SEAT-NEG")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read MCP TLS CA")
	})

	t.Run("negative_untrusted_ca_and_revoked_cert_fail_closed", func(t *testing.T) {
		rogueDir := t.TempDir()
		rogueCA := newFeedMTLSTestCA(t, rogueDir, "Rogue Untrusted CA")
		rogueCert, rogueKey := rogueCA.issueClientCertFiles(t, rogueDir, "rogue_client", "ACC-CONTAINER-WAKE", "")

		// Rogue client cert rejected by server CA verification (never falls back to plaintext).
		_, err := executeFeedCommand(
			t, tempDir, provider,
			"wake",
			"--tcp", addr,
			"--tls-cert", rogueCert,
			"--tls-key", rogueKey,
			"--tls-ca", ca.certFile,
			"--message", "rogue cert",
		)
		require.Error(t, err)

		// Wrong CA bundle verifying server cert rejected fail-closed by feed watch.
		validCert, validKey := ca.issueClientCertFiles(t, certDir, "valid_wrong_ca", "ACC-REMOTE-WATCH", "")
		_, err = executeFeedCommand(
			t, tempDir, provider,
			"watch",
			"--tcp", addr,
			"--tls-cert", validCert,
			"--tls-key", validKey,
			"--tls-ca", rogueCA.certFile,
			"--agent-id", "SEAT-NEG-CA",
		)
		require.Error(t, err)

		// CA-signed client cert bound to a revoked kernel account rejected fail-closed on both wake and watch.
		revokedCert, revokedKey := ca.issueClientCertFiles(t, certDir, "revoked_client", "ACC-REVOKED-CLIENT", "")
		_, err = executeFeedCommand(
			t, tempDir, provider,
			"wake",
			"--tcp", addr,
			"--tls-cert", revokedCert,
			"--tls-key", revokedKey,
			"--tls-ca", ca.certFile,
			"--message", "revoked wake",
		)
		require.Error(t, err)
		assert.Contains(t, strings.ToLower(err.Error()), "revoked")

		_, err = executeFeedCommand(
			t, tempDir, provider,
			"watch",
			"--tcp", addr,
			"--tls-cert", revokedCert,
			"--tls-key", revokedKey,
			"--tls-ca", ca.certFile,
			"--agent-id", "SEAT-NEG-REVOKED",
		)
		require.Error(t, err)
		assert.Contains(t, strings.ToLower(err.Error()), "revoked")
	})
}

// TestFeedWakeAndWatch_RemoteMTLS3167 verifies the Three-Fold Proof for remote MCP TCP + mTLS
// client certificate authentication across feed wake, agent feed wake, and feed watch (GH #3167).
func TestFeedWakeAndWatch_RemoteMTLS3167(t *testing.T) {
	t.Run("static_floor_flags_help_and_spec_builder_parity", func(t *testing.T) {
		runStaticFloorRemoteMTLS3167(t)
	})

	tempDir, provider := initSeededFeedTestProject(t)
	require.NoError(t, datacell.WriteAgentChatChannelConfig(tempDir, datacell.AgentChatChannelConfig{
		SchemaVersion:         datacell.AgentChatChannelSchemaVersion,
		Enabled:               true,
		DeliveryMode:          datacell.DeliveryModeNotify,
		FeedID:                "AGF-MTLS-3167",
		ContractSchemaVersion: "1",
	}))
	seedFeedMTLSAccounts(t, tempDir)

	certDir := t.TempDir()
	ca := newFeedMTLSTestCA(t, certDir, "Feed Remote mTLS Test CA")
	_, addr, traceBuf := startFeedMTLSServer(t, tempDir, ca, certDir)

	t.Run("operational_remote_mtls_wake_delivers_to_mtls_watch_via_flags_and_env", func(t *testing.T) {
		runOperationalRemoteMTLS3167(t, tempDir, provider, addr, ca, certDir, traceBuf)
	})

	runNegativeBoundaryRemoteMTLS3167(t, tempDir, provider, addr, ca, certDir)
}
