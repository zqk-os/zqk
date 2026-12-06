package mcp

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWriteGuardedWorkspaceFileWithRoot_RejectsSymlinkEscapeBeforeMkdir(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()

	escapeDir := filepath.Join(root, "escape_dir")
	require.NoError(t, fileutil.Symlink(outside, escapeDir))

	err := writeGuardedWorkspaceFileWithRoot(root, "escape_dir/new_subdir/pwned.txt", "secret")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")

	// Must NOT have created new_subdir or pwned.txt outside project root
	_, statErr := fileutil.Stat(filepath.Join(outside, "new_subdir"))
	assert.True(t, fileutil.IsNotExist(statErr), "must not create directories outside project root before symlink verification")
}

func TestWriteGuardedWorkspaceFileWithRoot_RejectsDanglingSymlinkEscape(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "pwned_via_dangling.txt")

	dangling := filepath.Join(root, "dangling_link.txt")
	require.NoError(t, fileutil.Symlink(outsideFile, dangling))

	err := writeGuardedWorkspaceFileWithRoot(root, "dangling_link.txt", "payload")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")

	_, statErr := fileutil.Stat(outsideFile)
	assert.True(t, fileutil.IsNotExist(statErr), "must not create file outside project root via dangling symlink")
}

func TestWriteGuardedWorkspaceFileWithRoot_AllowsNormalNestedWrite(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, writeGuardedWorkspaceFileWithRoot(root, "sub/dir/ok.txt", "hello"))
	data, err := fileutil.ReadFile(filepath.Join(root, "sub/dir/ok.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
}

func TestCheckCandidatePathArg_RejectsDeepNestedPathUnderEscapingSymlink(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	evalRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)

	require.NoError(t, fileutil.Symlink(outside, filepath.Join(root, "link_out")))

	err = checkCandidatePathArg("link_out/nonexistent_a/nonexistent_b/file.txt", "link_out/nonexistent_a/nonexistent_b/file.txt", root, evalRoot, root, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes project root")
}
