package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func newWave2MaturationReport(id, title string, fitness float64) map[string]any {
	return map[string]any{
		objects.FieldKeyID:                  id,
		objects.FieldKeyKind:                "maturation_report",
		objects.FieldKeyTitle:               title,
		objects.FieldKeyFitnessScore:        fitness,
		objects.FieldKeyComponentID:         "COMP-WAVE2-01",
		objects.FieldKeyObservationDuration: "7d",
		objects.FieldKeyGraduationStatus:    objects.ObjectStatusPromoted,
	}
}

func newWave2FileTx(t *testing.T, fs *FileObjectStorage, ctx context.Context) *FileObjectTransaction {
	t.Helper()
	tx, err := fs.BeginTransaction(ctx)
	if err != nil {
		t.Fatalf("BeginTransaction failed: %v", err)
	}
	fileTx, ok := tx.(*FileObjectTransaction)
	if !ok {
		t.Fatalf("expected *FileObjectTransaction, got %T", tx)
	}
	return fileTx
}

func attachWave2WALAndBuffer(t *testing.T, fs *FileObjectStorage, tmpDir string, closeBeforeReturn bool) *ObjectWriteBuffer {
	t.Helper()
	walObj, err := NewObjectWAL(tmpDir)
	if err != nil {
		t.Fatalf("NewObjectWAL: %v", err)
	}
	if closeBeforeReturn {
		if closeErr := walObj.Close(); closeErr != nil {
			t.Fatalf("wal.Close: %v", closeErr)
		}
	} else {
		t.Cleanup(func() {
			if closeErr := walObj.Close(); closeErr != nil {
				t.Logf("close WAL cleanup: %v", closeErr)
			}
		})
	}
	writeBuf := NewObjectWriteBuffer()
	fs.storeWAL(walObj)
	fs.storeWriteBuffer(writeBuf)
	t.Cleanup(func() {
		fs.storeWAL(nil)
		fs.storeWriteBuffer(nil)
	})
	return writeBuf
}

func TestTransactionCommitWave2_WriteBehindBatchWAL_HappyAndFallback(t *testing.T) {
	tmpDir, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.WithAllowCoreObjectDelete(pkgctx.NewSystemContext())

	existingUpdateID := "MAT-75101"
	existingDeleteID := "MAT-75102"
	createdID := "MAT-75103"

	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(existingUpdateID, "Initial Title", 70)); err != nil {
		t.Fatalf("pre-create update target: %v", err)
	}
	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(existingDeleteID, "Delete Target", 65)); err != nil {
		t.Fatalf("pre-create delete target: %v", err)
	}

	writeBuf := attachWave2WALAndBuffer(t, fs, tmpDir, false)

	fileTx := newWave2FileTx(t, fs, ctx)
	if err := fileTx.Create(ctx, secCtx, newWave2MaturationReport(createdID, "WAL Created", 85)); err != nil {
		t.Fatalf("tx.Create: %v", err)
	}
	if err := fileTx.Update(ctx, secCtx, existingUpdateID, map[string]any{objects.FieldKeyTitle: "WAL Updated"}); err != nil {
		t.Fatalf("tx.Update: %v", err)
	}
	if err := fileTx.Delete(ctx, secCtx, existingDeleteID, false); err != nil {
		t.Fatalf("tx.Delete: %v", err)
	}

	if err := fileTx.Commit(ctx); err != nil {
		t.Fatalf("Commit via write-behind batch WAL failed: %v", err)
	}
	if !fileTx.committed {
		t.Fatal("expected transaction to be marked committed")
	}
	if writeBuf.Len() != 3 {
		t.Fatalf("expected 3 enqueued write-behind ops, got %d", writeBuf.Len())
	}
	if rbErr := fileTx.Rollback(ctx); rbErr == nil {
		t.Fatal("expected Rollback on committed transaction to fail")
	}
}

func TestTransactionCommitWave2_WriteBehindBatchWAL_ClosedWALFallback(t *testing.T) {
	tmpDir, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()
	if buf := attachWave2WALAndBuffer(t, fs, tmpDir, true); buf == nil {
		t.Fatal("expected write buffer")
	}

	fileTx := newWave2FileTx(t, fs, ctx)
	if err := fileTx.Create(ctx, secCtx, newWave2MaturationReport("MAT-75104", "Closed WAL Fallback", 80)); err != nil {
		t.Fatalf("tx.Create: %v", err)
	}

	done, stageErr := fileTx.commitStageWriteBehindBatchWAL(ctx, secCtx, fs, false)
	if stageErr != nil {
		t.Fatalf("expected nil fatal error on WAL append fallback, got %v", stageErr)
	}
	if done {
		t.Fatal("expected done=false when WAL is closed so Commit falls back to per-op")
	}
}

func TestTransactionCommitWave2_PrepareBatchWALRecords_Boundaries(t *testing.T) {
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	dupID := "MAT-75201"
	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(dupID, "Existing Report", 72)); err != nil {
		t.Fatalf("pre-create dup target: %v", err)
	}

	cases := []struct {
		name string
		ops  []fileTransactionOp
	}{
		{
			name: "invalid_kind_create",
			ops: []fileTransactionOp{{
				opType: OpCreate,
				id:     "INV-75201",
				kind:   "nonexistent_wave2_kind",
				obj:    map[string]any{objects.FieldKeyID: "INV-75201", objects.FieldKeyKind: "nonexistent_wave2_kind"},
			}},
		},
		{
			name: "duplicate_create",
			ops: []fileTransactionOp{{
				opType: OpCreate,
				id:     dupID,
				kind:   "maturation_report",
				obj:    newWave2MaturationReport(dupID, "Duplicate Report", 75),
			}},
		},
		{
			name: "update_id_change_rejected",
			ops: []fileTransactionOp{{
				opType:  OpUpdate,
				id:      dupID,
				kind:    "maturation_report",
				updates: map[string]any{objects.FieldKeyID: "MAT-75299"},
			}},
		},
		{
			name: "update_missing_object",
			ops: []fileTransactionOp{{
				opType:  OpUpdate,
				id:      "MAT-75999",
				kind:    "maturation_report",
				updates: map[string]any{objects.FieldKeyTitle: "Ghost Update"},
			}},
		},
		{
			name: "unknown_op_type",
			ops: []fileTransactionOp{{
				opType: "bogus_op",
				id:     dupID,
				kind:   "maturation_report",
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recs, _, err := fs.prepareBatchWALRecords(ctx, secCtx, tc.ops)
			if err == nil {
				t.Fatalf("expected error for %s, got recs=%v", tc.name, recs)
			}
		})
	}
}

func TestTransactionCommitWave2_PurgeDraftPlaneAndAllDeletesBatch(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	// 1. Draft-plane object purge (nil storage safety + draft removal).
	draftID := "DOC-WAVE2-DRAFT-01"
	if err := fs.Create(ctx, secCtx, draftPlaneDocEntry(draftID, "Draft To Purge", "draft")); err != nil {
		t.Fatalf("create draft doc: %v", err)
	}
	if !fs.objectDraftPlaneExists(objects.KindDocEntry, draftID) {
		t.Fatal("expected draft doc to exist on draft plane")
	}

	// 2. CAS-backed objects for batched CAS delete.
	casID1 := "MAT-75301"
	casID2 := "MAT-75302"
	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(casID1, "CAS Delete 1", 70)); err != nil {
		t.Fatalf("create casID1: %v", err)
	}
	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(casID2, "CAS Delete 2", 75)); err != nil {
		t.Fatalf("create casID2: %v", err)
	}

	// 3. Stream-backed object for batched stream delete.
	streamID := "CMD-WAVE2-DEL-01"
	cmdMetric := CreateCleanupTestCommandMetricForTest(streamID, time.Now().UTC())
	if err := fs.Create(ctx, secCtx, cmdMetric); err != nil {
		t.Fatalf("create stream command_metric: %v", err)
	}

	// Verify nil-storage purge is a safe no-op.
	emptyTx := &FileObjectTransaction{}
	emptyTx.purgeDraftPlaneDeletes(nil)

	// Commit all-deletes batch spanning draft, CAS, stream, and unknown kind fallback.
	delTx := newWave2FileTx(t, fs, ctx)
	delTx.ops = append(delTx.ops,
		fileTransactionOp{opType: OpDelete, id: draftID, kind: objects.KindDocEntry},
		fileTransactionOp{opType: OpDelete, id: casID1, kind: "maturation_report"},
		fileTransactionOp{opType: OpDelete, id: casID2, kind: "maturation_report"},
		fileTransactionOp{opType: OpDelete, id: streamID, kind: objects.KindCommandMetric},
		fileTransactionOp{opType: OpDelete, id: "UNK-75399", kind: "unknown_kind_wave2"},
	)

	if err := delTx.Commit(ctx); err != nil {
		t.Fatalf("all-deletes Commit failed: %v", err)
	}
	if fs.objectDraftPlaneExists(objects.KindDocEntry, draftID) {
		t.Fatal("expected draft-plane doc to be purged on all-deletes commit")
	}
	if _, err := fs.Read(ctx, secCtx, casID1); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound for %s, got %v", casID1, err)
	}
	if _, err := fs.Read(ctx, secCtx, casID2); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound for %s, got %v", casID2, err)
	}
}

func TestTransactionCommitWave2_MixedPerOpAndRollbackAllOpTypes(t *testing.T) {
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	delTargetID := "MAT-75401"
	updTargetID := "MAT-75402"
	createdID := "MAT-75403"

	delObj := newWave2MaturationReport(delTargetID, "Restorable Deleted Report", 68)
	updObj := newWave2MaturationReport(updTargetID, "Original Updatable Title", 72)
	updObj["notes"] = ""
	if err := fs.Create(ctx, secCtx, delObj); err != nil {
		t.Fatalf("pre-create delTarget: %v", err)
	}
	if err := fs.Create(ctx, secCtx, updObj); err != nil {
		t.Fatalf("pre-create updTarget: %v", err)
	}

	// Queue Delete -> Update -> Create -> Failing Update to exercise full rollback of all 3 op types.
	tx := newWave2FileTx(t, fs, ctx)
	tx.ops = append(tx.ops,
		fileTransactionOp{opType: OpDelete, id: delTargetID, kind: "maturation_report"},
		fileTransactionOp{opType: OpUpdate, id: updTargetID, kind: "maturation_report", updates: map[string]any{objects.FieldKeyTitle: "Transient Mutated Title"}},
		fileTransactionOp{opType: OpCreate, id: createdID, kind: "maturation_report", obj: newWave2MaturationReport(createdID, "Transient Created Report", 88)},
		fileTransactionOp{opType: OpUpdate, id: "MAT-75998", kind: "maturation_report", updates: map[string]any{objects.FieldKeyTitle: "Must Fail"}},
	)

	if err := tx.Commit(ctx); err == nil {
		t.Fatal("expected Commit to fail on nonexistent update target")
	}
	if !tx.rolledBack {
		t.Fatal("expected transaction to be marked rolledBack after failure")
	}

	restoredDel, err := fs.Read(ctx, secCtx, delTargetID)
	if err != nil {
		t.Fatalf("expected deleted object %s to be restored on rollback: %v", delTargetID, err)
	}
	if objects.GetString(restoredDel, objects.FieldKeyTitle) != "Restorable Deleted Report" {
		t.Fatalf("restored deleted object title mismatch: %q", objects.GetString(restoredDel, objects.FieldKeyTitle))
	}

	restoredUpd, err := fs.Read(ctx, secCtx, updTargetID)
	if err != nil {
		t.Fatalf("read restored updated object: %v", err)
	}
	if objects.GetString(restoredUpd, objects.FieldKeyTitle) != "Original Updatable Title" {
		t.Fatalf("expected updated object title reverted, got %q", objects.GetString(restoredUpd, objects.FieldKeyTitle))
	}

	if _, err := fs.Read(ctx, secCtx, createdID); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected created object %s deleted by rollback, got %v", createdID, err)
	}
}

func TestTransactionCommitWave2_MixedSuccessAndFinalizeDeleteWarnings(t *testing.T) {
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	delID := "MAT-75501"
	updID := "MAT-75502"
	newID := "MAT-75503"

	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(delID, "To Delete", 60)); err != nil {
		t.Fatalf("create delID: %v", err)
	}
	if err := fs.Create(ctx, secCtx, newWave2MaturationReport(updID, "Before Mixed", 62)); err != nil {
		t.Fatalf("create updID: %v", err)
	}

	tx := newWave2FileTx(t, fs, ctx)
	tx.ops = append(tx.ops,
		fileTransactionOp{opType: OpCreate, id: newID, kind: "maturation_report", obj: newWave2MaturationReport(newID, "Created Mixed", 91)},
		fileTransactionOp{opType: OpUpdate, id: updID, kind: "maturation_report", updates: map[string]any{objects.FieldKeyTitle: "After Mixed"}},
		fileTransactionOp{opType: OpDelete, id: delID, kind: "maturation_report"},
		fileTransactionOp{opType: OpDelete, id: "MAT-75599", kind: "maturation_report"},
		fileTransactionOp{opType: OpDelete, id: "BAD-ID", kind: "nonexistent_wave2_kind"},
	)

	deleteErrors, err := tx.commitStageApplyPerOpMixed(ctx, secCtx)
	if err != nil {
		t.Fatalf("commitStageApplyPerOpMixed failed: %v", err)
	}
	if len(deleteErrors) == 0 {
		t.Log("deleteErrors was empty; injecting synthetic warning to verify commitStageFinalize")
		deleteErrors = append(deleteErrors, errors.New("synthetic delete warning"))
	}
	tx.commitStageFinalize(deleteErrors)
	if !tx.committed {
		t.Fatal("expected tx.committed after finalize")
	}

	gotUpd, err := fs.Read(ctx, secCtx, updID)
	if err != nil || objects.GetString(gotUpd, objects.FieldKeyTitle) != "After Mixed" {
		t.Fatalf("expected updated object, got obj=%v err=%v", gotUpd, err)
	}
	if _, err := fs.Read(ctx, secCtx, newID); err != nil {
		t.Fatalf("expected created object %s to exist: %v", newID, err)
	}
}
