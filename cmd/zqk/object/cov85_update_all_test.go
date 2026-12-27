package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestCov85RunUpdateAll_ListFailure(t *testing.T) {
	st := &cov85ObjStorage{listErr: errCov85Obj}
	h := newCov85UpdateCmd(t, st, "all", "true", "kind", objects.KindBacklogItem, "field", "priority=high")

	err := runUpdateAll(h.cmd, nil)
	require.ErrorContains(t, err, "failed to list objects")
	require.ErrorIs(t, err, errCov85Obj)
	assert.Equal(t, 1, st.listCalls, "a list failure aborts without retrying")
	assert.NotContains(t, h.out.String(), "Success:")
}

func cov85UpdateAllListing(withID ...string) []map[string]any {
	listed := make([]map[string]any, 0, len(withID)+6)
	for _, id := range withID {
		listed = append(listed, cov85BLI(id))
	}
	for range 6 {
		listed = append(listed, map[string]any{objects.FieldKeyKind: objects.KindBacklogItem})
	}
	return listed
}

func TestCov85RunUpdateAll_PerObjectCacheContextSkipsIDLess(t *testing.T) {
	st := &cov85ObjStorage{listRes: &storage.QueryResult{Objects: cov85UpdateAllListing("BLI-COV85-ALL1", "BLI-COV85-ALL2")}}
	h := newCov85UpdateCmd(t, st, "all", "true", "kind", objects.KindBacklogItem, "field", "priority=high")

	require.NoError(t, runUpdateAll(h.cmd, nil))
	assert.Contains(t, h.out.String(), "Success: 2")
	require.Len(t, st.updated, 2, "objects without an id are skipped")
	assert.Equal(t, "high", st.updated["BLI-COV85-ALL1"][objects.FieldKeyPriority])
}

func TestCov85RunUpdateAll_NoUpdatesLeavesObjectsUntouched(t *testing.T) {
	st := &cov85ObjStorage{listRes: &storage.QueryResult{Objects: cov85UpdateAllListing("BLI-COV85-ALL1")}}
	h := newCov85UpdateCmd(t, st, "all", "true", "kind", objects.KindBacklogItem)

	require.NoError(t, runUpdateAll(h.cmd, nil))
	assert.Contains(t, h.out.String(), "Success: 0")
	assert.Empty(t, st.updated)
}

func TestCov85RunUpdateAll_ForceOnCriticalKindNeedsReasonCode(t *testing.T) {
	critical := objects.ListKernelCriticalKinds()
	require.NotEmpty(t, critical, "spec index must declare kernel-critical kinds")
	obj := map[string]any{objects.FieldKeyID: "OBJ-COV85-CRIT", objects.FieldKeyKind: critical[0], objects.FieldKeyTitle: "c"}
	st := &cov85ObjStorage{listRes: &storage.QueryResult{Objects: []map[string]any{obj}}}
	h := newCov85UpdateCmd(t, st, "all", "true", "kind", objects.KindBacklogItem, "field", "priority=high", "force", "true")

	require.ErrorContains(t, runUpdateAll(h.cmd, nil), "--reason-code is required when using --force/--override on critical kinds")
	assert.Empty(t, st.updated)
}

func TestCov85HasAppendFieldFlag(t *testing.T) {
	assert.True(t, hasAppendFieldFlag([]string{"title=x", "notes+=y"}))
	assert.False(t, hasAppendFieldFlag([]string{"title=x"}))
	assert.False(t, hasAppendFieldFlag(nil))
}
