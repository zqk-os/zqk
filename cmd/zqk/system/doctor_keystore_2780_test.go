package system

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestSystemDoctor_WarnsOnReadableInProjectAuditorPrivKey_GH2780(t *testing.T) {
	root := t.TempDir()
	keystoreDir := filepath.Join(root, paths.ProjectDataDir, "keystore")
	require.NoError(t, fileutil.MkdirAll(keystoreDir, paths.DirPerm755))

	// Clean project without auditor.priv passes hygiene check
	cleanChk := checkDoctorHygiene(context.Background(), root)
	assert.Equal(t, DoctorStatusPass, cleanChk.Status)

	// Project with readable .zqk/keystore/auditor.priv emits a clear warning
	privPath := filepath.Join(keystoreDir, "auditor.priv")
	require.NoError(t, fileutil.WriteFile(privPath, []byte("dummy-key-fixture\n"), paths.FilePerm600))

	warnChk := checkDoctorHygiene(context.Background(), root)
	assert.Equal(t, DoctorStatusWarn, warnChk.Status)
	assert.Contains(t, warnChk.Detail, "auditor.priv")
	assert.Contains(t, warnChk.Remediation, "outside the project directory")
}

func TestSystemDoctor_MigrateAuditorKeyClearsWarningAndResolvesExternalKey(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")

	root := t.TempDir()
	keystoreDir := filepath.Join(root, paths.ProjectDataDir, "keystore")
	require.NoError(t, fileutil.MkdirAll(keystoreDir, paths.DirPerm755))

	privPath := filepath.Join(keystoreDir, "auditor.priv")
	origSigner, err := qa.NewAuditorSigner(privPath)
	require.NoError(t, err)

	// Before migration: hygiene emits a warning.
	beforeChk := checkDoctorHygiene(context.Background(), root)
	assert.Equal(t, DoctorStatusWarn, beforeChk.Status)
	assert.Contains(t, beforeChk.Detail, "auditor.priv")

	// Run doctor's auditor key migration helper.
	summary, err := remediateDoctorMigrateAuditorKey(context.Background(), root)
	require.NoError(t, err)
	assert.Contains(t, summary, qa.AuditorMigrateStatusMigrated)

	// After migration: hygiene passes with 0 warnings and external key resolves cleanly.
	afterChk := checkDoctorHygiene(context.Background(), root)
	assert.Equal(t, DoctorStatusPass, afterChk.Status)
	assert.False(t, fileutil.Exists(privPath))

	expectedExt := filepath.Join(fakeHome, ".config", "zqk", "auditor.priv")
	assert.Equal(t, expectedExt, qa.ResolveAuditorPrivKeyPath(root))

	reloaded, err := qa.NewAuditorSigner(qa.ResolveAuditorPrivKeyPath(root))
	require.NoError(t, err)
	assert.Equal(t, origSigner.PublicKey(), reloaded.PublicKey())

	// Command exposes --migrate-auditor-key flag.
	docCmd := NewDoctorCmd()
	assert.NotNil(t, docCmd.Flags().Lookup(doctorFlagMigrateAuditorKey))
}
