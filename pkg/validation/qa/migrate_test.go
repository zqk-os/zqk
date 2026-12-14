package qa

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMigrateAuditorPrivKey_CopyVerifyRemoveAndIdempotent(t *testing.T) {
	projectRoot := t.TempDir()
	extDir := t.TempDir()
	destPath := filepath.Join(extDir, "auditor.priv")

	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	signer, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)
	expectedPubHex := signer.PublicKey()
	origBytes, err := fileutil.ReadFile(srcPath)
	require.NoError(t, err)
	require.NotEmpty(t, origBytes)

	// 1. Migrate from project root to external destination.
	res, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusMigrated, res.Status)
	assert.True(t, res.Verified)
	assert.True(t, res.SourceRemoved)
	assert.True(t, res.PublicKeyEnsured)
	assert.False(t, fileutil.Exists(srcPath), "source project-root private key must be removed")
	assert.True(t, fileutil.IsRegularFile(destPath), "destination private key must exist")

	migratedBytes, err := fileutil.ReadFile(destPath)
	require.NoError(t, err)
	assert.Equal(t, origBytes, migratedBytes, "migrated bytes must match original byte-for-byte")

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(destPath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm(), "migrated private key must have 0600 permissions")
	}

	pubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")
	pubBytes, err := fileutil.ReadFile(pubPath)
	require.NoError(t, err)
	assert.Equal(t, expectedPubHex, strings.TrimSpace(string(pubBytes)), "auditor.pub must match migrated private key")

	// 2. Idempotent second run reports already_migrated without error.
	res2, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusAlreadyMigrated, res2.Status)
	assert.True(t, res2.Verified)
	assert.False(t, res2.SourceRemoved)
}

func TestMigrateAuditorPrivKey_RefusesConflictingDestination(t *testing.T) {
	projectRoot := t.TempDir()
	extDir := t.TempDir()
	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	destPath := filepath.Join(extDir, "auditor.priv")

	_, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)
	_, err = NewAuditorSigner(destPath)
	require.NoError(t, err)

	_, err = MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to overwrite")
	assert.True(t, fileutil.IsRegularFile(srcPath), "source must remain untouched on conflict")
}

func TestMigrateAuditorPrivKey_RefusesDestInsideProjectRoot(t *testing.T) {
	projectRoot := t.TempDir()
	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	_, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)

	insideDest := filepath.Join(projectRoot, "keys", "auditor.priv")
	_, err = MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    insideDest,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "outside project root")
	assert.True(t, fileutil.IsRegularFile(srcPath))
}

func TestMigrateAuditorPrivKey_DryRunDoesNotModify(t *testing.T) {
	projectRoot := t.TempDir()
	extDir := t.TempDir()
	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	destPath := filepath.Join(extDir, "auditor.priv")

	_, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)

	res, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
		DestPath:    destPath,
		DryRun:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusDryRun, res.Status)
	assert.True(t, fileutil.IsRegularFile(srcPath), "dry-run must not remove source")
	assert.False(t, fileutil.Exists(destPath), "dry-run must not create destination")
}

func TestResolveAuditorPrivKeyPath_UsesMigratedExternalKey(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")

	projectRoot := t.TempDir()
	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	origSigner, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)

	res, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditorMigrateStatusMigrated, res.Status)

	expectedExt := filepath.Join(fakeHome, ".config", "zqk", "auditor.priv")
	resolved := ResolveAuditorPrivKeyPath(projectRoot)
	assert.Equal(t, expectedExt, resolved)

	loadedSigner, err := NewAuditorSigner(resolved)
	require.NoError(t, err)
	assert.Equal(t, origSigner.PublicKey(), loadedSigner.PublicKey())
	assert.False(t, fileutil.Exists(srcPath), "loading resolved external key must not recreate project-root auditor.priv")
}

func TestMigrateAuditorPrivKey_PreservesAttestSignVerify(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")

	projectRoot := t.TempDir()
	srcPath := DefaultAuditorPrivKeyPath(projectRoot)
	preSigner, err := NewAuditorSigner(srcPath)
	require.NoError(t, err)

	payload := []byte("attest-after-migrate-payload")
	preSig, err := preSigner.Sign(payload)
	require.NoError(t, err)
	require.NoError(t, VerifySignature(preSigner.PublicKey(), payload, preSig))

	res, err := MigrateAuditorPrivKey(MigrateAuditorKeyOptions{ProjectRoot: projectRoot})
	require.NoError(t, err)
	require.Equal(t, AuditorMigrateStatusMigrated, res.Status)
	require.True(t, res.PublicKeyEnsured)

	// Project-local auditor.pub must still verify pre-migration attestations.
	pubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")
	pubBytes, err := fileutil.ReadFile(pubPath)
	require.NoError(t, err)
	pubHex := strings.TrimSpace(string(pubBytes))
	require.Equal(t, preSigner.PublicKey(), pubHex)
	require.NoError(t, VerifySignature(pubHex, payload, preSig), "auditor.pub must still verify signatures after priv migration")

	// Resolved external private key must sign payloads that auditor.pub can verify.
	resolved := ResolveAuditorPrivKeyPath(projectRoot)
	postSigner, err := NewAuditorSigner(resolved)
	require.NoError(t, err)
	postSig, err := postSigner.Sign(payload)
	require.NoError(t, err)
	require.NoError(t, VerifySignature(pubHex, payload, postSig), "post-migration signatures must verify with project auditor.pub")
	assert.False(t, fileutil.Exists(srcPath), "project-root auditor.priv must remain absent after migration")
}
