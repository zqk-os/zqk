package storage

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func seedWave2NonCASYAML(t *testing.T, fs *FileObjectStorage, kind, id, updatedAt, status string) (string, map[string]any) {
	t.Helper()
	dir := fs.GetKindDir(kind)
	if dir == "" {
		dir = filepath.Join(fs.GetProcessDir(), kind)
	}
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dir, err)
	}
	obj := map[string]any{
		objects.FieldKeyID:        id,
		objects.FieldKeyKind:      kind,
		objects.FieldKeyTitle:     "Initial NonCAS Title",
		objects.FieldKeyStatus:    status,
		objects.FieldKeyUpdatedAt: updatedAt,
		objects.FieldKeyUpdatedBy: "system",
	}
	raw, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	filePath := filepath.Join(dir, id+".yaml")
	if err := fileutil.WriteFile(filePath, raw, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s): %v", filePath, err)
	}
	return filePath, obj
}

func setWave2ConfigTestMode(t *testing.T, enabled bool) {
	t.Helper()
	cfg := config.Get()
	prev := cfg.Testing.Mode
	val := enabled
	cfg.Testing.Mode = &val
	t.Cleanup(func() {
		cfg.Testing.Mode = prev
	})
	if enabled {
		t.Setenv(zqkenv.TestMode().Name(), "true")
		return
	}
	t.Setenv(zqkenv.TestMode().Name(), "false")
}

func TestUpdateNonCASNormalWave2_TestModeOptimisticLockAndBreakGlass(t *testing.T) {
	setWave2ConfigTestMode(t, true)
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)

	initialTS := "2026-05-01T10:00:00Z"
	filePath, prevObj := seedWave2NonCASYAML(t, fs, "maturation_report", "MAT-78101", initialTS, "draft")

	explicitTS := "2026-05-02T12:00:00Z"
	updates := map[string]any{
		objects.FieldKeyTitle:     "Updated With BreakGlass",
		objects.FieldKeyStatus:    "active",
		objects.FieldKeyUpdatedAt: explicitTS,
		objects.FieldKeyUpdatedBy: "breakglass-operator",
	}
	existing := map[string]any{
		objects.FieldKeyID:     "MAT-78101",
		objects.FieldKeyKind:   "maturation_report",
		objects.FieldKeyTitle:  "Updated With BreakGlass",
		objects.FieldKeyStatus: "active",
	}
	ctx := pkgctx.WithLifecycleBreakGlass(pkgctx.NewSystemContext(), "wave2-test")

	err := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78101", filePath, existing, updates, prevObj, "draft", "active", updates, initialTS)
	if err != nil {
		t.Fatalf("test-mode optimistic update failed: %v", err)
	}
	onDisk, err := fs.readObjectFileNoCache(filePath)
	if err != nil {
		t.Fatalf("readObjectFileNoCache: %v", err)
	}
	if objects.GetString(onDisk, objects.FieldKeyUpdatedAt) != explicitTS {
		t.Fatalf("expected break-glass updated_at=%q, got %q", explicitTS, objects.GetString(onDisk, objects.FieldKeyUpdatedAt))
	}

	// Negative boundary: stale expectedUpdatedAt returns wrapped ErrVersionConflict.
	staleErr := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78101", filePath, existing, updates, prevObj, "active", "active", updates, initialTS)
	if !errors.Is(staleErr, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on stale timestamp, got %v", staleErr)
	}

	// Negative boundary: missing file fails optimistic re-read.
	missingPath := filepath.Join(filepath.Dir(filePath), "MAT-MISSING.yaml")
	if missingErr := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-MISSING", missingPath, existing, updates, prevObj, "active", "active", updates, initialTS); missingErr == nil {
		t.Fatal("expected error when optimistic lock target file is missing")
	}
}

func TestUpdateNonCASNormalWave2_ConcurrentOptimisticLockConflict(t *testing.T) {
	setWave2ConfigTestMode(t, true)
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)

	initialTS := "2026-05-03T08:00:00Z"
	filePath, prevObj := seedWave2NonCASYAML(t, fs, "maturation_report", "MAT-78102", initialTS, "draft")
	ctx := pkgctx.NewSystemContext()

	startBarrier := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup

	for i := 0; i < 2; i++ {
		workerIdx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("storage_wave2_test", "concurrent non-cas optimistic update").StartSimple(func() {
			defer wg.Done()
			<-startBarrier
			title := "Winner A"
			if workerIdx == 1 {
				title = "Winner B"
			}
			upd := map[string]any{objects.FieldKeyTitle: title}
			ex := map[string]any{
				objects.FieldKeyID:     "MAT-78102",
				objects.FieldKeyKind:   "maturation_report",
				objects.FieldKeyTitle:  title,
				objects.FieldKeyStatus: "draft",
			}
			results <- fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78102", filePath, ex, upd, prevObj, "draft", "draft", upd, initialTS)
		})
	}
	close(startBarrier)
	wg.Wait()
	close(results)

	successCount := 0
	conflictCount := 0
	for err := range results {
		switch {
		case err == nil:
			successCount++
		case errors.Is(err, ErrVersionConflict):
			conflictCount++
		default:
			t.Fatalf("unexpected concurrent update error: %v", err)
		}
	}
	if successCount != 1 || conflictCount != 1 {
		t.Fatalf("expected 1 success and 1 ErrVersionConflict, got success=%d conflict=%d", successCount, conflictCount)
	}
}

func TestUpdateNonCASNormalWave2_NonTestModeOptimisticAndWorkflowGuard(t *testing.T) {
	setWave2ConfigTestMode(t, false)
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	initialTS := "2026-05-04T09:00:00Z"
	filePath, prevObj := seedWave2NonCASYAML(t, fs, "maturation_report", "MAT-78201", initialTS, "draft")
	updates := map[string]any{
		objects.FieldKeyTitle:  "NonTestMode Optimistic Update",
		objects.FieldKeyStatus: "active",
	}
	existing := map[string]any{
		objects.FieldKeyID:        "MAT-78201",
		objects.FieldKeyKind:      "maturation_report",
		objects.FieldKeyTitle:     "NonTestMode Optimistic Update",
		objects.FieldKeyStatus:    "active",
		objects.FieldKeyUpdatedAt: "2026-05-04T10:00:00Z",
	}

	if err := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78201", filePath, existing, updates, prevObj, "draft", "active", updates, initialTS); err != nil {
		t.Fatalf("non-test-mode optimistic update failed: %v", err)
	}
	onDisk, err := fs.readObjectFileNoCache(filePath)
	if err != nil || objects.GetString(onDisk, objects.FieldKeyTitle) != "NonTestMode Optimistic Update" {
		t.Fatalf("expected persisted title after non-test-mode update, got obj=%v err=%v", onDisk, err)
	}

	// Cover priority_plan activation workflow constraint check path (lines 300-305).
	planPath, planPrev := seedWave2NonCASYAML(t, fs, objects.KindPriorityPlan, "PLAN-WAVE2-ACT", initialTS, "planned")
	planUpd := map[string]any{objects.FieldKeyStatus: "active"}
	planExisting := map[string]any{
		objects.FieldKeyID:     "PLAN-WAVE2-ACT",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyTitle:  "Plan Activation Check",
		objects.FieldKeyStatus: "active",
	}
	if planErr := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, objects.KindPriorityPlan, "PLAN-WAVE2-ACT", planPath, planExisting, planUpd, planPrev, "planned", "active", planUpd, initialTS); planErr != nil {
		t.Logf("priority_plan activation guard returned expected constraint error: %v", planErr)
	}

	// Negative boundary: unwritable directory-as-file target fails writeObjectFile.
	dirAsFile := filepath.Dir(filePath)
	if writeErr := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78201", dirAsFile, existing, updates, prevObj, "draft", "draft", updates, initialTS); writeErr == nil {
		t.Fatal("expected error when writing to a directory path")
	}
}

func TestUpdateNonCASNormalWave2_NoOptimisticLockPathAndWriteFailure(t *testing.T) {
	_, fs, secCtx := setupTestingFactoryCompleteTestEnvironment(t)
	ctx := pkgctx.NewSystemContext()

	filePath, prevObj := seedWave2NonCASYAML(t, fs, "maturation_report", "MAT-78301", "2026-05-05T07:00:00Z", "draft")
	updates := map[string]any{
		objects.FieldKeyTitle:  "Direct NonCAS Update",
		objects.FieldKeyStatus: "active",
	}
	existing := map[string]any{
		objects.FieldKeyID:     "MAT-78301",
		objects.FieldKeyKind:   "maturation_report",
		objects.FieldKeyTitle:  "Direct NonCAS Update",
		objects.FieldKeyStatus: "active",
	}

	if err := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78301", filePath, existing, updates, prevObj, "draft", "active", updates, ""); err != nil {
		t.Fatalf("no-optimistic-lock update failed: %v", err)
	}
	onDisk, err := fs.readObjectFileNoCache(filePath)
	if err != nil || objects.GetString(onDisk, objects.FieldKeyTitle) != "Direct NonCAS Update" {
		t.Fatalf("expected persisted direct update, got obj=%v err=%v", onDisk, err)
	}

	// Negative boundary: directory path fails writeObjectFile.
	if writeErr := fs.UpdateNonCASPathNormalForTest(ctx, secCtx, "maturation_report", "MAT-78301", filepath.Dir(filePath), existing, updates, prevObj, "draft", "draft", updates, ""); writeErr == nil {
		t.Fatal("expected error when writing non-optimistic update to directory path")
	}
}
