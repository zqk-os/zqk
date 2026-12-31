package grant

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeTempEd25519KeyPairFiles(t *testing.T, dir string) (privPath, pubPath, pubHex string) {
	t.Helper()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)

	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	privPath = filepath.Join(dir, "operator.ed25519")
	require.NoError(t, fileutil.WriteFile(privPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), 0o600))

	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	pubPath = filepath.Join(dir, "operator.ed25519.pub")
	require.NoError(t, fileutil.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o644))

	return privPath, pubPath, hex.EncodeToString(pub)
}

func TestGrantCLI_DelegationLifecycle_TrustAnchorVerifyExportImportRevoke(t *testing.T) {
	sourceRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(sourceRoot, ".zqk", "process"), 0o755))

	targetRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(targetRoot, ".zqk", "process"), 0o755))

	keyDir := t.TempDir()
	privPath, pubPath, _ := writeTempEd25519KeyPairFiles(t, keyDir)

	// 1. Register trust anchor in source kernel.
	out, err := runGrantCmd(t, sourceRoot, "trust-anchor", "add", "--public-key", pubPath, "--label", "op-main", "--json")
	require.NoError(t, err)
	var anchor guard.TrustAnchor
	require.NoError(t, json.Unmarshal([]byte(out), &anchor))
	assert.Equal(t, "op-main", anchor.Label)

	// 2. Issue signed delegation grant in source kernel.
	out, err = runGrantCmd(t, sourceRoot, "delegate",
		"--delegator", "operator-alice",
		"--delegate-seat", "peer-coord-1",
		"--delegate-persona", "PER-TPM",
		"--allow", "steering",
		"--allow", "handoff",
		"--exclude", "deploy",
		"--expires-in", "2h",
		"--reason", "Authorize sprint coordination",
		"--key", privPath,
		"--json",
	)
	require.NoError(t, err)
	var issued guard.DelegationGrant
	require.NoError(t, json.Unmarshal([]byte(out), &issued))
	assert.Contains(t, issued.ID, "DGR-")

	// 3. List delegation grants.
	out, err = runGrantCmd(t, sourceRoot, "list", "--delegation", "--seat", "peer-coord-1", "--json")
	require.NoError(t, err)
	var listItems []DelegationGrantListItem
	require.NoError(t, json.Unmarshal([]byte(out), &listItems))
	require.Len(t, listItems, 1)
	assert.True(t, listItems[0].Verified)
	assert.Equal(t, guard.DelegationStatusActive, listItems[0].Status)

	// 4. Verify in source kernel (valid, and exclusion fails with exit code 4).
	out, err = runGrantCmd(t, sourceRoot, "verify", issued.ID, "--seat", "peer-coord-1", "--persona", "PER-TPM", "--instruction-class", "steering", "--json")
	require.NoError(t, err)
	var verRes guard.DelegationVerificationResult
	require.NoError(t, json.Unmarshal([]byte(out), &verRes))
	assert.True(t, verRes.Valid)
	assert.Equal(t, guard.DelegationExitValid, verRes.ExitCode)

	_, err = runGrantCmd(t, sourceRoot, "verify", issued.ID, "--seat", "peer-coord-1", "--persona", "PER-TPM", "--instruction-class", "deploy")
	require.Error(t, err)
	var exitCoder interface{ ExitCode() int }
	require.True(t, errors.As(err, &exitCoder))
	assert.Equal(t, guard.DelegationExitScopeMismatch, exitCoder.ExitCode())

	// 5. Export portable bundle and import into target kernel.
	bundlePath := filepath.Join(t.TempDir(), "delegation-bundle.json")
	_, err = runGrantCmd(t, sourceRoot, "export", issued.ID, "--out", bundlePath, "--source-kernel", "source-k1")
	require.NoError(t, err)

	// Without trust anchor in target kernel, import fails closed.
	_, err = runGrantCmd(t, targetRoot, "import", bundlePath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "untrusted key")

	// Register trust anchor in target kernel, then import and verify.
	_, err = runGrantCmd(t, targetRoot, "trust-anchor", "add", "--public-key", pubPath, "--label", "op-main")
	require.NoError(t, err)
	out, err = runGrantCmd(t, targetRoot, "import", bundlePath, "--json")
	require.NoError(t, err)
	var imported guard.DelegationGrant
	require.NoError(t, json.Unmarshal([]byte(out), &imported))
	assert.Equal(t, issued.ID, imported.ID)

	_, err = runGrantCmd(t, targetRoot, "verify", issued.ID, "--seat", "peer-coord-1", "--persona", "PER-TPM", "--instruction-class", "handoff")
	require.NoError(t, err)

	// 6. Revoke in target kernel and confirm verify returns exit code 3.
	_, err = runGrantCmd(t, targetRoot, "revoke", issued.ID, "--reason", "done")
	require.NoError(t, err)

	_, err = runGrantCmd(t, targetRoot, "verify", issued.ID)
	require.Error(t, err)
	require.True(t, errors.As(err, &exitCoder))
	assert.Equal(t, guard.DelegationExitRevoked, exitCoder.ExitCode())
}

var _ = ed25519.PublicKeySize
