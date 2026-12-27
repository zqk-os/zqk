package object

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const cov85CreateID = "BLI-COV85-CREATE"

var cov85CreateBoolFlags = []string{"dry-run", "force", "promote", "cas", "override", "relaxed"}

func newCov85CreateCmd() *cobra.Command {
	return newCov85BareCmd("json", cov85CreateBoolFlags, []string{"reason-code"})
}

func TestCov85RunCreateWithData_RejectsUnknownKindAndManualStatus(t *testing.T) {
	cmd := newCov85CreateCmd()
	attachCov85Proc(t, cmd, &cov85ObjStorage{}, t.TempDir())

	require.Error(t, RunCreateWithData(cmd, "cov85_no_such_kind", map[string]any{}))

	status := map[string]any{objects.FieldKeyTitle: "t", objects.FieldKeyStatus: "complete"}
	require.ErrorContains(t, RunCreateWithData(cmd, objects.KindBacklogItem, status), "manual status assignment on create is prohibited")

	setCov85Flags(t, cmd, "override", "true")
	require.ErrorContains(t, RunCreateWithData(cmd, objects.KindBacklogItem, status), "--reason-code is required")
}

func TestCov85GuardManualStatusOnCreate_BlankStatusAllowed(t *testing.T) {
	cmd := newCov85CreateCmd()
	proc := attachCov85Proc(t, cmd, &cov85ObjStorage{}, t.TempDir()).proc
	assert.NoError(t, guardManualStatusOnCreate(cmd, proc, objects.KindBacklogItem, map[string]any{objects.FieldKeyStatus: "   "}))
	assert.NoError(t, guardManualStatusOnCreate(cmd, proc, objects.KindBacklogItem, map[string]any{objects.FieldKeyStatus: 7}))
}

func TestCov85RunCreateWithData_FillsKindAndReportsCreatedObject(t *testing.T) {
	st := &cov85ObjStorage{assignID: cov85CreateID}
	cmd := newCov85CreateCmd()
	out := attachCov85Proc(t, cmd, st, t.TempDir()).out

	require.NoError(t, RunCreateWithData(cmd, objects.KindBacklogItem, map[string]any{objects.FieldKeyTitle: "cov85 create"}))
	require.Len(t, st.created, 1)
	assert.Equal(t, objects.KindBacklogItem, st.created[0][objects.FieldKeyKind])
	assert.Contains(t, out.String(), cov85CreateID)
}

func TestCov85ExecuteObjectStorageCreate_ForceBranches(t *testing.T) {
	st := &cov85ObjStorage{createErr: storage.ErrObjectExists}
	cmd := newCov85CreateCmd()
	proc := attachCov85Proc(t, cmd, st, t.TempDir()).proc
	kind := objects.KindBacklogItem

	err := executeObjectStorageCreate(cmd, proc, map[string]any{objects.FieldKeyKind: kind}, kind, "", true, false, false)
	require.ErrorContains(t, err, "cannot use --force without object ID")

	st.updateErr = errCov85Obj
	obj := map[string]any{objects.FieldKeyID: cov85CreateID, objects.FieldKeyKind: kind}
	err = executeObjectStorageCreate(cmd, proc, obj, kind, "", true, false, false)
	require.ErrorContains(t, err, "failed to update existing object with --force")
	require.ErrorIs(t, err, errCov85Obj)
}

func TestCov85FinalizeCLIObjectCreate_EmptyIDWritesRepairDraft(t *testing.T) {
	root := t.TempDir()
	cmd := newCov85CreateCmd()
	h := attachCov85Proc(t, cmd, &cov85ObjStorage{}, root)

	err := finalizeCLIObjectCreate(cmd, h.proc, map[string]any{objects.FieldKeyTitle: "ghost"}, objects.KindBacklogItem, "", "")
	require.ErrorContains(t, err, "repair draft at")
	assert.Contains(t, h.out.String(), "create produced empty object id")
	drafts, globErr := filepath.Glob(filepath.Join(root, paths.ProjectDataDir, paths.DraftsDir, "create-repair-backlog_item-unknown-id-*.yaml"))
	require.NoError(t, globErr)
	assert.Len(t, drafts, 1)
}

func writeCov85DraftPlaneFile(t *testing.T, root, kind, id string) {
	t.Helper()
	path := storage.ObjectDraftPlanePath(root, kind, id)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, fileutil.WriteFile(path, []byte("id: "+id+"\n"), 0o600))
}

func TestCov85FinalizeCLIObjectCreate_DraftPlaneFileProvesVisibility(t *testing.T) {
	kind := objects.KindBacklogItem
	for _, failReads := range []int{1, 100} {
		root := t.TempDir()
		writeCov85DraftPlaneFile(t, root, kind, cov85CreateID)
		obj := map[string]any{objects.FieldKeyID: cov85CreateID, objects.FieldKeyKind: kind}
		st := &cov85ObjStorage{failReads: failReads, objs: map[string]map[string]any{cov85CreateID: obj}}
		cmd := newCov85CreateCmd()
		h := attachCov85Proc(t, cmd, st, root)

		require.NoError(t, finalizeCLIObjectCreate(cmd, h.proc, obj, kind, cov85CreateID, ""), "failReads=%d", failReads)
		assert.Contains(t, h.out.String(), cov85CreateID)
		assert.Equal(t, 2, st.readCalls, "draft-plane presence stops after one retry (failReads=%d)", failReads)
	}
}

func TestCov85FinalizeCLIObjectCreate_PostFlushRetry(t *testing.T) {
	kind := objects.KindBacklogItem
	obj := map[string]any{objects.FieldKeyID: cov85CreateID, objects.FieldKeyKind: kind}

	st := &cov85ObjStorage{failReads: 2, objs: map[string]map[string]any{cov85CreateID: obj}}
	cmd := newCov85CreateCmd()
	proc := attachCov85Proc(t, cmd, st, t.TempDir()).proc
	require.NoError(t, finalizeCLIObjectCreate(cmd, proc, obj, kind, cov85CreateID, ""))
	assert.Equal(t, 3, st.readCalls)

	stGone := &cov85ObjStorage{failReads: 100}
	cmdGone := newCov85CreateCmd()
	procGone := attachCov85Proc(t, cmdGone, stGone, t.TempDir()).proc
	require.ErrorContains(t, finalizeCLIObjectCreate(cmdGone, procGone, obj, kind, cov85CreateID, ""), "repair draft at")
	assert.Equal(t, 5, stGone.readCalls)
}

type cov85UnmarshalableYAML struct{}

func (cov85UnmarshalableYAML) MarshalYAML() (any, error) { return nil, errCov85Obj }

func TestCov85CreateRepairDraft_WriteFailures(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir, paths.DraftsDir), []byte("blocker"), 0o600))

	_, err := writeCreateRepairDraft(root, objects.KindBacklogItem, cov85CreateID, map[string]any{})
	require.ErrorContains(t, err, "create repair drafts dir")

	_, err = writeCreateRepairDraft(t.TempDir(), objects.KindBacklogItem, cov85CreateID, map[string]any{"bad": cov85UnmarshalableYAML{}})
	require.ErrorContains(t, err, "marshal create repair draft")

	cmd := newCov85CreateCmd()
	proc := attachCov85Proc(t, cmd, &cov85ObjStorage{}, root).proc
	err = emitCreateRepairDraft(cmd, proc, map[string]any{}, objects.KindBacklogItem, cov85CreateID, errCov85Obj, storage.ErrObjectNotFound)
	require.ErrorContains(t, err, "create not membrane-visible and draft write failed")
}
