package utility

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/system"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type g07StorageContext = storage.StorageContext

type g07StorageStub struct {
	storage.ObjectStorageProvider
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	listFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *g07StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
	existsFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error)
}

func (s *g07StorageStub) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return s.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

func (s *g07StorageStub) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return s.ObjectStorageProvider.Update(ctx, secCtx, id, updates)
}

func (s *g07StorageStub) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return s.ObjectStorageProvider.Read(ctx, secCtx, id)
}

func (s *g07StorageStub) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *g07StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return s.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func (s *g07StorageStub) Exists(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error) {
	if s.existsFn != nil {
		return s.existsFn(ctx, secCtx, id)
	}
	return s.ObjectStorageProvider.Exists(ctx, secCtx, id)
}

func newG07BuilderWithStub(t *testing.T, stub *g07StorageStub) *ScenarioBuilder {
	t.Helper()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true, configTargetDir: true})
	stub.ObjectStorageProvider = h.storage
	sb := NewScenarioBuilder(h.root, stub, h.coordinator)
	sb.logger = h.builder.logger
	sb.config.TargetDir = h.root
	return sb
}

func TestG07_ScenarioCreateHelpers_FindAndBuild(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "SCN-MYTEST", generateScenarioID("my-test"))
	assert.NotEmpty(t, getInitialStatusForScenario())

	sb := newG07BuilderWithStub(t, &g07StorageStub{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			if id == "SCN-HIT" {
				return map[string]any{objects.FieldKeyID: "SCN-HIT"}, nil
			}
			return nil, errors.New("not found")
		},
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *g07StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "SCN-LISTED"}}}, nil
		},
	})

	obj, id, ok := sb.findExistingScenarioByIDOrName(pkgctx.NewSystemContext(), "SCN-HIT", "demo")
	require.True(t, ok)
	assert.Equal(t, "SCN-HIT", id)
	assert.Equal(t, "SCN-HIT", obj[objects.FieldKeyID])

	_, id2, ok2 := sb.findExistingScenarioByIDOrName(pkgctx.NewSystemContext(), "", "demo")
	require.True(t, ok2)
	assert.Equal(t, "SCN-LISTED", id2)

	builtNoID := sb.buildNewScenarioObject("alpha", "", "proposed")
	assert.Nil(t, builtNoID[objects.FieldKeyID])
	builtWithID := sb.buildNewScenarioObject("alpha", "SCN-ALPHA", "proposed")
	assert.Equal(t, "SCN-ALPHA", builtWithID[objects.FieldKeyID])
}

func TestG07_ScenarioCreateHelpers_CreateAndConflict(t *testing.T) {
	t.Parallel()
	ctx := pkgctx.NewSystemContext()
	cases := []struct {
		name    string
		stub    *g07StorageStub
		wantErr string
	}{
		{
			name: "created_without_id_falls_back_to_find",
			stub: &g07StorageStub{
				createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error { return nil },
				readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
					return nil, errors.New("miss")
				},
				listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *g07StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
					return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "SCN-FOUND"}}}, nil
				},
			},
		},
		{
			name: "conflict_updates_existing",
			stub: &g07StorageStub{
				createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
					return errors.New("already exists")
				},
				listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *g07StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
					return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "SCN-EX"}}}, nil
				},
				updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error { return nil },
			},
		},
		{
			name: "conflict_missing_existing_errors",
			stub: &g07StorageStub{
				createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
					return errors.New("already exists")
				},
				listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *g07StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
					return &storage.QueryResult{}, nil
				},
			},
			wantErr: "scenario already exists but could not be found",
		},
		{
			name: "create_failure_wraps_error",
			stub: &g07StorageStub{
				createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
					return errors.New("disk full")
				},
			},
			wantErr: "failed to create scenario object",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sb := newG07BuilderWithStub(t, tc.stub)
			err := sb.createNewScenario(ctx, "demo", "")
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestG07_ScenarioCreateHelpers_Updates(t *testing.T) {
	t.Parallel()
	ctx := pkgctx.NewSystemContext()

	sbOK := newG07BuilderWithStub(t, &g07StorageStub{
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error { return nil },
	})
	require.NoError(t, sbOK.updateScenarioOnConflict(ctx, "demo", "SCN-1"))
	require.NoError(t, sbOK.updateExistingScenario(ctx, map[string]any{objects.FieldKeyID: "SCN-1"}))

	sbErr := newG07BuilderWithStub(t, &g07StorageStub{
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("update boom")
		},
	})
	require.ErrorContains(t, sbErr.updateScenarioOnConflict(ctx, "demo", "SCN-1"), "failed to update scenario object")
	require.ErrorContains(t, sbErr.updateExistingScenario(ctx, map[string]any{objects.FieldKeyID: "SCN-1"}), "failed to update scenario object")
}

func TestG07_DataLoader_EventsAndLocks(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true})
	assert.Panics(t, func() {
		(&ScenarioBuilder{}).emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, "info", "boom", nil)
	})

	h.builder.emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, scenarioBuilderStatusProgress, "evt", map[string]any{
		"target_dir":                h.root,
		objects.FieldKeyObjectCount: float64(3),
		objects.FieldKeyKind:        objects.KindGoal,
		"count":                     float64(2),
	})
	assert.NotNil(t, h.builder.getLockMetricsRecorder())

	var mu sync.Mutex
	require.NoError(t, h.builder.withLockTimeoutDuration(&mu, time.Second, "fast", func() error { return nil }))

	cancelCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	cancel()
	waitCh := make(chan struct{})
	defer close(waitCh)
	err := h.builder.withLockTimeout(cancelCtx, &mu, "cancelled", func() error {
		<-waitCh
		return nil
	})
	require.ErrorContains(t, err, "operation timed out")
}

func TestG07_DataLoader_DependencyGraphEdgeCases(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true})
	assert.True(t, h.builder.usesContentAddressableStorage(objects.KindAccount))
	assert.True(t, h.builder.usesContentAddressableStorage(objects.KindKeystoreEntry))
	assert.False(t, h.builder.usesContentAddressableStorage(objects.KindGoal))

	extracted := extractReferenceIDsFromFields(map[string]any{
		"a": "ID-1",
		"b": []any{"ID-2", "", 42},
		"c": []string{"ID-3"},
	})
	assert.ElementsMatch(t, []string{"ID-1", "ID-2", "ID-3"}, extracted)

	objMap := map[string]map[string]any{
		"account:alice": {objects.FieldKeyID: "ACC-ALICE", objects.FieldKeyKind: objects.KindAccount},
		"ACC-ALICE":     {objects.FieldKeyID: "ACC-ALICE", objects.FieldKeyKind: objects.KindAccount},
		"bob":           {objects.FieldKeyID: "ACC-BOB", objects.FieldKeyKind: objects.KindAccount},
		"account:bad":   {objects.FieldKeyID: "account:bad", objects.FieldKeyKind: objects.KindAccount},
	}
	assert.Equal(t, "", resolveAccountDependencyID("GOAL-1", objMap))
	assert.Equal(t, "ACC-ALICE", resolveAccountDependencyID("account:alice", objMap))
	assert.Equal(t, "ACC-BOB", resolveAccountDependencyID("account:bob", objMap))
	assert.Equal(t, "", resolveAccountDependencyID("account:bad", objMap))
	assert.Equal(t, "", resolveAccountDependencyID("account:missing", objMap))

	layers, err := h.builder.buildDependencyGraphAndSort([]map[string]any{
		{objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyUsername: "sys"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-A", "parent_ref": "GOAL-B"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-B", "parent_ref": "GOAL-A"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "No ID"},
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(layers), 2)
}

func TestG07_DataLoader_Paths(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true})

	assert.Empty(t, (&ScenarioBuilder{}).reconstructFilePath("GOAL-1", objects.KindGoal))
	assert.Empty(t, h.builder.reconstructFilePath("UNK-1", "unknown_kind_xyz"))

	accColonPath := h.builder.reconstructFilePath("account:alice", objects.KindAccount)
	assert.Contains(t, accColonPath, "account-alice.yaml")
	accIDPath := h.builder.reconstructFilePath("ACC-ALICE", objects.KindAccount)
	assert.Contains(t, accIDPath, "ACC-ALICE.yaml")
	goalPath := h.builder.reconstructFilePath("GOAL-G07-PATH", objects.KindGoal)
	assert.Contains(t, goalPath, "GOAL-G07-PATH.yaml")
	assert.Equal(t, goalPath, h.builder.getObjectFilePath("GOAL-G07-PATH", objects.KindGoal))

	customPath := filepath.Join(h.root, "custom-goal.yaml")
	require.NoError(t, fileutil.WriteFile(customPath, []byte("id: GOAL-G07-CACHE\n"), paths.FilePerm644))
	require.NoError(t, h.builder.updateObjectIDCacheSync("GOAL-G07-CACHE", objects.KindGoal, customPath))
	assert.Contains(t, h.builder.getObjectFilePath("GOAL-G07-CACHE", objects.KindGoal), "custom-goal.yaml")
}

func TestG07_DataLoader_LoadPathsAndErrors(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true})
	relName := "rel-data.yaml"
	absInRoot := filepath.Join(h.root, relName)
	require.NoError(t, fileutil.WriteFile(absInRoot, []byte("- kind: goal\n  id: GOAL-1\n  title: G1\n"), paths.FilePerm644))

	require.NoError(t, handleLoadDataFile(nil, h.builder, &ScenarioBuilderFlags{DataFile: relName, Force: true}))
	assert.True(t, h.builder.force)
	assert.Len(t, h.builder.dataFileObjects, 1)

	t.Chdir(h.root)
	h.builder.projectRoot = ""
	require.NoError(t, handleLoadDataFile(nil, h.builder, &ScenarioBuilderFlags{DataFile: relName}))

	badYAML := filepath.Join(h.root, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte(":\n  - [unclosed"), paths.FilePerm644))
	err := handleLoadDataFile(nil, h.builder, &ScenarioBuilderFlags{DataFile: badYAML})
	require.ErrorContains(t, err, "failed to parse YAML data file")

	missingErr := handleLoadDataFile(nil, h.builder, &ScenarioBuilderFlags{DataFile: filepath.Join(h.root, "missing.yaml")})
	require.ErrorContains(t, missingErr, "failed to read data file")
}

func TestG07_DataLoader_References(t *testing.T) {
	t.Parallel()
	ctx := pkgctx.NewSystemContext()
	sb := newG07BuilderWithStub(t, &g07StorageStub{
		existsFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (bool, error) {
			return id == "GOAL-STORED", nil
		},
	})
	sb.dataFileObjects = []map[string]any{
		{objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyID: "MIL-FWD"},
	}

	idStream := map[string]string{"WS-PLACEHOLDER": "WS-REAL"}
	idMu := &sync.Mutex{}
	refCache := map[string]bool{"GOAL-CACHED": true}
	refMu := &sync.Mutex{}

	obj := map[string]any{
		"workstream_ref": "WS-PLACEHOLDER",
		"goal_refs":      []any{"WS-PLACEHOLDER", "", 99},
		"other_field":    "unchanged",
	}
	sb.resolveReferencesFromIDStream(obj, idStream, idMu)
	assert.Equal(t, "WS-REAL", obj["workstream_ref"])
	assert.Equal(t, []any{"WS-REAL", "", 99}, obj["goal_refs"])
	assert.False(t, processSingleReferenceField(obj, "not_a_ref", "x", idStream))
	assert.False(t, processReferenceListField(obj, "goal_refs", "not-a-slice", idStream))

	validObj := map[string]any{
		"ws_ref":   "WS-PLACEHOLDER",
		"goal_ref": "GOAL-CACHED",
		"str_refs": []string{"GOAL-STORED", "MIL-FWD"},
		"any_refs": []any{"GOAL-CACHED"},
	}
	require.NoError(t, sb.verifyReferencedObjectsExistMemoized(ctx, validObj, objects.KindBacklogItem, idStream, idMu, refCache, refMu))

	badObj := map[string]any{
		"ws_ref":   "WS-NOPE",
		"str_refs": []string{"BLI-NOPE"},
	}
	err := sb.verifyReferencedObjectsExistMemoized(ctx, badObj, objects.KindGoal, idStream, idMu, refCache, refMu)
	require.ErrorContains(t, err, "referenced objects do not exist")
}

func newG07LayerContext(t *testing.T) (context.Context, *layerProcessingState) {
	t.Helper()
	t.Parallel()
	return pkgctx.NewSystemContext(), newLayerTestState()
}

func TestG07_DataLoader_LayersPanicAndValidation(t *testing.T) {
	ctx, state := newG07LayerContext(t)

	sbPanicWG := newG07BuilderWithStub(t, &g07StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			panic("sync: negative WaitGroup counter")
		},
	})
	err := sbPanicWG.createObjectWithPanicRecovery(ctx, ctx, map[string]any{}, objects.KindGoal, "GOAL-1", 0)
	require.ErrorContains(t, err, "storage operation panicked")
	errNoLayer := sbPanicWG.createObjectWithPanicRecovery(ctx, ctx, map[string]any{}, objects.KindGoal, "GOAL-1", -1)
	require.ErrorContains(t, errNoLayer, "storage operation panicked")

	sbOtherPanic := newG07BuilderWithStub(t, &g07StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			panic("unexpected boom")
		},
	})
	assert.Panics(t, func() {
		require.NoError(t, sbOtherPanic.createObjectWithPanicRecovery(ctx, ctx, map[string]any{}, objects.KindGoal, "GOAL-1", 0))
	})

	cleanup := sbPanicWG.trackValidationScope(ctx, state, objects.KindGoal, "GOAL-1", 0)
	cleanup()
	cleanup()
}

func TestG07_DataLoader_LayersDuplicateAndSequential(t *testing.T) {
	ctx, state := newG07LayerContext(t)

	sbDup := newG07BuilderWithStub(t, &g07StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return storage.ErrObjectExists
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string, _ map[string]any) error {
			if id == "GOAL-FAIL" {
				return errors.New("update err")
			}
			return nil
		},
	})

	ok, err := sbDup.handleDuplicateObjectCreation(ctx, map[string]any{}, objects.KindGoal, objects.KindGoal, "GOAL-1", 0, 0, state, storage.ErrObjectExists)
	assert.False(t, ok)
	assert.NoError(t, err)

	sbDup.force = true
	persisted, pErr := sbDup.persistObjectInScope(ctx, map[string]any{objects.FieldKeyID: "GOAL-OK", objects.FieldKeyKind: objects.KindGoal}, objects.KindGoal, "GOAL-OK", 0, 0, state)
	require.NoError(t, pErr)
	assert.True(t, persisted)

	for _, tc := range []struct {
		obj   map[string]any
		objID string
		layer int
	}{
		{obj: map[string]any{}, objID: "", layer: -1},
		{obj: map[string]any{objects.FieldKeyID: "GOAL-FAIL"}, objID: "GOAL-FAIL", layer: 0},
	} {
		_, dupErr := sbDup.handleDuplicateObjectCreation(ctx, tc.obj, objects.KindGoal, objects.KindGoal, tc.objID, 0, tc.layer, state, storage.ErrObjectExists)
		require.Error(t, dupErr)
	}

	cleaned := cleanObjectForUpdate(map[string]any{
		objects.FieldKeyID: "X", objects.FieldKeyKind: "goal",
		objects.FieldKeyCreatedAt: "t", objects.FieldKeyCreatedBy: "u",
		objects.FieldKeyUpdatedAt: "t", objects.FieldKeyUpdatedBy: "u",
		objects.FieldKeyTitle: "Keep",
	})
	assert.Equal(t, map[string]any{objects.FieldKeyTitle: "Keep"}, cleaned)
}

func TestG07_DataLoader_LayersPersistAndSequentialRun(t *testing.T) {
	t.Parallel()
	ctx := pkgctx.NewSystemContext()
	sb := newG07BuilderWithStub(t, &g07StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
			if objects.GetString(obj, objects.FieldKeyID) == "GOAL-ERR" {
				return errors.New("write error")
			}
			return nil
		},
		existsFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (bool, error) {
			return false, nil
		},
	})
	require.NoError(t, sb.setupInfrastructure())
	sb.dataFileObjects = []map[string]any{
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-MISS", "ws_ref": "WS-MISSING"},
		{objects.FieldKeyKind: "", objects.FieldKeyID: "UNK-INVALID"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-ERR", objects.FieldKeyTitle: "Err Goal", objects.FieldKeyObjective: "Obj"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-OK", objects.FieldKeyTitle: "OK Goal", objects.FieldKeyObjective: "Obj"},
	}

	created, skipped := sb.processObjectsSequentially(ctx, newLayerTestState())
	assert.Equal(t, 1, created)
	assert.Equal(t, 3, skipped)
}

func TestG07_DataLoader_PipelineStagesAndCacheChecker(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true, configTargetDir: true})
	_, err := stageScenarioIngest(&pipeline.Context{Outcome: map[string]any{}}, "bad-payload")
	require.ErrorContains(t, err, "expected *scenarioBuilderPayload")

	h.builder.dataFileObjects = nil
	require.ErrorContains(t, h.builder.BuildFromDataFile(pkgctx.NewSystemContext()), "no objects loaded from data file")

	fileAsDir := filepath.Join(h.root, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileAsDir, []byte("x"), paths.FilePerm644))
	h.builder.config.TargetDir = fileAsDir
	_, setupErr := stageScenarioSetupInfrastructure(&pipeline.Context{}, &scenarioBuilderPayload{sb: h.builder, ctx: pkgctx.NewSystemContext()})
	require.ErrorContains(t, setupErr, "failed to create target directory")

	h.builder.config.TargetDir = h.root
	h.builder.logger = nil
	h.builder.dataFileObjects = []map[string]any{
		{objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyID: "ACC-G07", objects.FieldKeyUsername: "g07", objects.FieldKeyTitle: "G07"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-G07", objects.FieldKeyTitle: "G07 Goal", objects.FieldKeyObjective: "Obj"},
	}
	require.NoError(t, h.builder.BuildFromDataFile(pkgctx.NewSystemContext()))

	gPath := filepath.Join(h.root, "g.yaml")
	require.NoError(t, fileutil.WriteFile(gPath, []byte("id: GOAL-G07-CACHED\n"), paths.FilePerm644))
	require.NoError(t, system.UpdateObjectIDCache("GOAL-G07-CACHED", objects.KindGoal, gPath))
	payload := &scenarioBuilderPayload{
		sb:                h.builder,
		ctx:               pkgctx.NewSystemContext(),
		referenceCache:    map[string]bool{"account:alice": true, "GOAL-G07-CACHED": true},
		referenceCacheMu:  &sync.Mutex{},
		idStream:          map[string]string{"WS-ALIAS": "GOAL-G07-CACHED"},
		idStreamMu:        &sync.Mutex{},
		activeValidations: &sync.WaitGroup{},
	}
	_, err = stageScenarioPrepareCache(&pipeline.Context{}, payload)
	require.NoError(t, err)
	defer storage.SetCacheChecker(nil)

	checker := storage.GetCacheChecker()
	require.NotNil(t, checker)
	_, ok1 := checker("WS-ALIAS")
	assert.True(t, ok1)
	_, ok2 := checker("account:alice")
	assert.True(t, ok2)
	_, ok3 := checker("GOAL-G07-CACHED")
	assert.True(t, ok3)
	_, ok4 := checker("NONEXISTENT-999")
	assert.False(t, ok4)
}

func TestG07_DataLoader_PipelineLayerPanicsAndEmptyLayers(t *testing.T) {
	t.Parallel()
	sb := newG07BuilderWithStub(t, &g07StorageStub{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
			switch objects.GetString(obj, objects.FieldKeyID) {
			case "GOAL-WG":
				panic("sync: negative WaitGroup counter")
			case "GOAL-PANIC":
				panic("layer boom")
			default:
				return nil
			}
		},
	})
	require.NoError(t, sb.setupInfrastructure())

	payload := &scenarioBuilderPayload{
		sb:                sb,
		ctx:               pkgctx.NewSystemContext(),
		referenceCache:    map[string]bool{},
		referenceCacheMu:  &sync.Mutex{},
		idStream:          map[string]string{},
		idStreamMu:        &sync.Mutex{},
		activeValidations: &sync.WaitGroup{},
		validationCounter: 1,
	}
	created, skipped := processScenarioLayer(payload, 0, 1, []map[string]any{
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-WG", objects.FieldKeyTitle: "WG", objects.FieldKeyObjective: "O"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-PANIC", objects.FieldKeyTitle: "P", objects.FieldKeyObjective: "O"},
		{objects.FieldKeyKind: "", objects.FieldKeyID: "UNK-1"},
	})
	assert.Equal(t, 0, created)
	assert.Equal(t, 3, skipped)

	sb.dataFileObjects = []map[string]any{
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-SEQ", objects.FieldKeyTitle: "Seq", objects.FieldKeyObjective: "O"},
	}
	sb.dataFileObjectLayers = [][]map[string]any{{}}
	_, err := stageScenarioCreateObjects(&pipeline.Context{}, payload)
	require.NoError(t, err)
	assert.Equal(t, 1, payload.created)

	_, err = stageScenarioFinalize(&pipeline.Context{}, payload)
	require.NoError(t, err)
}
