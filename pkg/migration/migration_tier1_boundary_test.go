package migration

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubKindStorageResolver struct {
	fileStorage  storage.ObjectStorageProvider
	graphStorage storage.ObjectStorageProvider
}

func (s *stubKindStorageResolver) GetStorage() storage.ObjectStorageProvider {
	return s.fileStorage
}

func (s *stubKindStorageResolver) GetStorageForKind(_ string) storage.ObjectStorageProvider {
	return s.graphStorage
}

type stubMigrationStorage struct {
	storage.ObjectStorageProvider
	readFn   func(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error)
	createFn func(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error
	deleteFn func(ctx context.Context, secCtx *storage.SecurityContext, id string, cascade bool) error
}

func (s *stubMigrationStorage) Read(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, storage.ErrObjectNotFound
}

func (s *stubMigrationStorage) Create(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *stubMigrationStorage) Delete(ctx context.Context, secCtx *storage.SecurityContext, id string, cascade bool) error {
	if s.deleteFn != nil {
		return s.deleteFn(ctx, secCtx, id, cascade)
	}
	return nil
}

func TestMigrationTier1_DatacellPilotAndDiscoveryAndLoader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// MigrateKindToGraph nil factory and nil storage guards.
	if err := MigrateKindToGraph(ctx, nil, objects.KindBacklogItem); err == nil {
		t.Fatal("expected error for nil factory")
	}
	if err := MigrateKindToGraph(ctx, &stubKindStorageResolver{}, objects.KindBacklogItem); err == nil {
		t.Fatal("expected error when both storages are nil")
	}
	stubStore := &stubMigrationStorage{}
	if err := MigrateKindToGraph(ctx, &stubKindStorageResolver{fileStorage: stubStore}, objects.KindBacklogItem); err == nil {
		t.Fatal("expected error when graph storage is nil")
	}
	if err := MigrateKindToGraph(ctx, &stubKindStorageResolver{fileStorage: stubStore, graphStorage: stubStore}, objects.KindBacklogItem); err != nil {
		t.Fatalf("expected nil error when both storages are available: %v", err)
	}

	// ListSpecs skips subdirectories, non-YAML files, and invalid spec files.
	root := t.TempDir()
	migDir := filepath.Join(datacell.CellCASPrimaryDir(root, "_internal"), MigrationsDirName)
	if err := fileutil.MkdirAll(filepath.Join(migDir, "nested_dir"), paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll nested_dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(migDir, "notes.txt"), []byte("ignore")); err != nil {
		t.Fatalf("WriteSecureFile notes.txt: %v", err)
	}
	invalidSpecPath := filepath.Join(migDir, "invalid_spec.yaml")
	if err := fileutil.WriteSecureFile(invalidSpecPath, []byte("name: MissingID\nsteps: []\n")); err != nil {
		t.Fatalf("WriteSecureFile invalid_spec.yaml: %v", err)
	}
	specs, err := ListSpecs(root)
	if err != nil {
		t.Fatalf("ListSpecs failed: %v", err)
	}
	if len(specs) != 0 {
		t.Fatalf("expected 0 valid specs, got %d", len(specs))
	}

	// LoadSpec validation failure branch.
	if _, err := LoadSpec(invalidSpecPath); err == nil {
		t.Fatal("expected LoadSpec validation error for spec missing id and steps")
	}

	// LoadHistory with empty JSON object hits h.Entries == nil branch.
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll stateDir: %v", err)
	}
	if err := fileutil.WriteSecureFile(historyFilePath(root), []byte(`{}`)); err != nil {
		t.Fatalf("WriteSecureFile history: %v", err)
	}
	hist, err := LoadHistory(root)
	if err != nil {
		t.Fatalf("LoadHistory failed: %v", err)
	}
	if len(hist.Entries) != 0 {
		t.Fatalf("expected 0 history entries, got %d", len(hist.Entries))
	}
}

func newTier1StubExecutor(t *testing.T, store storage.ObjectStorageProvider) (*Executor, string) {
	t.Helper()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile("test")
	if store == nil {
		store = &stubMigrationStorage{}
	}
	exec := NewExecutor(store, root, logger)
	t.Cleanup(exec.Drain)
	return exec, root
}

func TestMigrationTier1_ExecutorValidationCheckpointAndPrereqCancel(t *testing.T) {
	t.Parallel()
	exec, root := newTier1StubExecutor(t, nil)
	logger := logging.GetLoggerFromProfile("test")

	// Cancelled context fails validatePrerequisites immediately.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := exec.validatePrerequisites(canceledCtx, &Spec{ID: "MIG-CANCEL"}); err == nil {
		t.Fatal("expected error for cancelled context in validatePrerequisites")
	}

	// Execute with Force option, Checkpoint (Snapshot=false and Snapshot=true failing),
	// and failing validation rule.
	forceTrue := true
	specFailVal := &Spec{
		ID:   "MIG-VAL-FAIL",
		Name: "Validation Failure Spec",
		Steps: []Step{
			{
				ID:     "scan",
				Type:   "scan_files",
				Config: map[string]any{mstepKeyDirectory: "."},
				Checkpoint: &CheckpointConfig{
					Interval: 1,
					Snapshot: false,
				},
			},
		},
		Validation: []ValidationRule{
			{
				Type:   "file_count",
				Config: map[string]any{"step_id": "scan", "expected": 99},
			},
		},
	}
	if err := fileutil.WriteSecureFile(filepath.Join(root, "one.txt"), []byte("x")); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}

	res, err := exec.Execute(context.Background(), specFailVal, ExecutionOptions{Force: &forceTrue})
	if err == nil {
		t.Fatal("expected Execute to fail validation")
	}
	if res == nil || res.Status != objects.ObjectStatusValidationFailed {
		t.Fatalf("expected validation_failed status, got %+v", res)
	}

	// Checkpoint snapshot failure path with custom SnapshotCreator.
	exec.SetSnapshotCreator(&mockSnapshotCreator{checkpointErr: errors.New("checkpoint boom")})
	exec.handleStepCheckpoint(context.Background(), specFailVal, Step{
		ID:         "scan",
		Checkpoint: &CheckpointConfig{Interval: 1, Snapshot: true},
	}, StepResult{
		Metadata: map[string]any{mstepKeyCount: 2},
	})

	// completeMigrationResult logs warning when RecordSuccess fails (blocked .zqk/state).
	blockedRoot := t.TempDir()
	zqkDir := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll .zqk: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(zqkDir, paths.StateDir), []byte("not-a-dir")); err != nil {
		t.Fatalf("WriteSecureFile blocking state: %v", err)
	}
	blockedExec := NewExecutor(&stubMigrationStorage{}, blockedRoot, logger)
	t.Cleanup(blockedExec.Drain)
	okSpec := &Spec{
		ID:   "MIG-REC-FAIL",
		Name: "History Record Failure Spec",
		Steps: []Step{
			{ID: "scan", Type: "scan_files", Config: map[string]any{mstepKeyDirectory: "."}},
		},
	}
	resOK, err := blockedExec.Execute(context.Background(), okSpec, ExecutionOptions{})
	if err != nil {
		t.Fatalf("Execute should succeed even when RecordSuccess warns: %v", err)
	}
	if resOK.Status != objects.ObjectStatusCompleted {
		t.Fatalf("expected completed status, got %s", resOK.Status)
	}
}

func TestMigrationTier1_StepsTransformCreateDeleteAndCommandEdges(t *testing.T) {
	t.Parallel()
	exec, root := newTier1StubExecutor(t, nil)
	ctx := context.Background()

	// extractStringSliceFromSource: valid []any and invalid non-slice.
	ids, err := extractStringSliceFromSource(map[string]any{mstepKeyIDs: []any{"BLI-1", "BLI-2"}}, mstepKeyIDs)
	if err != nil || len(ids) != 2 {
		t.Fatalf("expected 2 ids from []any, got %v err=%v", ids, err)
	}
	if _, err := extractStringSliceFromSource(map[string]any{mstepKeyIDs: 42}, mstepKeyIDs); err == nil {
		t.Fatal("expected error for non-slice ids")
	}

	// resolveTransformInputs error branches.
	if _, _, _, err := resolveTransformInputs(&Step{ID: "t1", ForEach: "src"}, map[string]any{"src": "not-a-map"}); err == nil {
		t.Fatal("expected error when source output is not a map")
	}
	if _, _, _, err := resolveTransformInputs(&Step{ID: "t2", ForEach: "src"}, map[string]any{"src": map[string]any{}}); err == nil {
		t.Fatal("expected error when step config is nil")
	}
	if _, _, _, err := resolveTransformInputs(&Step{
		ID:      "t3",
		ForEach: "src",
		Config:  map[string]any{mstepKeyTransform: map[string]any{}},
	}, map[string]any{"src": map[string]any{}}); err == nil {
		t.Fatal("expected error when builder is missing")
	}

	// transformItemsStep error propagation via transformSlice.
	if _, err := exec.transformItemsStep("lifecycle_id_transform", []map[string]any{{}}); err == nil {
		t.Fatal("expected error from lifecycle_id_transform on item missing object_type")
	}

	// transformFilesStep error branches for lifecycle_instance_builder and yaml_file_to_object.
	missingFile := FileInfo{Name: "missing_lifecycle.yaml", Path: filepath.Join(root, "missing_lifecycle.yaml")}
	if _, err := exec.transformFilesStep("lifecycle_instance_builder", "v1_0_0", []FileInfo{missingFile}); err == nil {
		t.Fatal("expected error for missing lifecycle file")
	}
	if _, err := exec.transformFilesStep("yaml_file_to_object", "v1_0_0", []FileInfo{missingFile}); err == nil {
		t.Fatal("expected error for missing yaml file")
	}
	badYAML := filepath.Join(root, "bad.yaml")
	if err := fileutil.WriteSecureFile(badYAML, []byte(":\tbad: [yaml\n")); err != nil {
		t.Fatalf("WriteSecureFile bad.yaml: %v", err)
	}
	if _, err := readYAMLObjectFile(badYAML); err == nil {
		t.Fatal("expected unmarshal error for malformed yaml")
	}

	// resolveDeleteTargetIDs invalid items type & isDeleteIgnorableNotFoundErr sentinel.
	if _, err := resolveDeleteTargetIDs(map[string]any{mstepKeyItems: "bad"}); err == nil {
		t.Fatal("expected error for non-slice items in resolveDeleteTargetIDs")
	}
	if !isDeleteIgnorableNotFoundErr(storage.ErrObjectNotFound) {
		t.Fatal("expected ErrObjectNotFound to be ignorable")
	}

	// executeCommandStep with relative working_dir.
	subDir := filepath.Join(root, "subcmd")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll subcmd: %v", err)
	}
	cmdRes := exec.executeCommandStep(ctx, &Step{
		ID:   "cmd-rel",
		Type: "execute_command",
		Config: map[string]any{
			objects.FieldKeyCommand: "pwd",
			mstepKeyWorkingDir:      "subcmd",
		},
	}, nil)
	if !cmdRes.Success {
		t.Fatalf("expected executeCommandStep with relative working_dir to succeed: %v", cmdRes.Error)
	}
}

func TestMigrationTier1_CreateSingleObjectStorageBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := logging.GetLoggerFromProfile("test")
	root := t.TempDir()

	// 1. Read finds existing object -> skipExisting returns skipped=1.
	existingStore := &stubMigrationStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: "BLI-1"}, nil
		},
	}
	exec1 := NewExecutor(existingStore, root, logger)
	c, s, er := exec1.createSingleObject(ctx, nil, map[string]any{objects.FieldKeyID: "BLI-1"}, true, false, false)
	if c != 0 || s != 1 || er != 0 {
		t.Fatalf("expected (0,1,0) when object exists, got (%d,%d,%d)", c, s, er)
	}

	// 2. Read returns unexpected error, Create returns ErrObjectExists with skipExisting=true -> skipped=1.
	existsOnCreateStore := &stubMigrationStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
			return nil, errors.New("transient io failure")
		},
		createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error {
			return storage.ErrObjectExists
		},
	}
	exec2 := NewExecutor(existsOnCreateStore, root, logger)
	c, s, er = exec2.createSingleObject(ctx, nil, map[string]any{objects.FieldKeyID: "BLI-2"}, true, false, false)
	if c != 0 || s != 1 || er != 0 {
		t.Fatalf("expected (0,1,0) on ErrObjectExists with skipExisting, got (%d,%d,%d)", c, s, er)
	}

	// 3. Create returns generic error -> errs=1.
	failCreateStore := &stubMigrationStorage{
		createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error {
			return errors.New("storage write failure")
		},
	}
	exec3 := NewExecutor(failCreateStore, root, logger)
	c, s, er = exec3.createSingleObject(ctx, nil, map[string]any{
		objects.FieldKeyID:   "BLI-3",
		objects.FieldKeyKind: objects.KindBacklogItem,
	}, false, false, false)
	if c != 0 || s != 0 || er != 1 {
		t.Fatalf("expected (0,0,1) on create failure, got (%d,%d,%d)", c, s, er)
	}
}

func TestMigrationTier1_LifecycleMigrationHelperEdges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile("test")

	// Empty object_type in both file and argument.
	noTypePath := filepath.Join(root, "no_type.yaml")
	if err := fileutil.WriteSecureFile(noTypePath, []byte("statuses:\n  - value: proposed\n    display: Proposed\n")); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}
	hBase := &lifecycleMigrationHelper{storageProvider: &stubMigrationStorage{}, projectRoot: root, logger: logger}
	if err := hBase.migrateLifecycleFile(ctx, noTypePath, "", "v1_0_0", false, false); err == nil {
		t.Fatal("expected error when object_type is missing from both file and param")
	}

	validPath := filepath.Join(root, "custom_lifecycle.yaml")
	validYAML := `object_type: custom_tier1
statuses:
  - value: proposed
    display: Proposed
    origin: true
    system: true
    description: Initial proposed state
transitions:
  - from: proposed
    to: approved
    description: Approve item
    postconditions:
      - notify_reviewers
percent_complete:
  method: status_based
  milestone_based:
    m1: 50
`
	if err := fileutil.WriteSecureFile(validPath, []byte(validYAML)); err != nil {
		t.Fatalf("WriteSecureFile valid: %v", err)
	}

	// Read returns already exists -> migrateLifecycleFile skips cleanly.
	hExists := &lifecycleMigrationHelper{
		storageProvider: &stubMigrationStorage{
			readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
				return map[string]any{objects.FieldKeyID: "LIFECYCLE-custom_tier1-v1_0_0"}, nil
			},
		},
		projectRoot: root,
		logger:      logger,
	}
	if err := hExists.migrateLifecycleFile(ctx, validPath, "", "v1_0_0", false, false); err != nil {
		t.Fatalf("expected skip when lifecycle already exists: %v", err)
	}

	// Read returns non-not-found error -> migrateLifecycleFile returns error.
	hReadErr := &lifecycleMigrationHelper{
		storageProvider: &stubMigrationStorage{
			readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
				return nil, errors.New("backend unavailable")
			},
		},
		projectRoot: root,
		logger:      logger,
	}
	if err := hReadErr.migrateLifecycleFile(ctx, validPath, "", "v1_0_0", false, false); err == nil {
		t.Fatal("expected error when storage Read fails")
	}

	// Read returns "ID patterns are currently loading" once, then ErrObjectNotFound; Create returns error.
	attempts := 0
	hRetryThenCreateErr := &lifecycleMigrationHelper{
		storageProvider: &stubMigrationStorage{
			readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
				attempts++
				if attempts == 1 {
					return nil, errors.New("ID patterns are currently loading")
				}
				return nil, storage.ErrObjectNotFound
			},
			createFn: func(_ context.Context, _ *storage.SecurityContext, _ map[string]any) error {
				return errors.New("create disk error")
			},
		},
		projectRoot: root,
		logger:      logger,
	}
	if err := hRetryThenCreateErr.migrateLifecycleFile(ctx, validPath, "", "v1_0_0", false, false); err == nil {
		t.Fatal("expected error when Create fails after retry")
	}
	if attempts != 2 {
		t.Fatalf("expected 2 Read attempts, got %d", attempts)
	}
}

func TestMigrationTier1_TransformLifecycleIDNonStringStatus(t *testing.T) {
	t.Parallel()
	hBase := &lifecycleMigrationHelper{
		storageProvider: &stubMigrationStorage{},
		projectRoot:     t.TempDir(),
		logger:          logging.GetLoggerFromProfile("test"),
	}
	transformed, err := hBase.transformLifecycleID(map[string]any{
		objects.FieldKeyObjectType: "custom_tier1",
		objects.FieldKeyTitle:      "Custom Tier1 Lifecycle",
		objects.FieldKeyStatus:     12345,
	})
	if err != nil {
		t.Fatalf("transformLifecycleID failed: %v", err)
	}
	if transformed[objects.FieldKeyStatus] != "approved" {
		t.Fatalf("expected non-string status to normalize to approved, got %v", transformed[objects.FieldKeyStatus])
	}
}
