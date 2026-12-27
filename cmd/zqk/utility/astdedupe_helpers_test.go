package utility

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// fullStorageFactoryProvider builds the full production storage factory (audit events and
// validation hooks included) for tests that must exercise the complete create path.
var fullStorageFactoryProvider = storage.NewStorageFactory

// fileObjectStorageForTestProvider builds bare file storage without the global audit/async wiring
// that the full factory adds.
var fileObjectStorageForTestProvider = storage.NewFileObjectStorageForTest

func newTestCoordinator() *coordination.Coordinator {
	return coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})
}

// utilityProjectOpts selects the isolated project seeding and the extra teardown steps a test needs
// beyond unregistering the project's storage.
type utilityProjectOpts struct {
	kind                   string
	seedSchema             bool
	resetCacheHandler      bool
	shutdownHashRegistries bool
}

func newUtilityTestProject(t *testing.T, opts utilityProjectOpts) testkit.IsolatedTempProject {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{Kind: opts.kind, SeedSchemaPlane: opts.seedSchema})
	t.Cleanup(func() {
		if opts.resetCacheHandler {
			storage.SetCacheOperationHandler(nil)
		}
		cli.UnregisterStorageForProjectRoot(proj.Root)
		if opts.shutdownHashRegistries {
			storage.ShutdownHashRegistriesForProjectTesting(proj.Root)
		}
	})
	return proj
}

// scenarioHarnessOpts describes how a ScenarioBuilder fixture is rooted and wired.
// With project nil the builder is rooted at a fresh t.TempDir(); fileStorage requires a project.
// parallel marks the test parallel before any fixture is built; configTargetDir points the
// builder config's TargetDir at the builder root.
type scenarioHarnessOpts struct {
	project         *utilityProjectOpts
	targetSubdir    string
	parallel        bool
	processDir      bool
	fileStorage     bool
	logger          bool
	configTargetDir bool
}

type scenarioHarness struct {
	proj        testkit.IsolatedTempProject
	root        string
	coordinator *coordination.Coordinator
	storage     storage.ObjectStorageProvider
	builder     *ScenarioBuilder
	layer       *layerProcessingState
}

func newScenarioHarness(t *testing.T, opts scenarioHarnessOpts) scenarioHarness {
	t.Helper()
	if opts.parallel {
		t.Parallel()
	}
	var h scenarioHarness
	if opts.project != nil {
		h.proj = newUtilityTestProject(t, *opts.project)
		h.root = filepath.Join(h.proj.Root, opts.targetSubdir)
	} else {
		h.root = filepath.Join(t.TempDir(), opts.targetSubdir)
	}
	if opts.processDir {
		require.NoError(t, fileutil.MkdirAll(datacell.ProcessPrimaryDir(h.root), paths.DirPerm755))
	}
	h.coordinator = newTestCoordinator()
	h.storage = scenarioHarnessStorage(t, h, opts.fileStorage)
	h.builder = NewScenarioBuilder(h.root, h.storage, h.coordinator)
	if opts.logger {
		h.builder.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	}
	if opts.configTargetDir {
		h.builder.config.TargetDir = h.root
	}
	h.layer = newLayerTestState()
	return h
}

func newGoalOnlyScenarioConfig(targetDir string) *ScenarioBuilderConfig {
	return &ScenarioBuilderConfig{
		TargetDir: targetDir,
		Kinds:     []string{objects.KindGoal},
	}
}

func scenarioHarnessStorage(t *testing.T, h scenarioHarness, useProjectFileStorage bool) storage.ObjectStorageProvider {
	t.Helper()
	if useProjectFileStorage {
		require.NotNil(t, h.proj.FileStorage, "fileStorage requires an isolated project")
		return h.proj.FileStorage
	}
	return setupTestStorageProvider(t, h.root)
}

// newLayerTestState returns layer-processing state with every cache, stream and validation
// counter initialised; the counter is reachable through state.validationCounter.
func newLayerTestState() *layerProcessingState {
	counter := 0
	return &layerProcessingState{
		referenceCache:      make(map[string]bool),
		referenceCacheMu:    &sync.Mutex{},
		idStream:            make(map[string]string),
		idStreamMu:          &sync.Mutex{},
		activeValidations:   &sync.WaitGroup{},
		validationCounter:   &counter,
		validationCounterMu: &sync.Mutex{},
	}
}

// newForcedLayerFixture returns a literal (non-constructor) builder with force enabled over a
// schema-seeded project's file storage, plus fresh layer state, as the direct layer-processing
// tests require.
func newForcedLayerFixture(t *testing.T) (*ScenarioBuilder, *layerProcessingState) {
	t.Helper()
	proj := newUtilityTestProject(t, utilityProjectOpts{seedSchema: true, resetCacheHandler: true, shutdownHashRegistries: true})
	sb := &ScenarioBuilder{
		projectRoot: proj.Root,
		storage:     proj.FileStorage,
		coordinator: newTestCoordinator(),
		secCtx:      pkgctx.NewSystemSecurityContext(),
		config:      &ScenarioBuilderConfig{TargetDir: proj.Root},
		force:       true,
		generated:   make(map[string]int),
	}
	return sb, newLayerTestState()
}

func newScenarioBuilderTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "scenario-builder"}
	cmd.SetContext(pkgctx.NewSystemContext())
	return cmd
}

// newScenarioBuilderCmdFixture returns an isolated project whose teardown also resets the cache
// operation handler, plus a scenario-builder command carrying a system context.
func newScenarioBuilderCmdFixture(t *testing.T) (testkit.IsolatedTempProject, *cobra.Command) {
	t.Helper()
	proj := newUtilityTestProject(t, utilityProjectOpts{resetCacheHandler: true, shutdownHashRegistries: true})
	return proj, newScenarioBuilderTestCmd()
}

// newValidateYAMLProjectCmd returns an isolated project and a validate-yaml command whose CLI
// context is rooted at it.
func newValidateYAMLProjectCmd(t *testing.T) (testkit.IsolatedTempProject, *cobra.Command) {
	t.Helper()
	proj := newUtilityTestProject(t, utilityProjectOpts{})
	cmd := NewValidateYAMLCmd()
	initTestCmdContext(t, cmd, proj.Root, nil)
	return proj, cmd
}

func subscribeTestEventLogger(coordinator *coordination.Coordinator) *testEventLogger {
	testLogger := &testEventLogger{}
	subscriber := &ScenarioBuilderEventSubscriber{
		id:      "test-subscriber",
		logger:  testLogger,
		profile: ScenarioBuilderProfileName,
	}
	subscriber.active.Store(true)
	coordinator.Subscribe(subscriber)
	return testLogger
}

func writeScenarioDataFile(t *testing.T, dir, yamlContent string) string {
	t.Helper()
	dataFile := filepath.Join(dir, "test-data.yaml")
	require.NoError(t, fileutil.WriteFile(dataFile, []byte(yamlContent), paths.FilePerm644), "write test data file")
	return dataFile
}

func loadScenarioDataFile(t *testing.T, builder *ScenarioBuilder, dataFile string) {
	t.Helper()
	flags := &ScenarioBuilderFlags{
		DataFile: dataFile,
		Force:    false,
	}
	require.NoError(t, handleLoadDataFile(nil, builder, flags), "handleLoadDataFile")
}

// newInfraScenarioBuilder returns a logger-equipped builder targeting root whose specs and
// lifecycles have been generated by setupInfrastructure.
func newInfraScenarioBuilder(t *testing.T, root string, provider storage.ObjectStorageProvider) *ScenarioBuilder {
	t.Helper()
	builder := NewScenarioBuilder(root, provider, newTestCoordinator())
	builder.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	builder.secCtx = pkgctx.NewSystemSecurityContext()
	builder.config.TargetDir = root
	require.NoError(t, builder.setupInfrastructure(), "setup infrastructure")
	return builder
}

// newFactoryStorageRoot creates a MkdirTemp project root with its process directory and full
// factory-built storage, torn down by cleanupStorageTestRoot (t.TempDir would race that removal).
func newFactoryStorageRoot(t *testing.T, tempPattern string) (string, storage.ObjectStorageProvider) {
	t.Helper()
	tmpDir, err := fileutil.MkdirTemp("", tempPattern)
	require.NoError(t, err, "create temp dir")
	require.NoError(t, fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpDir), paths.DirPerm755), "create process directory")
	storageFactory, err := fullStorageFactoryProvider(pkgctx.NewSystemContext(), tmpDir)
	require.NoError(t, err, "create storage factory")
	provider := storageFactory.GetStorage()
	cleanupStorageTestRoot(t, tmpDir, provider)
	return tmpDir, provider
}

// waitGroupPanicFixture is a builder over full factory-built storage whose test account
// ACC-TEST-USER has already been created once, so every further create is a duplicate.
type waitGroupPanicFixture struct {
	storage    storage.ObjectStorageProvider
	builder    *ScenarioBuilder
	accountObj map[string]any
}

func newWaitGroupPanicFixture(t *testing.T, tempPattern string) waitGroupPanicFixture {
	t.Helper()
	tmpDir, provider := newFactoryStorageRoot(t, tempPattern)
	f := waitGroupPanicFixture{storage: provider, builder: newInfraScenarioBuilder(t, tmpDir, provider)}

	f.accountObj = map[string]any{
		objects.FieldKeyKind:          "account",
		objects.FieldKeyUsername:      "test-user",
		objects.FieldKeyTitle:         "Test Account",
		objects.FieldKeyStatus:        scenarioBuilderStatusActive,
		objects.FieldKeySchemaVersion: scenarioBuilderSchemaV2,
	}
	require.NoError(t, f.storage.Create(testAccountCacheUpdateCtx(), f.builder.secCtx, f.accountObj), "first account creation should succeed")
	return f
}

func testAccountCacheUpdateCtx() context.Context {
	return pkgctx.WithCacheUpdate(pkgctx.NewSystemContext(), "ACC-TEST-USER", "account", "")
}

// createDuplicate re-creates obj; the "already exists" error is the expected outcome and is only
// logged, mirroring the scenario builder's skip-silently path.
func (f waitGroupPanicFixture) createDuplicate(t *testing.T, obj map[string]any) {
	if err := f.storage.Create(testAccountCacheUpdateCtx(), f.builder.secCtx, obj); err != nil {
		t.Logf("Expected error (object already exists): %v", err)
	}
}

// duplicateCreateRun mirrors the scenario builder's layer and active-validation WaitGroups and
// counts every panic raised by a duplicate-create goroutine or its validation teardown.
type duplicateCreateRun struct {
	layerWg           sync.WaitGroup
	activeValidations sync.WaitGroup
	mu                sync.Mutex
	panics            int
}

func (r *duplicateCreateRun) recordPanic(t *testing.T, source string, v any) {
	r.mu.Lock()
	r.panics++
	count := r.panics
	r.mu.Unlock()
	if strings.Contains(fmt.Sprint(v), "negative WaitGroup counter") {
		t.Logf("WaitGroup panic caught in %s (count: %d): %v", source, count, v)
		return
	}
	t.Logf("Other panic caught in %s: %v", source, v)
}

func (r *duplicateCreateRun) onPanic(t *testing.T) func(any) {
	return func(v any) { r.recordPanic(t, "goroutine", v) }
}

func (r *duplicateCreateRun) recoverPanic(t *testing.T) {
	if v := recover(); v != nil {
		r.recordPanic(t, "validation defer", v)
	}
}

// trackValidation registers one active validation exactly like the scenario builder and returns
// the deferred teardown that releases it, recovering any WaitGroup panic raised by Done.
func (r *duplicateCreateRun) trackValidation(t *testing.T) func() {
	r.activeValidations.Add(1)
	return func() {
		defer r.recoverPanic(t)
		r.activeValidations.Done()
	}
}

func (r *duplicateCreateRun) waitAndAssertNoPanics(t *testing.T) {
	t.Helper()
	r.layerWg.Wait()
	r.activeValidations.Wait()
	r.mu.Lock()
	count := r.panics
	r.mu.Unlock()
	if count > 0 {
		t.Errorf("WaitGroup panic occurred %d time(s) - this is the bug we need to fix", count)
		return
	}
	t.Log("No WaitGroup panic occurred - test passed")
}

// sortDependencyLayers runs buildDependencyGraphAndSort and flattens its layers in order.
func sortDependencyLayers(t *testing.T, builder *ScenarioBuilder, objSlice []map[string]any) []map[string]any {
	t.Helper()
	layers, err := builder.buildDependencyGraphAndSort(objSlice)
	require.NoError(t, err, "buildDependencyGraphAndSort")
	var sorted []map[string]any
	for _, layer := range layers {
		sorted = append(sorted, layer...)
	}
	return sorted
}

// sortWithParallelBuilder sorts objSlice with a logger-equipped builder over fresh test storage,
// marking the test parallel.
func sortWithParallelBuilder(t *testing.T, objSlice []map[string]any) []map[string]any {
	t.Helper()
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true})
	return sortDependencyLayers(t, h.builder, objSlice)
}

func assertSortedIDs(t *testing.T, sorted []map[string]any, wantIDs ...string) {
	t.Helper()
	if len(sorted) != len(wantIDs) {
		t.Fatalf("Expected %d objects, got %d", len(wantIDs), len(sorted))
	}
	for i, wantID := range wantIDs {
		if id := objects.GetString(sorted[i], objects.FieldKeyID); id != wantID {
			t.Errorf("Position %d: expected %s, got %v", i, wantID, sorted[i][objects.FieldKeyID])
		}
	}
}

// fieldIndexes returns the positions of objs whose string field key equals want.
func fieldIndexes(objs []map[string]any, key, want string) []int {
	var idx []int
	for i, obj := range objs {
		if objects.GetString(obj, key) == want {
			idx = append(idx, i)
		}
	}
	return idx
}

// cacheTimingRun mirrors the scenario builder's ID stream and reference cache, which the storage
// cache checker it installs consults while dependent objects are validated and created.
type cacheTimingRun struct {
	builder *ScenarioBuilder
	storage storage.ObjectStorageProvider
	state   *layerProcessingState
	ctx     context.Context
}

// newCacheTimingRun returns a run over the account -> workstream fixture objects with the
// reference cache primed and the cache checker installed (reset again on cleanup).
func newCacheTimingRun(t *testing.T) (*cacheTimingRun, []map[string]any) {
	t.Helper()
	builder, provider := newTimingTestScenarioBuilder(t)
	r := &cacheTimingRun{builder: builder, storage: provider, state: newLayerTestState(), ctx: pkgctx.NewSystemContext()}
	testObjects := []map[string]any{
		{
			objects.FieldKeyKind:     "account",
			objects.FieldKeyID:       "ACC-SCENARIO-OWNER",
			objects.FieldKeyTitle:    "Scenario Owner",
			objects.FieldKeyUsername: "scenario-owner",
			objects.FieldKeyStatus:   scenarioBuilderStatusActive,
		},
		{
			objects.FieldKeyKind:       "workstream",
			objects.FieldKeyID:         "WS-TEST-001",
			objects.FieldKeyTitle:      "Test Workstream",
			objects.FieldKeyStatus:     scenarioBuilderStatusActive,
			objects.FieldKeyEntryPoint: "main",               // Required field
			objects.FieldKeyOwnerRef:   "ACC-SCENARIO-OWNER", // References account created in same batch
		},
	}
	r.primeReferenceCache(testObjects)
	t.Cleanup(func() { storage.SetCacheChecker(nil) })
	storage.SetCacheChecker(r.checkCache)
	return r, testObjects
}

func (r *cacheTimingRun) primeReferenceCache(objs []map[string]any) {
	for _, obj := range objs {
		if objID := objects.GetString(obj, objects.FieldKeyID); objID != emptyValue {
			r.cacheReference(objID)
		}
		// Account usernames resolve to storage-assigned ACC-* IDs, so only the empty placeholder is cached.
		if objects.GetString(obj, objects.FieldKeyKind) == "account" && objects.GetString(obj, objects.FieldKeyUsername) != emptyValue {
			r.cacheReference("")
		}
	}
}

func (r *cacheTimingRun) cacheReference(id string) {
	r.state.referenceCacheMu.Lock()
	r.state.referenceCache[id] = true
	r.state.referenceCacheMu.Unlock()
}

// checkCache reports an object as existing when it is in the ID stream or positively cached.
func (r *cacheTimingRun) checkCache(objectID string) (string, bool) {
	r.state.idStreamMu.Lock()
	_, streamed := r.state.idStream[objectID]
	r.state.idStreamMu.Unlock()
	if streamed {
		return "", true
	}
	r.state.referenceCacheMu.Lock()
	exists, cached := r.state.referenceCache[objectID]
	r.state.referenceCacheMu.Unlock()
	return "", cached && exists
}

func (r *cacheTimingRun) recordCreated(id string) {
	r.state.idStreamMu.Lock()
	r.state.idStream[id] = id
	r.state.idStreamMu.Unlock()
}

func (r *cacheTimingRun) prepareAndValidate(t *testing.T, obj map[string]any, kind string) {
	t.Helper()
	require.NoError(t, r.builder.prepareObjectFromDataFile(obj, kind), "prepare %s", kind)
	require.NoError(t, r.builder.validateObjectBeforeCreation(obj, kind), "validate %s", kind)
}

// create persists obj synchronously with a cache-update context and returns its ID.
func (r *cacheTimingRun) create(obj map[string]any, kind string) (string, error) {
	objID := objects.GetString(obj, objects.FieldKeyID)
	createCtx := storage.WithSyncCreateForKind(pkgctx.WithCacheUpdate(r.ctx, objID, kind, ""), kind)
	return objID, r.storage.Create(createCtx, r.builder.secCtx, obj)
}

func (r *cacheTimingRun) assertCreated(t *testing.T, objs []map[string]any) {
	t.Helper()
	for _, obj := range objs {
		objID := objects.GetString(obj, objects.FieldKeyID)
		exists, err := r.storage.Exists(r.ctx, r.builder.secCtx, objID)
		if err != nil {
			t.Errorf("Failed to check if object %s exists: %v", objID, err)
		}
		if !exists {
			t.Errorf("Object %s was not created", objID)
		}
	}
}

// newSeededWriteThroughHarness returns a logger-equipped builder over a schema-seeded project's
// file storage plus a context that bypasses write-behind.
func newSeededWriteThroughHarness(t *testing.T) (scenarioHarness, context.Context) {
	t.Helper()
	h := newScenarioHarness(t, scenarioHarnessOpts{project: &utilityProjectOpts{seedSchema: true}, fileStorage: true, logger: true})
	return h, storage.WithSkipWriteBehind(context.Background())
}

func allowMetricsRecording(t *testing.T) {
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)
}

func requireGeneratedSpecs(t *testing.T, root string) {
	t.Helper()
	specFiles, err := fileutil.ReadDir(filepath.Join(root, paths.ProcessInternalObjectSpecsDir))
	require.NoError(t, err, "read specs directory")
	t.Logf("Generated %d spec files", len(specFiles))
	require.NotEmpty(t, specFiles, "No spec files generated - validation will fail")
}

func logCASMetrics(t *testing.T, title string) caspkg.CASMetricsSnapshot {
	t.Helper()
	snapshot := caspkg.GetObjectStorageMetrics().GetSnapshot()
	t.Logf("=== %s ===", title)
	t.Logf("Creates: %d", snapshot.Creates)
	t.Logf("Create Failures: %d", snapshot.CreateFailures)
	return snapshot
}

// waitForGroupWithin fails the test when wg has not drained within timeout, which indicates
// blocked creates.
func waitForGroupWithin(t *testing.T, wg *sync.WaitGroup, timeout time.Duration) {
	t.Helper()
	startTime := time.Now()
	done := make(chan bool)
	goroutinelabels.NewGoroutine("utility_test", "wait for parallel create").StartSimple(func() {
		wg.Wait()
		done <- true
	})
	select {
	case <-done:
		t.Logf("All goroutines completed in %v", time.Since(startTime))
	case <-time.After(timeout):
		t.Fatalf("TIMEOUT: Goroutines did not complete within %v - this indicates blocking!", timeout)
	}
}

// parallelCreator performs the per-goroutine create steps of the parallel create reproductions.
type parallelCreator struct {
	builder *ScenarioBuilder
	storage storage.ObjectStorageProvider
	ctx     context.Context
}

// prepareAndTimedCreate prepares and validates obj like the scenario builder, then creates it.
func (p parallelCreator) prepareAndTimedCreate(t *testing.T, idx int, obj map[string]any) error {
	kind := objects.GetString(obj, objects.FieldKeyKind)
	if err := p.builder.prepareObjectFromDataFile(obj, kind); err != nil {
		t.Logf("Goroutine %d: prepareObjectFromDataFile failed: %v", idx, err)
		return err
	}
	if err := p.builder.validateObjectBeforeCreation(obj, kind); err != nil {
		t.Logf("Goroutine %d: validateObjectBeforeCreation failed: %v", idx, err)
		return err
	}
	return p.timedCreate(t, idx, obj, false)
}

// timedCreate calls storage.Create directly (optionally promoting the object off the draft plane)
// and logs suspiciously slow writes.
func (p parallelCreator) timedCreate(t *testing.T, idx int, obj map[string]any, promote bool) error {
	kind := objects.GetString(obj, objects.FieldKeyKind)
	objID := objects.GetString(obj, objects.FieldKeyID)
	createStart := time.Now()
	t.Logf("Goroutine %d: Creating %s %s", idx, kind, objID)
	createCtx := pkgctx.WithCacheUpdate(p.ctx, objID, kind, "")
	createErr := p.storage.Create(createCtx, p.builder.secCtx, obj)
	if promote && createErr == nil {
		createErr = p.storage.Update(createCtx, p.builder.secCtx, objID, map[string]any{
			objects.FieldKeyStatus: scenarioBuilderStatusActive,
		})
	}
	createDuration := time.Since(createStart)
	if createDuration > 1*time.Second {
		t.Logf("WARNING: Goroutine %d: storage.Create took %v (suspiciously long)", idx, createDuration)
	}
	if createErr != nil {
		t.Logf("Goroutine %d: storage.Create returned error for %s %s: %v", idx, kind, objID, createErr)
		return createErr
	}
	t.Logf("Goroutine %d: storage.Create succeeded for %s %s in %v", idx, kind, objID, createDuration)
	return nil
}

// newTestAccounts returns n active accounts ACC-TEST1..n with matching titles and usernames.
func newTestAccounts(n int) []map[string]any {
	accounts := make([]map[string]any, 0, n)
	for i := 1; i <= n; i++ {
		accounts = append(accounts, map[string]any{
			objects.FieldKeyKind:     "account",
			objects.FieldKeyID:       fmt.Sprintf("ACC-TEST%d", i),
			objects.FieldKeyTitle:    fmt.Sprintf("Test Account %d", i),
			objects.FieldKeyUsername: fmt.Sprintf("test%d", i),
			objects.FieldKeyStatus:   scenarioBuilderStatusActive,
		})
	}
	return accounts
}

func requireFileContent(t *testing.T, path, want, msg string) {
	t.Helper()
	got, err := fileutil.ReadFile(path)
	require.NoError(t, err, "read %s", path)
	if string(got) != want {
		t.Error(msg)
	}
}

func fileModTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := fileutil.Stat(path)
	require.NoError(t, err, "stat %s", path)
	return info.ModTime()
}

// newOutputCaptureCmd returns a bare command whose output writer is the returned buffer.
func newOutputCaptureCmd() (*cobra.Command, *bytes.Buffer) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	return cmd, &buf
}

// chdirForTest switches the working directory to dir and restores the original on cleanup.
func chdirForTest(t *testing.T, dir string) {
	t.Helper()
	origWd, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := fileutil.Chdir(origWd); err != nil {
			t.Errorf("restore working directory %s: %v", origWd, err)
		}
	})
	require.NoError(t, fileutil.Chdir(dir))
}
