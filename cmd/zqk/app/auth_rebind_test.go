package app

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupMinimalInitializedAuthWorkspace(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	// Minimal RBAC specs required by authcred.RequireRBACSpecs.
	specDir := paths.ObjectSpecsDir(root)
	require.NoError(t, os.MkdirAll(specDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "account.yaml"), []byte("kind: account\nfields: {}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "role.yaml"), []byte("kind: role\nfields: {}\n"), 0o600))
	return home, root
}

func makeLegacyPathBoundEnvelope(t *testing.T, oldRoot, accountID string) string {
	t.Helper()
	key, err := authcred.EnsureCredentialSigningKey()
	require.NoError(t, err)
	env := authcred.CredentialEnvelope{
		Version:         authcred.CredentialEnvelopeVersion,
		AccountID:       accountID,
		ProjectRootHash: authcred.ProjectRootHash(oldRoot),
		IssuedAt:        time.Now().UTC().Format(time.RFC3339),
	}
	payloadBytes, err := json.Marshal(env)
	require.NoError(t, err)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(authcred.CredentialEnvelopePrefix + payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return authcred.CredentialEnvelopePrefix + payloadB64 + "." + sigB64
}

func TestAuthRebind_DryRunRequiresConfirmAndRecoversIdempotently(t *testing.T) {
	_, projectRoot := setupMinimalInitializedAuthWorkspace(t)
	oldRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)
	legacyToken := makeLegacyPathBoundEnvelope(t, oldRoot, "ACC-SYSTEM")
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte(legacyToken+"\n")))

	keyBytes, err := authcred.LoadCredentialSigningKey()
	require.NoError(t, err)
	keyHex := hex.EncodeToString(keyBytes)

	// 1. Dry-run previews changes without mutating credentials or writing audit records.
	dryOutFile := filepath.Join(projectRoot, "dry.json")
	dryCmd := NewAuthRebindCmd()
	dryOut := new(bytes.Buffer)
	dryErr := new(bytes.Buffer)
	dryCmd.SetOut(dryOut)
	dryCmd.SetErr(dryErr)
	dryCmd.SetArgs([]string{"--dry-run", "-f", "json", "-o", dryOutFile})
	require.NoError(t, dryCmd.Execute())

	dryBytes, err := os.ReadFile(dryOutFile)
	require.NoError(t, err)
	var dryReport authRebindReport
	require.NoError(t, json.Unmarshal(dryBytes, &dryReport))
	assert.Equal(t, rebindActionWouldRebind, dryReport.Action)
	assert.Equal(t, rebindStatusDryRun, dryReport.Status)
	assert.Equal(t, rebindStateLegacyMismatch, dryReport.CurrentState)
	assert.False(t, dryReport.Changed)
	assert.True(t, dryReport.DryRun)
	assert.Equal(t, legacyToken, authcred.ReadCredentialToken(credPath))
	assert.False(t, fileutil.IsRegularFile(paths.AuthRebindAuditLogPath(projectRoot)))
	assert.NotContains(t, string(dryBytes)+dryOut.String(), authcred.CredentialEnvelopePrefix)
	assert.NotContains(t, string(dryBytes)+dryOut.String(), keyHex)

	// 2. Non-interactive invocation without --confirm / -y fails closed.
	noConfirmCmd := NewAuthRebindCmd()
	noConfirmCmd.SetIn(strings.NewReader(""))
	noConfirmCmd.SetOut(new(bytes.Buffer))
	noConfirmCmd.SetErr(new(bytes.Buffer))
	err = noConfirmCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--confirm")

	// 3. Explicit --confirm rebinds credentials, records audit trail, and leaks zero secrets.
	rebindOutFile := filepath.Join(projectRoot, "rebind.json")
	rebindCmd := NewAuthRebindCmd()
	rebindOut := new(bytes.Buffer)
	rebindErr := new(bytes.Buffer)
	rebindCmd.SetOut(rebindOut)
	rebindCmd.SetErr(rebindErr)
	rebindCmd.SetArgs([]string{"--confirm", "--reason", "renamed repo directory", "-f", "json", "-o", rebindOutFile})
	require.NoError(t, rebindCmd.Execute())

	rebindBytes, err := os.ReadFile(rebindOutFile)
	require.NoError(t, err)
	var report authRebindReport
	require.NoError(t, json.Unmarshal(rebindBytes, &report))
	assert.Equal(t, rebindActionRebound, report.Action)
	assert.Equal(t, rebindStatusSuccess, report.Status)
	assert.True(t, report.Changed)
	assert.True(t, report.AuditRecorded)
	assert.True(t, authcred.IsValidProjectID(report.NewProjectID))
	assert.Equal(t, authcred.ReadProjectID(projectRoot), report.NewProjectID)
	assert.NotContains(t, string(rebindBytes)+rebindOut.String()+rebindErr.String(), authcred.CredentialEnvelopePrefix)
	assert.NotContains(t, string(rebindBytes)+rebindOut.String()+rebindErr.String(), keyHex)

	// Verify rebound credential authenticates cleanly.
	accID, verified, err := authcred.ResolveFileCredential(credPath, projectRoot)
	require.NoError(t, err)
	assert.True(t, verified)
	assert.Equal(t, "ACC-SYSTEM", accID)

	// Verify durable audit log exists, has old/new metadata, and contains zero secrets.
	auditBytes, err := fileutil.ReadFile(paths.AuthRebindAuditLogPath(projectRoot))
	require.NoError(t, err)
	assert.NotContains(t, string(auditBytes), authcred.CredentialEnvelopePrefix)
	assert.NotContains(t, string(auditBytes), keyHex)
	var auditRec authRebindAuditRecord
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(auditBytes), &auditRec))
	assert.Equal(t, authRebindAuditEventType, auditRec.EventType)
	assert.Equal(t, rebindStateLegacyMismatch, auditRec.PreviousState)
	assert.Equal(t, report.NewProjectID, auditRec.NewProjectID)
	assert.Equal(t, "renamed repo directory", auditRec.Reason)

	// 4. Running `auth rebind --confirm` again is an idempotent no-op.
	noopOutFile := filepath.Join(projectRoot, "noop.json")
	noopCmd := NewAuthRebindCmd()
	noopOut := new(bytes.Buffer)
	noopCmd.SetOut(noopOut)
	noopCmd.SetErr(new(bytes.Buffer))
	noopCmd.SetArgs([]string{"--confirm", "-f", "json", "-o", noopOutFile})
	require.NoError(t, noopCmd.Execute())

	noopBytes, err := os.ReadFile(noopOutFile)
	require.NoError(t, err)
	var noopReport authRebindReport
	require.NoError(t, json.Unmarshal(noopBytes, &noopReport))
	assert.Equal(t, rebindActionNoop, noopReport.Action)
	assert.Equal(t, rebindStatusAlreadyBound, noopReport.Status)
	assert.False(t, noopReport.Changed)
}

func TestAuthRebind_LostKeystoreDisasterRecoveryAndInteractivePrompt(t *testing.T) {
	_, projectRoot := setupMinimalInitializedAuthWorkspace(t)
	credPath := paths.CredentialsPath(projectRoot)
	require.NoError(t, authcred.WriteSignedCredential(credPath, projectRoot, "ACC-SYSTEM", 0))

	// Simulate lost out-of-tree signing key.
	keyPath, err := authcred.CredentialSigningKeyPath()
	require.NoError(t, err)
	require.NoError(t, os.Remove(keyPath))
	_, _, verifyErr := authcred.ResolveFileCredential(credPath, projectRoot)
	require.Error(t, verifyErr)

	// Reissue keystore + rebind restores access cleanly.
	outFile := filepath.Join(projectRoot, "reissue.json")
	cmd := NewAuthRebindCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"--reissue-keystore", "--yes", "-f", "json", "-o", outFile})
	require.NoError(t, cmd.Execute())

	outBytes, err := os.ReadFile(outFile)
	require.NoError(t, err)
	var report authRebindReport
	require.NoError(t, json.Unmarshal(outBytes, &report))
	assert.Equal(t, rebindKeystoreReissue, report.KeystoreAction)
	assert.Equal(t, rebindStateSigningKeyMissing, report.CurrentState)
	assert.True(t, report.Changed)

	accID, verified, err := authcred.ResolveFileCredential(credPath, projectRoot)
	require.NoError(t, err)
	assert.True(t, verified)
	assert.Equal(t, "ACC-SYSTEM", accID)

	// Interactive prompt accepts exact "rebind" word and rejects anything else.
	require.NoError(t, promptRebindConfirmation(strings.NewReader("rebind\n"), new(bytes.Buffer), projectRoot))
	require.Error(t, promptRebindConfirmation(strings.NewReader("no\n"), new(bytes.Buffer), projectRoot))
}

func TestAuthRebind_RejectsInvalidAndPrototypeAccounts(t *testing.T) {
	_, _ = setupMinimalInitializedAuthWorkspace(t)
	for _, bad := range []string{"not-an-account", "ACC-DEV-MOCK", "ACC-NONEXISTENT-USER"} {
		cmd := NewAuthRebindCmd()
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"--confirm", "--account", bad})
		err := cmd.Execute()
		require.Error(t, err, "expected account %q to be rejected", bad)
	}
}

func TestAuthMiddleware_SurfacesRebindHintAndAllowsRebindCommand(t *testing.T) {
	_, projectRoot := setupMinimalInitializedAuthWorkspace(t)
	otherRoot := t.TempDir()
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(otherRoot), otherRoot, "ACC-SYSTEM", 0))
	// Copy otherRoot's valid signed credential into projectRoot (cross-project replay).
	foreignRaw, err := fileutil.ReadFile(paths.CredentialsPath(otherRoot))
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(paths.CredentialsPath(projectRoot), foreignRaw))

	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.APIKey().Name(), "")

	// A normal authenticated command fails closed with an actionable `auth rebind` hint.
	protectedCmd := &cobra.Command{Use: "protected"}
	mwErr := AuthMiddleware(protectedCmd, projectRoot)
	require.Error(t, mwErr)
	assert.Contains(t, mwErr.Error(), "auth rebind")

	// `auth rebind` itself is session-optional so operators can recover a broken workspace.
	rebindCmd := NewAuthRebindCmd()
	require.NoError(t, AuthMiddleware(rebindCmd, projectRoot))
}
