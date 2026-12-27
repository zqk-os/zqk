package object

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func newCov85UpdateCmd(t *testing.T, st storage.ObjectStorageProvider, flags ...string) cov85Harness {
	t.Helper()
	h := attachCov85Proc(t, NewUpdateCmd(), st, t.TempDir())
	setCov85Flags(t, h.cmd, flags...)
	return h
}

func TestCov85ReadSingleUpdateCurrentObject_UnreadableBlobReconstitutes(t *testing.T) {
	st := &cov85ObjStorage{failReads: 1, readErr: errors.New("content hash mismatch: deadbeef")}
	h := newCov85UpdateCmd(t, st)

	current, reconstitute, err := readSingleUpdateCurrentObject(h.cmd, h.proc, "BLI-COV85-UPD", false)
	require.NoError(t, err)
	assert.Nil(t, current)
	assert.True(t, reconstitute)
}

func TestCov85PrepareNormalObjectUpdate_SeedsCurrentFromUpdates(t *testing.T) {
	h := newCov85UpdateCmd(t, &cov85ObjStorage{}, "relaxed", "true")
	updates := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTitle: "seeded"}

	prepared, err := prepareNormalObjectUpdate(h.cmd, h.proc, "BLI-COV85-UPD", nil, updates, false)
	require.NoError(t, err)
	assert.Equal(t, "BLI-COV85-UPD", prepared.current[objects.FieldKeyID])
	assert.Equal(t, "seeded", prepared.current[objects.FieldKeyTitle])
	assert.True(t, pkgctx.IsRelaxedValidation(prepared.opCtx))
}

func TestCov85ExecuteForceCreateUpdate_InfersKindAndSurfacesCreateFailure(t *testing.T) {
	st := &cov85ObjStorage{}
	h := newCov85UpdateCmd(t, st)

	require.NoError(t, executeForceCreateUpdate(h.cmd, h.proc, "GOAL-COV85-F", map[string]any{objects.FieldKeyTitle: "g"}))
	require.NoError(t, executeForceCreateUpdate(h.cmd, h.proc, "PRI-COV85-F", map[string]any{objects.FieldKeyTitle: "p"}))
	require.Len(t, st.created, 2)
	assert.Equal(t, objects.KindGoal, st.created[0][objects.FieldKeyKind])
	assert.Equal(t, objects.KindBacklogItem, st.created[1][objects.FieldKeyKind])

	st.createErr = errCov85Obj
	err := executeForceCreateUpdate(h.cmd, h.proc, "GOAL-COV85-F", map[string]any{objects.FieldKeyTitle: "g"})
	require.ErrorContains(t, err, "failed to create object with --force")
	require.ErrorIs(t, err, errCov85Obj)
}

func TestCov85ResolveFinalUpdatedObjectKind(t *testing.T) {
	assert.Equal(t, objects.KindGoal, resolveFinalUpdatedObjectKind(nil, map[string]any{objects.FieldKeyKind: objects.KindGoal}))
	assert.Equal(t, objects.KindBacklogItem, resolveFinalUpdatedObjectKind(nil, map[string]any{}))
	current := map[string]any{objects.FieldKeyKind: objects.KindRoadmap}
	assert.Equal(t, objects.KindRoadmap, resolveFinalUpdatedObjectKind(current, map[string]any{objects.FieldKeyKind: objects.KindGoal}))
}

func TestCov85EnforcePriorityOrder_ListFailureAndNoActivePlans(t *testing.T) {
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	err := enforcePriorityOrder(ctx, sec, &cov85ObjStorage{listErr: errCov85Obj}, "BLI-COV85-1")
	require.ErrorContains(t, err, "failed to query active priority plans")
	require.ErrorIs(t, err, errCov85Obj)
	assert.NoError(t, enforcePriorityOrder(ctx, sec, &cov85ObjStorage{}, "BLI-COV85-1"))
}

func TestCov85BuildBulkUpdateOperationContext_RelaxedAndUnset(t *testing.T) {
	h := newCov85UpdateCmd(t, &cov85ObjStorage{}, "unset-field", "stray")
	ctx, err := buildBulkUpdateOperationContext(h.cmd, h.proc, true, []string{objects.KindBacklogItem})
	require.NoError(t, err)
	assert.True(t, pkgctx.IsRelaxedValidation(ctx))
	assert.True(t, pkgctx.IsUnsetFieldOperation(ctx))
}

func cov85BLI(id string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyTitle:  "old title",
		objects.FieldKeyStatus: "draft",
	}
}

func TestCov85RunMultiTargetUpdate_SkipsUnreadableAndReportsBulkFailure(t *testing.T) {
	t.Cleanup(func() { storage.SetCacheChecker(nil) })
	st := &cov85ObjStorage{bulkErr: errCov85Obj, objs: map[string]map[string]any{"BLI-COV85-B": cov85BLI("BLI-COV85-B")}}
	h := newCov85UpdateCmd(t, st, "relaxed", "true", "field", "title=new title")

	err := runMultiTargetUpdate(h.cmd, h.proc, []string{"BLI-COV85-A", "BLI-COV85-B"})
	require.ErrorContains(t, err, "bulk update failed")
	require.Len(t, st.bulkItems, 1, "unreadable BLI-COV85-A is skipped")
	assert.Equal(t, "BLI-COV85-B", st.bulkItems[0].ID)
}

func TestCov85RunMultiTargetUpdate_DryRunForceAndBadData(t *testing.T) {
	st := &cov85ObjStorage{}
	h := newCov85UpdateCmd(t, st, "force", "true", "dry-run", "true", "field", "title=forced", "format", "json")
	require.NoError(t, runMultiTargetUpdate(h.cmd, h.proc, []string{"BLI-COV85-X", "BLI-COV85-Y"}))
	assert.Contains(t, h.out.String(), "Would update 2 objects")

	bad := newCov85UpdateCmd(t, st, "dry-run", "true", "data", "{bad: [", "format", "json")
	require.NoError(t, runMultiTargetUpdate(bad.cmd, bad.proc, []string{"BLI-COV85-B", "BLI-COV85-C"}))
	assert.Contains(t, bad.out.String(), "Would update 0 objects")
	assert.Empty(t, st.bulkItems, "dry-run never writes")
}
