package object

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type allowAgentTaskAdapter struct{}

func (allowAgentTaskAdapter) Kind() string { return objects.KindAgentTask }

func (allowAgentTaskAdapter) Process(context.Context, *storage.KindProcessorContext, map[string]any) error {
	return nil
}

// kindProcessorStorage is a storage provider whose kind processors can be swapped during seeding.
type kindProcessorStorage interface {
	storage.ObjectStorageProvider
	GetKindProcessors() *storage.KindProcessorRegistry
}

// seedUnjournaledImplementedAgentTask reproduces the GH #3556 end state: the task is implemented in
// CAS without commit evidence while the lifecycle WAL still says in_progress.
func seedUnjournaledImplementedAgentTask(t *testing.T, tempDir string, provider kindProcessorStorage, id string) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	fieldRegistry := objects.GetGlobalFieldRegistry()
	require.NoError(t, fieldRegistry.LoadFields())
	seed := func(kind, objID, status string, extra map[string]any) {
		fields, err := fieldRegistry.GetFieldsForKind(kind)
		require.NoError(t, err)
		obj := createTestObject(kind, objID, fields, 0)
		obj[objects.FieldKeyStatus] = status
		for k, v := range extra {
			obj[k] = v
		}
		storage.CreateCASVisible(t, provider, ctx, secCtx, obj, status)
	}
	seed(objects.KindAgentSkill, "ASK-3556-TEST", objects.ObjectStatusApproved, nil)
	seed(objects.KindPersona, "PER-3556-TEST", objects.ObjectStatusImplemented, map[string]any{objects.FieldKeyAgentSkillRefs: []any{"ASK-3556-TEST"}})

	provider.GetKindProcessors().Register(allowAgentTaskAdapter{})
	seed(objects.KindAgentTask, id, objects.ObjectStatusImplemented, map[string]any{objects.FieldKeyAssigneePersonaRef: "PER-3556-TEST"})
	provider.GetKindProcessors().Register(&storage.AgentTaskProcessorAdapter{})

	lifecycle.AppendStatusTransition(tempDir, objects.KindAgentTask, id, objects.ObjectStatusPendingVerification, objects.ObjectStatusInProgress)
	require.Equal(t, objects.ObjectStatusInProgress, latestWALStatus(t, tempDir, id))
}

// journalLifecycleTransitions wires the storage lifecycle hook to the lifecycle WAL as the app
// composition root does, so the test sees what system check compares against.
func journalLifecycleTransitions(t *testing.T) {
	t.Helper()
	storage.SetLifecycleHookHandler(func(ctx context.Context, kind, from, to string, obj map[string]any) error {
		lifecycle.AppendStatusTransition(pkgctx.GetLifecycleProjectRoot(ctx), kind, objects.GetString(obj, objects.FieldKeyID), from, to)
		return nil
	})
	t.Cleanup(func() { storage.SetLifecycleHookHandler(nil) })
}

func latestWALStatus(t *testing.T, projectRoot, id string) string {
	t.Helper()
	lifecycle.InvalidateWALStatusCache(projectRoot)
	status, found, err := lifecycle.LookupLatestWALStatus(projectRoot, objects.KindAgentTask, id)
	require.NoError(t, err)
	require.True(t, found, "lifecycle WAL must hold an entry for %s", id)
	return status
}

// TestObjectDemote_AgentTaskImplementedToPendingVerificationRepairsWAL_3556 is the documented
// non-interactive repair for a flagged WAL mismatch: an audited demote back to pending_verification.
func TestObjectDemote_AgentTaskImplementedToPendingVerificationRepairsWAL_3556(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	t.Cleanup(func() {
		if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
			t.Logf("close lifecycle WAL: %v", err)
		}
	})
	id := "ATK-3556-REPAIR"
	seedUnjournaledImplementedAgentTask(t, tempDir, provider, id)
	journalLifecycleTransitions(t)
	readStatus := func() string {
		obj, err := provider.Read(storage.WithCLIOperation(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext(), id)
		require.NoError(t, err)
		return objects.GetString(obj, objects.FieldKeyStatus)
	}

	out, err := executeObjectCommand(t, tempDir, provider, "demote", id, "--to", objects.ObjectStatusPendingVerification)
	require.Error(t, err, "demote without --reason must stay refused: %s", out)
	require.Contains(t, err.Error(), "--reason")
	require.Contains(t, err.Error(), objects.ObjectStatusPendingVerification)
	require.Equal(t, objects.ObjectStatusImplemented, readStatus())

	reason := "GH #3556: implemented without a lifecycle WAL entry or commit evidence"
	out, err = executeObjectCommand(t, tempDir, provider, "demote", id, "--to", objects.ObjectStatusPendingVerification, "--reason", reason, "--dry-run")
	require.NoError(t, err, "dry-run output: %s", out)
	require.Contains(t, out, objects.ObjectStatusImplemented+" -> "+objects.ObjectStatusPendingVerification)
	require.Equal(t, objects.ObjectStatusImplemented, readStatus())

	out, err = executeObjectCommand(t, tempDir, provider, "demote", id, "--to", objects.ObjectStatusPendingVerification, "--reason", reason)
	require.NoError(t, err, "audited demote output: %s", out)
	require.Contains(t, out, reason)
	require.Equal(t, objects.ObjectStatusPendingVerification, readStatus())
	require.Equal(t, objects.ObjectStatusPendingVerification, latestWALStatus(t, tempDir, id), "repair must leave CAS and the lifecycle WAL in agreement")
}
