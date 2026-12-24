package authcred

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPersonaLessAgentSeatAllowed_Boundaries(t *testing.T) {
	t.Parallel()

	// Scoped seat role with safe permissions is allowed.
	assert.True(t, PersonaLessAgentSeatAllowed(
		[]string{AgentSeatRoleID},
		[]string{"read:*", "write:backlog_item"},
		[]string{"execute:test"},
	))

	// Missing AgentSeatRoleID is rejected.
	assert.False(t, PersonaLessAgentSeatAllowed([]string{"developer"}, []string{"read:*"}, nil))

	// Admin/system roles are always rejected even alongside AgentSeatRoleID.
	for _, privileged := range []string{"admin", "ROL-ADMIN", "system"} {
		assert.False(t, PersonaLessAgentSeatAllowed([]string{AgentSeatRoleID, privileged}, []string{"read:*"}, nil))
	}

	// Wildcard/administrative permissions are rejected in both role and account permissions.
	for _, perm := range []string{"*", "write:*", "delete:*", "admin", "admin:*"} {
		assert.False(t, PersonaLessAgentSeatAllowed([]string{AgentSeatRoleID}, []string{perm}, nil))
		assert.False(t, PersonaLessAgentSeatAllowed([]string{AgentSeatRoleID}, []string{"read:*"}, []string{perm}))
	}
}

func TestSessionTokenValidatorAndPresentedCredential(t *testing.T) {
	t.Cleanup(func() { RegisterSessionTokenValidator(nil) })

	root := t.TempDir()
	sessionToken := "ZS-1798055682819997000-abcdef12"

	// Unregistered validator fails closed.
	RegisterSessionTokenValidator(nil)
	_, err := validatedSessionAccount(root, sessionToken)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "session storage is unavailable")
	require.Error(t, verifySessionToken(root, sessionToken))

	// Validator returning an error propagates cleanly.
	sentinel := errors.New("session expired")
	RegisterSessionTokenValidator(func(projectRoot, token string) (string, error) {
		return "", sentinel
	})
	_, err = validatedSessionAccount(root, sessionToken)
	require.ErrorIs(t, err, sentinel)

	// Validator returning empty account_id fails closed.
	RegisterSessionTokenValidator(func(projectRoot, token string) (string, error) {
		return "   ", nil
	})
	_, err = validatedSessionAccount(root, sessionToken)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no account_id")

	// Validator returning active account succeeds across session lookup and VerifyPresentedCredential.
	RegisterSessionTokenValidator(func(projectRoot, token string) (string, error) {
		if projectRoot == root && token == sessionToken {
			return "ACC-AGENT-WORKER-1", nil
		}
		return "", errors.New("unknown session")
	})

	acc, ok := resolvePresentedSessionAccount("")
	assert.False(t, ok)
	assert.Empty(t, acc)

	t.Setenv("HOME", t.TempDir())
	t.Setenv("ZQK_TEST_BYPASS_AUTH", "0")
	t.Setenv("ZQK_API_KEY", sessionToken)
	t.Setenv("ZQK_ACCOUNT_ID", "")
	t.Setenv("ZQK_AGENT_ID", "")

	acc, ok = resolvePresentedSessionAccount(root)
	assert.True(t, ok)
	assert.Equal(t, "ACC-AGENT-WORKER-1", acc)

	envAcc, ok := ResolveActiveAccountFromEnv(root)
	assert.True(t, ok)
	assert.Equal(t, "ACC-AGENT-WORKER-1", envAcc)

	require.NoError(t, VerifyPresentedCredential(root))

	// Bare account ID in ZQK_API_KEY is rejected when bypass is disabled.
	t.Setenv("ZQK_API_KEY", "ACC-SYSTEM")
	err = VerifyPresentedCredential(root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bare account ID cannot be used")

	// Unrecognized issued API key is rejected.
	t.Setenv("ZQK_API_KEY", "zqk_live_00000000000000000000000000000000")
	err = VerifyPresentedCredential(root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid API key")

	// Empty ZQK_API_KEY with no credentials file fails closed.
	t.Setenv("ZQK_API_KEY", "")
	err = VerifyPresentedCredential(root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing token")
}

func TestResolveSeatAccountFromAgentEnv_HermeticIndex(t *testing.T) {
	root := t.TempDir()

	// Seed a hermetic account index mapping ACC-AGENT-WORKER-A.
	idxPath := paths.AccountIndexPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(idxPath), paths.DirPerm755))
	idxBytes, err := json.Marshal(map[string]any{
		"mappings": map[string]string{
			"ACC-AGENT-WORKER-A": "hash_worker_a",
		},
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(idxPath, idxBytes, paths.FilePerm644))

	t.Setenv("ZQK_API_KEY", "")
	t.Setenv("ZQK_ACCOUNT_ID", "")
	t.Setenv("ZQK_AGENT_ID", "worker-a")

	seatAcc, ok := ResolveSeatAccountFromAgentEnv(root)
	assert.True(t, ok)
	assert.Equal(t, "ACC-AGENT-WORKER-A", seatAcc)

	activeAcc, ok := ResolveActiveAccountFromEnv(root)
	assert.True(t, ok)
	assert.Equal(t, "ACC-AGENT-WORKER-A", activeAcc)

	t.Setenv("ZQK_AGENT_ID", "unregistered-worker")
	_, ok = ResolveSeatAccountFromAgentEnv(root)
	assert.False(t, ok)
}

func TestValidateDelegationClaims_AdversarialMatrix(t *testing.T) {
	root := t.TempDir()
	projectID, err := EnsureProjectID(root)
	require.NoError(t, err)
	assert.True(t, IsValidProjectID(projectID))
	assert.False(t, IsValidProjectID("not-a-valid-project-id"))

	now := time.Now().UTC().Truncate(time.Second)
	validTok := MCPDelegationToken{
		Version:         MCPDelegationTokenVersion,
		AccountID:       "ACC-AGENT-WORKER-A",
		ProjectID:       projectID,
		ProjectRootHash: ProjectRootHash(root),
		IssuedAt:        now.Add(-time.Minute).Format(time.RFC3339),
		ExpiresAt:       now.Add(5 * time.Minute).Format(time.RFC3339),
	}
	require.NoError(t, validateDelegationClaims(validTok, root, now))
	require.NoError(t, validateDelegationClaims(validTok, "", now))

	badCases := []struct {
		name    string
		mutate  func(*MCPDelegationToken)
		wantErr string
	}{
		{name: "missing account", mutate: func(d *MCPDelegationToken) { d.AccountID = "" }, wantErr: "incomplete token fields"},
		{name: "missing timestamps", mutate: func(d *MCPDelegationToken) { d.ExpiresAt = "" }, wantErr: "missing issued_at or expires_at"},
		{name: "bad issued_at", mutate: func(d *MCPDelegationToken) { d.IssuedAt = "not-a-time" }, wantErr: "invalid issued_at"},
		{name: "bad expires_at", mutate: func(d *MCPDelegationToken) { d.ExpiresAt = "not-a-time" }, wantErr: "invalid expires_at"},
		{name: "future issued_at", mutate: func(d *MCPDelegationToken) { d.IssuedAt = now.Add(time.Hour).Format(time.RFC3339) }, wantErr: "in the future"},
		{name: "excessive lifetime", mutate: func(d *MCPDelegationToken) { d.ExpiresAt = now.Add(24 * time.Hour).Format(time.RFC3339) }, wantErr: "invalid token lifetime"},
		{name: "expired", mutate: func(d *MCPDelegationToken) {
			d.IssuedAt = now.Add(-10 * time.Minute).Format(time.RFC3339)
			d.ExpiresAt = now.Add(-time.Minute).Format(time.RFC3339)
		}, wantErr: "token expired"},
		{name: "missing project binding", mutate: func(d *MCPDelegationToken) {
			d.ProjectID = ""
			d.ProjectRootHash = ""
		}, wantErr: "lacks project binding"},
		{name: "project id mismatch", mutate: func(d *MCPDelegationToken) { d.ProjectID = "proj_0000000000000000" }, wantErr: ErrProjectIdentityMismatch.Error()},
		{name: "project root hash mismatch", mutate: func(d *MCPDelegationToken) { d.ProjectRootHash = "deadbeef" }, wantErr: ErrProjectRootMismatch.Error()},
	}
	for _, tc := range badCases {
		tok := validTok
		tc.mutate(&tok)
		err := validateDelegationClaims(tok, root, now)
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.wantErr, tc.name)
	}

	// splitMCPDelegationToken negative boundaries.
	_, _, err = splitMCPDelegationToken("not-a-delegation-token")
	require.Error(t, err)
	_, _, err = splitMCPDelegationToken(MCPDelegationTokenPrefix + "onlyonepart")
	require.Error(t, err)
}

func TestSigningKeyRotation_EnvelopeAndMCPDelegationBoundaries(t *testing.T) {
	root := t.TempDir()

	// CheckCredentialFilePermissions and IsBareAccountToken boundaries.
	credFile := filepath.Join(root, "creds")
	require.NoError(t, CheckCredentialFilePermissions(credFile))
	require.NoError(t, fileutil.WriteFile(credFile, []byte("ACC-TEST\n"), paths.FilePerm600))
	require.NoError(t, CheckCredentialFilePermissions(credFile))
	require.NoError(t, os.Chmod(credFile, 0o660))
	err := CheckCredentialFilePermissions(credFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsafe writable permissions")

	assert.True(t, IsBareAccountToken("ACC-123"))
	assert.True(t, IsBareAccountToken("agent-session-token"))
	assert.False(t, IsBareAccountToken(""))
	assert.False(t, IsBareAccountToken("zqk_live_abc"))
	assert.True(t, strings.Contains(RecoveryHintForCredentialError(ErrProjectIdentityMismatch), "rebind") ||
		RecoveryHintForCredentialError(ErrProjectIdentityMismatch) != "")

	// Hermetic out-of-tree signing key rotation, envelope inspect, and WriteSignedCredential round-trip.
	t.Setenv("HOME", t.TempDir())
	assert.False(t, HasCredentialSigningKey())
	key1, err := RotateCredentialSigningKey()
	require.NoError(t, err)
	assert.NotEmpty(t, key1)
	assert.True(t, HasCredentialSigningKey())

	envCredPath := filepath.Join(root, ".zqk", "credentials")
	require.NoError(t, WriteSignedCredential(envCredPath, root, "ACC-AGENT-WORKER-A", time.Hour))
	rawEnv := ReadCredentialToken(envCredPath)
	inspected, err := InspectCredentialEnvelopeUnverified(rawEnv)
	require.NoError(t, err)
	assert.Equal(t, "ACC-AGENT-WORKER-A", inspected.AccountID)

	resolvedAcc, signed, err := ResolveFileCredential(envCredPath, root)
	require.NoError(t, err)
	assert.True(t, signed)
	assert.Equal(t, "ACC-AGENT-WORKER-A", resolvedAcc)

	// Negative boundaries on InspectCredentialEnvelopeUnverified & ResolveFileCredential.
	_, err = InspectCredentialEnvelopeUnverified("not-an-envelope")
	require.Error(t, err)
	_, err = InspectCredentialEnvelopeUnverified(CredentialEnvelopePrefix + "onlyonepart")
	require.Error(t, err)
	_, err = sanitizeSeatAccountID("   ")
	require.Error(t, err)
	cleanSeatID, err := sanitizeSeatAccountID("ACC-AGENT-FOO-BAR")
	require.NoError(t, err)
	assert.Equal(t, "ACC-AGENT-FOO-BAR", cleanSeatID)

	// Unsigned bare ACC-* token inside project-local credentials rejected while signing key is active.
	require.NoError(t, fileutil.WriteFile(envCredPath, []byte("ACC-SYSTEM\n"), paths.FilePerm600))
	_, _, err = ResolveFileCredential(envCredPath, root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsigned project credentials file")

	// Empty credential file resolves cleanly to empty token.
	require.NoError(t, fileutil.WriteFile(envCredPath, []byte("   \n"), paths.FilePerm600))
	emptyTok, emptySigned, err := ResolveFileCredential(envCredPath, root)
	require.NoError(t, err)
	assert.Empty(t, emptyTok)
	assert.False(t, emptySigned)

	// Missing/blank path in ResolveFileCredential returns empty cleanly.
	_, _, err = ResolveFileCredential("", root)
	require.NoError(t, err)
	_, _, err = ResolveFileCredential(filepath.Join(root, "does-not-exist"), root)
	require.NoError(t, err)

	// SignMCPDelegationToken + VerifyMCPDelegationToken round-trip and negative boundaries.
	secCtx := &pkgctx.SecurityContext{AccountID: "ACC-AGENT-WORKER-A", Roles: []string{"developer"}}
	signedDel, err := SignMCPDelegationToken(root, secCtx, os.Getpid(), 5*time.Minute)
	require.NoError(t, err)
	verifiedDel, err := VerifyMCPDelegationToken(signedDel, root)
	require.NoError(t, err)
	assert.Equal(t, "ACC-AGENT-WORKER-A", verifiedDel.AccountID)
	_, err = VerifyMCPDelegationToken(signedDel+"tampered", root)
	require.Error(t, err)
	_, err = SignMCPDelegationToken(root, nil, os.Getpid(), time.Minute)
	require.Error(t, err)
	clampedDel, err := SignMCPDelegationToken(root, secCtx, os.Getpid(), 24*time.Hour)
	require.NoError(t, err)
	verifiedClamped, err := VerifyMCPDelegationToken(clampedDel, root)
	require.NoError(t, err)
	issuedAt, err := time.Parse(time.RFC3339, verifiedClamped.IssuedAt)
	require.NoError(t, err)
	expiresAt, err := time.Parse(time.RFC3339, verifiedClamped.ExpiresAt)
	require.NoError(t, err)
	assert.LessOrEqual(t, expiresAt.Sub(issuedAt), MaxMCPDelegationTTL)
	defaultDel, err := SignMCPDelegationToken(root, secCtx, os.Getpid(), 0)
	require.NoError(t, err)
	_, err = VerifyMCPDelegationToken(defaultDel, root)
	require.NoError(t, err)
}

func TestAuthcred_KeystoreAndStatusBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// WriteIdentityStatus / ReadIdentityStatus round-trip and missing/empty root edges.
	WriteIdentityStatus("", IdentityStatus{})
	_, found := ReadIdentityStatus("")
	assert.False(t, found)
	_, found = ReadIdentityStatus(root)
	assert.False(t, found)

	wantStatus := IdentityStatus{
		AccountID: "ACC-AGENT-WORKER-A",
	}
	WriteIdentityStatus(root, wantStatus)
	gotStatus, found := ReadIdentityStatus(root)
	assert.True(t, found)
	assert.Equal(t, "ACC-AGENT-WORKER-A", gotStatus.AccountID)

	// lookupAccountIDForIssuedToken skips revoked, expired, and non-API-key records and resolves active match.
	rawAPIKey := "zqk_live_11223344556677889900aabbccddeeff"
	digest := NormalizeCredentialHash(HashIdentity(rawAPIKey))
	ksDir := filepath.Join(root, paths.ProjectDataDir, "process", "keystore")
	require.NoError(t, fileutil.MkdirAll(ksDir, paths.DirPerm755))

	records := map[string]string{
		"KS-REVOKED": strings.Join([]string{
			"id: KS-REVOKED",
			"kind: keystore",
			"key_type: api_key",
			"account_id: ACC-REVOKED",
			"credential_hash: " + digest,
			"revoked: true",
		}, "\n"),
		"KS-EXPIRED": strings.Join([]string{
			"id: KS-EXPIRED",
			"kind: keystore",
			"key_type: api_key",
			"account_id: ACC-EXPIRED",
			"credential_hash: " + digest,
			"expires_at: 2020-01-01T00:00:00Z",
		}, "\n"),
		"KS-SSH": strings.Join([]string{
			"id: KS-SSH",
			"kind: keystore",
			"key_type: ssh_key",
			"account_id: ACC-SSH",
			"credential_hash: " + digest,
		}, "\n"),
		"KS-ACTIVE": strings.Join([]string{
			"id: KS-ACTIVE",
			"kind: keystore",
			"key_type: api_key",
			"account_id: ACC-AGENT-WORKER-A",
			"credential_hash: " + digest,
		}, "\n"),
	}
	mappings := make(map[string]string, len(records))
	for id, body := range records {
		hash := strings.ToLower(strings.ReplaceAll(id, "-", "_"))
		mappings[id] = hash
		require.NoError(t, fileutil.WriteFile(filepath.Join(ksDir, hash+paths.YAMLExtension), []byte(body), paths.FilePerm644))
	}
	idxBytes, marshalErr := json.Marshal(map[string]any{"mappings": mappings})
	require.NoError(t, marshalErr)
	require.NoError(t, fileutil.WriteFile(filepath.Join(ksDir, "index.json"), idxBytes, paths.FilePerm644))

	foundAcc, ok := lookupAccountIDForIssuedToken(root, digest)
	assert.True(t, ok)
	assert.Equal(t, "ACC-AGENT-WORKER-A", foundAcc)

	_, ok = lookupAccountIDForIssuedToken(root, "0000000000000000000000000000000000000000000000000000000000000000")
	assert.False(t, ok)

	// ListAuthStrategyRecords returns empty cleanly on empty or uninitialized roots.
	assert.Empty(t, ListAuthStrategyRecords(""))
	assert.Empty(t, ListAuthStrategyRecords(root))
}
