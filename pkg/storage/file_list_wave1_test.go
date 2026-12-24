package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave1_FileList_DeduplicateAndProject(t *testing.T) {
	input := []map[string]any{
		{objects.FieldKeyID: "GOAL-DUP-1", objects.FieldKeyTitle: "First"},
		{objects.FieldKeyID: "GOAL-DUP-1", objects.FieldKeyTitle: "Duplicate"},
		{objects.FieldKeyID: "GOAL-DUP-2", objects.FieldKeyTitle: "Second"},
		{objects.FieldKeyTitle: "NoIDEntry"},
		{objects.FieldKeyID: "", objects.FieldKeyTitle: "EmptyIDEntry"},
	}

	deduped := deduplicateObjectListByID(input)
	require.Len(t, deduped, 4)
	assert.Equal(t, "First", objects.GetString(deduped[0], objects.FieldKeyTitle))
	assert.Equal(t, "GOAL-DUP-2", objects.GetString(deduped[1], objects.FieldKeyID))
	assert.Equal(t, "NoIDEntry", objects.GetString(deduped[2], objects.FieldKeyTitle))
	assert.Equal(t, "EmptyIDEntry", objects.GetString(deduped[3], objects.FieldKeyTitle))

	res := &QueryResult{
		Objects: []map[string]any{},
		Groups: map[string][]map[string]any{
			"g1": {{objects.FieldKeyID: "GOAL-DUP-1", objects.FieldKeyTitle: "First", objects.FieldKeyDescription: "DropMe"}},
		},
		Meta: map[string]any{},
	}
	filter := ListFilter{
		Kind:   objects.KindGoal,
		Fields: []string{objects.FieldKeyID, objects.FieldKeyTitle},
	}
	projectAndSetResultObjects(objects.KindGoal, filter, res, deduped[:2])
	assert.Equal(t, 2, res.Meta[ConstStreamReturnedCount])
	require.Len(t, res.Objects, 2)
}

func TestWave1_FileList_ListImplDispatchAndCache(t *testing.T) {
	env := newWave1TestEnv(t)

	// 1. Permission denied fails closed
	deniedSec := &pkgctx.SecurityContext{AccountID: "ACC-NO-READ", Permissions: []string{"write:*"}}
	_, err := env.fos.ListImpl(env.cliCtx, deniedSec, env.storageCtx, ListFilter{Kind: objects.KindGoal})
	require.Error(t, err)

	// 2. CAS dispatch + cache population and hit on second call
	wave1CreateGoalObject(t, env.fos, env.cliCtx, env.secCtx, "GOAL-LIST-001", "List Goal 1")
	filter := ListFilter{Kind: objects.KindGoal, Limit: 10}
	res1, err := env.fos.ListImpl(env.cliCtx, env.secCtx, env.storageCtx, filter)
	require.NoError(t, err)
	require.NotNil(t, res1)
	assert.GreaterOrEqual(t, len(res1.Objects), 1)

	res2, err := env.fos.ListImpl(env.cliCtx, env.secCtx, env.storageCtx, filter)
	require.NoError(t, err)
	assert.Equal(t, len(res1.Objects), len(res2.Objects))

	// 3. Stream-backed kind dispatch
	streamRes, err := env.fos.ListImpl(env.cliCtx, env.secCtx, env.storageCtx, ListFilter{Kind: objects.KindAuditAggregationMetric, Limit: 5})
	require.NoError(t, err)
	require.NotNil(t, streamRes)

	// 4. Keystore kind bypasses cache and checks access
	ksRes, err := env.fos.ListImpl(env.cliCtx, env.secCtx, env.storageCtx, ListFilter{Kind: objects.KindKeystoreEntry, Limit: 5})
	require.NoError(t, err)
	require.NotNil(t, ksRes)
}

func TestWave1_FileList_NonCASPath_DirectoryBoundaries(t *testing.T) {
	env := newWave1TestEnv(t)

	// 1. Unknown kind -> error from resolveKindDir
	_, err := env.fos.listNonCASPath(env.ctx, env.secCtx, env.storageCtx, ListFilter{Kind: "unknown_wave1_kind"}, 10, true, env.eventLogger)
	require.Error(t, err)

	// 2. Missing kind directory -> empty cached result
	kindDir, err := env.fos.resolveKindDir(objects.KindGoal)
	require.NoError(t, err)
	require.NoError(t, fileutil.RemoveAll(kindDir))
	emptyRes, err := env.fos.listNonCASPath(env.ctx, env.secCtx, env.storageCtx, ListFilter{Kind: objects.KindGoal, Limit: 5}, 5, true, env.eventLogger)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.Objects)
	assert.Equal(t, 0, emptyRes.Meta["total_count"])

	// 3. Empty existing directory -> numWorkers == 0 path
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	zeroRes, err := env.fos.listNonCASPath(env.ctx, env.secCtx, env.storageCtx, ListFilter{Kind: objects.KindGoal, Limit: 5}, 5, false, env.eventLogger)
	require.NoError(t, err)
	assert.Empty(t, zeroRes.Objects)

	// 4. Stat error (path with NUL byte triggers non-NotExist stat error)
	origProcessDir := env.fos.processDir
	env.fos.processDir = filepath.Join(origProcessDir, "bad\x00dir")
	t.Cleanup(func() { env.fos.processDir = origProcessDir })
	_, statErr := env.fos.listNonCASPath(env.ctx, env.secCtx, env.storageCtx, ListFilter{Kind: objects.KindGoal, Limit: 5}, 5, false, env.eventLogger)
	require.Error(t, statErr)
}

func seedWave1NonCASGoalFiles(t *testing.T, kindDir string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	for i := 1; i <= 11; i++ {
		id := fmt.Sprintf("GOAL-W1-%02d", i)
		group := "alpha"
		if i%2 == 0 {
			group = "beta"
		}
		body := fmt.Sprintf("id: %s\nkind: goal\ntitle: Goal %02d\nstatus: active\npriority: %s\n", id, i, group)
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, id+".yaml"), []byte(body)))
	}
	dupBody := "id: GOAL-W1-01\nkind: goal\ntitle: Duplicate Goal 01\nstatus: active\npriority: alpha\n"
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, "GOAL-W1-01-dup.yaml"), []byte(dupBody)))
	wrongKindBody := "id: MS-W1-99\nkind: milestone\ntitle: Wrong Kind\nstatus: active\n"
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, "MS-W1-99.yaml"), []byte(wrongKindBody)))
	mismatchBody := "id: GOAL-W1-SKIP\nkind: goal\ntitle: Draft Goal\nstatus: archived\npriority: alpha\n"
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, "GOAL-W1-SKIP.yaml"), []byte(mismatchBody)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, "corrupt.yaml"), []byte("id: [unclosed\nkind: :::")))
	noIDBody := "kind: goal\ntitle: NoID\nstatus: active\npriority: alpha\n"
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, "no-id.yaml"), []byte(noIDBody)))
	numIDBody := "id: 4242\nkind: goal\ntitle: NumericID\nstatus: active\npriority: beta\n"
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(kindDir, "num-id.yaml"), []byte(numIDBody)))
}

func TestWave1_FileList_NonCASPath_ParseFilterGroupPaginateAndWriteBehind(t *testing.T) {
	env := newWave1TestEnv(t)
	kindDir, err := env.fos.resolveKindDir(objects.KindGoal)
	require.NoError(t, err)
	seedWave1NonCASGoalFiles(t, kindDir)

	wb := NewObjectWriteBuffer()
	wb.Enqueue("create", objects.KindGoal, "GOAL-W1-WB", 1, []byte("id: GOAL-W1-WB\nkind: goal\ntitle: Pending WB\nstatus: active\npriority: alpha\n"))
	wb.Enqueue("create", objects.KindGoal, "GOAL-W1-01", 2, []byte("id: GOAL-W1-01\nkind: goal\ntitle: Already Seen\n"))
	wb.Enqueue("create", objects.KindGoal, "GOAL-W1-EMPTY", 3, nil)
	wb.Enqueue("create", objects.KindGoal, "GOAL-W1-BADYAML", 4, []byte("id: [broken"))
	wb.Enqueue("delete", objects.KindGoal, "GOAL-W1-02", 5, nil)
	prevWB := env.fos.loadWriteBuffer()
	env.fos.storeWriteBuffer(wb)
	t.Cleanup(func() { env.fos.storeWriteBuffer(prevWB) })

	groupCtx := &pkgctx.StorageContext{EnableGrouping: true, MaxGroupSize: 50}
	filter := ListFilter{
		Kind:    objects.KindGoal,
		Filters: map[string]any{objects.FieldKeyStatus: "active"},
		SortBy:  objects.FieldKeyTitle,
		SortAsc: false,
		GroupBy: "priority",
		Offset:  1,
		Limit:   5,
	}

	res, err := env.fos.listNonCASPath(env.ctx, env.secCtx, groupCtx, filter, 5, true, env.eventLogger)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Len(t, res.Objects, 5)
	assert.GreaterOrEqual(t, len(res.Groups), 1)
	assert.Greater(t, res.Meta["total_groups"], 0)

	fullRes, err := env.fos.listNonCASPath(env.ctx, env.secCtx, env.storageCtx, ListFilter{
		Kind:    objects.KindGoal,
		Filters: map[string]any{objects.FieldKeyStatus: "active"},
	}, 0, false, env.eventLogger)
	require.NoError(t, err)
	foundWB := false
	foundDeleted := false
	for _, obj := range fullRes.Objects {
		id := objects.GetString(obj, objects.FieldKeyID)
		if id == "GOAL-W1-WB" {
			foundWB = true
		}
		if id == "GOAL-W1-02" {
			foundDeleted = true
		}
	}
	assert.True(t, foundWB, "expected write-behind pending create GOAL-W1-WB in results")
	assert.False(t, foundDeleted, "expected write-behind pending delete GOAL-W1-02 to be excluded")
}

func TestWave1_FileList_NonCASPath_KeystoreAccessAndHelpers(t *testing.T) {
	env := newWave1TestEnv(t)

	draftPath := filepath.Join(ObjectDraftPlaneRoot(env.root), "goal", "GOAL-DRAFT.yaml")
	parsed, err := env.fos.parseSingleNonCASFile(draftPath, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	assert.Nil(t, parsed)

	dupPaths := deduplicateNormalizedPaths([]string{
		filepath.Join(env.root, "a.yaml"),
		filepath.Join(env.root, ".", "a.yaml"),
		filepath.Join(env.root, "b.yaml"),
	})
	assert.Len(t, dupPaths, 2)

	sample := []map[string]any{{objects.FieldKeyID: "1"}, {objects.FieldKeyID: "2"}, {objects.FieldKeyID: "3"}}
	assert.Empty(t, paginateObjectList(sample, 10, 5))
	assert.Len(t, paginateObjectList(sample, 1, 0), 2)

	rawStrObj := &objects.ParsedObject{Raw: map[string]any{objects.FieldKeyID: "RAW-STR"}}
	assert.Equal(t, "RAW-STR", extractParsedObjectID(rawStrObj))
	rawIntObj := &objects.ParsedObject{Raw: map[string]any{objects.FieldKeyID: 99}}
	assert.Equal(t, "99", extractParsedObjectID(rawIntObj))
	emptyObj := &objects.ParsedObject{Raw: map[string]any{}}
	assert.Equal(t, "", extractParsedObjectID(emptyObj))

	entries := []map[string]any{
		{objects.FieldKeyID: "KEY-1", objects.FieldKeyAccountID: "ACC-ALICE", objects.FieldKeyKind: objects.KindKeystoreEntry},
		{objects.FieldKeyID: "KEY-2", objects.FieldKeyAccountID: "ACC-BOB", objects.FieldKeyKind: objects.KindKeystoreEntry},
	}
	aliceSec := &pkgctx.SecurityContext{AccountID: "ACC-ALICE", Permissions: []string{"read:*"}}
	aliceFiltered := env.fos.filterKeystoreListObjects(entries, aliceSec)
	assert.Len(t, aliceFiltered, 1)
	assert.Equal(t, "KEY-1", objects.GetString(aliceFiltered[0], objects.FieldKeyID))

	assert.Len(t, env.fos.filterKeystoreListObjects(entries, wave1AdminSecCtx("ACC-ADMIN")), 2)
	assert.Len(t, env.fos.filterKeystoreListObjects(entries, env.secCtx), 2)

	cancelledCtx, cancel := context.WithCancel(env.ctx)
	cancel()
	ch := make(chan nonCASParseResult)
	_, _, cancelErr := collectParsedListResults(cancelledCtx, ch, 2, env.eventLogger)
	require.ErrorIs(t, cancelErr, context.Canceled)

	kindDir, kindErr := env.fos.resolveKindDir(objects.KindGoal)
	require.NoError(t, kindErr)
	require.NoError(t, fileutil.MkdirAll(kindDir, paths.DirPerm755))
	_, listCancelErr := env.fos.listNonCASPath(cancelledCtx, env.secCtx, env.storageCtx, ListFilter{Kind: objects.KindGoal}, 5, false, env.eventLogger)
	require.ErrorIs(t, listCancelErr, context.Canceled)
}
