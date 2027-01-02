package lifecycle

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func setupWALTestRoot(t *testing.T) string {
	t.Helper()
	projectRoot := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, CloseLifecycleWAL(projectRoot))
		InvalidateWALStatusCache(projectRoot)
	})
	return projectRoot
}

func TestEnsureStatusTransitionInWAL_AppendsMissingTransitionAndIsIdempotent(t *testing.T) {
	projectRoot := setupWALTestRoot(t)

	const bliID = "BLI-WAL-3873-001"
	AppendStatusTransition(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusPlanned, objects.ObjectStatusInProgress)

	// No-op boundaries: empty inputs and identical from/to statuses.
	EnsureStatusTransitionInWAL("", objects.KindBacklogItem, bliID, objects.ObjectStatusInProgress, objects.ObjectStatusComplete)
	EnsureStatusTransitionInWAL(projectRoot, "", bliID, objects.ObjectStatusInProgress, objects.ObjectStatusComplete)
	EnsureStatusTransitionInWAL(projectRoot, objects.KindBacklogItem, "", objects.ObjectStatusInProgress, objects.ObjectStatusComplete)
	EnsureStatusTransitionInWAL(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusInProgress, "")
	EnsureStatusTransitionInWAL(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusInProgress, objects.ObjectStatusInProgress)

	st, found, err := LookupLatestWALState(projectRoot, objects.KindBacklogItem, bliID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, objects.ObjectStatusInProgress, st.Status)

	// Appends in_progress -> complete when WAL is behind.
	EnsureStatusTransitionInWAL(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusInProgress, objects.ObjectStatusComplete)

	st, found, err = LookupLatestWALState(projectRoot, objects.KindBacklogItem, bliID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, objects.ObjectStatusComplete, st.Status)

	// Second call is idempotent (no duplicate event appended).
	EnsureStatusTransitionInWAL(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusInProgress, objects.ObjectStatusComplete)

	wal, err := GetOrCreateLifecycleWAL(projectRoot)
	require.NoError(t, err)
	var transitions int
	require.NoError(t, wal.ReplayFrom(0, func(ev *LifecycleEvent) error {
		if ev.EventType == EventTypeStatusTransition && ev.ID == bliID && ev.ToStatus == objects.ObjectStatusComplete {
			transitions++
		}
		return nil
	}))
	require.Equal(t, 1, transitions)
}

func TestUpdaterApply_InProgressBacklogItemToComplete_AppendsLifecycleWAL(t *testing.T) {
	projectRoot := setupWALTestRoot(t)

	ctx := context.Background()
	pool := testkit.PrepareGraphConnectionForTest(t)
	realStorage := storage.NewPoolAwareGraphStorage(pool, projectRoot)
	sysCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	const bliID = "BLI-UPD-3873-001"
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Updater WAL parity test",
		objects.FieldKeyDescription:     "Verify Updater.apply appends in_progress -> complete to lifecycle WAL",
		objects.FieldKeyEstimatedEffort: "1h",
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
	})
	AppendStatusTransition(projectRoot, objects.KindBacklogItem, bliID, objects.ObjectStatusPlanned, objects.ObjectStatusInProgress)

	updater := &Updater{
		projectRoot: projectRoot,
		getStorage:  func(string) (storage.ObjectStorageProvider, bool) { return realStorage, true },
		logger:      logging.NewEventLogger(ctx),
	}

	// Simulate Updater.apply running without cmd/zqk/app lifecycle hook registered.
	storage.SetLifecycleHookHandler(nil)
	err := updater.apply(ctx, TransitionRequest{
		Kind:     objects.KindBacklogItem,
		ID:       bliID,
		ToStatus: objects.ObjectStatusComplete,
	})
	require.NoError(t, err)

	got, err := realStorage.Read(ctx, secCtx, bliID)
	require.NoError(t, err)
	require.Equal(t, objects.ObjectStatusComplete, got[objects.FieldKeyStatus])

	InvalidateWALStatusCache(projectRoot)
	walState, found, err := LookupLatestWALState(projectRoot, objects.KindBacklogItem, bliID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, objects.ObjectStatusComplete, walState.Status)
}
