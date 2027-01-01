package paths

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBinaryStorePlatformTagFor(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "darwin-arm64", BinaryStorePlatformTagFor("Darwin", "arm64"))
	assert.Equal(t, "linux-amd64", BinaryStorePlatformTagFor("linux", "x86_64"))
	assert.Equal(t, "linux-arm64", BinaryStorePlatformTagFor("LINUX", "aarch64"))
	assert.Equal(t, "", BinaryStorePlatformTagFor("", "amd64"))
	assert.Equal(t, "", BinaryStorePlatformTagFor("linux", ""))
	assert.Equal(t, runtime.GOOS+"-"+runtime.GOARCH, BinaryStorePlatformTag())
}

func TestUserBinaryStorePaths(t *testing.T) {
	t.Parallel()

	home := filepath.Join(string(filepath.Separator), "tmp", "test-home")
	assert.Equal(t, filepath.Join(home, ".zqk"), UserZQKDir(home))
	assert.Equal(t, filepath.Join(home, ".zqk", "linux-amd64", "bin"), UserBinaryStoreDirFor(home, "linux", "amd64"))
	assert.Equal(t, filepath.Join(home, ".zqk", "bin"), UserActiveBinSymlinkPath(home))
	assert.Equal(t, filepath.Join(home, ".zqk", runtime.GOOS+"-"+runtime.GOARCH, "bin", "zgrep"), UserBinaryStoreExecutablePath(home, "zgrep"))
	assert.Equal(t, filepath.Join(home, ".zqk", runtime.GOOS+"-"+runtime.GOARCH, "bin", "zqk"), UserBinaryStoreExecutablePath(home, ""))
}

func TestEnsureUserBinaryStoreSymlinkFor_CreatesUpdatesAndFailsClosed(t *testing.T) {
	t.Parallel()

	home := t.TempDir()

	// 1. Initial creation for darwin-arm64.
	storeDir, linkPath, changed, err := EnsureUserBinaryStoreSymlinkFor(home, "darwin", "arm64")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, filepath.Join(home, ".zqk", "darwin-arm64", "bin"), storeDir)
	assert.Equal(t, filepath.Join(home, ".zqk", "bin"), linkPath)
	assert.DirExists(t, storeDir)

	target, err := fileutil.Readlink(linkPath)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("darwin-arm64", "bin"), target)

	resolved, err := filepath.EvalSymlinks(linkPath)
	require.NoError(t, err)
	expectedResolved, err := filepath.EvalSymlinks(storeDir)
	require.NoError(t, err)
	assert.Equal(t, expectedResolved, resolved)

	// 2. Idempotent second call reports changed=false.
	_, _, changed, err = EnsureUserBinaryStoreSymlinkFor(home, "darwin", "arm64")
	require.NoError(t, err)
	assert.False(t, changed)

	// 3. Switching platform atomically retargets ~/.zqk/bin.
	linuxStore, _, changed, err := EnsureUserBinaryStoreSymlinkFor(home, "linux", "amd64")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.DirExists(t, linuxStore)

	target, err = fileutil.Readlink(linkPath)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("linux-amd64", "bin"), target)

	// 4. Empty existing directory at ~/.zqk/bin is replaced cleanly.
	homeEmptyDir := t.TempDir()
	emptyBin := filepath.Join(homeEmptyDir, ".zqk", "bin")
	require.NoError(t, fileutil.MkdirAll(emptyBin, DirPerm755))
	_, _, changed, err = EnsureUserBinaryStoreSymlinkFor(homeEmptyDir, "linux", "arm64")
	require.NoError(t, err)
	assert.True(t, changed)
	target, err = fileutil.Readlink(emptyBin)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("linux-arm64", "bin"), target)

	// 5. Non-empty existing directory at ~/.zqk/bin fails closed without data loss.
	homeNonEmpty := t.TempDir()
	nonEmptyBin := filepath.Join(homeNonEmpty, ".zqk", "bin")
	require.NoError(t, fileutil.MkdirAll(nonEmptyBin, DirPerm755))
	keepFile := filepath.Join(nonEmptyBin, "custom-tool")
	require.NoError(t, fileutil.WriteFile(keepFile, []byte("keep"), FilePerm644))
	_, _, _, err = EnsureUserBinaryStoreSymlinkFor(homeNonEmpty, "linux", "amd64")
	require.Error(t, err)
	assert.FileExists(t, keepFile)
}
