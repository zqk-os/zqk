package lifecycle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupTestCASObject(t *testing.T, root, kind, objectID string, content []byte, modTime time.Time) (string, string) {
	t.Helper()
	kindDir := filepath.Join(root, paths.ProjectDataDir, "process", kind+"s")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll %s: %v", kindDir, err)
	}
	hash := storage.CalculateSHA256Hash(content)
	filePath := filepath.Join(kindDir, hash+".yaml")
	if err := fileutil.WriteFile(filePath, content, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile CAS blob: %v", err)
	}
	if err := os.Chtimes(filePath, modTime, modTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	cas := storage.NewContentAddressableStorage(kindDir, kind)
	if err := cas.GetIndex().SetMapping(objectID, hash); err != nil {
		t.Fatalf("SetMapping: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("Save index: %v", err)
	}
	return kindDir, filePath
}

func appendTestWALEntry(t *testing.T, root, kind, objectID, fromStatus, toStatus string) time.Time {
	t.Helper()
	wal, err := GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	if err := wal.Append(&LifecycleEvent{
		EventType:  EventTypeStatusTransition,
		Kind:       kind,
		ID:         objectID,
		FromStatus: fromStatus,
		ToStatus:   toStatus,
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	InvalidateWALStatusCache(root)
	st, found, err := LookupLatestWALState(root, kind, objectID)
	if err != nil || !found {
		t.Fatalf("LookupLatestWALState after append: found=%v err=%v", found, err)
	}
	return st.Timestamp.UTC()
}

func TestReconcileWALFromCAS_ValidNewerCASAppendsAuditedEntry(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer func() {
		_ = CloseLifecycleWAL(root)
		InvalidateWALStatusCache(root)
	}()

	kind := "goal"
	goalID := "GOAL-RECONCILE-001"
	walTS := appendTestWALEntry(t, root, kind, goalID, "conceptual", "active")

	// CAS object has a valid schema status ("complete") and mtime strictly newer than wal_ts.
	casModTime := walTS.Add(5 * time.Second)
	content := []byte("id: " + goalID + "\nkind: goal\ntitle: Reconcile Me\nstatus: complete\n")
	_, filePath := setupTestCASObject(t, root, kind, goalID, content, casModTime)

	elig, err := CanReconcileWALMismatch(root, kind, goalID, filePath)
	if err != nil {
		t.Fatalf("CanReconcileWALMismatch: %v", err)
	}
	if !elig.Eligible {
		t.Fatalf("expected eligible=true, got false (reason=%q)", elig.Reason)
	}
	if elig.CASStatus != "complete" || elig.WALStatus != "active" {
		t.Fatalf("unexpected statuses: cas=%q wal=%q", elig.CASStatus, elig.WALStatus)
	}

	res, err := ReconcileWALFromCAS(root, WALReconcileRequest{
		Kind:     kind,
		ObjectID: goalID,
		FilePath: filePath,
		Actor:    "operator-reconcile-test",
		Reason:   "historical_cas_wal_drift",
	})
	if err != nil {
		t.Fatalf("ReconcileWALFromCAS: %v", err)
	}
	if !res.Reconciled || res.AlreadySynced {
		t.Fatalf("expected Reconciled=true AlreadySynced=false, got %+v", res)
	}
	if res.FromStatus != "active" || res.ToStatus != "complete" {
		t.Fatalf("unexpected transition: %+v", res)
	}
	if res.Seq <= res.PreviousWALSeq {
		t.Fatalf("expected new seq (%d) > previous seq (%d)", res.Seq, res.PreviousWALSeq)
	}

	// Verify append-only history: both the original WAL entry and the new audited reconciliation entry exist.
	wal, err := GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	var events []*LifecycleEvent
	if err := wal.ReplayFrom(0, func(ev *LifecycleEvent) error {
		events = append(events, ev)
		return nil
	}); err != nil {
		t.Fatalf("ReplayFrom: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 WAL events (append-only, never rewritten), got %d", len(events))
	}
	if events[0].ToStatus != "active" {
		t.Errorf("original WAL entry was altered: got %+v", events[0])
	}
	reconcileEv := events[1]
	if reconcileEv.EventType != EventTypeStatusTransition || reconcileEv.FromStatus != "active" || reconcileEv.ToStatus != "complete" {
		t.Errorf("unexpected reconciliation event: %+v", reconcileEv)
	}
	if reconcileEv.Scope[WALReconcileScopeKeyReconciled] != "true" ||
		reconcileEv.Scope[WALReconcileScopeKeyActor] != "operator-reconcile-test" ||
		reconcileEv.Scope[WALReconcileScopeKeyReason] != "historical_cas_wal_drift" {
		t.Errorf("missing expected audit metadata in scope: %+v", reconcileEv.Scope)
	}

	// Re-running reconciliation is idempotent and does not append a duplicate entry.
	res2, err := ReconcileWALFromCAS(root, WALReconcileRequest{
		Kind:     kind,
		ObjectID: goalID,
		FilePath: filePath,
	})
	if err != nil {
		t.Fatalf("second ReconcileWALFromCAS: %v", err)
	}
	if res2.Reconciled || !res2.AlreadySynced {
		t.Fatalf("expected idempotent AlreadySynced=true, got %+v", res2)
	}
}

func TestReconcileWALFromCAS_RejectsInvalidAndCorruptedCases(t *testing.T) {
	t.Parallel()

	t.Run("invalid_schema_status", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		defer func() {
			_ = CloseLifecycleWAL(root)
			InvalidateWALStatusCache(root)
		}()

		walTS := appendTestWALEntry(t, root, "goal", "GOAL-BAD-STATUS", "conceptual", "active")
		content := []byte("id: GOAL-BAD-STATUS\nkind: goal\ntitle: Bad\nstatus: totally_invalid_status\n")
		_, filePath := setupTestCASObject(t, root, "goal", "GOAL-BAD-STATUS", content, walTS.Add(5*time.Second))

		elig, err := CanReconcileWALMismatch(root, "goal", "GOAL-BAD-STATUS", filePath)
		if err != nil {
			t.Fatalf("CanReconcileWALMismatch: %v", err)
		}
		if elig.Eligible {
			t.Fatalf("expected invalid CAS status to be ineligible, got %+v", elig)
		}
		if !strings.Contains(elig.Reason, "not a valid schema status") {
			t.Errorf("unexpected reason: %q", elig.Reason)
		}
		if _, err := ReconcileWALFromCAS(root, WALReconcileRequest{Kind: "goal", ObjectID: "GOAL-BAD-STATUS", FilePath: filePath}); err == nil {
			t.Fatal("expected ReconcileWALFromCAS to reject invalid schema status")
		}
	})

	t.Run("corrupted_yaml_object", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		defer func() {
			_ = CloseLifecycleWAL(root)
			InvalidateWALStatusCache(root)
		}()

		walTS := appendTestWALEntry(t, root, "goal", "GOAL-CORRUPT-YAML", "conceptual", "active")
		content := []byte(":::not valid yaml::: [\n")
		_, filePath := setupTestCASObject(t, root, "goal", "GOAL-CORRUPT-YAML", content, walTS.Add(5*time.Second))

		elig, err := CanReconcileWALMismatch(root, "goal", "GOAL-CORRUPT-YAML", filePath)
		if err != nil {
			t.Fatalf("CanReconcileWALMismatch: %v", err)
		}
		if elig.Eligible {
			t.Fatalf("expected corrupted YAML to be ineligible, got %+v", elig)
		}
		if _, err := ReconcileWALFromCAS(root, WALReconcileRequest{Kind: "goal", ObjectID: "GOAL-CORRUPT-YAML", FilePath: filePath}); err == nil {
			t.Fatal("expected ReconcileWALFromCAS to reject corrupted YAML")
		}
	})

	t.Run("corrupted_cas_content_hash", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		defer func() {
			_ = CloseLifecycleWAL(root)
			InvalidateWALStatusCache(root)
		}()

		walTS := appendTestWALEntry(t, root, "goal", "GOAL-BAD-HASH", "conceptual", "active")
		content := []byte("id: GOAL-BAD-HASH\nkind: goal\ntitle: Original\nstatus: complete\n")
		_, filePath := setupTestCASObject(t, root, "goal", "GOAL-BAD-HASH", content, walTS.Add(5*time.Second))

		// Tamper file content in-place without updating filename hash.
		tampered := []byte("id: GOAL-BAD-HASH\nkind: goal\ntitle: Tampered\nstatus: complete\n")
		if err := fileutil.WriteFile(filePath, tampered, paths.FilePerm644); err != nil {
			t.Fatalf("tamper WriteFile: %v", err)
		}
		newer := walTS.Add(10 * time.Second)
		_ = os.Chtimes(filePath, newer, newer)

		elig, err := CanReconcileWALMismatch(root, "goal", "GOAL-BAD-HASH", filePath)
		if err != nil {
			t.Fatalf("CanReconcileWALMismatch: %v", err)
		}
		if elig.Eligible {
			t.Fatalf("expected hash-corrupted CAS blob to be ineligible, got %+v", elig)
		}
		if !strings.Contains(elig.Reason, "content hash does not match filename hash") {
			t.Errorf("unexpected reason: %q", elig.Reason)
		}
	})

	t.Run("cas_older_than_wal", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		defer func() {
			_ = CloseLifecycleWAL(root)
			InvalidateWALStatusCache(root)
		}()

		walTS := appendTestWALEntry(t, root, "goal", "GOAL-STALE-CAS", "conceptual", "active")
		content := []byte("id: GOAL-STALE-CAS\nkind: goal\ntitle: Stale\nstatus: complete\n")
		// CAS mtime is strictly older than wal_ts.
		_, filePath := setupTestCASObject(t, root, "goal", "GOAL-STALE-CAS", content, walTS.Add(-30*time.Second))

		elig, err := CanReconcileWALMismatch(root, "goal", "GOAL-STALE-CAS", filePath)
		if err != nil {
			t.Fatalf("CanReconcileWALMismatch: %v", err)
		}
		if elig.Eligible {
			t.Fatalf("expected CAS older than WAL to be ineligible, got %+v", elig)
		}
		if !strings.Contains(elig.Reason, "is not newer than latest WAL timestamp") {
			t.Errorf("unexpected reason: %q", elig.Reason)
		}
	})
}
