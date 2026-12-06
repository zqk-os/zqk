package quality

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMatrixRegistryResolve_NilReceiverReturnsErrorWithoutPanic(t *testing.T) {
	t.Parallel()

	var reg *MatrixRegistry
	_, _, _, err := reg.Resolve("/tmp/proj", "")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoMatricesConfigured)
}

func TestResolveMatrixForCLI_FallsBackToLegacyDefaultAlias(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	regPath := filepath.Join(root, paths.DocsQualityDir, "matrix_registry.yaml")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(regPath)))
	raw := `schema_version: "2.0.0"
default: legacy_matrix
matrices:
  legacy_matrix:
    csv: docs/quality/m.csv
    profile: docs/quality/p.yaml
`
	require.NoError(t, fileutil.WriteFileAtomic(regPath, []byte(raw), paths.FilePerm600))

	res, err := ResolveMatrixForCLI(root, "", "", "", "")
	require.NoError(t, err)
	assert.Equal(t, "legacy_matrix", res.Alias)
	assert.Equal(t, filepath.Join(root, "docs/quality/m.csv"), res.CSVPath)
}

func TestCopyFileForBackup_AtomicWriteAndSamePathGuard(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "matrix.csv")
	dst := filepath.Join(dir, "matrix.csv.bak")
	require.NoError(t, fileutil.WriteFileAtomic(src, []byte("a,b\n1,2\n"), paths.FilePerm600))

	require.Error(t, copyFileForBackup(src, src))
	require.NoError(t, copyFileForBackup(src, dst))

	got, err := fileutil.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "a,b\n1,2\n", string(got))
}
