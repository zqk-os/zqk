package system

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSyncUpgradeBinaryStore_DryRunLiveUpdateAndIdempotent(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	srcDir := t.TempDir()
	srcBin := filepath.Join(srcDir, "zqk")
	require.NoError(t, fileutil.WriteFile(srcBin, []byte("#!/bin/sh\necho v1\n"), paths.FilePerm755))

	wantStoreDir := filepath.Join(home, ".zqk", runtime.GOOS+"-"+runtime.GOARCH, "bin")
	wantLinkPath := filepath.Join(home, ".zqk", "bin")
	wantBinPath := filepath.Join(wantStoreDir, "zqk")

	// 1. Dry-run detects missing store and symlink without mutating disk.
	dryRes := syncUpgradeBinaryStore(home, srcBin, true)
	require.NotNil(t, dryRes)
	assert.False(t, dryRes.Skipped)
	assert.Empty(t, dryRes.Warning)
	assert.True(t, dryRes.Updated)
	assert.True(t, dryRes.SymlinkUpdated)
	assert.Equal(t, wantStoreDir, dryRes.StoreDir)
	assert.Equal(t, wantLinkPath, dryRes.SymlinkPath)
	assert.NoFileExists(t, wantBinPath)
	_, lstatErr := fileutil.Lstat(wantLinkPath)
	assert.Error(t, lstatErr)

	// 2. Live sync populates ~/.zqk/<os>-<arch>/bin/{zqk,zgrep} and ~/.zqk/bin symlink.
	liveRes := syncUpgradeBinaryStore(home, srcBin, false)
	require.NotNil(t, liveRes)
	assert.False(t, liveRes.Skipped)
	assert.Empty(t, liveRes.Warning)
	assert.True(t, liveRes.Updated)
	assert.True(t, liveRes.SymlinkUpdated)
	assert.FileExists(t, wantBinPath)

	gotBytes, err := fileutil.ReadFile(wantBinPath)
	require.NoError(t, err)
	assert.Equal(t, "#!/bin/sh\necho v1\n", string(gotBytes))

	zgrepTarget, err := fileutil.Readlink(filepath.Join(wantStoreDir, "zgrep"))
	require.NoError(t, err)
	assert.Equal(t, "zqk", zgrepTarget)

	linkTarget, err := fileutil.Readlink(wantLinkPath)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(runtime.GOOS+"-"+runtime.GOARCH, "bin"), linkTarget)

	// 3. Idempotent second run reports no changes needed.
	idemRes := syncUpgradeBinaryStore(home, srcBin, false)
	require.NotNil(t, idemRes)
	assert.False(t, idemRes.Updated)
	assert.False(t, idemRes.SymlinkUpdated)
	assert.Empty(t, idemRes.Warning)

	// 4. Updated source binary refreshes the store binary.
	require.NoError(t, fileutil.WriteFile(srcBin, []byte("#!/bin/sh\necho v2-upgraded\n"), paths.FilePerm755))
	updRes := syncUpgradeBinaryStore(home, srcBin, false)
	require.NotNil(t, updRes)
	assert.True(t, updRes.Updated)
	assert.False(t, updRes.SymlinkUpdated)
	gotBytes, err = fileutil.ReadFile(wantBinPath)
	require.NoError(t, err)
	assert.Equal(t, "#!/bin/sh\necho v2-upgraded\n", string(gotBytes))
}

func TestSyncUpgradeBinaryStore_SkipsTestBinaryAndWarnsOnNonEmptyDir(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	skipRes := syncUpgradeBinaryStore(home, "/tmp/go-build123/system.test", false)
	require.NotNil(t, skipRes)
	assert.True(t, skipRes.Skipped)

	// Non-empty ~/.zqk/bin directory produces a warning without deleting existing files.
	srcDir := t.TempDir()
	srcBin := filepath.Join(srcDir, "zqk")
	require.NoError(t, fileutil.WriteFile(srcBin, []byte("#!/bin/sh\necho v1\n"), paths.FilePerm755))

	existingBinDir := filepath.Join(home, ".zqk", "bin")
	require.NoError(t, fileutil.MkdirAll(existingBinDir, paths.DirPerm755))
	keepFile := filepath.Join(existingBinDir, "custom")
	require.NoError(t, fileutil.WriteFile(keepFile, []byte("keep"), paths.FilePerm644))

	warnRes := syncUpgradeBinaryStore(home, srcBin, false)
	require.NotNil(t, warnRes)
	assert.NotEmpty(t, warnRes.Warning)
	assert.FileExists(t, keepFile)
}

func TestFormatSystemUpgradeSummary_BinaryStore(t *testing.T) {
	t.Parallel()

	out := formatSystemUpgradeSummary(&SystemUpgradeResult{
		DryRun: true,
		BinaryStore: &UpgradeBinaryStoreResult{
			StoreDir:       "/home/u/.zqk/linux-amd64/bin",
			SymlinkPath:    "/home/u/.zqk/bin",
			Updated:        true,
			SymlinkUpdated: true,
		},
	})
	assert.Contains(t, out, "Binary store:   would update (/home/u/.zqk/bin -> /home/u/.zqk/linux-amd64/bin)")
}
