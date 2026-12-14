package keystore

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestKeystoreMigrateAuditorCmd(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir, "keystore"), paths.DirPerm755))

	srcPath := qa.DefaultAuditorPrivKeyPath(projectRoot)
	_, err := qa.NewAuditorSigner(srcPath)
	require.NoError(t, err)
	origBytes, err := fileutil.ReadFile(srcPath)
	require.NoError(t, err)

	extDir := t.TempDir()
	destPath := filepath.Join(extDir, "auditor.priv")

	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)

	// 1. First execution migrates auditor.priv to destPath with 0600, ensures auditor.pub, removes source.
	cmd := NewKeystoreCmd()
	cmd.SetArgs([]string{"migrate-auditor", "--dest", destPath, "--format", "json"})
	require.NoError(t, cmd.Execute())

	assert.False(t, fileutil.Exists(srcPath), "source project-root auditor.priv must be removed")
	assert.True(t, fileutil.IsRegularFile(destPath), "migrated external auditor.priv must exist")
	migratedBytes, err := fileutil.ReadFile(destPath)
	require.NoError(t, err)
	assert.Equal(t, origBytes, migratedBytes)
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(destPath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm())
	}
	pubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")
	assert.True(t, fileutil.IsRegularFile(pubPath), "project auditor.pub must be preserved/created")

	// 2. Second execution is idempotent.
	cmd2 := NewKeystoreCmd()
	cmd2.SetArgs([]string{"migrate-auditor", "--dest", destPath, "--format", "json"})
	require.NoError(t, cmd2.Execute())
}
