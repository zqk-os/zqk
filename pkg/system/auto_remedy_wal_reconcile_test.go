package system_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedWALMismatchForRemedyTest(t *testing.T, root, kind, objectID, walStatus, casStatus string, casOffset time.Duration) string {
	t.Helper()
	wal, err := lifecycle.GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         objectID,
		FromStatus: "conceptual",
		ToStatus:   walStatus,
	}); err != nil {
		t.Fatalf("Append WAL: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}
	lifecycle.InvalidateWALStatusCache(root)
	st, found, err := lifecycle.LookupLatestWALState(root, kind, objectID)
	if err != nil || !found {
		t.Fatalf("LookupLatestWALState: found=%v err=%v", found, err)
	}

	kindDir := filepath.Join(root, paths.ProjectDataDir, "process", kind+"s")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	content := []byte("id: " + objectID + "\nkind: " + kind + "\ntitle: Test Object\nstatus: " + casStatus + "\n")
	hash := storage.CalculateSHA256Hash(content)
	filePath := filepath.Join(kindDir, hash+".yaml")
	if err := fileutil.WriteFile(filePath, content, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	mtime := st.Timestamp.UTC().Add(casOffset)
	if err := os.Chtimes(filePath, mtime, mtime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	cas := storage.NewContentAddressableStorage(kindDir, kind)
	if err := cas.GetIndex().SetMapping(objectID, hash); err != nil {
		t.Fatalf("SetMapping: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("Save index: %v", err)
	}
	return filePath
}

func TestAutoRemedy_DiagnosesAndAppliesWALReconciliation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer func() {
		_ = lifecycle.CloseLifecycleWAL(root)
		lifecycle.InvalidateWALStatusCache(root)
	}()

	// Pre-seed policies/personas dirs so Diagnose focuses on the WAL mismatch check issue.
	for _, sub := range []string{"policies", "personas"} {
		dir := filepath.Join(root, paths.ProcessDir, sub)
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll %s: %v", sub, err)
		}
		if err := fileutil.WriteFile(filepath.Join(dir, "seed.yaml"), []byte("id: SEED-1\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile seed: %v", err)
		}
	}

	filePath := seedWALMismatchForRemedyTest(t, root, "goal", "GOAL-AUTO-REMEDY-001", "active", "complete", 5*time.Second)

	checkResults := []systemcheck.CheckResult{
		{
			ObjectID:   "GOAL-AUTO-REMEDY-001",
			ObjectKind: "goal",
			FilePath:   filePath,
			Status:     "complete",
			Issues: []systemcheck.Issue{
				{
					Tier:        1,
					Category:    "integrity",
					Message:     lifecycle.WALMismatchMessagePrefix + `GOAL-AUTO-REMEDY-001 (kind: goal): CAS status "complete" does not match latest journaled WAL status "active"`,
					AutoFixable: false,
				},
			},
		},
	}

	engine := system.NewDiagnosticsRemedyEngine(root)
	plans, err := engine.Diagnose(context.Background(), checkResults)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}

	var walPlans []system.RemedyPlan
	for _, p := range plans {
		if p.ActionType == system.ActionReconcileWAL {
			walPlans = append(walPlans, p)
		}
	}
	if len(walPlans) != 1 {
		t.Fatalf("expected 1 ActionReconcileWAL plan, got %d (%+v)", len(walPlans), plans)
	}
	if !walPlans[0].AutoApply || walPlans[0].Target != "GOAL-AUTO-REMEDY-001" {
		t.Fatalf("unexpected WAL reconcile plan: %+v", walPlans[0])
	}

	report, err := engine.Apply(context.Background(), walPlans)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if report.TotalApplied != 1 {
		t.Fatalf("expected TotalApplied=1, got %+v", report)
	}

	st, found, err := lifecycle.LookupLatestWALState(root, "goal", "GOAL-AUTO-REMEDY-001")
	if err != nil || !found || st.Status != "complete" {
		t.Fatalf("expected WAL status=complete after Apply, got state=%+v found=%v err=%v", st, found, err)
	}
}

func TestAutoRemedy_SkipsIneligibleWALMismatch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer func() {
		_ = lifecycle.CloseLifecycleWAL(root)
		lifecycle.InvalidateWALStatusCache(root)
	}()

	filePath := seedWALMismatchForRemedyTest(t, root, "goal", "GOAL-INVALID-STATUS", "active", "not_a_real_status", 5*time.Second)

	checkResults := []systemcheck.CheckResult{
		{
			ObjectID:   "GOAL-INVALID-STATUS",
			ObjectKind: "goal",
			FilePath:   filePath,
			Status:     "not_a_real_status",
			Issues: []systemcheck.Issue{
				{
					Tier:        1,
					Category:    "integrity",
					Message:     lifecycle.WALMismatchMessagePrefix + `GOAL-INVALID-STATUS (kind: goal): CAS status "not_a_real_status" does not match latest journaled WAL status "active"`,
					AutoFixable: false,
				},
			},
		},
	}

	engine := system.NewDiagnosticsRemedyEngine(root)
	plans, err := engine.Diagnose(context.Background(), checkResults)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	for _, p := range plans {
		if p.ActionType == system.ActionReconcileWAL {
			t.Fatalf("expected invalid CAS status NOT to produce ActionReconcileWAL plan, got %+v", p)
		}
	}
}
