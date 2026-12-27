package agent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

// TestSyncLoop_VerifiedTaskWithoutCommitEvidenceStaysUnimplemented_3556 reproduces GH #3556: a
// pending_verification agent_task whose steps verify, but which records no commit evidence, must not
// reach implemented through the sync-loop's transactional status write.
func TestSyncLoop_VerifiedTaskWithoutCommitEvidenceStaysUnimplemented_3556(t *testing.T) {
	root, store := setupSyncLoopTestProject(t)

	ctx := storage.WithSkipWriteBehind(storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask))
	secCtx := pkgctx.NewSystemSecurityContext()
	taskID := "ATK-VERIFY-NO-EVIDENCE-3556"
	storage.CreateCASVisible(t, store, ctx, secCtx, map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Verified task without commit evidence",
		objects.FieldKeyStatus:             objects.ObjectStatusPendingVerification,
		objects.FieldKeySchemaVersion:      "2.0.0",
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaOrchestratorAlpha,
		objects.FieldKeyEstimatedEffort:    "1h",
		objects.FieldKeyTaskSteps: []any{
			map[string]any{
				objects.FieldKeyName:        "Step1",
				objects.FieldKeyTitle:       "Step 1",
				objects.FieldKeyStatus:      objects.ObjectStatusPendingVerification,
				"verification_strategy":     "command_exit_code",
				objects.FieldKeyCommand:     "echo ok",
				objects.FieldKeyDescription: "Exit code verification",
			},
		},
	}, objects.ObjectStatusPendingVerification)

	cmd := NewSyncLoopCmd()
	cmd.SetArgs([]string{taskID})
	errChan := make(chan error, 1)
	goroutinelabels.NewGoroutine("sync_loop_test", "runSyncLoop no commit evidence").StartSimple(func() {
		errChan <- cmd.ExecuteContext(context.Background())
	})

	select {
	case loopErr := <-errChan:
		require.ErrorContains(t, loopErr, "commit_hash")
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for runSyncLoop to refuse implemented without commit evidence")
	}

	updated, err := store.Read(pkgctx.WithBypassCache(context.Background()), secCtx, taskID)
	require.NoError(t, err)
	assert.NotEqual(t, objects.ObjectStatusImplemented, updated[objects.FieldKeyStatus])

	if writeQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(root); writeQueue != nil {
		require.NoError(t, writeQueue.FlushAll(1*time.Second))
		require.NoError(t, writeQueue.Shutdown())
	}
	require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, nil)))
}
