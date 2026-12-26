package architecture

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParsePackageSummary_SkipsSubdirsNonGoFilesAndCountsPackages(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	nestedDir := filepath.Join(dir, "nested")
	require.NoError(t, fileutil.MkdirAll(nestedDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(nestedDir, "ignored.go"), []byte("package nested\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte("# docs\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "a.go"), []byte("package alpha\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "b.go"), []byte("package alpha\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "a_test.go"), []byte("package alpha_test\n"), paths.FilePerm644))

	meta, err := ParsePackageSummary(dir)
	require.NoError(t, err)
	require.NotNil(t, meta)
	assert.Equal(t, dir, meta.Path)
	assert.Equal(t, 3, meta.FileCount)
	assert.Equal(t, LayerFoundation, meta.Layer)
}

func TestParsePackageSummary_InvalidGoSyntaxReturnsFirstParseError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "a_broken.go"), []byte("not valid go syntax\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "b_broken.go"), []byte("still broken %%%\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "c_valid.go"), []byte("package valid\n"), paths.FilePerm644))

	meta, err := ParsePackageSummary(dir)
	assert.Error(t, err)
	assert.Nil(t, meta)

	pkgs, parseErr := parseDirPackages(token.NewFileSet(), dir, nil, parser.PackageClauseOnly)
	assert.Error(t, parseErr)
	require.Len(t, pkgs, 1)
	require.Contains(t, pkgs, "valid")
	assert.Len(t, pkgs["valid"].Files, 1)
}

func TestClassifyLayer_BoundaryPaths(t *testing.T) {
	t.Parallel()

	assert.Equal(t, LayerAppSurface, ClassifyLayer("cmd/zqk"))
	assert.Equal(t, LayerAppSurface, ClassifyLayer("pkg/services/mcp/server"))
	assert.Equal(t, LayerCoreEngine, ClassifyLayer("pkg/storage"))
	assert.Equal(t, LayerCoreEngine, ClassifyLayer("pkg/scheduler/worker"))
	assert.Equal(t, LayerCoreEngine, ClassifyLayer("pkg/orchestration"))
	assert.Equal(t, LayerFoundation, ClassifyLayer("pkg/architecture"))
}
