package agent

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestCertProc(t *testing.T, root string) *cli.Processor {
	t.Helper()
	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)
	return proc
}

func TestAgentCert_IssueInspectRevokeLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "agent_cert_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	proc := newTestCertProc(t, root)

	projectID, err := authcred.EnsureProjectID(root)
	require.NoError(t, err)

	store := secretstore.NewMemoryStore()
	openStore := func(_ context.Context) (secretstore.Store, error) {
		return store, nil
	}
	_, err = pki.InitProjectCA(context.Background(), store, root, projectID)
	require.NoError(t, err)

	// Seed an active session object in CAS storage.
	sessionObj := map[string]any{
		objects.FieldKeyID:            "ZS-CERT-001",
		objects.FieldKeyKind:          objects.KindZqkSession,
		objects.FieldKeyAccountID:     "ACC-CERT-001",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, sessionObj))

	var issuedCertPath string
	var issuedSerial string

	// 1. Issue cert bound to ZS-CERT-001 (account populated from CAS session if omitted)
	{
		cmd := newCertIssueCmdWithStore(openStore)
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("session", "ZS-CERT-001"))
		require.NoError(t, cmd.Flags().Set("seat", "worker-1"))
		require.NoError(t, cmd.Flags().Set("roles", "tpm,worker"))
		require.NoError(t, cmd.Flags().Set("ttl", "2h"))
		require.NoError(t, cmd.Flags().Set("format", "json"))

		require.NoError(t, runCertIssue(cmd, proc, openStore))

		// Private key material must never appear in stdout
		assert.NotContains(t, out.String(), "EC PRIVATE KEY")

		var payload certIssuePayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, projectID, payload.ProjectID)
		assert.Equal(t, "ACC-CERT-001", payload.AccountID)
		assert.Equal(t, "worker-1", payload.SeatID)
		assert.Equal(t, "ZS-CERT-001", payload.SessionID)
		assert.Equal(t, []string{"tpm", "worker"}, payload.Roles)
		assert.NotEmpty(t, payload.Serial)
		issuedCertPath = payload.CertPath
		issuedSerial = payload.Serial

		// Verify key file permissions are 0600
		info, statErr := os.Stat(payload.KeyPath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm())

		// Verify certificate chains to Project CA
		certPEM, readErr := fileutil.ReadFile(issuedCertPath)
		require.NoError(t, readErr)
		block, _ := pem.Decode(certPEM)
		require.NotNil(t, block)
		leaf, parseErr := x509.ParseCertificate(block.Bytes)
		require.NoError(t, parseErr)
		_, pool, caErr := pki.LoadProjectCA(root)
		require.NoError(t, caErr)
		claims, verifyErr := pki.VerifyAgentCert(leaf, pool, time.Now().UTC())
		require.NoError(t, verifyErr)
		assert.Equal(t, "ACC-CERT-001", claims.AccountID)
		assert.Equal(t, "ZS-CERT-001", claims.SessionID)
	}

	// 2. Inspect issued certificate
	{
		cmd := NewCertInspectCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runCertInspect(cmd, []string{issuedCertPath}, proc))

		var payload certInspectPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, projectID, payload.ProjectID)
		assert.Equal(t, "ACC-CERT-001", payload.AccountID)
		assert.Equal(t, "worker-1", payload.SeatID)
		assert.Equal(t, "ZS-CERT-001", payload.SessionID)
		assert.Equal(t, []string{"tpm", "worker"}, payload.Roles)
		assert.Equal(t, issuedSerial, payload.Serial)
		assert.True(t, payload.CAVerified)
		assert.False(t, payload.Expired)
	}

	// 3. Revoke session + serial updates CAS session and .zqk/pki/revoked.json
	{
		cmd := NewCertRevokeCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("session", "ZS-CERT-001"))
		require.NoError(t, cmd.Flags().Set("serial", issuedSerial))
		require.NoError(t, cmd.Flags().Set("reason", "operator rotation"))
		require.NoError(t, cmd.Flags().Set("format", "json"))
		require.NoError(t, runCertRevoke(cmd, nil, proc))

		var payload certRevokePayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, "ZS-CERT-001", payload.SessionID)
		assert.Equal(t, issuedSerial, payload.Serial)
		assert.True(t, payload.SessionUpdated)

		updatedSess, readErr := fs.Read(context.Background(), secCtx, "ZS-CERT-001")
		require.NoError(t, readErr)
		assert.Equal(t, "completed", updatedSess[objects.FieldKeyStatus])
	}

	// 4. Issuing again for the revoked session must fail closed
	{
		cmd := newCertIssueCmdWithStore(openStore)
		require.NoError(t, cmd.Flags().Set("session", "ZS-CERT-001"))
		require.NoError(t, cmd.Flags().Set("account", "ACC-CERT-001"))
		err := runCertIssue(cmd, proc, openStore)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "revoked")
	}
}

func TestAgentCert_ExplicitFlagsWithoutCASSessionAndErrors(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "agent_cert_explicit_test",
	})
	root := proj.Root
	proc := newTestCertProc(t, root)

	store := secretstore.NewMemoryStore()
	openStore := func(_ context.Context) (secretstore.Store, error) {
		return store, nil
	}
	_, err := pki.InitProjectCA(context.Background(), store, root, "PRJ-EXPLICIT")
	require.NoError(t, err)

	outDir := filepath.Join(t.TempDir(), "custom-certs")
	cmd := newCertIssueCmdWithStore(openStore)
	var out bytes.Buffer
	cmd.SetOut(&out)
	require.NoError(t, cmd.Flags().Set("project", "PRJ-EXPLICIT"))
	require.NoError(t, cmd.Flags().Set("session", "SES-OFFLINE-1"))
	require.NoError(t, cmd.Flags().Set("account", "ACC-OFFLINE-1"))
	require.NoError(t, cmd.Flags().Set("out-dir", outDir))
	require.NoError(t, runCertIssue(cmd, proc, openStore))

	assert.Contains(t, out.String(), "Issued Agent Certificate")
	_, err = os.Stat(filepath.Join(outDir, certFileName))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(outDir, keyFileName))
	require.NoError(t, err)

	// Builder exposes issue, inspect, revoke subcommands
	certCmd := NewCertCmd()
	subNames := make([]string, 0, len(certCmd.Commands()))
	for _, sub := range certCmd.Commands() {
		subNames = append(subNames, sub.Name())
	}
	assert.ElementsMatch(t, []string{"issue", "inspect", "revoke"}, subNames)

	// Missing --session fails
	missingSess := newCertIssueCmdWithStore(openStore)
	require.ErrorContains(t, runCertIssue(missingSess, proc, openStore), "session ID is required")

	// Missing --session and --serial on revoke fails
	badRevoke := NewCertRevokeCmd()
	require.ErrorContains(t, runCertRevoke(badRevoke, nil, proc), "at least one of --session or --serial")

	// Inspect non-existent cert fails
	badInspect := NewCertInspectCmd()
	require.Error(t, runCertInspect(badInspect, []string{filepath.Join(outDir, "missing.pem")}, proc))
}
