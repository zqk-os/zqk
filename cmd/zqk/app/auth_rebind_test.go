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
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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
	require.NoError(t, fileutil.MkdirAll(specDir, 0o750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specDir, "account.yaml"), []byte("kind: account\nfields: {}\n"), 0o600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specDir, "role.yaml"), []byte("kind: role\nfields: {}\n"), 0o600))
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
	_, err = mac.Write([]byte(authcred.CredentialEnvelopePrefix + payloadB64))
	require.NoError(t, err)
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return authcred.CredentialEnvelopePrefix + payloadB64 + "." + sigB64
}

func runRebindCommandJSON(t *testing.T, projectRoot, outFileName string, args ...string) (authRebindReport, string) {
	t.Helper()
	outFile := filepath.Join(projectRoot, outFileName)
	cmd := NewAuthRebindCmd()
	outBuf := new(bytes.Buffer)
	errBuf := new(bytes.Buffer)
	cmd.SetOut(outBuf)
	cmd.SetErr(errBuf)
	cmd.SetArgs(append(append([]string{}, args...), "-f", "json", "-o", outFile))
	require.NoError(t, cmd.Execute())

	raw, err := fileutil.ReadFile(outFile)
	require.NoError(t, err)
	var report authRebindReport
	require.NoError(t, json.Unmarshal(raw, &report))
	return report, string(raw) + outBuf.String() + errBuf.String()
}

func assertVerifiedCredentialAccount(t *testing.T, credPath, projectRoot, expectedAccount string) {
	t.Helper()
	accID, verified, err := authcred.ResolveFileCredential(credPath, projectRoot)
	require.NoError(t, err)
	assert.True(t, verified)
	assert.Equal(t, expectedAccount, accID)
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
	dryReport, dryCombined := runRebindCommandJSON(t, projectRoot, "dry.json", "--dry-run")
	assert.Equal(t, rebindActionWouldRebind, dryReport.Action)
	assert.Equal(t, rebindStatusDryRun, dryReport.Status)
	assert.Equal(t, rebindStateLegacyMismatch, dryReport.CurrentState)
	assert.False(t, dryReport.Changed)
	assert.True(t, dryReport.DryRun)
	assert.Equal(t, legacyToken, authcred.ReadCredentialToken(credPath))
	assert.False(t, fileutil.IsRegularFile(paths.AuthRebindAuditLogPath(projectRoot)))
	assert.NotContains(t, dryCombined, authcred.CredentialEnvelopePrefix)
	assert.NotContains(t, dryCombined, keyHex)

	// 2. Non-interactive invocation without --confirm / -y fails closed.
	noConfirmCmd := NewAuthRebindCmd()
	noConfirmCmd.SetIn(strings.NewReader(""))
	noConfirmCmd.SetOut(new(bytes.Buffer))
	noConfirmCmd.SetErr(new(bytes.Buffer))
	err = noConfirmCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--confirm")

	// 3. Explicit --confirm rebinds credentials, records audit trail, and leaks zero secrets.
	report, rebindCombined := runRebindCommandJSON(t, projectRoot, "rebind.json", "--confirm", "--reason", "renamed repo directory")
	assert.Equal(t, rebindActionRebound, report.Action)
	assert.Equal(t, rebindStatusSuccess, report.Status)
	assert.True(t, report.Changed)
	assert.True(t, report.AuditRecorded)
	assert.True(t, authcred.IsValidProjectID(report.NewProjectID))
	assert.Equal(t, authcred.ReadProjectID(projectRoot), report.NewProjectID)
	assert.NotContains(t, rebindCombined, authcred.CredentialEnvelopePrefix)
	assert.NotContains(t, rebindCombined, keyHex)

	assertVerifiedCredentialAccount(t, credPath, projectRoot, "ACC-SYSTEM")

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
	noopReport, noopCombined := runRebindCommandJSON(t, projectRoot, "noop.json", "--confirm")
	assert.NotContains(t, noopCombined, authcred.CredentialEnvelopePrefix)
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
	report, reissueCombined := runRebindCommandJSON(t, projectRoot, "reissue.json", "--reissue-keystore", "--yes")
	assert.NotContains(t, reissueCombined, authcred.CredentialEnvelopePrefix)
	assert.Equal(t, rebindKeystoreReissue, report.KeystoreAction)
	assert.Equal(t, rebindStateSigningKeyMissing, report.CurrentState)
	assert.True(t, report.Changed)

	assertVerifiedCredentialAccount(t, credPath, projectRoot, "ACC-SYSTEM")

	// Interactive prompt accepts exact "rebind" word and rejects anything else.
	require.NoError(t, promptRebindConfirmation(strings.NewReader("rebind\n"), new(bytes.Buffer), projectRoot))
	require.Error(t, promptRebindConfirmation(strings.NewReader("no\n"), new(bytes.Buffer), projectRoot))
}

func TestAuthRebind_RejectsInvalidAndPrototypeAccounts(t *testing.T) {
	_, projectRoot := setupMinimalInitializedAuthWorkspace(t)
	require.NotEmpty(t, projectRoot)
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
