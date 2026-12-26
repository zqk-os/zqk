package cleanup

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunQuarantine_StatWalkAndRemoveErrorBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Non-IsNotExist stat error (NUL byte fails path safety / OS stat without IsNotExist).
	badPath := filepath.Join(t.TempDir(), "invalid\x00root")
	removed, errs := RunQuarantine(&QuarantineContext{
		QuarantineRoot: badPath,
		OlderThan:      time.Hour,
	})
	assert.Equal(t, 0, removed)
	require.Len(t, errs, 1)

	// 2. Unreadable subdirectory triggers filepath.Walk callback err != nil branch,
	// and read-only subdirectory containing an old YAML triggers fileutil.Remove error branch.
	qRoot := t.TempDir()
	unreadableDir := filepath.Join(qRoot, "unreadable")
	roDir := filepath.Join(qRoot, "readonly")
	require.NoError(t, fileutil.MkdirAll(unreadableDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(roDir, paths.DirPerm755))

	lockedOld := filepath.Join(roDir, "stale.yaml")
	require.NoError(t, fileutil.WriteStandardFile(lockedOld, []byte("id: STALE-1\n")))
	past := time.Now().Add(-48 * time.Hour)
	require.NoError(t, fileutil.Chtimes(lockedOld, past, past))

	require.NoError(t, fileutil.Chmod(unreadableDir, 0o000))
	require.NoError(t, fileutil.Chmod(roDir, 0o555))
	t.Cleanup(func() {
		if err := fileutil.Chmod(unreadableDir, paths.DirPerm755); err != nil {
			t.Errorf("restore unreadableDir mode: %v", err)
		}
		if err := fileutil.Chmod(roDir, paths.DirPerm755); err != nil {
			t.Errorf("restore roDir mode: %v", err)
		}
	})

	removed, errs = RunQuarantine(&QuarantineContext{
		QuarantineRoot: qRoot,
		OlderThan:      24 * time.Hour,
		Verbose:        true,
	})
	assert.Equal(t, 0, removed)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Error(), "remove")
}
