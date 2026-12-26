package authcred

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupDelegationProject(t *testing.T) string {
	t.Helper()
	project := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(paths.ProjectDataDirPath(project)))
	_, err := EnsureProjectID(project)
	require.NoError(t, err)
	return project
}

func mintExpiredDelegationToken(t *testing.T, projectRoot, accountID string) string {
	t.Helper()
	key, err := LoadCredentialSigningKey()
	require.NoError(t, err)
	past := time.Now().UTC().Add(-10 * time.Minute)
	expiredPayload := MCPDelegationToken{
		Version:         MCPDelegationTokenVersion,
		AccountID:       accountID,
		ProjectID:       ReadProjectID(projectRoot),
		ProjectRootHash: ProjectRootHash(projectRoot),
		IssuedAt:        past.Format(time.RFC3339),
		ExpiresAt:       past.Add(time.Minute).Format(time.RFC3339),
	}
	rawBytes, err := json.Marshal(expiredPayload)
	require.NoError(t, err)
	b64 := base64.RawURLEncoding.EncodeToString(rawBytes)
	sig := base64.RawURLEncoding.EncodeToString(computeDelegationMAC(key, b64))
	return MCPDelegationTokenPrefix + b64 + "." + sig
}

func TestMCPDelegationToken_RoundTripAndValidation(t *testing.T) {
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())

	projectA := setupDelegationProject(t)
	projectB := setupDelegationProject(t)

	secCtx := &pkgctx.SecurityContext{
		AccountID:   "ACC-AGENT-VIEWER",
		Roles:       []string{"ROL-VIEWER"},
		Permissions: []string{"read:*"},
		PersonaID:   "PER-VIEWER",
	}

	tok, err := SignMCPDelegationToken(projectA, secCtx, 4242, DefaultMCPDelegationTTL)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(tok, MCPDelegationTokenPrefix))

	verified, err := VerifyMCPDelegationToken(tok, projectA)
	require.NoError(t, err)
	assert.Equal(t, secCtx.AccountID, verified.AccountID)
	assert.Equal(t, secCtx.Roles, verified.Roles)
	assert.Equal(t, secCtx.Permissions, verified.Permissions)
	assert.Equal(t, secCtx.PersonaID, verified.PersonaID)
	assert.Equal(t, 4242, verified.ParentPID)

	t.Run("rejects_cross_project_replay", func(t *testing.T) {
		_, err := VerifyMCPDelegationToken(tok, projectB)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrProjectIdentityMismatch)
	})

	t.Run("does_not_create_project_id_and_binds_root_hash", func(t *testing.T) {
		readOnlyDir := t.TempDir()
		otherDir := t.TempDir()
		roTok, signErr := SignMCPDelegationToken(readOnlyDir, secCtx, 1, DefaultMCPDelegationTTL)
		require.NoError(t, signErr)
		assert.False(t, fileutil.Exists(paths.ProjectDataDirPath(readOnlyDir)), "signing must not create .zqk state")
		_, vErr := VerifyMCPDelegationToken(roTok, readOnlyDir)
		require.NoError(t, vErr)
		_, vErr = VerifyMCPDelegationToken(roTok, otherDir)
		require.Error(t, vErr)
		assert.ErrorIs(t, vErr, ErrProjectRootMismatch)
	})

	t.Run("rejects_tampered_payload", func(t *testing.T) {
		parts := strings.Split(tok, ".")
		require.Len(t, parts, 4)
		payloadBytes, decErr := base64.RawURLEncoding.Strict().DecodeString(parts[2])
		require.NoError(t, decErr)
		mutated := strings.ReplaceAll(string(payloadBytes), "ACC-AGENT-VIEWER", "ACC-SYSTEM")
		forged := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString([]byte(mutated)) + "." + parts[3]
		_, err := VerifyMCPDelegationToken(forged, projectA)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrCredentialSignatureInvalid)
	})

	t.Run("rejects_credential_envelope_substitution", func(t *testing.T) {
		credTok, err := SignCredentialEnvelope(projectA, "ACC-SYSTEM", time.Minute)
		require.NoError(t, err)
		_, err = VerifyMCPDelegationToken(credTok, projectA)
		require.Error(t, err)
	})

	t.Run("rejects_expired_token", func(t *testing.T) {
		expiredTok := mintExpiredDelegationToken(t, projectA, "ACC-AGENT-VIEWER")
		_, err := VerifyMCPDelegationToken(expiredTok, projectA)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expired")
	})

	t.Run("rejects_missing_signing_key", func(t *testing.T) {
		t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
		_, err := VerifyMCPDelegationToken(tok, projectA)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrSigningKeyUnavailable)
	})

	t.Run("rejects_nil_secCtx", func(t *testing.T) {
		_, err := SignMCPDelegationToken(projectA, nil, 0, DefaultMCPDelegationTTL)
		require.Error(t, err)
	})
}
