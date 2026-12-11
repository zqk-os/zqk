package system

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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
