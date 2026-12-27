package utility

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/system"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	specbuilders "github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type failingMetricRecorder struct {
	err error
}

func (r failingMetricRecorder) IsEnabled() bool {
	return true
}

func (r failingMetricRecorder) Record(_ string, _ MetricBuilder) error {
	return r.err
}

type failingUtilityWriter struct {
	err error
}

func (w failingUtilityWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type utilityStorageQueryContext = storage.StorageContext

type mockUtilityStorageOverride struct {
	storage.ObjectStorageProvider
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	listFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *utilityStorageQueryContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

func (m *mockUtilityStorageOverride) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if m.createFn != nil {
		return m.createFn(ctx, secCtx, obj)
	}
	return m.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

func (m *mockUtilityStorageOverride) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if m.updateFn != nil {
		return m.updateFn(ctx, secCtx, id, updates)
	}
	return m.ObjectStorageProvider.Update(ctx, secCtx, id, updates)
}

func (m *mockUtilityStorageOverride) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if m.readFn != nil {
		return m.readFn(ctx, secCtx, id)
	}
	return m.ObjectStorageProvider.Read(ctx, secCtx, id)
}

func (m *mockUtilityStorageOverride) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *utilityStorageQueryContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(ctx, secCtx, storageCtx, filter)
	}
	return m.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func newBoundaryIsolatedProject(t *testing.T) testkit.IsolatedTempProject {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Cleanup(func() {
		cli.UnregisterStorageForProjectRoot(proj.Root)
		storage.ShutdownHashRegistriesForProjectTesting(proj.Root)
	})
	return proj
}

func newBoundaryIsolatedScenarioBuilder(t *testing.T, sp storage.ObjectStorageProvider) (*ScenarioBuilder, string) {
	t.Helper()
	proj := newBoundaryIsolatedProject(t)
	if sp == nil {
		sp = proj.FileStorage
	}
	coord := coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})
	sb := NewScenarioBuilder(proj.Root, sp, coord)
	sb.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	sb.config.TargetDir = proj.Root
	return sb, proj.Root
}

func TestUtilityBoundary_PipelineStagesAndCacheChecker(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	defer storage.SetCacheChecker(nil)

	// Pipeline run with nil logger hits fallback logger branch.
	sb.logger = nil
	err := sb.BuildFromDataFileViaPipeline(context.Background())
	require.Error(t, err)

	// Invalid payload type to stageScenarioIngest.
	pctx := &pipeline.Context{Ctx: context.Background(), Outcome: make(map[string]any)}
	_, err = stageScenarioIngest(pctx, "wrong-type")
	require.Error(t, err)

	// Cache checker resolution across idStream, referenceCache, and ObjectIDCache.
	sb.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	sb.dataFileObjects = []map[string]any{
		{objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyUsername: "alice"},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-CACHE-001"},
	}
	payload := &scenarioBuilderPayload{
		sb:                sb,
		ctx:               context.Background(),
		referenceCache:    map[string]bool{"account:alice": true, "GOAL-CACHE-002": true, "UNKNOWN-KEY": true},
		referenceCacheMu:  &sync.Mutex{},
		idStream:          map[string]string{"ALIAS-1": "GOAL-CACHE-001", "ALIAS-2": "UNKNOWN-ID"},
		idStreamMu:        &sync.Mutex{},
		activeValidations: &sync.WaitGroup{},
		validationCounter: 1,
	}
	goalPath := sb.reconstructFilePath("GOAL-CACHE-001", objects.KindGoal)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(goalPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(goalPath, []byte("id: GOAL-CACHE-001\n"), paths.FilePerm644))
	require.NoError(t, sb.updateObjectIDCacheSync("GOAL-CACHE-001", objects.KindGoal, goalPath))
	require.NoError(t, sb.updateObjectIDCacheSync("GOAL-CACHE-003", objects.KindGoal, goalPath))

	_, err = stageScenarioPrepareCache(pctx, payload)
	require.NoError(t, err)

	// Test stageScenarioCreateObjects with empty layer fallback to sequential processing.
	sb.dataFileObjectLayers = [][]map[string]any{{}}
	_, err = stageScenarioCreateObjects(pctx, payload)
	require.NoError(t, err)

	// Trigger SaveCache failure in stageScenarioFinalize by making .zqk/cache a file.
	cacheParent := filepath.Join(root, paths.ProjectDataDir)
	require.NoError(t, fileutil.RemoveAll(filepath.Join(cacheParent, paths.CacheDir)))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cacheParent, paths.CacheDir), []byte("block"), paths.FilePerm644))
	_, err = stageScenarioFinalize(pctx, payload)
	require.NoError(t, err)
}

func newBoundaryLayerPayload(sb *ScenarioBuilder) *scenarioBuilderPayload {
	return &scenarioBuilderPayload{
		sb:                sb,
		ctx:               context.Background(),
		referenceCache:    make(map[string]bool),
		referenceCacheMu:  &sync.Mutex{},
		idStream:          make(map[string]string),
		idStreamMu:        &sync.Mutex{},
		activeValidations: &sync.WaitGroup{},
	}
}

func runBoundaryLayerCreations(sb *ScenarioBuilder, objs ...map[string]any) (int, int) {
	payload := newBoundaryLayerPayload(sb)
	var wg sync.WaitGroup
	var muC, muS sync.Mutex
	created, skipped := 0, 0
	for i, obj := range objs {
		startLayerObjectCreation(payload, &wg, obj, i, 0, &muC, &muS, &created, &skipped)
	}
	wg.Wait()
	return created, skipped
}

func setupUtilityFailingOutFixture(t *testing.T) (testkit.IsolatedTempProject, logging.Logger, failingUtilityWriter) {
	t.Helper()
	return newBoundaryIsolatedProject(t), logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)), failingUtilityWriter{err: errors.New("write err")}
}

func TestUtilityBoundary_PipelineSetupInfrastructureErrorsAndPanicRecovery(t *testing.T) {
	skipSlowUnderShort(t)
	sb, _ := newBoundaryIsolatedScenarioBuilder(t, nil)
	pctx := &pipeline.Context{Ctx: context.Background(), Outcome: make(map[string]any)}

	// Block TargetDir with a regular file so MkdirAll fails.
	fileBlocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = fileBlocker
	payload := newBoundaryLayerPayload(sb)
	_, err := stageScenarioSetupInfrastructure(pctx, payload)
	require.Error(t, err)

	// Block _internal/object_specs with a file so setupInfrastructure fails inside stageScenarioSetupInfrastructure.
	dirRoot := t.TempDir()
	internalDir := filepath.Join(datacell.ProcessPrimaryDir(dirRoot), "_internal")
	require.NoError(t, fileutil.MkdirAll(internalDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(internalDir, "object_specs"), []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = dirRoot
	_, err = stageScenarioSetupInfrastructure(pctx, payload)
	require.Error(t, err)

	// startLayerObjectCreation panic handler (negative WaitGroup counter) and error handler.
	panicMock := &mockUtilityStorageOverride{
		ObjectStorageProvider: sb.storage,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			panic("sync: negative WaitGroup counter")
		},
	}
	sb.storage = panicMock
	_, skipped := runBoundaryLayerCreations(sb,
		map[string]any{
			objects.FieldKeyKind:  objects.KindGoal,
			objects.FieldKeyID:    "GOAL-PANIC-1",
			objects.FieldKeyTitle: "Panic Goal",
		},
		map[string]any{},
	)
	assert.Equal(t, 2, skipped)
}

func TestUtilityBoundary_LayersValidationPanicAndDuplicates(t *testing.T) {
	skipSlowUnderShort(t)
	sb, _ := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := storage.WithSkipWriteBehind(context.Background())

	// 1. Missing kind validation error in both layer and sequential mode.
	err := sb.prepareAndValidateLayerObject(ctx, map[string]any{}, "", "", 0, 0)
	require.Error(t, err)
	err = sb.prepareAndValidateLayerObject(ctx, map[string]any{}, "", "", 0, -1)
	require.Error(t, err)

	// 2. Panic recovery in createObjectWithPanicRecovery (WaitGroup counter panic).
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: sb.storage,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			panic("sync: negative WaitGroup counter")
		},
	}
	err = sb.createObjectWithPanicRecovery(ctx, ctx, map[string]any{}, objects.KindGoal, "GOAL-WG-1", 0)
	require.Error(t, err)
	err = sb.createObjectWithPanicRecovery(ctx, ctx, map[string]any{}, objects.KindGoal, "GOAL-WG-2", -1)
	require.Error(t, err)

	// 3. ensureCreatedObjectIDCache when file does not exist on disk.
	sb.ensureCreatedObjectIDCache(ctx, ctx, objects.KindGoal, "GOAL-MISSING-CACHE-1")

	// 4. trackValidationScope panic recovery when Done is invoked twice.
	state := &layerProcessingState{
		referenceCache:      make(map[string]bool),
		referenceCacheMu:    &sync.Mutex{},
		idStream:            make(map[string]string),
		idStreamMu:          &sync.Mutex{},
		activeValidations:   &sync.WaitGroup{},
		validationCounter:   new(int),
		validationCounterMu: &sync.Mutex{},
	}
	cleanup := sb.trackValidationScope(ctx, state, objects.KindGoal, "GOAL-TRACK-1", 0)
	cleanup()
	cleanup()
}

func TestUtilityBoundary_LayersDuplicateUpdateAndSequentialSkip(t *testing.T) {
	skipSlowUnderShort(t)
	sb, _ := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := storage.WithSkipWriteBehind(context.Background())
	baseStorage := sb.storage

	state := &layerProcessingState{
		referenceCache:      make(map[string]bool),
		referenceCacheMu:    &sync.Mutex{},
		idStream:            make(map[string]string),
		idStreamMu:          &sync.Mutex{},
		activeValidations:   &sync.WaitGroup{},
		validationCounter:   new(int),
		validationCounterMu: &sync.Mutex{},
	}

	// Duplicate with force=true and empty ID.
	sb.force = true
	ok, err := sb.handleDuplicateObjectCreation(ctx, map[string]any{}, objects.KindGoal, objects.KindGoal, "", 0, 0, state, storage.ErrObjectExists)
	assert.False(t, ok)
	require.Error(t, err)

	ok, err = sb.handleDuplicateObjectCreation(ctx, map[string]any{}, objects.KindGoal, objects.KindGoal, "", 0, -1, state, storage.ErrObjectExists)
	assert.False(t, ok)
	require.Error(t, err)

	// Duplicate with force=true and Update failure.
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: baseStorage,
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("forced update error")
		},
	}
	ok, err = sb.handleDuplicateObjectCreation(ctx, map[string]any{objects.FieldKeyID: "GOAL-DUP-ERR"}, objects.KindGoal, objects.KindGoal, "GOAL-DUP-ERR", 0, 0, state, storage.ErrObjectExists)
	assert.False(t, ok)
	require.Error(t, err)

	// Duplicate with force=true and Update success.
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: baseStorage,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return storage.ErrObjectExists
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return nil
		},
	}
	ok, err = sb.persistObjectInScope(ctx, map[string]any{objects.FieldKeyTitle: "Dup"}, objects.KindGoal, "GOAL-DUP-OK", 0, 0, state)
	assert.True(t, ok)
	require.NoError(t, err)

	// Sequential processing: missing ref skip, validation skip, create error skip.
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: baseStorage,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("create failed")
		},
	}
	sb.dataFileObjects = []map[string]any{
		{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyGoalRefs: []string{"GOAL-DOES-NOT-EXIST"}},
		{objects.FieldKeyKind: ""},
		{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-SEQ-FAIL", objects.FieldKeyTitle: "Seq Fail", objects.FieldKeyStatus: "proposed"},
	}
	created, skipped := sb.processObjectsSequentially(ctx, state)
	assert.Equal(t, 0, created)
	assert.Equal(t, 3, skipped)
}

func TestUtilityBoundary_InfrastructureAndGeneratorsErrors(t *testing.T) {
	skipSlowUnderShort(t)
	sb, _ := newBoundaryIsolatedScenarioBuilder(t, nil)

	// recordInfraMetric error path.
	recordInfraMetric(failingMetricRecorder{err: errors.New("metric err")}, "op", NewMetricBuilder("op"))

	// findBootstrapSourceDir failing both projectRoot and TargetDir walks.
	isolated := t.TempDir()
	sb.projectRoot = isolated
	sb.config.TargetDir = isolated
	_, err := sb.findBootstrapSourceDir(GetNoOpMetricRecorder())
	require.Error(t, err)

	// checkBootstrapFileCopy error paths when source or target parent is a regular file.
	fileBlocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	_, _, _, _, err = sb.checkBootstrapFileCopy(filepath.Join(fileBlocker, "child.yaml"), filepath.Join(t.TempDir(), "t.yaml"), "child.yaml")
	require.Error(t, err)

	srcFile := filepath.Join(t.TempDir(), "src.yaml")
	require.NoError(t, fileutil.WriteFile(srcFile, []byte("k: v\n"), paths.FilePerm644))
	_, _, _, _, err = sb.checkBootstrapFileCopy(srcFile, filepath.Join(fileBlocker, "child.yaml"), "child.yaml")
	require.Error(t, err)

	// notifyBootstrapFileCopied with isUpdate=true and failing reloadHandler.
	sb.notifyBootstrapFileCopied("cfg.yaml", srcFile, srcFile, time.Now(), true, func() error {
		return errors.New("reload err")
	})

	// copyConfigFile errors: source is a directory (io.Copy fails), target parent is file, target is dir.
	dirSrc := t.TempDir()
	require.Error(t, sb.copyConfigFile(dirSrc, filepath.Join(t.TempDir(), "out.yaml")))
	require.Error(t, sb.copyConfigFile(srcFile, filepath.Join(fileBlocker, "out.yaml")))
	require.Error(t, sb.copyConfigFile(srcFile, t.TempDir()))

	// copyScenarioBuilderProfile error when target profiles dir is blocked by a file.
	require.Error(t, sb.copyScenarioBuilderProfile(fileBlocker))
	profileTarget := t.TempDir()
	profilesParent := filepath.Join(profileTarget, "pkg", "cli", "profiles")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(profilesParent, ScenarioBuilderProfileName+".yaml"), paths.DirPerm755))
	require.Error(t, sb.copyScenarioBuilderProfile(profileTarget))

	// generateSpecs / generateLifecycles error paths when dir is blocked by a file.
	_, err = sb.generateSpecs(fileBlocker)
	require.Error(t, err)
	_, err = sb.generateLifecycles(fileBlocker)
	require.Error(t, err)
	sb.reportGeneratedSpecFiles(filepath.Join(t.TempDir(), "missing-specs"))

	// generateSpecsFromOntologies error branch with unknown ontology (>3 errors to hit threshold).
	gen := specbuilders.NewSpecGenerator(t.TempDir())
	require.NoError(t, gen.EnsureOutputDir())
	okCount, errCount := sb.generateSpecsFromOntologies(gen, []string{"bad_1", "bad_2", "bad_3", "bad_4"})
	assert.Equal(t, 0, okCount)
	assert.Equal(t, 4, errCount)
}

func TestUtilityBoundary_SetupInfraAndCopyFileErrors(t *testing.T) {
	skipSlowUnderShort(t)
	sb, _ := newBoundaryIsolatedScenarioBuilder(t, nil)
	fileBlocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))

	// setupInfrastructure: _internal/lifecycles is a file -> MkdirAll fails.
	root1 := t.TempDir()
	internal1 := filepath.Join(datacell.ProcessPrimaryDir(root1), "_internal")
	require.NoError(t, fileutil.MkdirAll(internal1, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(internal1, "lifecycles"), []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = root1
	require.Error(t, sb.setupInfrastructure())

	// setupInfrastructure: _internal/object_specs is a file -> MkdirAll fails.
	root2 := t.TempDir()
	internal2 := filepath.Join(datacell.ProcessPrimaryDir(root2), "_internal")
	require.NoError(t, fileutil.MkdirAll(internal2, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(internal2, "object_specs"), []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = root2
	require.Error(t, sb.setupInfrastructure())

	// setupInfrastructure: pkg/cli is a file -> copyScenarioBuilderProfile warns, watcher runs.
	root3 := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root3, "pkg"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root3, "pkg", "cli"), []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = root3
	require.NoError(t, sb.setupInfrastructure())

	// copyFile error paths: target dir blocked by file, target path is directory, source is directory.
	srcFile := filepath.Join(t.TempDir(), "src.txt")
	require.NoError(t, fileutil.WriteFile(srcFile, []byte("hello"), paths.FilePerm644))
	require.Error(t, sb.copyFile(srcFile, filepath.Join(fileBlocker, "out.txt")))
	require.Error(t, sb.copyFile(srcFile, t.TempDir()))
	require.Error(t, sb.copyFile(t.TempDir(), filepath.Join(t.TempDir(), "out.txt")))

	// copyDirectory skipping hidden subdirectory.
	srcDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(srcDir, ".hidden_sub"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcDir, ".hidden_sub", "ignored.txt"), []byte("no"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcDir, "kept.txt"), []byte("yes"), paths.FilePerm644))
	dstDir := filepath.Join(t.TempDir(), "dst")
	require.NoError(t, sb.copyDirectory(srcDir, dstDir))
	assert.True(t, fileutil.Exists(filepath.Join(dstDir, "kept.txt")))
	assert.False(t, fileutil.Exists(filepath.Join(dstDir, ".hidden_sub")))
}

func TestUtilityBoundary_BuildAndCopyHelpersErrors(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := context.Background()

	// BuildFromObjects failure when TargetDir is a regular file.
	fileBlocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	sb.copyConfig = &ScenarioCopyConfig{TargetDir: fileBlocker, ObjectIDs: []string{"GOAL-1"}}
	require.Error(t, sb.BuildFromObjects(ctx))
	sb.copyConfig = nil

	// Build failure when TargetDir is a regular file, and when unknown kind is requested.
	sb.config.Kinds = []string{"unknown_kind_boundary_xyz"}
	sb.config.TargetDir = fileBlocker
	require.Error(t, sb.Build(ctx))

	sb.config.TargetDir = filepath.Join(t.TempDir(), "scenario_out")
	sb.scenarioID = "SCN-EXISTING"
	require.Error(t, sb.Build(ctx))

	// Build with valid kind, DefaultCount=10, LinkProbability > 0, and Create error on odd calls.
	calls := 0
	base := sb.storage
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		createFn: func(c context.Context, sc *pkgctx.SecurityContext, obj map[string]any) error {
			calls++
			if calls == 1 {
				return errors.New("injected create failure")
			}
			return base.Create(c, sc, obj)
		},
	}
	sb.config.Kinds = []string{objects.KindGoal}
	sb.config.Counts = map[string]int{}
	sb.config.DefaultCount = 10
	sb.config.LinkProbability = 0.5
	require.NoError(t, sb.Build(ctx))
	assert.Equal(t, 9, sb.generated[objects.KindGoal])

	// Copy helpers: empty ObjectIDs, injectable source storage factory error, generateScenarioID fallbacks.
	require.Error(t, validateCopyConfig(&ScenarioCopyConfig{}))
	origFactory := defaultSourceStorageFactoryProvider
	defaultSourceStorageFactoryProvider = func(_ context.Context, _ string) (*storage.StorageFactory, error) {
		return nil, errors.New("injected factory failure")
	}
	t.Cleanup(func() { defaultSourceStorageFactoryProvider = origFactory })
	require.Error(t, sb.CaptureSnapshotHashes(ctx, &ScenarioCopyConfig{SourceProjectRoot: root, ObjectIDs: []string{"GOAL-1"}}))
	require.Error(t, sb.CopyObjectsFromProject(ctx, &ScenarioCopyConfig{SourceProjectRoot: root, ObjectIDs: []string{"GOAL-1"}}))

	idVal, err := loadUtilityIDValidator()
	require.NoError(t, err)
	assert.Equal(t, "CUSTOM-NOHYPHEN", sb.generateScenarioID("NOHYPHEN", objects.KindGoal, &ScenarioCopyConfig{IDPrefixOverride: "CUSTOM-"}, idVal))
	assert.Equal(t, "TEST-NOHYPHEN", sb.generateScenarioID("NOHYPHEN", "unknown_kind_xyz", &ScenarioCopyConfig{}, idVal))

	// updateScenarioObject failure path.
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("update err")
		},
	}
	sb.scenarioID = "SCN-999"
	updateScenarioObject(ctx, sb, &ScenarioCopyConfig{ObjectIDs: []string{"GOAL-1"}})
	require.NoError(t, sb.updateReferences(ctx, map[string]string{"GOAL-1": "TEST-1"}, &ScenarioCopyConfig{}))
}

func TestUtilityBoundary_FixRegistrationAndFixHashesAndValidateYAML(t *testing.T) {
	skipSlowUnderShort(t)
	proj := newBoundaryIsolatedProject(t)

	// 1. fix-registration Args validation & context errors.
	regCmd := NewFixRegistrationCmd()
	require.Error(t, regCmd.Args(regCmd, []string{}))
	require.NoError(t, regCmd.Flags().Set("all", "true"))
	require.NoError(t, regCmd.Args(regCmd, []string{}))
	cli.SetContext(regCmd, &cli.Context{})
	require.Error(t, runFixRegistration(regCmd, []string{}, "", true, false, false, false))

	// 2. fix-registration: missing kind dir, invalid YAML, non-yaml & dotfile skipped, corrupt id_prefixes, NOHYPHEN issue.
	idVal, err := loadUtilityIDValidator()
	require.NoError(t, err)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	assert.Empty(t, findKindRegistrationIssues(proj.Root, objects.KindDecision, idVal, logger))

	goalDir := datacell.CellCASPrimaryDir(proj.Root, objects.GetDirectoryFromKind(objects.KindGoal))
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "BAD-001.yaml"), []byte("kind: [bad\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "notes.txt"), []byte("text"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, ".hidden.yaml"), []byte("id: x\n"), paths.FilePerm644))
	assert.Empty(t, collectRegistrationIssuesInDir(goalDir, proj.Root, idVal, logger))

	idCfgPath := filepath.Join(proj.Root, paths.ProcessInternalConfigsDir, paths.IdPrefixesConfigFile)
	require.NoError(t, fileutil.WriteFile(idCfgPath, []byte("kind_to_prefixes: [broken\n"), paths.FilePerm600))
	_, err = applyRegistrationFix(regCmd, proj.Root, []registrationIssue{{ObjectID: "NOHYPHEN", Kind: objects.KindGoal}}, false, false, logger)
	require.Error(t, err)

	assert.False(t, ensurePrefixForKind(nil, objects.KindGoal, "G-"))
	cfg := &validation.IDPrefixesConfig{}
	assert.True(t, ensurePrefixForKind(cfg, objects.KindGoal, "G-"))
	assert.False(t, ensurePrefixForKind(cfg, objects.KindGoal, "G-"))

	// 3. fix-hashes: relative vs absolute Rel error, corrupt hash registry, dotfile skip, AppleDouble skip, showProgress > 100.
	var outBuf bytes.Buffer
	fixCmd := NewFixHashesCmd()
	initTestCmdContext(t, fixCmd, proj.Root, proj.FileStorage)
	fixCmd.SetContext(pkgctx.WithCommandOutputWriter(fixCmd.Context(), &outBuf))
	res := &FixHashesResult{}
	processFileForHashFix(fixCmd, context.Background(), "relative.yaml", proj.Root, &FixHashesFlags{}, logger, res)
	assert.Equal(t, 1, res.ErrorCount)

	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, ".goal.hashes"), []byte("hashes: [corrupt\n"), paths.FilePerm644))
	goalFile := filepath.Join(goalDir, "GOAL-BAD-REG.yaml")
	require.NoError(t, fileutil.WriteFile(goalFile, []byte("id: GOAL-BAD-REG\nkind: goal\n"), paths.FilePerm644))
	ok := fixHashForFile(context.Background(), goalFile, []byte("id: GOAL-BAD-REG\nkind: goal\n"), objects.KindGoal, "GOAL-BAD-REG", "GOAL-BAD-REG.yaml", proj.Root, &FixHashesFlags{}, logger, res)
	assert.False(t, ok)

	appleDoublePath := filepath.Join(goalDir, "._appledouble.yaml")
	require.NoError(t, fileutil.WriteFile(appleDoublePath, []byte("id: appledouble\n"), paths.FilePerm644))
	collected, errs := collectFilesFromArgs([]string{goalDir}, true, false)
	assert.Empty(t, errs)
	assert.NotContains(t, collected, appleDoublePath)
	showProgress(fixCmd, false, 0, 101)
	showProgress(fixCmd, false, 100, 101)
	outputSummary(fixCmd, &FixHashesResult{FixedCount: 1, Errors: []string{"err1"}, DryRun: true, TotalFiles: 1})

	// 4. validate-yaml: missing context for --register-hashes, getRelativePath fallback, AppleDouble skip.
	valCmd := NewValidateYAMLCmd()
	cli.SetContext(valCmd, &cli.Context{})
	require.Error(t, runValidateYAML(valCmd, []string{goalFile}, false, false, true))
	assert.Equal(t, "relative.yaml", getRelativePath(proj.Root, "relative.yaml"))
	yamlFiles, yamlErrs := collectYAMLFiles([]string{goalDir}, true, false)
	assert.NotEmpty(t, yamlFiles)
	assert.Empty(t, yamlErrs)
}

func TestUtilityBoundary_WatcherLifecycleAndDependencyLoaders(t *testing.T) {
	skipSlowUnderShort(t)
	// 1. ConfigFileWatcher: zero pollInterval fallback, ReloadFn error, canceled context lock timeout.
	coord := coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	w := NewConfigFileWatcher(t.TempDir(), coord, logger)
	w.mu.Lock()
	w.pollInterval = 0
	w.mu.Unlock()
	assert.Equal(t, DefaultConfigPollInterval, w.getPollInterval())

	w.RegisterFile("cfg.yaml", "cfg_changed", func() error {
		return errors.New("reload failed")
	})
	w.handleWatchedFileChanged(context.Background(), logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), "cfg.yaml", fileState{
		Path:      filepath.Join(w.internalDir, "cfg.yaml"),
		ReloadFn:  func() error { return errors.New("reload failed") },
		EventType: "cfg_changed",
	}, time.Now(), 42)

	// 2. Data loader dependency & references & prepare helpers.
	refs := extractReferenceIDsFromFields(map[string]any{
		"a_ref":  "GOAL-1",
		"b_refs": []any{"REQ-1"},
		"c_refs": []string{"BLI-1"},
	})
	assert.Len(t, refs, 3)

	objMap := map[string]map[string]any{
		"account:alice": {objects.FieldKeyID: "ACC-ALICE"},
		"ACC-ALICE":     {objects.FieldKeyID: "ACC-ALICE"},
		"bob":           {objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyID: "ACC-BOB"},
	}
	assert.Equal(t, "ACC-ALICE", resolveAccountDependencyID("account:alice", objMap))
	assert.Equal(t, "ACC-BOB", resolveAccountDependencyID("account:bob", objMap))
	assert.Equal(t, "", resolveAccountDependencyID("not-account", objMap))

	assert.False(t, processSingleReferenceField(map[string]any{}, "goal_ref", "", map[string]string{}))

	// 3. ScenarioBuilderEventSubscriber float64 count, empty messages, and profile variants.
	for _, prof := range []string{
		ScenarioBuilderProfileName,
		string(pkgctx.ProfileMCP),
		string(pkgctx.ProfileSystem),
		string(pkgctx.ProfileAIAgent),
		string(pkgctx.ProfileDebug),
		string(pkgctx.ProfileHuman),
		"custom",
	} {
		sub := NewScenarioBuilderEventSubscriber(prof)
		for _, status := range []string{scenarioBuilderStatusProgress, scenarioBuilderStatusError, scenarioBuilderStatusWarning, scenarioBuilderStatusComplete} {
			require.NoError(t, sub.HandleEvent(&coordination.OperationalEvent{
				OperationType: ScenarioBuilderProfileName,
				Status:        status,
				Metadata:      map[string]any{"count": float64(3)},
			}))
		}
	}

	// 4. Lifecycle creator error cases and duplicate skipping.
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	lcDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	require.NoError(t, fileutil.MkdirAll(lcDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(lcDir, "ignored_lifecycle.yaml.bak"), []byte("bad"), paths.FilePerm644))
	for i := 1; i <= 4; i++ {
		require.NoError(t, fileutil.WriteFile(filepath.Join(lcDir, fmt.Sprintf("broken%d_lifecycle.yaml", i)), []byte("statuses: [broken\n"), paths.FilePerm644))
	}
	require.NoError(t, sb.createLifecycleObjects(context.Background()))
}

func TestUtilityBoundary_CacheCheckerAndCacheHandler(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	defer storage.SetCacheChecker(nil)
	defer storage.SetCacheOperationHandler(nil)

	goalPath := sb.reconstructFilePath("GOAL-CACHE-003", objects.KindGoal)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(goalPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(goalPath, []byte("id: GOAL-CACHE-003\n"), paths.FilePerm644))
	require.NoError(t, sb.updateObjectIDCacheSync("GOAL-CACHE-003", objects.KindGoal, goalPath))

	pctx := &pipeline.Context{Ctx: context.Background(), Outcome: make(map[string]any)}
	payload := &scenarioBuilderPayload{
		sb:                sb,
		ctx:               context.Background(),
		referenceCache:    map[string]bool{"GOAL-CACHE-002": true, "UNKNOWN-KEY": true},
		referenceCacheMu:  &sync.Mutex{},
		idStream:          map[string]string{"ALIAS-GOAL": "GOAL-999", "ALIAS-BAD": "UNKNOWN-999", "ALIAS-CACHE": "GOAL-CACHE-003"},
		idStreamMu:        &sync.Mutex{},
		activeValidations: &sync.WaitGroup{},
	}
	_, err := stageScenarioPrepareCache(pctx, payload)
	require.NoError(t, err)

	checker := storage.GetCacheChecker()
	require.NotNil(t, checker)
	p, ok := checker("ALIAS-CACHE")
	assert.True(t, ok)
	assert.Equal(t, filepath.Base(goalPath), filepath.Base(p))
	p, ok = checker("ALIAS-GOAL")
	assert.True(t, ok)
	assert.NotEmpty(t, p)
	p, ok = checker("ALIAS-BAD")
	assert.True(t, ok)
	assert.Empty(t, p)
	p, ok = checker("GOAL-CACHE-002")
	assert.True(t, ok)
	assert.NotEmpty(t, p)
	p, ok = checker("UNKNOWN-KEY")
	assert.True(t, ok)
	assert.Empty(t, p)
	p, ok = checker("GOAL-CACHE-003")
	assert.True(t, ok)
	assert.Equal(t, filepath.Base(goalPath), filepath.Base(p))
	_, ok = checker("NOT-IN-ANY-CACHE")
	assert.False(t, ok)

	// resolveScenarioBuilderProfile fallback to OperationContext logging profile.
	cmd := &cobra.Command{Use: "sb-prof"}
	initTestCmdContext(t, cmd, root, sb.storage)
	cli.GetContext(cmd).Profile = ""
	cmd.SetContext(pkgctx.WithLoggingContext(context.Background(), pkgctx.NewLoggingContext(pkgctx.ProfileMCP)))
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	assert.Equal(t, string(pkgctx.ProfileMCP), resolveScenarioBuilderProfile(proc))

	// registerScenarioCacheHandler operations & SaveCache error branch.
	objCache := system.GetGlobalObjectIDCache()
	registerScenarioCacheHandler(sb, root, objCache)
	handler := storage.GetCacheOperationHandler()
	require.NotNil(t, handler)
	require.NoError(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidate, OldID: "GOAL-CACHE-003"}))
	require.NoError(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidateAndUpdate, OldID: "GOAL-1", NewID: "GOAL-2", Kind: objects.KindGoal, FilePath: goalPath}))
	require.Error(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidateAndUpdate, OldID: "GOAL-1", NewID: "", Kind: objects.KindGoal, FilePath: goalPath}))
	require.NoError(t, handler(&pkgctx.CacheContext{Operation: "noop"}))
	require.NoError(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationUpdate, FilePath: ""}))

	cacheDir := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir)
	require.NoError(t, fileutil.RemoveAll(cacheDir))
	require.NoError(t, fileutil.WriteFile(cacheDir, []byte("block"), paths.FilePerm644))
	require.NoError(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationUpdate, NewID: "GOAL-2", Kind: objects.KindGoal, FilePath: goalPath}))
}

func TestUtilityBoundary_DataLoaderPathsFlagsAndScenarios(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := context.Background()

	// 1. handleLoadDataFile relative to projectRoot and relative to CWD.
	relData := filepath.Join(root, "rel_data.yaml")
	require.NoError(t, fileutil.WriteFile(relData, []byte("- kind: goal\n  id: GOAL-REL-1\n  title: Rel Goal\n"), paths.FilePerm644))
	require.NoError(t, handleLoadDataFile(nil, sb, &ScenarioBuilderFlags{DataFile: "rel_data.yaml"}))
	assert.Len(t, sb.dataFileObjects, 1)

	cwdDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(cwdDir, "cwd_data.yaml"), []byte("- kind: goal\n  id: GOAL-CWD-1\n  title: CWD Goal\n"), paths.FilePerm644))
	t.Chdir(cwdDir)
	sb.projectRoot = t.TempDir()
	require.NoError(t, handleLoadDataFile(nil, sb, &ScenarioBuilderFlags{DataFile: "cwd_data.yaml"}))
	assert.Len(t, sb.dataFileObjects, 1)
	sb.projectRoot = root

	// 2. resolveTargetDirectory, handleDryRun fallback, applyScenarioSourceFromFlags.
	t.Setenv("ZQK_PROJECT_ROOT", "")
	assert.NotEmpty(t, resolveTargetDirectory("rel/sub"))
	sb.config.Kinds = nil
	require.NoError(t, handleDryRun(sb, []string{objects.KindGoal}))
	require.Error(t, applyScenarioSourceFromFlags(nil, sb, &ScenarioBuilderFlags{ScenarioID: "SCN-MISSING"}, root))
	require.Error(t, applyScenarioSourceFromFlags(nil, sb, &ScenarioBuilderFlags{DataFile: "missing.yaml"}, root))

	// 3. createNewScenario conflict branches, updateExistingScenario failure, findScenarioByName.
	base := sb.storage
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("object already exists")
		},
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *utilityStorageQueryContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "SCN-001", objects.FieldKeyTitle: "Test Scenario: alpha"}}}, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("update err")
		},
	}
	require.Error(t, sb.createNewScenario(ctx, "alpha", ""))
	foundID, err := sb.findScenarioByName(ctx, "alpha")
	require.NoError(t, err)
	assert.Equal(t, "SCN-001", foundID)

	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("object already exists")
		},
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *utilityStorageQueryContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list failed")
		},
	}
	require.Error(t, sb.createNewScenario(ctx, "alpha", ""))
	_, err = sb.findScenarioByName(ctx, "alpha")
	require.Error(t, err)
}

func TestUtilityBoundary_FixHandlersOutputErrorsAndValidateYAML(t *testing.T) {
	skipSlowUnderShort(t)
	proj, logger, fw := setupUtilityFailingOutFixture(t)

	// 1. Failing writer on showProgress, outputSummary, notifyScanning, outputValidationSummary.
	errCmd := &cobra.Command{Use: "err-out"}
	errCmd.SetOut(fw)
	errCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), fw))
	showProgress(errCmd, false, 0, 101)
	showProgress(errCmd, false, 100, 101)
	outputSummary(errCmd, &FixHashesResult{FixedCount: 1, DryRun: true, Errors: []string{"e1"}, TotalFiles: 1})
	outputSummary(errCmd, &FixHashesResult{FixedCount: 1, DryRun: false, Quiet: false, TotalFiles: 1})

	var okBuf bytes.Buffer
	okCmd := &cobra.Command{Use: "ok-out"}
	okCmd.SetOut(&okBuf)
	okCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &okBuf))
	outputSummary(okCmd, &FixHashesResult{FixedCount: 1, DryRun: false, Quiet: false, TotalFiles: 1})
	assert.Contains(t, okBuf.String(), "All hashes fixed successfully")
	notifyScanning(errCmd, false)

	// 2. fixHashForFile Save() error on read-only kindDir, runFixHashes nil ctx, collectFilesByKind / collectInternalFiles.
	goalDir := datacell.CellCASPrimaryDir(proj.Root, objects.GetDirectoryFromKind(objects.KindGoal))
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))
	goalFile := filepath.Join(goalDir, "GOAL-SAVE-ERR.yaml")
	require.NoError(t, fileutil.WriteFile(goalFile, []byte("id: GOAL-SAVE-ERR\nkind: goal\n"), paths.FilePerm644))
	processFileForHashFix(errCmd, context.Background(), goalFile, proj.Root, &FixHashesFlags{DryRun: true}, logger, &FixHashesResult{})

	roDir := filepath.Join(t.TempDir(), "ro_goals")
	require.NoError(t, fileutil.MkdirAll(roDir, paths.DirPerm755))
	roGoal := filepath.Join(roDir, "GOAL-RO-1.yaml")
	require.NoError(t, fileutil.WriteFile(roGoal, []byte("id: GOAL-RO-1\nkind: goal\n"), paths.FilePerm644))
	require.NoError(t, fileutil.Chmod(roDir, 0o555))
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(roDir, paths.DirPerm755); chErr != nil {
			t.Logf("restore roDir perms: %v", chErr)
		}
	})
	res := &FixHashesResult{}
	assert.False(t, fixHashForFile(context.Background(), roGoal, []byte("id: GOAL-RO-1\nkind: goal\n"), objects.KindGoal, "GOAL-RO-1", "GOAL-RO-1.yaml", proj.Root, &FixHashesFlags{}, logger, res))

	_, kindErrs := collectFilesByKind(proj.Root, "unknown_kind_xyz", logger, false)
	assert.NotEmpty(t, kindErrs)
	_, intErrs := collectInternalFiles(t.TempDir(), logger, false)
	assert.Empty(t, intErrs)

	nilCtxFixCmd := NewFixHashesCmd()
	initTestCmdContext(t, nilCtxFixCmd, proj.Root, proj.FileStorage)
	nilCtxFixCmd.SetArgs([]string{goalFile})
	require.NoError(t, nilCtxFixCmd.Execute())

	// 3. validate-yaml outputValidationSummary, mismatch error, and zqk script invocation.
	outputValidationSummary(errCmd, &ValidateYAMLResult{ValidCount: 1, RegisterHashes: true, FixedCount: 1, Errors: []string{"e1"}})
	outputValidationSummary(okCmd, &ValidateYAMLResult{ValidCount: 1, RegisterHashes: true, FixedCount: 1, Quiet: false})
	assert.Contains(t, okBuf.String(), "1 hashes registered")

	nonObjYAML := filepath.Join(proj.Root, "plain.yaml")
	require.NoError(t, fileutil.WriteFile(nonObjYAML, []byte("foo: bar\n"), paths.FilePerm644))
	valCmd := NewValidateYAMLCmd()
	initTestCmdContext(t, valCmd, proj.Root, proj.FileStorage)
	valRes := processYAMLFiles(valCmd, []string{nonObjYAML}, cli.GetContext(valCmd), logger, &ValidateYAMLFlags{RegisterHashes: true})
	assert.Equal(t, 1, valRes.FixedCount)

	// Hash mismatch on goalFile triggers error path in processSingleYAMLFile + registerHashViaSystemCheck.
	reg := storage.NewHashRegistry(pkgctx.NewSystemContext(), objects.KindGoal, goalDir)
	reg.SetHash("GOAL-SAVE-ERR.yaml", "0000000000000000000000000000000000000000000000000000000000000000")
	require.NoError(t, reg.Save())
	mismatchRes := processYAMLFiles(valCmd, []string{goalFile}, cli.GetContext(valCmd), logger, &ValidateYAMLFlags{RegisterHashes: true})
	assert.Equal(t, 0, mismatchRes.FixedCount)

	// Exercise registerHashViaSystemCheckCommand success & failure using POSIX-safe script.
	zqkBin := filepath.Join(proj.Root, "zqk")
	require.NoError(t, fileutil.WriteFile(zqkBin, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755))
	assert.Equal(t, zqkBin, findZQKPath(proj.Root))
	require.NoError(t, registerHashViaSystemCheckCommand(cli.GetContext(valCmd), logger, goalFile, "GOAL-SAVE-ERR", false))
	require.NoError(t, fileutil.WriteFile(zqkBin, []byte("#!/bin/sh\nexit 1\n"), paths.FilePerm755))
	require.Error(t, registerHashViaSystemCheckCommand(cli.GetContext(valCmd), logger, goalFile, "GOAL-SAVE-ERR", false))
}

func TestUtilityBoundary_RegistrationFixErrorsAndApply(t *testing.T) {
	skipSlowUnderShort(t)
	proj, logger, fw := setupUtilityFailingOutFixture(t)

	regCmd := NewFixRegistrationCmd()
	initTestCmdContext(t, regCmd, proj.Root, proj.FileStorage)
	regCmd.SetArgs([]string{"--all"})
	require.NoError(t, regCmd.Execute())

	// Seed a goal with non-matching prefix CUSTOM-001.yaml and test fix/dryRun output error branches.
	goalDir := datacell.CellCASPrimaryDir(proj.Root, objects.GetDirectoryFromKind(objects.KindGoal))
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "CUSTOM-001.yaml"), []byte("id: CUSTOM-001\nkind: goal\n"), paths.FilePerm644))
	regCmd.SetOut(fw)
	regCmd.SetContext(pkgctx.WithCommandOutputWriter(regCmd.Context(), fw))
	require.Error(t, runFixRegistration(regCmd, []string{}, "", true, true, true, false))
	require.Error(t, runFixRegistration(regCmd, []string{}, "", true, true, false, false))

	// applyRegistrationFix with NOHYPHEN (skipped prefix) & read-only config dir write failure.
	cfgDir := filepath.Join(proj.Root, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.Chmod(cfgDir, 0o555))
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(cfgDir, paths.DirPerm755); chErr != nil {
			t.Logf("restore cfgDir perms: %v", chErr)
		}
	})
	_, err := applyRegistrationFix(regCmd, proj.Root, []registrationIssue{
		{ObjectID: "NOHYPHEN", Kind: objects.KindGoal},
		{ObjectID: "NEWPFX-001", Kind: objects.KindGoal},
	}, false, false, logger)
	require.Error(t, err)
}

func TestUtilityBoundary_CopyPoliciesLifecycleAndVersion(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := context.Background()

	// 1. Copy policies, verifyObjectHash mismatch, copySingleObject branches, and updateReferences error.
	require.NoError(t, sb.storage.Create(ctx, sb.secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyID:          "GOAL-SRC-1",
		objects.FieldKeyTitle:       "Source Goal",
		objects.FieldKeyDescription: "Valid description for source goal copy.",
		objects.FieldKeyStatus:      "proposed",
	}))
	cfg := &ScenarioCopyConfig{
		SourceProjectRoot: root,
		ObjectIDs:         []string{"NOHYPHEN", "GOAL-MISSING-999"},
		ChangePolicy:      "reject",
	}
	require.NoError(t, sb.CaptureSnapshotHashes(ctx, cfg))

	objMap := map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "Goal"}
	filtered, _, err := processObjectForCopy(ctx, sb, objMap, "GOAL-1", objects.KindGoal, nil, &ScenarioCopyConfig{}, validation.GetIDValidator())
	require.NoError(t, err)
	assert.Equal(t, "test:scenario", filtered[objects.FieldKeyNamespaceID])

	_, keep := verifyObjectHash(ctx, sb, sb.storage, "GOAL-SRC-1", objects.KindGoal, &ScenarioCopyConfig{
		SnapshotHashes: map[string]string{"GOAL-SRC-1": "stale"}, ChangePolicy: "reject",
	}, objMap)
	assert.False(t, keep)
	srcHash, err := sb.getObjectHash(ctx, sb.storage, "GOAL-SRC-1", objects.KindGoal, root)
	require.NoError(t, err)
	_, keep = handleHashChange(ctx, sb, sb.storage, "GOAL-SRC-1", objects.KindGoal, srcHash, "other", &ScenarioCopyConfig{ChangePolicy: "reconstruct"}, objMap)
	assert.True(t, keep)
	_, keep = handleHashChange(ctx, sb, sb.storage, "GOAL-1", objects.KindGoal, "h1", "h2", &ScenarioCopyConfig{ChangePolicy: "include"}, objMap)
	assert.True(t, keep)

	copyCtx := &CopyContext{SourceStorage: sb.storage, IDValidator: validation.GetIDValidator(), CopiedObjects: make(map[string]string)}
	require.NoError(t, copySingleObject(ctx, sb, copyCtx, "UNKNOWN-1", &ScenarioCopyConfig{}))
	require.NoError(t, copySingleObject(ctx, sb, copyCtx, "GOAL-SRC-1", &ScenarioCopyConfig{
		SnapshotHashes: map[string]string{"GOAL-SRC-1": "stale"}, ChangePolicy: "reject",
	}))
	require.NoError(t, copySingleObject(ctx, sb, copyCtx, "GOAL-SRC-1", &ScenarioCopyConfig{IDPrefixOverride: "GOAL-"}))
	assert.Equal(t, 1, sb.generated[objects.KindGoal])
	require.Error(t, sb.CopyObjectsFromProject(ctx, &ScenarioCopyConfig{}))

	// 2. Lifecycle creator: valid create + second pass duplicate skip + mock create already exists.
	lcDir := filepath.Join(root, paths.ProcessInternalLifecyclesDir)
	require.NoError(t, fileutil.MkdirAll(lcDir, paths.DirPerm755))
	lcFile := filepath.Join(lcDir, "goal_lifecycle.yaml")
	require.NoError(t, fileutil.WriteFile(lcFile, []byte("object_type: goal\nstatuses:\n  - value: proposed\n    display: Proposed\n    origin: true\n"), paths.FilePerm644))
	require.NoError(t, sb.createLifecycleObjects(ctx))
	require.NoError(t, sb.createLifecycleObjects(ctx))

	base := sb.storage
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: "TEST-1", "goal_ref": "GOAL-SRC-1"}, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("ref update err")
		},
	}
	require.NoError(t, sb.updateReferences(ctx, map[string]string{"GOAL-SRC-1": "TEST-1"}, &ScenarioCopyConfig{}))

	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return nil, storage.ErrObjectNotFound
		},
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("already exists")
		},
	}
	require.Error(t, sb.createLifecycleObjectFromFile(ctx, lcFile, objects.KindGoal, "002"))
}

func TestUtilityBoundary_VersionAndMigrateFlags(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)

	origVer := versionInfo
	t.Cleanup(func() { versionInfo = origVer })
	versionInfo = nil
	var nilBuf bytes.Buffer
	nilVerCmd := NewVersionCmd()
	verRoot := &cobra.Command{Use: "zqk", Version: "0.9.0"}
	verRoot.AddCommand(nilVerCmd)
	nilVerCmd.SetOut(&nilBuf)
	nilVerCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &nilBuf))
	RunVersion(nilVerCmd, nil)
	assert.Contains(t, nilBuf.String(), "0.9.0")

	SetVersionInfo("1.2.3", "2026-12-25", "abc1234")
	var verBuf bytes.Buffer
	verCmd := NewVersionCmd()
	verRoot.AddCommand(verCmd)
	verCmd.SetOut(&verBuf)
	verCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &verBuf))
	RunVersion(verCmd, nil)
	assert.Contains(t, verBuf.String(), "1.2.3")
	verCmd.Flags().String("format", "json", "")
	initTestCmdContext(t, verCmd, root, sb.storage)
	cli.GetContext(verCmd).Format = cli.FormatJSON
	RunVersion(verCmd, nil)

	badMigrate := &cobra.Command{Use: "migrate"}
	badMigrate.Flags().Int("source", 0, "")
	require.Error(t, runMigrate(badMigrate, nil))
}

func TestUtilityBoundary_PipelinePanicsSubscribersAndHandlers(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	proj := newBoundaryIsolatedProject(t)

	// 1. startLayerObjectCreation non-WaitGroup panic & non-panic create error.
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: sb.storage,
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
			if obj[objects.FieldKeyID] == "GOAL-P1" {
				panic("boom panic")
			}
			return errors.New("create failed")
		},
	}
	_, skipped := runBoundaryLayerCreations(sb,
		map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-P1", objects.FieldKeyTitle: "P1"},
		map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-E1", objects.FieldKeyTitle: "E1"},
	)
	assert.Equal(t, 2, skipped)

	// 2. ScenarioBuilderEventSubscriber empty message fallbacks + event.Error non-empty.
	sub := NewScenarioBuilderEventSubscriber(ScenarioBuilderProfileName)
	for _, st := range []string{scenarioBuilderStatusProgress, scenarioBuilderStatusError, scenarioBuilderStatusWarning} {
		require.NoError(t, sub.HandleEvent(&coordination.OperationalEvent{
			OperationType: ScenarioBuilderProfileName, Status: st, Error: "err detail",
		}))
	}

	// 3. setupInfrastructure with proj.Root bootstrap configs, handleCopyObjects DryRun & missing source, BuildFromObjects setupInfrastructure error.
	sb.projectRoot = proj.Root
	require.NoError(t, sb.setupInfrastructure())
	badInfraDir := t.TempDir()
	badInternal := filepath.Join(datacell.ProcessPrimaryDir(badInfraDir), "_internal")
	require.NoError(t, fileutil.MkdirAll(badInternal, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badInternal, "object_specs"), []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = badInfraDir
	sb.copyConfig = &ScenarioCopyConfig{TargetDir: badInfraDir, ObjectIDs: []string{"GOAL-1"}}
	require.Error(t, sb.BuildFromObjects(context.Background()))
	sb.config.TargetDir = root
	sb.copyConfig = nil

	require.NoError(t, handleCopyObjects(nil, sb, &ScenarioBuilderFlags{
		SourceProject: root, TargetDir: root, ObjectIDs: []string{"GOAL-1"}, DryRun: true,
	}))
	noProjDir := t.TempDir()
	t.Chdir(noProjDir)
	t.Setenv("ZQK_PROJECT_ROOT", "")
	assert.NotEmpty(t, resolveTargetDirectory("rel/sub"))
	require.Error(t, handleCopyObjects(nil, sb, &ScenarioBuilderFlags{TargetDir: noProjDir}))
	fileBlocker := filepath.Join(noProjDir, "blocker")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	_, err := createScenarioBuilder(&cobra.Command{Use: "bad"}, fileBlocker)
	require.Error(t, err)
}

func TestUtilityBoundary_BootstrapCopyAndLayerHelpers(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := context.Background()

	// 1. copyBootstrapConfigFiles success & second-pass up-to-date skip + copySingleBootstrapFile error when source is dir.
	srcRoot := t.TempDir()
	srcSpecs := filepath.Join(srcRoot, paths.ProcessInternalDir)
	require.NoError(t, fileutil.MkdirAll(srcSpecs, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcSpecs, "id_prefixes_config.yaml"), []byte("kind_to_prefixes:\n  goal: [GOAL-]\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcSpecs, "paths_config.yaml"), []byte("version: \"1\"\n"), paths.FilePerm644))
	sb.projectRoot = srcRoot
	require.NoError(t, sb.setupInfrastructure())
	require.Error(t, sb.copyBootstrapConfigFiles(filepath.Join(datacell.ProcessPrimaryDir(root), "_internal")))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(srcSpecs, "namespaces_config.yaml"), paths.DirPerm755))
	_, err := sb.copySingleBootstrapFile(GetNoOpMetricRecorder(), srcSpecs, filepath.Join(datacell.ProcessPrimaryDir(root), "_internal"), "namespaces_config.yaml", nil)
	require.Error(t, err)

	// 2. resolveInitialLifecycleStatus unknown kind fallback, recordObjectIDsInState, ensureCreatedObjectIDCache.
	assert.Equal(t, "conceptual", sb.resolveInitialLifecycleStatus(map[string]any{}, "unknown_kind_xyz"))
	state := &layerProcessingState{
		referenceCache: make(map[string]bool), referenceCacheMu: &sync.Mutex{},
		idStream: make(map[string]string), idStreamMu: &sync.Mutex{},
		activeValidations: &sync.WaitGroup{}, validationCounter: new(int), validationCounterMu: &sync.Mutex{},
	}
	recordObjectIDsInState(state, map[string]any{}, objects.KindGoal, "TEMP-1", "GOAL-1")
	assert.Equal(t, "GOAL-1", state.idStream["TEMP-1"])
	goalPath := sb.reconstructFilePath("GOAL-CACHE-99", objects.KindGoal)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(goalPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(goalPath, []byte("id: GOAL-CACHE-99\n"), paths.FilePerm644))
	sb.ensureCreatedObjectIDCache(ctx, pkgctx.WithCacheUpdate(ctx, "GOAL-CACHE-99", objects.KindGoal, goalPath), objects.KindGoal, "GOAL-CACHE-99")
	require.NoError(t, sb.validateObjectBeforeCreation(map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: ""}, objects.KindGoal))
	require.Error(t, sb.validateObjectBeforeCreation(map[string]any{}, ""))

	// 3. outputValidationSummary failing on final success message.
	fw := failingUtilityWriter{err: errors.New("write err")}
	errCmd := &cobra.Command{Use: "val-err"}
	errCmd.SetOut(fw)
	errCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, fw))
	outputValidationSummary(errCmd, &ValidateYAMLResult{ValidCount: 1, Quiet: false})
}

func TestUtilityBoundary_BuilderFlagsCreateAndPrepareEdges(t *testing.T) {
	skipSlowUnderShort(t)
	sb, root := newBoundaryIsolatedScenarioBuilder(t, nil)
	ctx := context.Background()

	// 1. Flag parsing errors, configureBuilderFromFlags empty kinds, handleLoadFromScenario fallback failure.
	badFlagCmd := &cobra.Command{Use: "flags"}
	badFlagCmd.Flags().Int("count", 0, "")
	_, err := parseKindIntMapFlag(badFlagCmd, "count", "count")
	require.Error(t, err)
	badFlagCmd.Flags().StringToString("diversity", map[string]string{"goal": "notint"}, "")
	require.NoError(t, badFlagCmd.Flags().Set("diversity", "goal=notint"))
	_, err = parseKindIntMapFlag(badFlagCmd, "diversity", "diversity")
	require.Error(t, err)
	require.Error(t, configureBuilderFromFlags(sb, &ScenarioBuilderFlags{}))
	require.Error(t, handleLoadFromScenario(sb, "SCN-NOPE", root))

	// 2. handleScenarioCacheUpdate error, tryBuildInstance/buildInstanceWithBuilder failure (empty ID), findBootstrapSourceDir empty projectRoot.
	require.Error(t, handleScenarioCacheUpdate(sb, root, system.GetGlobalObjectIDCache(), &pkgctx.CacheContext{NewID: "", Kind: objects.KindGoal, FilePath: "x.yaml"}))
	built, ok := sb.tryBuildInstance(map[string]any{}, objects.KindGoal, "2.0.0", "", "proposed")
	assert.False(t, ok)
	assert.Nil(t, built)
	ok, err = sb.buildInstanceWithBuilder(map[string]any{}, objects.KindGoal, "2.0.0", "", "proposed")
	assert.False(t, ok)
	require.NoError(t, err)

	emptyCwd := t.TempDir()
	t.Chdir(emptyCwd)
	sb.projectRoot = ""
	sb.config.TargetDir = emptyCwd
	_, err = sb.findBootstrapSourceDir(GetNoOpMetricRecorder())
	require.Error(t, err)

	// 3. createNewScenario when Create succeeds without mutating ID on scenarioObj.
	base := sb.storage
	sb.storage = &mockUtilityStorageOverride{
		ObjectStorageProvider: base,
		createFn:              func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error { return nil },
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *utilityStorageQueryContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "SCN-AUTO-1"}}}, nil
		},
	}
	require.NoError(t, sb.createNewScenario(ctx, "beta", ""))
}
