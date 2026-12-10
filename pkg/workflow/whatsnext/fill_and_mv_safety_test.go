package whatsnext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLooksLikeProductCLI_RejectsShellMetacharacters(t *testing.T) {
	t.Parallel()

	assert.True(t, looksLikeProductCLI("zqk system check --incremental"))
	assert.False(t, looksLikeProductCLI(""))
	assert.False(t, looksLikeProductCLI("zqk system check; rm -rf /"))
	assert.False(t, looksLikeProductCLI("zqk system check && echo pwned"))
	assert.False(t, looksLikeProductCLI("zqk system check | cat /etc/passwd"))
	assert.False(t, looksLikeProductCLI("zqk system check $(whoami)"))
	assert.False(t, looksLikeProductCLI("zqk system check `id`"))
	assert.False(t, looksLikeProductCLI("zqk system check\nrm -rf /"))
	assert.False(t, looksLikeProductCLI("zqk system check\r\nfoo"))
	assert.False(t, looksLikeProductCLI("zqk system check > /tmp/out"))
}

func TestSaveToLiteFile_RejectsSymlinkAndWritesAtomic0600(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	targetPath := WhatsNextLiteFilePath(tmpDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm755))

	outside := filepath.Join(tmpDir, "outside.json")
	require.NoError(t, fileutil.WriteFile(outside, []byte(`{"sentinel":true}`), paths.FilePerm600))
	require.NoError(t, os.Symlink(outside, targetPath))

	view := &WhatsNextMaterializedView{projectRoot: tmpDir}
	err := view.SaveToLiteFile()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-regular")

	rawOutside, err := fileutil.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, `{"sentinel":true}`, string(rawOutside))

	require.NoError(t, os.Remove(targetPath))
	require.NoError(t, view.SaveToLiteFile())

	info, err := fileutil.Lstat(targetPath)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.Equal(t, os.FileMode(paths.FilePerm600), info.Mode().Perm())
}
