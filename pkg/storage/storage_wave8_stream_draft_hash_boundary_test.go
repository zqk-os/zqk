package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupWave8StreamProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)))
	BuildPathAliasCacheForProject(root)
	return root
}

func TestWave8_StreamStorage_TimestampsAppendBatchAndRead(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	rec := map[string]any{
		"created_at":   now.Format(time.RFC3339),
		"updated_at":   "not-a-timestamp",
		"window_start": now,
		"window_end":   12345,
	}
	encodeStreamRecordTimestamps(rec)
	assert.Equal(t, now.Unix(), rec["created_at"])
	assert.Equal(t, now.Unix(), rec["window_start"])

	decRec := map[string]any{
		"created_at": float64(now.Unix()),
		"updated_at": int64(now.Unix()),
		"first_seen": int(now.Unix()),
		"last_seen":  "already-str",
	}
	decodeStreamRecordTimestamps(decRec)
	assert.Equal(t, now.Format(time.RFC3339), decRec["created_at"])
	assert.Equal(t, now.Format(time.RFC3339), decRec["updated_at"])
	assert.Equal(t, now.Format(time.RFC3339), decRec["first_seen"])

	// Required arg errors and format helpers.
	_, _, err := AppendToStream("", objects.KindAuditEvent, "AUD-1", map[string]any{}, now)
	require.Error(t, err)
	_, err = AppendBatchToStream("", objects.KindAuditEvent, []StreamBatchRecord{{ID: "A"}})
	require.Error(t, err)
	resEmpty, err := AppendBatchToStream(t.TempDir(), objects.KindAuditEvent, nil)
	require.NoError(t, err)
	assert.Nil(t, resEmpty)

	loc := FormatStreamLocation("/tmp/seg.json", 42)
	p, off, ok := StreamPathAndOffset(loc)
	assert.True(t, ok)
	assert.Equal(t, "/tmp/seg.json", p)
	assert.Equal(t, int64(42), off)
	_, _, ok = StreamPathAndOffset("no-sep")
	assert.False(t, ok)
	_, _, ok = StreamPathAndOffset("/a::notanint")
	assert.False(t, ok)

	root := setupWave8StreamProject(t)
	segPath, offset, err := AppendToStream(root, objects.KindAuditEvent, "AUD-W8-1", map[string]any{
		"created_at": now.Format(time.RFC3339),
		"action":     "create",
	}, now)
	require.NoError(t, err)

	readBack, err := ReadRecordAt(segPath, offset)
	require.NoError(t, err)
	assert.Equal(t, "AUD-W8-1", readBack[objects.FieldKeyID])
	assert.Equal(t, now.Format(time.RFC3339), readBack["created_at"])

	// Batch across two dates + delta fields kind (change_journal).
	nextDay := now.Add(24 * time.Hour)
	batchRes, err := AppendBatchToStream(root, objects.KindChangeJournalEntry, []StreamBatchRecord{
		{ID: "CJ-W8-1", Obj: map[string]any{"operation": "update", "created_at": now}, CreatedAt: now},
		{ID: "CJ-W8-2", Obj: map[string]any{"operation": "update", "created_at": now}, CreatedAt: now},
		{ID: "CJ-W8-3", Obj: map[string]any{"operation": "delete", "created_at": nextDay}, CreatedAt: nextDay},
	})
	require.NoError(t, err)
	require.Len(t, batchRes, 3)

	// Batch validation errors: empty ID and unmarshalable payload.
	_, err = AppendBatchToStream(root, objects.KindAuditEvent, []StreamBatchRecord{{ID: ""}})
	require.Error(t, err)
	_, err = AppendBatchToStream(root, objects.KindAuditEvent, []StreamBatchRecord{
		{ID: "AUD-BAD", Obj: map[string]any{"bad": make(chan int)}, CreatedAt: now},
	})
	require.Error(t, err)
	_, _, err = AppendToStream(root, objects.KindAuditEvent, "AUD-BAD-2", map[string]any{"bad": make(chan int)}, now)
	require.Error(t, err)
}

func TestWave8_StreamStorage_ReadCountAndIOErrors(t *testing.T) {
	ctx := context.Background()
	root := setupWave8StreamProject(t)

	// ReadRecordAt error branches: open fail, negative seek, invalid JSON.
	_, err := ReadRecordAt(filepath.Join(root, "missing.json"), 0)
	require.Error(t, err)
	badJSON := filepath.Join(root, "bad.json")
	require.NoError(t, fileutil.WriteSecureFile(badJSON, []byte("{broken\n")))
	_, err = ReadRecordAt(badJSON, -1)
	require.Error(t, err)
	_, err = ReadRecordAt(badJSON, 0)
	require.Error(t, err)

	// CountStreamSegmentLines: empty args, missing dir, non-segment files, mixed legacy+new segments, canceled ctx.
	cnt, err := CountStreamSegmentLines(ctx, "", objects.KindAuditEvent)
	require.NoError(t, err)
	assert.Equal(t, 0, cnt)

	cnt, err = CountStreamSegmentLines(ctx, root, objects.KindAuditEvent)
	require.NoError(t, err)
	assert.Equal(t, 0, cnt)

	segDir, err := GetStreamSegmentDir(root, objects.KindAuditEvent)
	require.NoError(t, err)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(segDir, "nested_subdir")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(segDir, "ignore.txt"), []byte("x\n")))
	cnt, err = CountStreamSegmentLines(ctx, root, objects.KindAuditEvent)
	require.NoError(t, err)
	assert.Equal(t, 0, cnt)

	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(segDir, "2026-05-01.jsonl"), []byte("{\"a\":1}\n{\"a\":2}\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(segDir, "2026-05-02_stream.json"), []byte("{\"a\":3}\n")))
	cnt, err = CountStreamSegmentLines(ctx, root, objects.KindAuditEvent)
	require.NoError(t, err)
	assert.Equal(t, 3, cnt)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = CountStreamSegmentLines(canceledCtx, root, objects.KindAuditEvent)
	require.Error(t, err)

	// Block segment dir with regular file to trigger ReadDir and mkdir errors.
	blockedDir, err := GetStreamSegmentDir(root, objects.KindChangeJournalEntry)
	require.NoError(t, err)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(blockedDir)))
	require.NoError(t, fileutil.WriteSecureFile(blockedDir, []byte("blocker")))
	_, err = CountStreamSegmentLines(ctx, root, objects.KindChangeJournalEntry)
	require.Error(t, err)
	_, _, err = AppendToStream(root, objects.KindChangeJournalEntry, "CJ-BLK", map[string]any{}, time.Now())
	require.Error(t, err)
	_, err = AppendBatchToStream(root, objects.KindChangeJournalEntry, []StreamBatchRecord{{ID: "CJ-BLK", Obj: map[string]any{}, CreatedAt: time.Now()}})
	require.Error(t, err)
}

func TestWave8_DraftPlane_InventoryTitleListAndPathHelpers(t *testing.T) {
	env := newWave1TestEnv(t)
	fos := env.fos
	root := env.root

	// Empty / missing root boundaries.
	assert.Equal(t, 0, InventoryObjectDraftPlane("").Total)
	assert.Equal(t, 0, InventoryObjectDraftPlane(t.TempDir()).Total)
	assert.False(t, DraftPlaneHasTitle("", objects.KindGoal, "x"))
	assert.False(t, DraftPlaneHasTitle(root, objects.KindGoal, "   "))
	ids, err := ListObjectDraftPlaneIDs("", objects.KindGoal)
	require.NoError(t, err)
	assert.Nil(t, ids)

	// Seed 4 drafts for goal (exercises per-kind sample cap 3) + 1 dual-plane goal (in CAS & draft) + 7 more kinds (exercises flat cap 20).
	wave1CreateGoalObject(t, fos, env.cliCtx, env.secCtx, "GOAL-W8-DUAL", "Dual Plane Goal")
	for _, id := range []string{"GOAL-W8-DUAL", "GOAL-W8-D1", "GOAL-W8-D2", "GOAL-W8-D3"} {
		payload := fmt.Sprintf("id: %s\nkind: goal\ntitle: Title %s\nstatus: conceptual\n", id, id)
		require.NoError(t, fos.WriteObjectToDraftPlane(id, objects.KindGoal, []byte(payload)))
	}
	extraKinds := []string{"k1", "k2", "k3", "k4", "k5", "k6", "k7"}
	for _, k := range extraKinds {
		for i := 0; i < 3; i++ {
			id := fmt.Sprintf("OBJ-%s-%d", k, i)
			require.NoError(t, fos.WriteObjectToDraftPlane(id, k, []byte("id: "+id+"\ntitle: T\n")))
		}
	}
	// Non-dir entry at draft plane root, non-dir in kind root, subdir & non-yaml in shard, corrupt yaml.
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(ObjectDraftPlaneRoot(root), "stray.txt"), []byte("x")))
	goalKindRoot := filepath.Join(ObjectDraftPlaneRoot(root), objects.KindGoal)
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(goalKindRoot, "stray.txt"), []byte("x")))
	shardDir := filepath.Dir(ObjectDraftPlanePath(root, objects.KindGoal, "GOAL-W8-D1"))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(shardDir, "nested")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(shardDir, "ignore.txt"), []byte("x")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(shardDir, "CORRUPT.yaml"), []byte(":::bad: [yaml")))

	inv := InventoryObjectDraftPlane(root)
	assert.GreaterOrEqual(t, inv.Total, 25)
	assert.Len(t, inv.SampleIDsByKind[objects.KindGoal], objectDraftPlaneSamplePerKindCap)
	assert.Len(t, inv.SampleIDs, objectDraftPlaneSampleIDCap)
	assert.Contains(t, inv.DualPlaneIDs, "GOAL-W8-DUAL")

	assert.True(t, DraftPlaneHasTitle(root, objects.KindGoal, "  title goal-w8-d1 "))
	assert.False(t, DraftPlaneHasTitle(root, objects.KindGoal, "nonexistent title"))

	// Path and draft-only predicates.
	draftPath := ObjectDraftPlanePath(root, objects.KindGoal, "GOAL-W8-D1")
	assert.True(t, IsObjectDraftPlanePath(root, draftPath))
	assert.True(t, IsObjectDraftPlanePath(root, filepath.Join(paths.ProjectDataDir, paths.ObjectDraftsDir, "goal")))
	assert.False(t, IsObjectDraftPlanePath(root, filepath.Join(root, "other")))
	assert.False(t, IsObjectDraftPlanePath("", draftPath))
	assert.False(t, shouldUseObjectDraftPlane(objects.KindAuditEvent, objects.ObjectStatusConceptual))
	assert.False(t, ObjectDraftPlaneExists("", objects.KindGoal, "x"))
	assert.False(t, IsDraftPlaneOnly("", objects.KindGoal, "x"))
	assert.True(t, IsDraftPlaneOnly(root, objects.KindGoal, "GOAL-W8-D1"))
	assert.False(t, IsDraftPlaneOnly(root, objects.KindGoal, "GOAL-W8-DUAL"))
	assert.True(t, fos.IsDraftPlaneOnly("GOAL-W8-D1"))
	assert.False(t, isDraftPlaneOnlyAnyKind("", "x"))
	assert.False(t, isDraftPlaneOnlyAnyKind(t.TempDir(), "MISSING"))
}

func TestWave8_DraftPlane_PlaceholdersTemplateAndIOBoundaries(t *testing.T) {
	env := newWave1TestEnv(t)
	fos := env.fos

	// Reference field & placeholder matrix across every switch branch.
	assert.False(t, isDraftPlaneReferenceField(objects.FieldInfo{Name: "x_ref", Type: "array"}))
	assert.True(t, isDraftPlaneReferenceField(objects.FieldInfo{Name: "x", Type: "reference"}))
	assert.True(t, isDraftPlaneReferenceField(objects.FieldInfo{Name: "owner_ref", Type: "string"}))
	assert.True(t, isDraftPlaneReferenceField(objects.FieldInfo{Name: "parent_id", Type: "string"}))
	assert.False(t, isDraftPlaneReferenceField(objects.FieldInfo{Name: "namespace_id", Type: "string"}))

	assert.Equal(t, "v1", draftFieldPlaceholder(objects.FieldInfo{Type: "string", EnumValues: []string{"v1"}}))
	assert.Nil(t, draftFieldPlaceholder(objects.FieldInfo{Type: "datetime"}))
	assert.Nil(t, draftFieldPlaceholder(objects.FieldInfo{Type: "reference"}))
	assert.Nil(t, draftFieldPlaceholder(objects.FieldInfo{Type: "string", Name: "goal_ref"}))
	assert.Equal(t, "", draftFieldPlaceholder(objects.FieldInfo{Type: "text"}))
	assert.Equal(t, 0, draftFieldPlaceholder(objects.FieldInfo{Type: "integer"}))
	assert.Equal(t, false, draftFieldPlaceholder(objects.FieldInfo{Type: "boolean"}))
	assert.Equal(t, []any{}, draftFieldPlaceholder(objects.FieldInfo{Type: "list"}))
	assert.Equal(t, map[string]any{}, draftFieldPlaceholder(objects.FieldInfo{Type: "map"}))
	assert.Equal(t, "", draftFieldPlaceholder(objects.FieldInfo{Type: "enum"}))
	assert.Equal(t, "", draftFieldPlaceholder(objects.FieldInfo{Type: "custom_other"}))

	// Residue helpers.
	omitEmptyEpicRefsDraftResidue(nil)
	m := map[string]any{objects.FieldKeyEpicRefs: []string{}}
	omitEmptyEpicRefsDraftResidue(m)
	assert.NotContains(t, m, objects.FieldKeyEpicRefs)
	assert.True(t, isEmptyDraftListResidue(nil))
	assert.True(t, isEmptyDraftListResidue([]any{}))
	assert.False(t, isEmptyDraftListResidue([]string{"EP-1"}))
	assert.False(t, isEmptyDraftListResidue(42))

	// Template caching + mergeDraftPlaneTemplate edge cases.
	tpl1 := getDraftPlaneTemplateForKind(objects.KindBacklogItem)
	tpl2 := getDraftPlaneTemplateForKind(objects.KindBacklogItem) // cache hit
	assert.Equal(t, len(tpl1), len(tpl2))
	assert.Nil(t, fos.mergeDraftPlaneTemplate(objects.KindGoal, "ID", nil))
	assert.Equal(t, []byte(":::bad:[yaml"), fos.mergeDraftPlaneTemplate(objects.KindGoal, "ID", []byte(":::bad:[yaml")))
	merged := fos.mergeDraftPlaneTemplate(objects.KindGoal, "GOAL-W8-M1", []byte("title: Hi\ncreated_at: 2026-01-01T00:00:00Z\n"))
	assert.NotContains(t, string(merged), "created_at:")

	// Write/Read/Delete errors and round-trip.
	emptyRootFOS := &FileObjectStorage{}
	require.Error(t, emptyRootFOS.WriteObjectToDraftPlane("ID", objects.KindGoal, []byte("a: 1\n")))
	require.Error(t, fos.WriteObjectToDraftPlane("ID", objects.KindGoal, nil))

	_, err := fos.readObjectDraftPlane(objects.KindGoal, "GOAL-MISSING-W8")
	require.ErrorIs(t, err, ErrObjectNotFound)

	corruptPath := fos.objectDraftPlanePath(objects.KindGoal, "GOAL-BADYAML-W8")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(corruptPath)))
	require.NoError(t, fileutil.WriteSecureFile(corruptPath, []byte(":::bad:[yaml")))
	_, err = fos.readObjectDraftPlane(objects.KindGoal, "GOAL-BADYAML-W8")
	require.Error(t, err)

	// Non-empty directory at draft path fails read & delete.
	dirPath := fos.objectDraftPlanePath(objects.KindGoal, "GOAL-DIR-W8")
	require.NoError(t, fileutil.EnsureDir(dirPath))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dirPath, "child"), []byte("x")))
	_, err = fos.readObjectDraftPlaneBytes(objects.KindGoal, "GOAL-DIR-W8")
	require.Error(t, err)
	require.Error(t, fos.deleteObjectDraftPlane(objects.KindGoal, "GOAL-DIR-W8"))

	// Clean write + read + delete prunes shard.
	require.NoError(t, fos.WriteObjectToDraftPlane("GOAL-RT-W8", objects.KindGoal, []byte("title: RT\n")))
	got, err := fos.readObjectDraftPlane(objects.KindGoal, "GOAL-RT-W8")
	require.NoError(t, err)
	assert.Equal(t, objects.KindGoal, got[objects.FieldKeyKind])
	require.NoError(t, fos.deleteObjectDraftPlane(objects.KindGoal, "GOAL-RT-W8"))
	require.NoError(t, fos.deleteObjectDraftPlane(objects.KindGoal, "GOAL-RT-W8"))

	// ListObjectDraftPlaneIDs error when kind root is a file.
	badKindRoot := filepath.Join(ObjectDraftPlaneRoot(env.root), "blocked_kind_w8")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(badKindRoot)))
	require.NoError(t, fileutil.WriteSecureFile(badKindRoot, []byte("not-a-dir")))
	_, err = ListObjectDraftPlaneIDs(env.root, "blocked_kind_w8")
	require.Error(t, err)
}

func TestWave8_TxCommitImpl_WriteBehindWALAndPrepare(t *testing.T) {
	env := newWave1TestEnv(t)
	ctx, secCtx, fos := env.cliCtx, env.secCtx, env.fos
	existingID := "GOAL-W8-TX-001"
	wave1CreateGoalObject(t, fos, ctx, secCtx, existingID, "Existing TX Goal")

	tx := &FileObjectTransaction{storage: fos, ctx: ctx}
	done, err := tx.commitStageWriteBehindBatchWAL(ctx, secCtx, fos, false)
	require.NoError(t, err)
	assert.False(t, done)

	require.NotNil(t, attachWave2WALAndBuffer(t, fos, env.root, false))
	badOps := [][]fileTransactionOp{
		{{opType: "unknown_op", id: "X", kind: objects.KindGoal}},
		{{opType: OpCreate, id: "UNK-W8-1", kind: "unknown_kind_w8", obj: map[string]any{objects.FieldKeyID: "UNK-W8-1", objects.FieldKeyKind: "unknown_kind_w8"}}},
		{{opType: OpUpdate, id: existingID, kind: objects.KindGoal, updates: map[string]any{objects.FieldKeyID: "RENAMED"}}},
		{{opType: OpUpdate, id: existingID, kind: objects.KindGoal, updates: map[string]any{"bad": wave8FailYAMLMarshaler{}}}},
		{{opType: OpUpdate, id: "GOAL-NOPE-W8", kind: objects.KindGoal, updates: map[string]any{"title": "x"}}},
		{{opType: OpCreate, id: existingID, kind: objects.KindGoal, obj: map[string]any{objects.FieldKeyID: existingID, objects.FieldKeyKind: objects.KindGoal}}},
		{{opType: OpCreate, id: "GOAL-BADY", kind: objects.KindGoal, obj: map[string]any{objects.FieldKeyID: "GOAL-BADY", objects.FieldKeyKind: objects.KindGoal, "bad": wave8FailYAMLMarshaler{}}}},
		{{opType: OpCreate, id: "GOAL-W8-VFAIL", kind: objects.KindGoal, obj: map[string]any{objects.FieldKeyID: "GOAL-W8-VFAIL", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "  \n  "}}},
	}
	for _, ops := range badOps {
		d, cErr := (&FileObjectTransaction{storage: fos, ctx: ctx, ops: ops}).commitStageWriteBehindBatchWAL(ctx, secCtx, fos, false)
		require.NoError(t, cErr)
		assert.False(t, d)
	}

	newGoal := map[string]any{
		objects.FieldKeyID: "GOAL-W8-TX-NEW", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "New Goal", objects.FieldKeyDescription: "Wave 8 WAL batch description", objects.FieldKeyStatus: objects.ObjectStatusActive,
	}
	txGood := &FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{
			{opType: OpCreate, id: "GOAL-W8-TX-NEW", kind: objects.KindGoal, obj: newGoal},
			{opType: OpUpdate, id: existingID, kind: objects.KindGoal, updates: map[string]any{objects.FieldKeyTitle: "Patched Title"}},
			{opType: OpDelete, id: "GOAL-W8-TX-DEL", kind: objects.KindGoal},
		},
	}
	done, err = txGood.commitStageWriteBehindBatchWAL(ctx, secCtx, fos, false)
	require.NoError(t, err)
	assert.True(t, done)
	assert.True(t, txGood.committed)

	require.NotNil(t, attachWave2WALAndBuffer(t, fos, env.root, true))
	done, err = (&FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{{opType: OpDelete, id: "GOAL-W8-TX-DEL2", kind: objects.KindGoal}},
	}).commitStageWriteBehindBatchWAL(ctx, secCtx, fos, false)
	require.NoError(t, err)
	assert.False(t, done)
}

func newWave8DeleteTxEnv(t *testing.T) (context.Context, *SecurityContext, *FileObjectStorage) {
	t.Helper()
	env := newWave1TestEnv(t)
	return pkgctx.WithAllowCoreObjectDelete(env.cliCtx), env.secCtx, env.fos
}

func TestWave8_TxCommitImpl_DeletesBatch(t *testing.T) {
	ctx, secCtx, fos := newWave8DeleteTxEnv(t)

	g1 := "GOAL-W8-DEL-1"
	gDraft := "GOAL-W8-DRAFT-1"
	wave1CreateGoalObject(t, fos, ctx, secCtx, g1, "Del 1")
	require.NoError(t, fos.WriteObjectToDraftPlane(gDraft, objects.KindGoal, []byte("id: "+gDraft+"\ntitle: Draft\n")))

	// purgeDraftPlaneDeletes nil guard, non-delete skip, delete error on non-empty dir, and valid draft purge.
	var nilTx FileObjectTransaction
	nilTx.purgeDraftPlaneDeletes(nil)
	badDraftDir := fos.objectDraftPlanePath(objects.KindGoal, "GOAL-W8-BAD-DRAFT")
	require.NoError(t, fileutil.EnsureDir(badDraftDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(badDraftDir, "child"), []byte("x")))

	// 1. Clean all-deletes batch (existing CAS goal + stream audit_event) -> exercises full CAS batch delete success path.
	txDelOK := &FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{
			{opType: OpDelete, id: g1, kind: objects.KindGoal},
			{opType: OpDelete, id: "AUD-W8-DEL-1", kind: objects.KindAuditEvent},
		},
	}
	assert.Empty(t, txDelOK.commitStageApplyAllDeletesBatch(ctx, secCtx, fos))

	// 2. Draft purge + CAS batch error + unknown kind CAS fallback delete path.
	txDelErr := &FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{
			{opType: OpCreate, id: "SKIP-ME", kind: objects.KindGoal},
			{opType: OpDelete, id: "GOAL-W8-BAD-DRAFT", kind: objects.KindGoal},
			{opType: OpDelete, id: gDraft, kind: objects.KindGoal},
			{opType: OpDelete, id: "UNK-W8-DEL-1", kind: "unknown_kind_w8"},
		},
	}
	delErrs := txDelErr.commitStageApplyAllDeletesBatch(ctx, secCtx, fos)
	assert.NotEmpty(t, delErrs)
	assert.False(t, fos.objectDraftPlaneExists(objects.KindGoal, gDraft))

	txDelOK.commitStageFinalize([]error{errors.New("non-fatal delete warn")})
	require.Error(t, txDelOK.Rollback(ctx)) // already committed
	txDelOK.rollbackAndLog(ctx)
}

func TestWave8_TxCommitImpl_PerOpMixedAndRollback(t *testing.T) {
	ctx, secCtx, fos := newWave8DeleteTxEnv(t)

	g2 := "GOAL-W8-MIX-1"
	g3 := "GOAL-W8-RB-DEL"
	wave1CreateGoalObject(t, fos, ctx, secCtx, g2, "Mix 1")
	wave1CreateGoalObject(t, fos, ctx, secCtx, g3, "RB Del")

	// Per-op mixed: Create + Update + Delete (existing + missing) + failing Update triggers rollbackApplied for all 3 op types.
	restore := prepareRollbackRestoreMap(map[string]any{
		objects.FieldKeyID: g2, objects.FieldKeyTitle: "Orig", "empty_str": "",
		objects.FieldKeyUpdatedAt: "ts", objects.FieldKeyUpdatedBy: "u",
		objects.FieldKeyCreatedAt: "ts", objects.FieldKeyCreatedBy: "u",
		"cas_address": "addr", "hash": "h",
	})
	assert.NotContains(t, restore, "empty_str")
	assert.NotContains(t, restore, objects.FieldKeyUpdatedAt)
	assert.NotContains(t, restore, "hash")

	txMixFail := &FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{
			{opType: OpCreate, id: "GOAL-W8-RB-NEW", kind: objects.KindGoal, obj: map[string]any{
				objects.FieldKeyID: "GOAL-W8-RB-NEW", objects.FieldKeyKind: objects.KindGoal,
				objects.FieldKeyTitle: "RB New", objects.FieldKeyDescription: "Wave 8 rollback test goal description", objects.FieldKeyStatus: objects.ObjectStatusActive,
			}},
			{opType: OpUpdate, id: g2, kind: objects.KindGoal, updates: map[string]any{objects.FieldKeyTitle: "Temporary Title"}},
			{opType: OpDelete, id: g3, kind: objects.KindGoal},
			{opType: OpDelete, id: "GOAL-W8-NOT-THERE", kind: objects.KindGoal},
			{opType: OpUpdate, id: "GOAL-W8-MISSING-FAIL", kind: objects.KindGoal, updates: map[string]any{objects.FieldKeyTitle: "Boom"}},
		},
	}
	_, mixErr := txMixFail.commitStageApplyPerOpMixed(ctx, secCtx)
	require.Error(t, mixErr)
	assert.True(t, txMixFail.rolledBack)

	txCreateFail := &FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{{opType: OpCreate, id: g2, kind: objects.KindGoal, obj: map[string]any{objects.FieldKeyID: g2, objects.FieldKeyKind: objects.KindGoal}}},
	}
	_, createErr := txCreateFail.commitStageApplyPerOpMixed(ctx, secCtx)
	require.Error(t, createErr)
	(&FileObjectTransaction{storage: fos, ctx: ctx, applied: []appliedTxOp{{opType: OpCreate, id: "GOAL-W8-RB-MISSING-LOG"}}}).rollbackApplied(ctx, secCtx)

	txMixOK := &FileObjectTransaction{
		storage: fos, ctx: ctx,
		ops: []fileTransactionOp{
			{opType: OpCreate, id: "GOAL-W8-MIX-OK", kind: objects.KindGoal, obj: map[string]any{
				objects.FieldKeyID: "GOAL-W8-MIX-OK", objects.FieldKeyKind: objects.KindGoal,
				objects.FieldKeyTitle: "OK", objects.FieldKeyDescription: "Wave 8 mixed success goal description", objects.FieldKeyStatus: objects.ObjectStatusActive,
			}},
			{opType: OpDelete, id: "GOAL-W8-MIX-OK", kind: objects.KindGoal},
		},
	}
	errs2, err := txMixOK.commitStageApplyPerOpMixed(ctx, secCtx)
	require.NoError(t, err)
	assert.Empty(t, errs2)
	assert.True(t, txMixOK.committed)

	denyCtx := WithCLIOperation(context.Background())
	denyErrs, err := (&FileObjectTransaction{storage: fos, ctx: denyCtx, ops: []fileTransactionOp{{opType: OpDelete, id: g2, kind: objects.KindGoal}}}).commitStageApplyPerOpMixed(denyCtx, secCtx)
	require.NoError(t, err)
	assert.NotEmpty(t, denyErrs)
}

func TestWave8_HashRegistrySave_WorkerIdleBatchAndErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()

	// Callback event verification with deterministic channel sync.
	prevCb := getHashRegistryEventCallback()
	t.Cleanup(func() { SetHashRegistryEventCallback(prevCb) })
	eventCh := make(chan string, 16)
	SetHashRegistryEventCallback(func(_ context.Context, _ string, _ ObjectStorageProvider, _ string, _, _ int, _ time.Duration, status string, _ error) {
		select {
		case eventCh <- status:
		default:
		}
	})

	hr := NewHashRegistry(ctx, objects.KindGoal, dir)
	hr.SetProjectRoot(dir)
	hr.SetStorage(&mockObjectStorage{})
	assert.Equal(t, saveBatchTimeout, hr.getBatchTimeout())
	hr.batchTimeout = 10 * time.Millisecond
	assert.Equal(t, 10*time.Millisecond, hr.getBatchTimeout())

	// effectiveBatchTimeout toggles with filecas skip wait when batchTimeout == 0.
	hrDefault := NewHashRegistry(ctx, objects.KindGoal, dir)
	hrDefault.batchTimeout = 0
	assert.Equal(t, saveBatchTimeout, hrDefault.getBatchTimeout())
	prevSkip := filecas.GetSkipIndexUpdateWait()
	filecas.SetSkipIndexUpdateWait(true)
	t.Cleanup(func() { filecas.SetSkipIndexUpdateWait(prevSkip) })
	assert.Equal(t, bulkSaveBatchTimeout, hrDefault.effectiveBatchTimeout(saveBatchTimeout))
	filecas.SetSkipIndexUpdateWait(false)
	assert.Equal(t, saveBatchTimeout, hrDefault.effectiveBatchTimeout(saveBatchTimeout))

	// processBatch empty no-op and multi-request batch with event emission.
	hr.processBatch(nil)
	req1 := &saveRequest{data: map[string]string{"a.yaml": "h1"}, done: make(chan error, 1)}
	req2 := &saveRequest{data: map[string]string{"b.yaml": "h2"}, done: make(chan error, 1)}
	hr.processBatch([]*saveRequest{req1, req2})
	assert.Nil(t, req1.data)
	require.NoError(t, <-req1.done)
	require.NoError(t, <-req2.done)
	select {
	case <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected hash registry batch event")
	}

	// handleSaveIdleTick branches: pending batch, not yet idle, idle exit, idle reclaim with queued item.
	idleTimer := time.NewTimer(time.Hour)
	defer idleTimer.Stop()
	_, exit := hr.handleSaveIdleTick(1, time.Now(), idleTimer)
	assert.False(t, exit)
	_, exit = hr.handleSaveIdleTick(0, time.Now(), idleTimer)
	assert.False(t, exit)
	hr.workerRunning.Store(1)
	_, exit = hr.handleSaveIdleTick(0, time.Now().Add(-2*hashRegistryIdleTimeout), idleTimer)
	assert.True(t, exit)

	// Reclaim branch when queue has a request while going idle.
	hrReclaim := NewHashRegistry(ctx, objects.KindGoal, dir)
	hrReclaim.workerRunning.Store(1)
	reclaimReq := &saveRequest{data: map[string]string{"r.yaml": "hr"}, done: make(chan error, 1)}
	hrReclaim.saveQueue <- reclaimReq
	_, exit = hrReclaim.handleSaveIdleTick(0, time.Now().Add(-2*hashRegistryIdleTimeout), idleTimer)
	assert.False(t, exit)
	hrReclaim.drainQueueAndCloseChannels(errors.New("drained"))
	require.Error(t, <-reclaimReq.done)
}

func TestWave8_HashRegistrySave_WorkerLifecycleAndIOErrors(t *testing.T) {
	// Pre-canceled worker exits immediately.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	hrCanceled := NewHashRegistry(canceledCtx, objects.KindGoal, t.TempDir())
	hrCanceled.workerRunning.Store(1)
	hrCanceled.startSaveWorker()
	assert.Equal(t, int32(0), hrCanceled.workerRunning.Load())

	// Worker running with empty batch timer fire + batch flush + closed queue shutdown.
	dir := t.TempDir()
	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()
	hr := NewHashRegistry(workerCtx, objects.KindGoal, dir)
	hr.batchTimeout = 5 * time.Millisecond
	var wg sync.WaitGroup
	wg.Add(1)
	hr.workerRunning.Store(1)
	goroutinelabels.NewGoroutine("wave8_hash_registry_save_worker", "drive hash registry save worker lifecycle").StartSimple(func() {
		defer wg.Done()
		if workerCtx.Err() != nil {
			return
		}
		hr.startSaveWorker()
	})
	t.Cleanup(func() {
		workerCancel()
		wg.Wait()
	})

	waitWave3Condition(t, 2*time.Second, func() bool {
		return hr.emptyBatchTimerFires.Load() >= 1
	}, "empty batch timer fire")

	// Fill full batch (>= saveBatchSize) to trigger immediate flush inside enqueueBatchSaveRequest.
	dones := make([]chan error, saveBatchSize)
	for i := range dones {
		dones[i] = make(chan error, 1)
		hr.saveQueue <- &saveRequest{data: map[string]string{fmt.Sprintf("f%d.yaml", i): "h"}, done: dones[i]}
	}
	for _, ch := range dones {
		require.NoError(t, <-ch)
	}
	close(hr.saveQueue)
	wg.Wait()

	// processSave error branches: empty hashes on missing dir -> nil; mkdir blocked by file; tmpFile is dir; rename onto non-empty dir.
	missingDir := filepath.Join(t.TempDir(), "does_not_exist")
	hrEmpty := NewHashRegistry(context.Background(), objects.KindGoal, missingDir)
	require.NoError(t, hrEmpty.processSave(map[string]string{}))

	blockerFile := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteSecureFile(blockerFile, []byte("x")))
	hrMkdirErr := NewHashRegistry(context.Background(), objects.KindGoal, filepath.Join(blockerFile, "sub"))
	require.Error(t, hrMkdirErr.processSave(map[string]string{"a": "b"}))

	tmpDirCase := t.TempDir()
	hrTmpErr := NewHashRegistry(context.Background(), objects.KindGoal, tmpDirCase)
	require.NoError(t, fileutil.EnsureDir(hrTmpErr.filePath+".tmp"))
	require.Error(t, hrTmpErr.processSave(map[string]string{"a": "b"}))

	renDirCase := t.TempDir()
	hrRenErr := NewHashRegistry(context.Background(), objects.KindGoal, renDirCase)
	require.NoError(t, fileutil.EnsureDir(hrRenErr.filePath))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(hrRenErr.filePath, "child"), []byte("x")))
	require.Error(t, hrRenErr.processSave(map[string]string{"a": "b"}))

	// processBatch error branch, shutdownSaveWorker with pending batch, missing tmpFile stat error, and removeTempFileBestEffort error.
	errReq := &saveRequest{data: map[string]string{"a": "b"}, done: make(chan error, 1)}
	hrTmpErr.processBatch([]*saveRequest{errReq})
	require.Error(t, <-errReq.done)
	t1, t2 := time.NewTimer(time.Hour), time.NewTimer(time.Hour)
	sdReq := &saveRequest{data: map[string]string{"s.yaml": "h"}, done: make(chan error, 1)}
	hrEmpty.shutdownSaveWorker([]*saveRequest{sdReq}, t1, t2, "wave8 shutdown")
	require.NoError(t, <-sdReq.done)
	require.Error(t, hrRenErr.prepareAndRenameHashRegistry(renDirCase, filepath.Join(renDirCase, "missing.tmp")))
	removeTempFileBestEffort(hrRenErr.filePath)
}
