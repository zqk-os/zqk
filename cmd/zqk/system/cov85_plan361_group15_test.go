package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type g15MemStorage struct {
	storage.ObjectStorageProvider
	objs      map[string]map[string]any
	existsErr error
	readErr   error
	listErr   error
	createErr error
}

func newG15MemStorage() *g15MemStorage {
	return &g15MemStorage{objs: make(map[string]map[string]any)}
}

func (m *g15MemStorage) Exists(_ context.Context, _ *pkgctx.SecurityContext, id string) (bool, error) {
	if m.existsErr != nil {
		return false, m.existsErr
	}
	_, ok := m.objs[id]
	return ok, nil
}

func (m *g15MemStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if m.createErr != nil {
		return m.createErr
	}
	id, _ := obj[objects.FieldKeyID].(string)
	cp := make(map[string]any, len(obj))
	for k, v := range obj {
		cp[k] = v
	}
	m.objs[id] = cp
	return nil
}

func (m *g15MemStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if m.readErr != nil {
		return nil, m.readErr
	}
	obj, ok := m.objs[id]
	if !ok {
		return nil, os.ErrNotExist
	}
	return obj, nil
}

func (m *g15MemStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	var out []map[string]any
	for _, obj := range m.objs {
		if filter.Kind == "" || objects.GetString(obj, objects.FieldKeyKind) == filter.Kind {
			out = append(out, obj)
		}
	}
	return &storage.QueryResult{Objects: out}, nil
}

func TestPlan361G15_SpecLoaderMetricsLogging(t *testing.T) {
	// Mutates global metrics; must not run in parallel.
	logSpecLoaderMetrics(nil)

	m := objects.GetGlobalSpecLoaderMetrics()
	m.Reset()
	t.Cleanup(m.Reset)

	logger := logging.GetLoggerFromProfile("test")
	// Zero waits and zero holds -> early return path.
	logSpecLoaderMetrics(logger)

	// Populate waits >50ms (contention), holds, and timeouts so both warn branches execute.
	m.RecordLockWait(120 * time.Millisecond)
	m.RecordLockHold(25 * time.Millisecond)
	m.RecordTimeout("load")
	logSpecLoaderMetrics(logger)

	snap := objects.GetGlobalSpecLoader().GetMetrics()
	if snap.TotalWaits == 0 || snap.ContentionRate <= 0.1 || snap.TimeoutRate <= 0.05 {
		t.Fatalf("expected elevated metrics snapshot, got %+v", snap)
	}
}

func TestPlan361G15_SpecLoaderMetricsAnalysisBranches(t *testing.T) {
	t.Parallel()

	// Nil logger early return.
	logSpecLoaderMetricsAnalysis(nil, SpecLoaderMetricsAnalysis{})

	// Medium contention (0.1 < rate <= 0.3), critical timeout (>0.2), medium max wait (>5s, <=10s),
	// and suggested timeout clamped to maxTimeout (120s).
	metrics := objects.SpecLoaderMetricsSnapshot{
		TotalWaits:      10,
		TotalHolds:      10,
		ContentionRate:  0.20,
		TimeoutRate:     0.25,
		TimeoutEvents:   3,
		MaxWaitTime:     7 * time.Second,
		AverageWaitTime: 500 * time.Millisecond,
	}
	analysis := analyzeSpecLoaderMetrics(metrics)
	if analysis.Severity != "critical" {
		t.Fatalf("expected critical severity, got %q", analysis.Severity)
	}
	if analysis.SuggestedSemaphore != 24 {
		t.Fatalf("expected suggested semaphore 24, got %d", analysis.SuggestedSemaphore)
	}

	// Low contention (<=0.1), high timeout (0.1 < rate <= 0.2), high max wait (10s < max <= 30s),
	// high average wait (>1s), and high max hold (>5s).
	highMetrics := objects.SpecLoaderMetricsSnapshot{
		TotalWaits:      20,
		TotalHolds:      20,
		ContentionRate:  0.05,
		TimeoutRate:     0.15,
		TimeoutEvents:   3,
		MaxWaitTime:     15 * time.Second,
		AverageWaitTime: 2 * time.Second,
		MaxHoldTime:     6 * time.Second,
	}
	highAnalysis := analyzeSpecLoaderMetrics(highMetrics)
	if highAnalysis.Severity != "high" || highAnalysis.SuggestedSemaphore != 16 {
		t.Fatalf("expected high severity and semaphore 16, got %q / %d", highAnalysis.Severity, highAnalysis.SuggestedSemaphore)
	}

	// Critical contention (>0.5), moderate timeout (0.05 < rate <= 0.1), critical max wait (>30s).
	critMetrics := objects.SpecLoaderMetricsSnapshot{
		TotalWaits:      20,
		TotalHolds:      20,
		ContentionRate:  0.60,
		TimeoutRate:     0.08,
		TimeoutEvents:   2,
		MaxWaitTime:     35 * time.Second,
		AverageWaitTime: 500 * time.Millisecond,
	}
	critAnalysis := analyzeSpecLoaderMetrics(critMetrics)
	if critAnalysis.Severity != "critical" || critAnalysis.SuggestedSemaphore != 32 {
		t.Fatalf("expected critical severity and semaphore 32, got %q / %d", critAnalysis.Severity, critAnalysis.SuggestedSemaphore)
	}

	// No waits -> default 60s timeout.
	if got := calculateSuggestedSpecLoaderTimeout(objects.SpecLoaderMetricsSnapshot{TotalWaits: 0}); got != 60*time.Second {
		t.Fatalf("expected 60s default timeout, got %v", got)
	}
	// Very small waits -> clamped to 100ms.
	if got := calculateSuggestedSpecLoaderTimeout(objects.SpecLoaderMetricsSnapshot{
		TotalWaits:      5,
		AverageWaitTime: 1 * time.Millisecond,
		MaxWaitTime:     2 * time.Millisecond,
	}); got != 100*time.Millisecond {
		t.Fatalf("expected 100ms min timeout, got %v", got)
	}
	// Very large waits -> clamped to 120s.
	if got := calculateSuggestedSpecLoaderTimeout(objects.SpecLoaderMetricsSnapshot{
		TotalWaits:      5,
		AverageWaitTime: 10 * time.Second,
		MaxWaitTime:     100 * time.Second,
	}); got != 120*time.Second {
		t.Fatalf("expected 120s max timeout, got %v", got)
	}
}

func TestPlan361G15_SpecCachePrewarm(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.spec_cache_prewarm",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(project.Root); err != nil {
			t.Logf("cleanup strip warning: %v", err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	specsDir := filepath.Join(project.Root, paths.ProcessInternalObjectSpecsDir)
	if err := fileutil.MkdirAll(filepath.Join(specsDir, "nested_dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"._appledouble.yaml", "notes.txt", "sample_placeholder.yaml"} {
		if err := fileutil.WriteStandardFile(filepath.Join(specsDir, name), []byte("ignored: true\n")); err != nil {
			t.Fatal(err)
		}
	}

	if err := prewarmSpecCacheForValidation(nil); err != nil {
		t.Fatalf("prewarmSpecCacheForValidation(nil) failed: %v", err)
	}
	logger := logging.GetLoggerFromProfile("test")
	if err := prewarmSpecCacheForValidation(&AsyncCheckContext{Logger: logger}); err != nil {
		t.Fatalf("prewarmSpecCacheForValidation(with logger) failed: %v", err)
	}
	if err := prewarmCommonSpecsByName(nil, logger); err != nil {
		t.Fatalf("prewarmCommonSpecsByName(nil) failed: %v", err)
	}
	if err := prewarmCommonSpecsByName(objects.GetGlobalSpecLoader(), logger); err != nil {
		t.Fatalf("prewarmCommonSpecsByName(loader) failed: %v", err)
	}
}

func TestPlan361G15_SpecWriterOperationsAndErrors(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.spec_writer",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(project.Root); err != nil {
			t.Logf("cleanup strip warning: %v", err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	if _, err := NewSpecWriter(t.TempDir(), "tester", nil); err == nil {
		t.Fatal("expected error for missing specs directory")
	}

	mem := newG15MemStorage()
	sw, err := NewSpecWriter(project.Root, "tester", mem)
	if err != nil {
		t.Fatalf("NewSpecWriter failed: %v", err)
	}
	if err := sw.ApplyFieldOperations("nonexistent_ontology_xyz", nil); err == nil {
		t.Fatal("expected error for nonexistent ontology")
	}

	// Test WriteSpec error path with unwritable specsDir.
	badWriter := &SpecWriter{
		specsDir: filepath.Join(t.TempDir(), "missing", "dir"),
		logger:   logging.GetLoggerFromProfile("test"),
	}
	if err := badWriter.WriteSpec("bad", &objects.Spec{Ontology: "bad"}); err == nil {
		t.Fatal("expected WriteSpec error for missing directory")
	}

	// Test createField, modifyField, deprecateField, archiveField, deleteField, and getFieldMap errors.
	spec := &objects.Spec{Ontology: "test_spec"}
	if _, err := sw.getFieldMap(spec, "missing"); err == nil {
		t.Fatal("expected error when spec.Fields is nil")
	}
	if err := sw.createField(spec, &FieldOperation{FieldName: "f1"}); err != nil {
		t.Fatalf("createField failed: %v", err)
	}
	if err := sw.createField(spec, &FieldOperation{FieldName: "f1"}); err == nil {
		t.Fatal("expected duplicate field error")
	}
	spec.Fields["not_map"] = "scalar"
	if _, err := sw.getFieldMap(spec, "not_map"); err == nil {
		t.Fatal("expected non-map field error")
	}
	spec.Fields["f1"] = map[string]any{"type": "string", "required": false}
	if err := sw.modifyField(spec, &FieldOperation{
		FieldName: "f1",
		FieldDef:  map[string]any{"type": "integer", "required": true},
		Reason:    "tighten",
	}); err != nil {
		t.Fatalf("modifyField failed: %v", err)
	}
	if err := sw.modifyField(spec, &FieldOperation{FieldName: "missing"}); err == nil {
		t.Fatal("expected modifyField error for missing field")
	}
	if err := sw.deprecateField(spec, &FieldOperation{FieldName: "f1", ReplacedBy: "f2", Reason: "old"}); err != nil {
		t.Fatalf("deprecateField failed: %v", err)
	}
	if err := sw.deprecateField(spec, &FieldOperation{FieldName: "missing"}); err == nil {
		t.Fatal("expected deprecateField error for missing field")
	}
	if err := sw.archiveField(spec, &FieldOperation{FieldName: "f1", Reason: "arch"}); err != nil {
		t.Fatalf("archiveField failed: %v", err)
	}
	if err := sw.archiveField(spec, &FieldOperation{FieldName: "missing"}); err == nil {
		t.Fatal("expected archiveField error for missing field")
	}
	if err := sw.deleteField(spec, &FieldOperation{FieldName: "f1", ReplacedBy: "f2", Reason: "del"}); err != nil {
		t.Fatalf("deleteField failed: %v", err)
	}
	if err := sw.deleteField(spec, &FieldOperation{FieldName: "missing"}); err == nil {
		t.Fatal("expected deleteField error for missing field")
	}
}

func TestPlan361G15_SpecWriterGetFieldChangesAndApply(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.spec_writer_changes",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(project.Root); err != nil {
			t.Logf("cleanup strip warning: %v", err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	sw, err := NewSpecWriter(project.Root, "tester", newG15MemStorage())
	if err != nil {
		t.Fatalf("NewSpecWriter failed: %v", err)
	}

	oldSpec := &objects.Spec{
		Fields: map[string]any{
			"removed": map[string]any{"type": "string", "replaced_by": "added"},
			"changed": map[string]any{"type": "string", "required": false},
		},
	}
	newSpec := &objects.Spec{
		Fields: map[string]any{
			"added":   map[string]any{"type": "string"},
			"changed": map[string]any{"type": "integer", "required": true},
		},
	}
	changes, err := sw.GetFieldChanges(oldSpec, newSpec)
	if err != nil {
		t.Fatalf("GetFieldChanges failed: %v", err)
	}
	if len(changes) != 3 {
		t.Fatalf("expected 3 changes, got %d", len(changes))
	}

	// ApplyFieldOperations on a valid bootstrapped spec (test_case) using temp project.
	err = sw.ApplyFieldOperations(objects.KindTestCase, []FieldOperation{
		{
			Operation: FieldOpCreate,
			FieldName: "g15_probe_field",
			FieldDef:  map[string]any{"type": "string"},
		},
	})
	if err != nil {
		t.Fatalf("ApplyFieldOperations failed: %v", err)
	}
	// Applying duplicate create should return batch error.
	err = sw.ApplyFieldOperations(objects.KindTestCase, []FieldOperation{
		{Operation: FieldOpCreate, FieldName: "g15_probe_field"},
	})
	if err == nil {
		t.Fatal("expected duplicate field error from ApplyFieldOperations")
	}
}

func TestPlan361G15_SnapshotVerifyAndHelpers(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.snapshot.verify",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(project.Root); err != nil {
			t.Logf("cleanup strip warning: %v", err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	// Test compareObjects wrapper.
	match, diffs := compareObjects(
		map[string]any{"id": "OBJ-1", "title": "A"},
		map[string]any{"id": "OBJ-1", "title": "A"},
		[]string{"id", "title"},
	)
	if !match || len(diffs) != 0 {
		t.Fatalf("expected objects to match, got match=%v diffs=%v", match, diffs)
	}
	match, diffs = compareObjects(
		map[string]any{"id": "OBJ-1", "title": "A"},
		map[string]any{"id": "OBJ-1", "title": "B"},
		[]string{"title"},
	)
	if match || len(diffs) == 0 {
		t.Fatalf("expected mismatch, got match=%v diffs=%v", match, diffs)
	}

	// Create a valid compressed snapshot and run NewSnapshotVerifyCmd.
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	cs, err := storage.CreateCompressedSnapshot([]map[string]any{
		{objects.FieldKeyID: "OBJ-V1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "G1"},
	}, time.Now().UTC(), logger)
	if err != nil {
		t.Fatalf("CreateCompressedSnapshot failed: %v", err)
	}
	snapPath := filepath.Join(project.Root, "verify.csnap")
	if err := storage.WriteCompressedSnapshot(cs, snapPath); err != nil {
		t.Fatalf("WriteCompressedSnapshot failed: %v", err)
	}

	cmd := NewSnapshotVerifyCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(project.Root))
	cmd.SetArgs([]string{snapPath, "--max-objects", "1", "--fields", "id,title"})
	if err := cmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf)); err != nil {
		t.Fatalf("snapshot-verify command failed: %v", err)
	}

	// Invalid project root (regular file instead of directory) exercises storage setup error path.
	notADir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteStandardFile(notADir, []byte("x")); err != nil {
		t.Fatal(err)
	}
	errCmd := NewSnapshotVerifyCmd()
	errCmd.SetOut(&buf)
	errCmd.SetErr(&buf)
	cli.SetContext(errCmd, cli.ContextForProjectRoot(notADir))
	errCmd.SetArgs([]string{snapPath})
	if err := errCmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf)); err == nil {
		t.Fatal("expected error when project root is a regular file")
	}
}

func TestPlan361G15_SnapshotScenarioImplAndHelpers(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.snapshot.scenario",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(project.Root); err != nil {
			t.Logf("cleanup strip warning: %v", err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	ctx := pkgctx.NewSystemContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	mem := newG15MemStorage()
	now := time.Now().UTC()
	earlier := now.Add(-1 * time.Hour)

	if err := mem.Create(ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:        "GOAL-1",
		objects.FieldKeyKind:      objects.KindGoal,
		objects.FieldKeyTitle:     "Goal One",
		objects.FieldKeyUpdatedAt: now.Format("2006-01-02T15:04:05Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := mem.Create(ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:    "NOKIND-1",
		objects.FieldKeyTitle: "No Kind",
	}); err != nil {
		t.Fatal(err)
	}

	// discoverObjects + deduplication + missing ID.
	ids, err := discoverObjects(ctx, mem, []string{"GOAL-1", "MISSING-1"}, []string{objects.KindGoal}, "", logger)
	if err != nil {
		t.Fatalf("discoverObjects failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != "GOAL-1" {
		t.Fatalf("expected [GOAL-1], got %v", ids)
	}

	// extractObjectsWithHandlers: reject policy drops changed object, include keeps it, reconstruct falls back on no journal.
	meta := &storage.SnapshotMetadata{
		Timestamp: earlier,
		ObjectIDs: []string{"GOAL-1", "NOKIND-1", "MISSING-1"},
		ModificationTimes: map[string]time.Time{
			"GOAL-1": earlier,
		},
		Hashes: map[string]string{"GOAL-1": "h1"},
	}
	rejected, err := extractObjectsWithHandlers(ctx, mem, meta, "reject", logger)
	if err != nil || len(rejected) != 0 {
		t.Fatalf("expected 0 rejected objects, got len=%d err=%v", len(rejected), err)
	}
	included, err := extractObjectsWithHandlers(ctx, mem, meta, "include", logger)
	if err != nil || len(included) != 1 {
		t.Fatalf("expected 1 included object, got len=%d err=%v", len(included), err)
	}
	reconstructed, err := extractObjectsWithHandlers(ctx, mem, meta, "reconstruct", logger)
	if err != nil || len(reconstructed) != 1 {
		t.Fatalf("expected 1 reconstructed fallback object, got len=%d err=%v", len(reconstructed), err)
	}

	// createScenarioObject with adaptors + adaptorConfig.
	cfg := &storage.AdaptorConfig{
		IDPrefix:       "PRE-",
		Namespace:      "ns:test",
		FieldOverrides: map[string]any{"status": "draft"},
		IDMapping:      map[string]string{"GOAL-1": "PRE-GOAL-1"},
		ExcludePII:     true,
		PreserveState:  true,
	}
	scenObj, err := createScenarioObject(ctx, mem, "target-dir", meta, included, "include", []string{"id-remap"}, cfg, logger)
	if err != nil {
		t.Fatalf("createScenarioObject failed: %v", err)
	}
	if getObjectID(scenObj) == "unknown" || getObjectID(map[string]any{}) != "unknown" {
		t.Fatalf("unexpected getObjectID result")
	}

	// Error paths on storage and applyFieldHandlers.
	testSnapshotScenarioErrorsAndFieldHandlers(t, ctx, project.Root, mem, meta, included, logger)
}

func testSnapshotScenarioErrorsAndFieldHandlers(
	t *testing.T,
	ctx context.Context,
	projectRoot string,
	_ *g15MemStorage,
	meta *storage.SnapshotMetadata,
	included []map[string]any,
	logger logging.Logger,
) {
	t.Helper()
	errMem := &g15MemStorage{
		existsErr: errors.New("exists boom"),
		listErr:   errors.New("list boom"),
		createErr: errors.New("create boom"),
	}
	if got := discoverObjectsByIDs(ctx, errMem, []string{"A"}, logger); len(got) != 0 {
		t.Fatalf("expected empty on exists error, got %v", got)
	}
	if got := discoverObjectsByKind(ctx, errMem, objects.KindGoal, "", objects.GetGlobalSpecLoader(), objects.NewTraitRegistry(), logger); len(got) != 0 {
		t.Fatalf("expected empty on list error, got %v", got)
	}
	if _, err := createScenarioObject(ctx, errMem, "t", meta, included, "include", nil, nil, logger); err == nil {
		t.Fatal("expected createScenarioObject error on storage failure")
	}

	// applyFieldHandlers on a snapable spec and on an unknown kind.
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	snapSpecPath := filepath.Join(specsDir, "snap_test.yaml")
	snapSpecYAML := "ontology: snap_test\ntraits:\n  - snapable\nfields:\n  title:\n    type: string\n"
	if err := fileutil.WriteStandardFile(snapSpecPath, []byte(snapSpecYAML)); err != nil {
		t.Fatal(err)
	}
	loader := objects.NewSpecLoader(specsDir)
	snapObj := map[string]any{
		objects.FieldKeyID:        "SNAP-1",
		objects.FieldKeyKind:      "snap_test",
		objects.FieldKeyTitle:     "Snap Title",
		objects.FieldKeyCreatedAt: "2026-01-01T00:00:00Z",
	}
	if processed, err := applyFieldHandlers(snapObj, "snap_test", loader, logger); err != nil || processed[objects.FieldKeyID] != "SNAP-1" {
		t.Fatalf("applyFieldHandlers(snap_test) = (%v, %v)", processed, err)
	}
	if processed, err := applyFieldHandlers(snapObj, "unknown_kind_xyz", loader, logger); err != nil || processed[objects.FieldKeyID] != "SNAP-1" {
		t.Fatalf("applyFieldHandlers(unknown) = (%v, %v)", processed, err)
	}
}

func TestPlan361G15_SnapshotScenarioCmdAndQueryHelpers(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.snapshot.scenario.cmd",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(project.Root); err != nil {
			t.Logf("cleanup strip warning: %v", err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	// Run snapshot-scenario dry-run + verbose via Cobra command.
	cmd := NewSnapshotScenarioCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(project.Root))
	cmd.SetArgs([]string{"--object-ids", "OBJ-1", "--dry-run", "--verbose"})
	if err := cmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf)); err != nil {
		t.Fatalf("snapshot-scenario dry-run failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Dry run:") {
		t.Fatalf("expected dry-run output, got %q", buf.String())
	}

	// Invalid inputs error path (no --object-ids or --kinds).
	invalidCmd := NewSnapshotScenarioCmd()
	invalidCmd.SetOut(&buf)
	invalidCmd.SetErr(&buf)
	cli.SetContext(invalidCmd, cli.ContextForProjectRoot(project.Root))
	if err := invalidCmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf)); err == nil {
		t.Fatal("expected error for missing --object-ids and --kinds")
	}

	// Full non-dry-run snapshot-scenario execution.
	execCmd := NewSnapshotScenarioCmd()
	execCmd.SetOut(&buf)
	execCmd.SetErr(&buf)
	cli.SetContext(execCmd, cli.ContextForProjectRoot(project.Root))
	execTarget := filepath.Join(t.TempDir(), "scen-out")
	execCmd.SetArgs([]string{"--kinds", objects.KindGoal, "--target", execTarget, "--change-policy", "include"})
	if err := execCmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf)); err == nil || !strings.Contains(err.Error(), "no objects found to capture") {
		t.Fatalf("expected 'no objects found to capture' error on empty project, got: %v", err)
	}

	// Test helper functions directly.
	if checkSnapableTrait(nil) || checkSnapableTrait(&objects.Spec{Traits: []string{"other"}}) {
		t.Fatal("expected checkSnapableTrait false")
	}
	if !checkSnapableTrait(&objects.Spec{Traits: []string{"snapable"}}) {
		t.Fatal("expected checkSnapableTrait true")
	}

	preset := buildListFilterFromPreset("goal", map[string]any{
		"filters":  map[string]any{"status": "active"},
		"sort_by":  "created_at",
		"sort_asc": true,
		"limit":    5,
	})
	if preset.SortBy != "created_at" || !preset.SortAsc || preset.Limit != 5 {
		t.Fatalf("unexpected preset filter: %+v", preset)
	}
	defFilter := buildListFilterFromDefault("goal", map[string]any{
		"filters":  map[string]any{"status": "open"},
		"sort_by":  "id",
		"sort_asc": false,
		"limit":    10,
	})
	merged := mergeListFilter(storage.ListFilter{Kind: "goal"}, defFilter)
	if merged.SortBy != "id" || merged.Limit != 10 {
		t.Fatalf("unexpected merged filter: %+v", merged)
	}
	if got := mergeListFilter(storage.ListFilter{Kind: "goal"}, nil); got.Kind != "goal" {
		t.Fatalf("expected unchanged filter when snapableFilter is nil")
	}
	if got := getSnapableQueryFilter("nonexistent_kind_xyz", "", objects.GetGlobalSpecLoader(), objects.NewTraitRegistry(), nil); got != nil {
		t.Fatalf("expected nil filter for nonexistent kind, got %+v", got)
	}
}
