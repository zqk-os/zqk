package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// TestHandleLifecycleHook_JournalsWithoutContextRoot_3510 reproduces GH #3510: a transition written
// with a context that has no lifecycle project root (verification callback) must still reach the WAL.
// The isolated project binds the test root under the current brand prefix, so the hook's fallback
// resolves to it regardless of which brand or test root earlier package tests left behind.
func TestHandleLifecycleHook_JournalsWithoutContextRoot_3510(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "lifecycle_hook_wal_3510",
		SkipFileStorage: true,
	})
	t.Cleanup(func() {
		require.NoError(t, lifecycle.CloseLifecycleWAL(proj.Root))
	})

	err := handleLifecycleHook(context.Background(), objects.KindAgentTask,
		objects.ObjectStatusPendingVerification, objects.ObjectStatusError,
		map[string]any{objects.FieldKeyID: "ATK-3510"})
	require.NoError(t, err)

	st, found, lookupErr := lifecycle.LookupLatestWALStatus(proj.Root, objects.KindAgentTask, "ATK-3510")
	require.NoError(t, lookupErr)
	require.True(t, found, "error transition must be journaled")
	require.Equal(t, objects.ObjectStatusError, st)
}
