package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestHandleLifecycleHook_JournalsWithoutContextRoot_3510 reproduces GH #3510: a transition written
// with a context that has no lifecycle project root (verification callback) must still reach the WAL.
func TestHandleLifecycleHook_JournalsWithoutContextRoot_3510(t *testing.T) {
	// Prime repo-write-guard before t.Chdir so the temp project dir is not mistaken for the live repo.
	_ = fileutil.WorkspaceRootForTestIsolation()
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")
	t.Chdir(root)
	t.Cleanup(func() { _ = lifecycle.ResetLifecycleWALCache() })

	err := handleLifecycleHook(context.Background(), objects.KindAgentTask,
		objects.ObjectStatusPendingVerification, objects.ObjectStatusError,
		map[string]any{objects.FieldKeyID: "ATK-3510"})
	require.NoError(t, err)

	st, found, lookupErr := lifecycle.LookupLatestWALStatus(root, objects.KindAgentTask, "ATK-3510")
	require.NoError(t, lookupErr)
	require.True(t, found, "error transition must be journaled")
	require.Equal(t, objects.ObjectStatusError, st)
}
