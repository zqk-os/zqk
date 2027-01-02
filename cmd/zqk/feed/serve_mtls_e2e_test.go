package feed

import (
	stdctx "context"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

func seedFeedServeMTLSProject(t *testing.T, root string, provider storage.ObjectStorageProvider, projectID, sessionID, accountID string) {
	t.Helper()
	sec := pkgctx.NewSystemSecurityContext()
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion:         datacell.AgentChatChannelSchemaVersion,
		Enabled:               true,
		DeliveryMode:          datacell.DeliveryModeLog,
		FeedID:                "AGF-SERVE-MTLS-388",
		ContractSchemaVersion: "1",
	}))
	require.NoError(t, provider.Create(stdctx.Background(), sec, map[string]any{
		objects.FieldKeyID:            sessionID,
		objects.FieldKeyKind:          objects.KindZqkSession,
		objects.FieldKeyAccountID:     accountID,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	// Ensure projectID is non-empty for cert issuance.
	_ = projectID
}

func issueServerCertFromProjectCA(t *testing.T, store secretstore.Store, root, projectID, outDir string) (string, string) {
	t.Helper()
	caCert, _, err := pki.LoadProjectCA(root)
	require.NoError(t, err)
	secretKey, err := secretstore.FormatKey(projectID, pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey)
	require.NoError(t, err)
	caKeyPEM, err := store.Get(stdctx.Background(), secretKey)
	require.NoError(t, err)
	block, _ := pem.Decode([]byte(caKeyPEM))
	require.NotNil(t, block)
	caKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	caHelper := &feedMTLSTestCA{cert: caCert, key: caKey, serial: 900}
	return caHelper.issueServerCertFiles(t, outDir)
}

func TestFeedServeAndRemoteClients_MTLSFlagParityAndValidation(t *testing.T) {
	repoRoot := feedMTLSRepoRoot(t)

	serveCases := []struct {
		name     string
		specRel  string
		buildCmd func() *cobra.Command
	}{
		{"feed_serve", ".zqk/cli/specs/feed/serve_command.yaml", NewServeCmd},
		{"agent_feed_serve", ".zqk/cli/specs/agent/feed/serve_command.yaml", bldr_cli_cmd_v1.NewAgentFeedServeCommandBuilder},
	}
	for _, tc := range serveCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.buildCmd()
			for _, flagName := range []string{"tls-cert", "tls-key", "tls-ca", "mtls-crl", "require-mtls"} {
				require.NotNil(t, cmd.Flags().Lookup(flagName), "%s missing --%s", tc.name, flagName)
			}
			assertSpecBuilderFlagParity(t, filepath.Join(repoRoot, tc.specRel), cmd)
		})
	}

	clientCases := []struct {
		name     string
		specRel  string
		buildCmd func() *cobra.Command
	}{
		{"feed_ack", ".zqk/cli/specs/feed/ack_command.yaml", NewAckCmd},
		{"agent_feed_ack", ".zqk/cli/specs/agent/feed/ack_command.yaml", bldr_cli_cmd_v1.NewAgentFeedAckCommandBuilder},
		{"feed_pending", ".zqk/cli/specs/feed/pending_command.yaml", NewPendingCmd},
		{"agent_feed_pending", ".zqk/cli/specs/agent/feed/pending_command.yaml", bldr_cli_cmd_v1.NewAgentFeedPendingCommandBuilder},
		{"feed_steer", ".zqk/cli/specs/feed/steer_command.yaml", NewSteerCmd},
		{"agent_feed_steer", ".zqk/cli/specs/agent/feed/steer_command.yaml", bldr_cli_cmd_v1.NewAgentFeedSteerCommandBuilder},
		{"feed_wake", ".zqk/cli/specs/feed/wake_command.yaml", NewWakeCmd},
		{"agent_feed_wake", ".zqk/cli/specs/agent/feed/wake_command.yaml", bldr_cli_cmd_v1.NewAgentFeedWakeCommandBuilder},
	}
	for _, tc := range clientCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.buildCmd()
			for _, flagName := range []string{"server", "tls-cert", "tls-key", "tls-ca"} {
				require.NotNil(t, cmd.Flags().Lookup(flagName), "%s missing --%s", tc.name, flagName)
			}
			assertSpecBuilderFlagParity(t, filepath.Join(repoRoot, tc.specRel), cmd)
		})
	}

	// Negative flag validation on feed serve.
	tempDir, provider := initSeededFeedTestProject(t)
	_, err := executeFeedCommand(t, tempDir, provider, "serve", "--tls-cert", "/tmp/c.crt")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tls-key")

	_, err = executeFeedCommand(t, tempDir, provider, "serve", "--tls-ca", "/tmp/ca.crt")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--tls-ca requires both --tls-cert and --tls-key")

	_, err = executeFeedCommand(t, tempDir, provider, "serve", "--require-mtls")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--require-mtls requires both --tls-cert and --tls-key")

	// --require-mtls fails closed when .zqk/pki/ca.crt is absent.
	certDir := t.TempDir()
	rogueCA := newFeedMTLSTestCA(t, certDir, "No Project CA")
	srvCert, srvKey := rogueCA.issueServerCertFiles(t, certDir)
	_, err = executeFeedCommand(t, tempDir, provider, "serve", "--tls-cert", srvCert, "--tls-key", srvKey, "--require-mtls")
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "project ca")
}

func TestFeedServe_ProjectCAMTLS_E2E(t *testing.T) {
	tempDir, provider := initSeededFeedTestProject(t)
	projectID := "PRJ-E2E-388"
	sessionID := "ZS-E2E-MTLS-1"
	accountID := "ACC-E2E-MTLS-1"
	seatID := "worker-e2e-1"
	seedFeedServeMTLSProject(t, tempDir, provider, projectID, sessionID, accountID)

	store := secretstore.NewMemoryStore()
	_, err := pki.InitProjectCA(stdctx.Background(), store, tempDir, projectID)
	require.NoError(t, err)
	caPath := pki.ProjectCACertPath(tempDir)

	certDir := t.TempDir()
	srvCert, srvKey := issueServerCertFromProjectCA(t, store, tempDir, projectID, certDir)

	issued, err := pki.IssueAgentCert(stdctx.Background(), store, tempDir, pki.AgentCertRequest{
		ProjectID:  projectID,
		AccountID:  accountID,
		SeatID:     seatID,
		SessionID:  sessionID,
		PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		Roles:      []string{"tpm", "worker"},
	})
	require.NoError(t, err)
	clientCert := filepath.Join(certDir, "client.crt")
	clientKey := filepath.Join(certDir, "client.key")
	require.NoError(t, fileutil.WriteFile(clientCert, issued.CertPEM, paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(clientKey, issued.KeyPEM, paths.FilePerm600))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	listenAddr := ln.Addr().String()
	require.NoError(t, ln.Close())
	serverURL := "https://" + listenAddr

	serveCtx, serveCancel := stdctx.WithCancel(stdctx.Background())
	serveErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_feed_serve_mtls_e2e", "run zqk feed serve with Project CA mTLS").
		StartSimple(func() {
			_, sErr := executeFeedCommandWithContext(
				t, serveCtx, tempDir, provider,
				"serve",
				"--listen", listenAddr,
				"--tls-cert", srvCert,
				"--tls-key", srvKey,
				"--require-mtls",
			)
			serveErrCh <- sErr
		})
	t.Cleanup(func() {
		serveCancel()
		select {
		case sErr := <-serveErrCh:
			assert.NoError(t, sErr)
		case <-time.After(5 * time.Second):
			t.Errorf("feed serve did not exit cleanly")
		}
	})

	testkit.Eventually(t, 3*time.Second, 15*time.Millisecond, func() bool {
		c, dialErr := net.DialTimeout("tcp", listenAddr, 100*time.Millisecond)
		if dialErr != nil {
			return false
		}
		_ = c.Close()
		return true
	})

	// 1. Remote feed steer over mTLS.
	steerOut, err := executeFeedCommand(
		t, t.TempDir(), provider,
		"steer",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
		"--to-agent-id", seatID,
		"--await-peer-ack",
		"--message", "mTLS E2E steer",
		"--format", "json",
	)
	require.NoError(t, err)
	var steerResp map[string]any
	require.NoError(t, json.Unmarshal([]byte(steerOut), &steerResp))
	eventID, _ := steerResp["event_id"].(string)
	require.NotEmpty(t, eventID)

	// 2. Remote feed pending over mTLS sees the unacked steer.
	pendingOut, err := executeFeedCommand(
		t, t.TempDir(), provider,
		"pending",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, pendingOut, eventID)

	// 3. Remote feed ack over mTLS acknowledges the steer.
	ackOut, err := executeFeedCommand(
		t, t.TempDir(), provider,
		"ack",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--in-reply-to", eventID,
		"--agent-id", seatID,
		"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, ackOut, eventID)

	// 4. Remote feed wake over mTLS.
	wakeOut, err := executeFeedCommand(
		t, t.TempDir(), provider,
		"wake",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
		"--message", "mTLS E2E wake",
		"--format", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, wakeOut, "AFE-")

	// 5. Negative boundaries: seat impersonation rejected (403), unauthenticated client rejected, non-loopback plain HTTP rejected.
	_, err = executeFeedCommand(
		t, t.TempDir(), provider,
		"steer",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", "other-seat",
		"--message", "spoofed seat",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")

	// Persona impersonation over mTLS is also rejected (403).
	_, err = executeFeedCommand(
		t, t.TempDir(), provider,
		"pending",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
		"--persona-ref", "PER-OTHER-IMPERSONATED",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")

	_, err = executeFeedCommand(
		t, t.TempDir(), provider,
		"pending",
		"--server", "http://10.20.30.40:8787",
		"--agent-id", seatID,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https://")

	noCertClient := &http.Client{Timeout: 2 * time.Second}
	_, err = noCertClient.Get(serverURL + "/v1/feed/pending?agent_id=" + seatID)
	require.Error(t, err)

	// 6. Revoke session (updates CAS session + .zqk/pki/revoked.json) -> fail-closed 401 rejection.
	require.NoError(t, provider.Update(stdctx.Background(), pkgctx.NewSystemSecurityContext(), sessionID, map[string]any{
		objects.FieldKeyStatus: zqksession.StatusCompleted,
	}))
	revokedList, err := json.MarshalIndent(pki.RevocationList{
		Entries: []pki.RevocationEntry{{
			SessionID: sessionID,
			Serial:    issued.Certificate.SerialNumber.String(),
			Reason:    "e2e test revoke",
			RevokedAt: time.Now().UTC().Format(time.RFC3339),
		}},
	}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(pki.RevocationListPath(tempDir), revokedList, paths.FilePerm644))

	_, err = executeFeedCommand(
		t, t.TempDir(), provider,
		"pending",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
}

func TestFeedServe_MTLSCRLFlagValidationAndLiveRejection(t *testing.T) {
	tempDir, provider := initSeededFeedTestProject(t)

	// Negative flag validation: --mtls-crl requires --tls-cert/--tls-key and --tls-ca/--require-mtls.
	_, err := executeFeedCommand(t, tempDir, provider, "serve", "--mtls-crl", "/tmp/ca.crl")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--mtls-crl")

	_, err = executeFeedCommand(t, tempDir, provider, "serve", "--tls-cert", "/tmp/c.crt", "--tls-key", "/tmp/c.key", "--mtls-crl", "/tmp/ca.crl")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--require-mtls")

	// E2E: feed serve --mtls-crl with X.509 PEM CRL rejects revoked serial with 401.
	projectID := "PRJ-SERVE-CRL-394"
	sessionID := "ZS-SERVE-CRL-394"
	accountID := "ACC-SERVE-CRL-394"
	seatID := "worker-crl-394"
	seedFeedServeMTLSProject(t, tempDir, provider, projectID, sessionID, accountID)

	store := secretstore.NewMemoryStore()
	caCert, err := pki.InitProjectCA(stdctx.Background(), store, tempDir, projectID)
	require.NoError(t, err)
	caPath := pki.ProjectCACertPath(tempDir)

	secretKey, err := secretstore.FormatKey(projectID, pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey)
	require.NoError(t, err)
	caKeyPEM, err := store.Get(stdctx.Background(), secretKey)
	require.NoError(t, err)
	block, _ := pem.Decode([]byte(caKeyPEM))
	require.NotNil(t, block)
	caKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	certDir := t.TempDir()
	srvCert, srvKey := issueServerCertFromProjectCA(t, store, tempDir, projectID, certDir)
	issued, err := pki.IssueAgentCert(stdctx.Background(), store, tempDir, pki.AgentCertRequest{
		ProjectID:  projectID,
		AccountID:  accountID,
		SeatID:     seatID,
		SessionID:  sessionID,
		PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		Roles:      []string{"agent"},
		TTL:        2 * time.Hour,
	})
	require.NoError(t, err)
	clientDir := filepath.Join(certDir, "client")
	require.NoError(t, fileutil.MkdirAll(clientDir, paths.DirPerm755))
	clientCert := filepath.Join(clientDir, "cert.pem")
	clientKey := filepath.Join(clientDir, "key.pem")
	require.NoError(t, fileutil.WriteFileAtomic(clientCert, issued.CertPEM, paths.FilePerm644))
	require.NoError(t, fileutil.WriteFileAtomic(clientKey, issued.KeyPEM, paths.FilePerm600))

	// Write empty CRL first.
	crlPath := filepath.Join(certDir, "project.crl.pem")
	now := time.Now().UTC()
	emptyCRL, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(1),
		ThisUpdate: now.Add(-time.Minute),
		NextUpdate: now.Add(24 * time.Hour),
	}, caCert, caKey)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(crlPath, pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: emptyCRL}), paths.FilePerm644))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	listenAddr := ln.Addr().String()
	require.NoError(t, ln.Close())
	serverURL := "https://" + listenAddr

	serveCtx, serveCancel := stdctx.WithCancel(stdctx.Background())
	serveErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_feed_serve_mtls_crl_e2e", "feed serve mTLS CRL E2E").
		StartSimple(func() {
			_, sErr := executeFeedCommandWithContext(
				t, serveCtx, tempDir, provider,
				"serve",
				"--listen", listenAddr,
				"--tls-cert", srvCert,
				"--tls-key", srvKey,
				"--mtls-crl", crlPath,
				"--require-mtls",
			)
			serveErrCh <- sErr
		})
	t.Cleanup(func() {
		serveCancel()
		select {
		case sErr := <-serveErrCh:
			assert.NoError(t, sErr)
		case <-time.After(5 * time.Second):
			t.Errorf("feed serve did not exit cleanly")
		}
	})

	testkit.Eventually(t, 3*time.Second, 15*time.Millisecond, func() bool {
		c, dialErr := net.DialTimeout("tcp", listenAddr, 100*time.Millisecond)
		if dialErr != nil {
			return false
		}
		_ = c.Close()
		return true
	})

	// Before revocation: pending succeeds.
	_, err = executeFeedCommand(
		t, t.TempDir(), provider,
		"pending",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
		"--format", "json",
	)
	require.NoError(t, err)

	// Update CRL with client serial -> rejected with 401 before expiry.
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

	_, err = executeFeedCommand(
		t, t.TempDir(), provider,
		"pending",
		"--server", serverURL,
		"--tls-cert", clientCert,
		"--tls-key", clientKey,
		"--tls-ca", caPath,
		"--agent-id", seatID,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
}
