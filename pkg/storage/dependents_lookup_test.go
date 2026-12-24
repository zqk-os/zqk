package storage

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type mockListStorageContext = *pkgctx.StorageContext

type mockStorageForDependents struct {
	ObjectStorageProvider
	listFn func(ctx context.Context, filter ListFilter) (*QueryResult, error)
}

func (m *mockStorageForDependents) List(ctx context.Context, secCtx *pkgctx.SecurityContext, stCtx mockListStorageContext, filter ListFilter) (*QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(ctx, filter)
	}
	return &QueryResult{}, nil
}

func TestDependentsForID_CriteriaFallback(t *testing.T) {
	mock := &mockStorageForDependents{
		listFn: func(ctx context.Context, filter ListFilter) (*QueryResult, error) {
			if filter.Kind == objects.KindTestCase {
				return &QueryResult{
					Objects: []map[string]any{
						{
							objects.FieldKeyID:           "TST-001",
							objects.FieldKeyCriteriaRefs: []string{"CRIT-100", "CRIT-200"},
						},
						{
							objects.FieldKeyID:           "TST-002",
							objects.FieldKeyCriteriaRefs: []any{"CRIT-200", "CRIT-300"},
						},
						{
							objects.FieldKeyID: "TST-003",
							"criteria_ref":     "CRIT-100",
						},
					},
				}, nil
			}
			return &QueryResult{}, nil
		},
	}

	deps := DependentsForID(context.Background(), mock, "CRIT-100")
	if len(deps) != 2 {
		t.Fatalf("expected 2 dependents for CRIT-100, got %d: %v", len(deps), deps)
	}
	if deps[0] != "TST-001" || deps[1] != "TST-003" {
		t.Errorf("unexpected dependents: %v", deps)
	}

	deps2 := DependentsForID(context.Background(), mock, "CRIT-200")
	if len(deps2) != 2 {
		t.Fatalf("expected 2 dependents for CRIT-200, got %d: %v", len(deps2), deps2)
	}
}

func TestDependentsForID_WrappedStorageUnwrap(t *testing.T) {
	tempDir := t.TempDir()
	fs, err := NewFileObjectStorageForTest(tempDir)
	if err != nil {
		t.Fatalf("failed to create test file storage: %v", err)
	}
	hybrid := NewHybridObjectStorage(fs, nil)

	// Clear bound root before test
	revRefBoundRoot.Store("")

	if deps := DependentsForID(context.Background(), hybrid, "PRI-TEST-999"); len(deps) != 0 {
		t.Errorf("expected no dependents for missing plan, got %v", deps)
	}

	bound := reverseReferenceBoundProjectRoot()
	if bound != tempDir {
		t.Errorf("expected bound project root %q, got %q", tempDir, bound)
	}
}

func newDependentsTestStorage(t *testing.T, dir string) *FileObjectStorage {
	t.Helper()
	fs, err := NewFileObjectStorageForTest(dir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	if fn := fs.GetTestCleanup(); fn != nil {
		t.Cleanup(fn)
	}
	return fs
}

func makeShockwaveTestCriteria(id string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Criteria for dependents lookup test",
		objects.FieldKeyDescription:   "Substantive criteria description for dependents lookup regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusAwaitingVerification,
		objects.FieldKeyCategory:      "acceptance",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
}

func makeShockwaveDraftTestCase(id, critID string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindTestCase,
		objects.FieldKeyTitle:         "Draft test case for dependents lookup",
		objects.FieldKeyDescription:   "Substantive test case description for dependents lookup regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusDraft,
		objects.FieldKeyCriteriaRefs:  []string{critID},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
}

func seedDraftPlaneCriteriaAndTestCase(t *testing.T, fs *FileObjectStorage, ctx context.Context, secCtx *pkgctx.SecurityContext, critID, tcID string) {
	t.Helper()
	if err := fs.Create(ctx, secCtx, makeShockwaveTestCriteria(critID)); err != nil {
		t.Fatalf("Create criteria: %v", err)
	}
	if err := fs.Create(ctx, secCtx, makeShockwaveDraftTestCase(tcID, critID)); err != nil {
		t.Fatalf("Create draft test_case: %v", err)
	}
}

// TestDependentsForID_FindsDraftPlaneTestCaseBeforeIndexPersisted reproduces the CI race
// where a fast test/process creates a draft-plane test_case and immediately queries
// DependentsForID before the 250ms reverse-reference persist debounce fires.
func TestDependentsForID_FindsDraftPlaneTestCaseBeforeIndexPersisted(t *testing.T) {
	tempDir := setupReverseRefSyncTestDir(t)
	fs := newDependentsTestStorage(t, tempDir)
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	const critID = "CRIT-FAST-001"
	const tcID = "TST-FAST-001"
	seedDraftPlaneCriteriaAndTestCase(t, fs, ctx, secCtx, critID, tcID)

	// Simulate fast execution where the 250ms debounce timer has not fired yet and index is not ready.
	if old := revRefPersistTimer.Swap(nil); old != nil {
		old.Stop()
	}

	deps := DependentsForID(ctx, fs, critID)
	if !slices.Contains(deps, tcID) {
		t.Fatalf("DependentsForID(%s) = %v, want %s included even before reverse-ref cache persists", critID, deps, tcID)
	}
}

// TestDependentsForID_FindsDraftPlaneTestCaseAcrossFreshStorageWithoutCache verifies
// that a fresh storage instance (new process) finds draft-plane dependents even when
// .zqk/cache/reverse-reference-index.json is absent.
func TestDependentsForID_FindsDraftPlaneTestCaseAcrossFreshStorageWithoutCache(t *testing.T) {
	tempDir := setupReverseRefSyncTestDir(t)
	fs1, err := NewFileObjectStorageForTest(tempDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(1): %v", err)
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	const critID = "CRIT-NOCACHE-001"
	const tcID = "TST-NOCACHE-001"
	seedDraftPlaneCriteriaAndTestCase(t, fs1, ctx, secCtx, critID, tcID)
	if err := fs1.Close(); err != nil {
		t.Fatalf("Close fs1: %v", err)
	}

	// Simulate a brand-new process with no reverse-reference cache on disk.
	resetReverseReferenceIndexSyncForTest(t)
	cachePath := filepath.Join(tempDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	if err := fileutil.Remove(cachePath); err != nil && !fileutil.IsNotExist(err) {
		t.Fatalf("remove cache: %v", err)
	}

	fs2 := newDependentsTestStorage(t, tempDir)

	deps := DependentsForID(ctx, fs2, critID)
	if !slices.Contains(deps, tcID) {
		t.Fatalf("DependentsForID(%s) on fresh storage without cache = %v, want %s", critID, deps, tcID)
	}
}

// TestDependentsForID_ProjectRootIsolationPreventsCrossRootPollution ensures a prior
// project root's reverse-reference index cannot pollute or hide dependents for a new root.
func TestDependentsForID_ProjectRootIsolationPreventsCrossRootPollution(t *testing.T) {
	resetReverseReferenceIndexSyncForTest(t)
	t.Cleanup(func() { resetReverseReferenceIndexSyncForTest(t) })

	rootA := t.TempDir()
	rootB := t.TempDir()
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	fsA := newDependentsTestStorage(t, rootA)
	if err := fsA.Create(ctx, secCtx, makeShockwaveTestCriteria("CRIT-ISO-A")); err != nil {
		t.Fatalf("Create CRIT-ISO-A: %v", err)
	}
	if err := fsA.Create(ctx, secCtx, makeShockwaveDraftTestCase("TST-ISO-A", "CRIT-ISO-A")); err != nil {
		t.Fatalf("Create TST-ISO-A: %v", err)
	}
	if err := GetReverseReferenceIndexForProject(rootA).SaveCache(rootA); err != nil {
		t.Fatalf("SaveCache(rootA): %v", err)
	}
	// Ensure global index is marked ready from rootA's cache.
	GetGlobalReverseReferenceIndex().Clear()
	ensureReverseReferenceIndexLoaded(rootA)
	if !GetGlobalReverseReferenceIndex().IsReady() {
		t.Fatal("expected global reverse-reference index to be ready from rootA cache")
	}

	fsB := newDependentsTestStorage(t, rootB)
	if err := fsB.Create(ctx, secCtx, makeShockwaveTestCriteria("CRIT-ISO-B")); err != nil {
		t.Fatalf("Create CRIT-ISO-B: %v", err)
	}
	if err := fsB.Create(ctx, secCtx, makeShockwaveDraftTestCase("TST-ISO-B", "CRIT-ISO-B")); err != nil {
		t.Fatalf("Create TST-ISO-B: %v", err)
	}

	depsB := DependentsForID(ctx, fsB, "CRIT-ISO-B")
	if !slices.Contains(depsB, "TST-ISO-B") {
		t.Fatalf("DependentsForID(fsB, CRIT-ISO-B) = %v, want TST-ISO-B", depsB)
	}
	depsAOnB := DependentsForID(ctx, fsB, "CRIT-ISO-A")
	if slices.Contains(depsAOnB, "TST-ISO-A") {
		t.Fatalf("DependentsForID(fsB, CRIT-ISO-A) leaked rootA dependent TST-ISO-A: %v", depsAOnB)
	}
}
