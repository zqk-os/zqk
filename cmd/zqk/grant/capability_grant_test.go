package grant

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupEd25519KeyFiles(t *testing.T) (pub ed25519.PublicKey, pemPath, hexPath, seedHexPath string) {
	t.Helper()
	var priv ed25519.PrivateKey
	var err error
	pub, priv, err = guard.GenerateEd25519KeyPair()
	require.NoError(t, err)

	keyDir := t.TempDir()

	// PKCS8 PEM format.
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	pemPath = filepath.Join(keyDir, "approver.pem")
	require.NoError(t, fileutil.WriteFile(pemPath, pemBytes, paths.FilePerm600))

	// 128-char hex full private key format.
	hexPath = filepath.Join(keyDir, "approver.hex")
	require.NoError(t, fileutil.WriteFile(hexPath, []byte(hex.EncodeToString(priv)+"\n"), paths.FilePerm600))

	// 64-char hex seed format.
	seedHexPath = filepath.Join(keyDir, "approver.seed")
	require.NoError(t, fileutil.WriteFile(seedHexPath, []byte(hex.EncodeToString(priv.Seed())), paths.FilePerm600))

	return pub, pemPath, hexPath, seedHexPath
}

func TestNewGrantCmd_IncludesCapabilitySubcommands(t *testing.T) {
	cmd := NewGrantCmd()
	require.NotNil(t, cmd)
	names := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["issue"])
	assert.True(t, names["request"])
	assert.True(t, names["approve"])
	assert.True(t, names["list"])
	assert.True(t, names["revoke"])
}

func TestGrantCLI_CapabilityRequestApproveListRevokeLifecycle(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), paths.DirPerm755))
	pub, pemPath, hexPath, seedHexPath := setupEd25519KeyFiles(t)
	keyID := guard.Ed25519KeyID(pub)
	require.NoError(t, fileutil.MkdirAll(guard.TrustedKeysDir(projectRoot), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(guard.TrustedKeysDir(projectRoot), "approver.pub"), []byte(hex.EncodeToString(pub)+"\n"), paths.FilePerm600))

	// 1. Empty capability list before any grants are approved.
	out, err := runGrantCmd(t, projectRoot, "list", "--capability")
	require.NoError(t, err)
	assert.Contains(t, out, "No capability grants found.")

	// 2. Request a capability grant (text output, env default account).
	t.Setenv(zqkenv.AccountID().Name(), "ACC-DEV")
	out, err = runGrantCmd(t, projectRoot, "request",
		"--capability", "docker.build",
		"--lifetime", "once",
		"--constraint", "forbid_privileged=true",
		"--constraint", "max_output_bytes=32768",
		"--reason", "Build release container",
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Capability grant request recorded: CGRQ-")
	assert.Contains(t, out, "Capability: docker.build")
	assert.Contains(t, out, "Account:    ACC-DEV")
	assert.Contains(t, out, "Approve:    zqk grant approve --capability docker.build")

	// 3. Request a time-boxed role-scoped capability grant with --json output.
	out, err = runGrantCmd(t, projectRoot, "request",
		"--capability", "package.publish",
		"--role", "builder",
		"--lifetime", "until",
		"--expires-in", "30m",
		"--constraint", "allowed_registries=ghcr.io",
		"--constraint", "allowed_registries=docker.io",
		"--reason", "Cut v0.14.0 release",
		"--json",
	)
	require.NoError(t, err)
	var reqRec CapabilityGrantRequestRecord
	require.NoError(t, json.Unmarshal([]byte(out), &reqRec))
	assert.True(t, strings.HasPrefix(reqRec.ID, "CGRQ-"))
	assert.Equal(t, "package.publish", reqRec.Capability)
	assert.Equal(t, "builder", reqRec.Role)
	assert.Equal(t, guard.LifetimeUntil, reqRec.Lifetime)
	assert.Equal(t, "30m0s", reqRec.ExpiresIn)
	assert.Equal(t, []any{"ghcr.io", "docker.io"}, reqRec.Constraints["allowed_registries"])

	// Verify persisted request file exists on disk.
	reqFile := filepath.Join(capabilityRequestsDir(projectRoot), reqRec.ID+capabilityRequestFileExt)
	_, err = fileutil.Stat(reqFile)
	require.NoError(t, err)

	// 4. Approve a one-time capability grant using PKCS8 PEM key (text output).
	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")
	out, err = runGrantCmd(t, projectRoot, "approve",
		"--capability", "docker.build",
		"--account", "ACC-DEV",
		"--lifetime", "once",
		"--constraint", "forbid_privileged=true",
		"--constraint", "max_output_bytes=32768",
		"--reason", "Build release container",
		"--key", pemPath,
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Capability grant approved: CGR-")
	assert.Contains(t, out, "Capability: docker.build")
	assert.Contains(t, out, "Account:    ACC-DEV")
	assert.Contains(t, out, "Key ID:     "+keyID)
	assert.Contains(t, out, "Issued By:  ACC-APPROVER")

	// 5. Approve a role-scoped time-boxed grant using hex key (--json output) and verify signature.
	out, err = runGrantCmd(t, projectRoot, "approve",
		"--capability", "package.publish",
		"--role", "builder",
		"--lifetime", "until",
		"--expires-in", "1h",
		"--constraint", "require_digest=true",
		"--reason", "Publish release artifacts",
		"--key", hexPath,
		"--json",
	)
	require.NoError(t, err)
	var approvedRoleGrant guard.CapabilityGrant
	require.NoError(t, json.Unmarshal([]byte(out), &approvedRoleGrant))
	assert.True(t, strings.HasPrefix(approvedRoleGrant.ID, "CGR-"))
	assert.Equal(t, "package.publish", approvedRoleGrant.Capability)
	assert.Equal(t, "builder", approvedRoleGrant.Role)
	assert.Equal(t, guard.LifetimeUntil, approvedRoleGrant.Lifetime)
	assert.NotNil(t, approvedRoleGrant.ExpiresAt)
	assert.Equal(t, true, approvedRoleGrant.Constraints["require_digest"])
	require.NoError(t, guard.VerifyCapabilityGrantSignature(&approvedRoleGrant, map[string]ed25519.PublicKey{keyID: pub}))

	// 6. Approve a persona-scoped standing grant using 64-char hex seed key (--json).
	out, err = runGrantCmd(t, projectRoot, "approve",
		"--capability", "secret.sync",
		"--persona", "PER-SECOPS",
		"--lifetime", "standing",
		"--reason", "Standing secret sync",
		"--key", seedHexPath,
		"--json",
	)
	require.NoError(t, err)
	var approvedPersonaGrant guard.CapabilityGrant
	require.NoError(t, json.Unmarshal([]byte(out), &approvedPersonaGrant))
	assert.Equal(t, "PER-SECOPS", approvedPersonaGrant.PersonaRef)
	assert.Equal(t, guard.LifetimeStanding, approvedPersonaGrant.Lifetime)

	// 7. List capability grants (text, capability filter, status filter, JSON).
	out, err = runGrantCmd(t, projectRoot, "list", "--capability")
	require.NoError(t, err)
	assert.Contains(t, out, approvedRoleGrant.ID)
	assert.Contains(t, out, approvedPersonaGrant.ID)
	assert.Contains(t, out, "[active]")

	out, err = runGrantCmd(t, projectRoot, "list", "--capability-filter", "package.publish", "--json")
	require.NoError(t, err)
	var filtered []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(out), &filtered))
	require.Len(t, filtered, 1)
	assert.Equal(t, approvedRoleGrant.ID, filtered[0].ID)
	assert.Equal(t, capabilityStatusActive, filtered[0].Status)

	// 8. Revoke a CGR-... grant (text output, then verify status changes to revoked).
	t.Setenv(zqkenv.AccountID().Name(), "ACC-SECOPS")
	out, err = runGrantCmd(t, projectRoot, "revoke", approvedRoleGrant.ID, "--reason", "release completed")
	require.NoError(t, err)
	assert.Contains(t, out, "Capability grant revoked: "+approvedRoleGrant.ID)
	assert.Contains(t, out, "revoked_by=ACC-SECOPS")

	// Revoke another CGR-... grant with --json output.
	out, err = runGrantCmd(t, projectRoot, "revoke", approvedPersonaGrant.ID, "--reason", "rotating", "--json")
	require.NoError(t, err)
	var rev guard.CapabilityRevocation
	require.NoError(t, json.Unmarshal([]byte(out), &rev))
	assert.Equal(t, approvedPersonaGrant.ID, rev.GrantID)
	assert.Equal(t, "ACC-SECOPS", rev.RevokedBy)
	assert.Equal(t, "rotating", rev.Reason)

	// Verify list --capability --status revoked returns both revoked grants.
	out, err = runGrantCmd(t, projectRoot, "list", "--capability", "--status", "revoked", "--json")
	require.NoError(t, err)
	var revokedItems []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(out), &revokedItems))
	assert.Len(t, revokedItems, 2)

	// Verify list --capability --status active returns only the remaining 1 active grant.
	out, err = runGrantCmd(t, projectRoot, "list", "--capability", "--status", "active", "--json")
	require.NoError(t, err)
	var activeItems []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(out), &activeItems))
	assert.Len(t, activeItems, 1)
	assert.Equal(t, "docker.build", activeItems[0].Capability)

	// 9. Revoking a non-existent CGR-... grant returns an error.
	_, err = runGrantCmd(t, projectRoot, "revoke", "CGR-DOES-NOT-EXIST")
	require.Error(t, err)
}

func TestGrantCLI_CapabilityValidationErrors(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), paths.DirPerm755))
	_, pemPath, _, _ := setupEd25519KeyFiles(t)

	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.ApproverKey().Name(), "")

	t.Run("request missing capability", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "request", "--account", "ACC-1", "--reason", "r")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--capability")
	})

	t.Run("request missing reason", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--account", "ACC-1")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--reason")
	})

	t.Run("request missing target without env account", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--reason", "r")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "at least one of --account, --persona, or --role")
	})

	t.Run("request invalid lifetime", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--account", "ACC-1", "--lifetime", "forever", "--reason", "r")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid --lifetime")
	})

	t.Run("request until missing expires-in", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--account", "ACC-1", "--lifetime", "until", "--reason", "r")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "requires a positive --expires-in")
	})

	t.Run("request malformed constraint", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--account", "ACC-1", "--constraint", "noequals", "--reason", "r")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid --constraint")
	})

	t.Run("approve missing key", func(t *testing.T) {
		_, err := runGrantCmd(t, projectRoot, "approve", "--capability", "docker.build", "--account", "ACC-1", "--reason", "r")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ed25519 signing key is required")
	})

	t.Run("approve rejects key inside project root", func(t *testing.T) {
		insideKey := filepath.Join(projectRoot, "leaked.key")
		pemData, readErr := fileutil.ReadFile(pemPath)
		require.NoError(t, readErr)
		require.NoError(t, fileutil.WriteFile(insideKey, pemData, paths.FilePerm600))

		_, err := runGrantCmd(t, projectRoot, "approve", "--capability", "docker.build", "--account", "ACC-1", "--reason", "r", "--key", insideKey)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must reside outside project root")
	})

	t.Run("approve rejects corrupt key file", func(t *testing.T) {
		badKey := filepath.Join(t.TempDir(), "bad.key")
		require.NoError(t, fileutil.WriteFile(badKey, []byte("not-a-valid-key"), paths.FilePerm600))

		_, err := runGrantCmd(t, projectRoot, "approve", "--capability", "docker.build", "--account", "ACC-1", "--reason", "r", "--key", badKey)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported ed25519 private key format")
	})
}
