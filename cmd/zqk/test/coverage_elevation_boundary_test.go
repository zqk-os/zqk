package test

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

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"github.com/zqk-os/zqk/pkg/testrunner"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingIOWriter struct {
	err error
}

func (w failingIOWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type cancelAfterWritesWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	writes int
	limit  int
	cancel context.CancelFunc
}

func (w *cancelAfterWritesWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	n, err := w.buf.Write(p)
	if w.writes >= w.limit && w.cancel != nil {
		w.cancel()
	}
	return n, err
}

type testStorageQueryContext = storage.StorageContext

type boundaryMockStorage struct {
	storage.ObjectStorageProvider
	listFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *testStorageQueryContext, filter storage.ListFilter) (*storage.QueryResult, error)
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
	existsFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error)
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
}

func (m *boundaryMockStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *testStorageQueryContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(ctx, secCtx, storageCtx, filter)
	}
	return m.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func (m *boundaryMockStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if m.readFn != nil {
		return m.readFn(ctx, secCtx, id)
	}
	return m.ObjectStorageProvider.Read(ctx, secCtx, id)
}

func (m *boundaryMockStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if m.updateFn != nil {
		return m.updateFn(ctx, secCtx, id, updates)
	}
	return m.ObjectStorageProvider.Update(ctx, secCtx, id, updates)
}

func (m *boundaryMockStorage) Exists(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error) {
	if m.existsFn != nil {
		return m.existsFn(ctx, secCtx, id)
	}
	return m.ObjectStorageProvider.Exists(ctx, secCtx, id)
}

func (m *boundaryMockStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if m.createFn != nil {
		return m.createFn(ctx, secCtx, obj)
	}
	return m.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

func newBoundaryTestProcessor(t *testing.T, root string, sp storage.ObjectStorageProvider) *cli.Processor {
	t.Helper()
	cmd := &cobra.Command{Use: "test-boundary"}
	ctx := cli.WithStorageProvider(context.Background(), sp)
	initCtx := pkgctx.NewCliInitializationContext(func(string) string { return root }, root)
	cliCtx, err := cli.GetContextFromCommand(cmd, initCtx)
	require.NoError(t, err)
	cli.SetContext(cmd, cliCtx)
	cmd.SetContext(ctx)
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	return proc
}

func TestTestBoundary_DashboardStorageAndStateEdges(t *testing.T) {
	root, baseSP := setupCycle140TestProject(t)
	ctx := context.Background()

	// resolveDashboardStorage empty root & factory error provider.
	assert.Nil(t, resolveDashboardStorage(ctx, ""))
	origFactory := defaultDashboardStorageFactoryProvider
	defaultDashboardStorageFactoryProvider = func(_ context.Context, _ string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory init failed")
	}
	t.Cleanup(func() { defaultDashboardStorageFactoryProvider = origFactory })
	assert.Nil(t, resolveDashboardStorage(ctx, root))

	// Nil error log, empty ID readers, nil WaitBackgroundWALSubscribers.
	logDashboardBestEffort("noop", nil)
	assert.Nil(t, makeStorageReader(ctx, baseSP, pkgctx.NewSystemSecurityContext())(""))
	assert.Nil(t, makeCachedStorageReader(ctx, baseSP, pkgctx.NewSystemSecurityContext())(""))
	var nilState *DashboardState
	nilState.WaitBackgroundWALSubscribers()
	nilState.StartBackgroundWALSubscriber(ctx, nil)

	// NewDashboardStateWithProjectRoot when lite file is corrupt JSON.
	litePath := LiteFilePath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(litePath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(litePath, []byte("{corrupt"), paths.FilePerm644))
	sCorrupt := NewDashboardStateWithProjectRoot(root)
	assert.Empty(t, sCorrupt.TestCases)

	// StartBackgroundWALSubscriber fallback without engine (empty projectRoot) & Wait.
	sNoRoot := NewDashboardState()
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	sNoRoot.StartBackgroundWALSubscriber(canceledCtx, nil)
	liveCtx, liveCancel := context.WithCancel(ctx)
	sNoRoot.projectRoot = ""
	sNoRoot.StartBackgroundWALSubscriber(liveCtx, make(chan struct{}, 1))
	liveCancel()
	sNoRoot.WaitBackgroundWALSubscribers()

	// applyPayloadLocked nil and empty payload, buildPayloadLocked with nil TC and regression TC.
	sNoRoot.applyPayloadLocked(nil)
	sNoRoot.applyPayloadLocked(&DashboardLitePayload{})
	sNoRoot.TestCaseOrder = []string{"TST-NIL", "TST-REG"}
	sNoRoot.TestCases["TST-NIL"] = nil
	sNoRoot.TestCases["TST-REG"] = &TestCaseModel{
		ID:      "TST-REG",
		Status:  objects.ObjectStatusComplete,
		Lineage: &LineageChain{IsIntact: true},
	}
	payload := sNoRoot.BuildPayload()
	assert.Equal(t, 1, payload.RegressionCount)
	assert.True(t, isLiteProjectionStale("", time.Now()))
	assert.True(t, isLiteProjectionStale(root, time.Time{}))
}

func setupTestBoundaryEnv(t *testing.T) (string, storage.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	root, baseSP := setupCycle140TestProject(t)
	return root, baseSP, context.Background(), pkgctx.NewSystemSecurityContext()
}

func TestTestBoundary_DashboardCommandWatchAndFilters(t *testing.T) {
	root, baseSP, ctx, secCtx := setupTestBoundaryEnv(t)

	// Seed an unbound automated_test criterion and a completed test case for filter & priority tests.
	require.NoError(t, baseSP.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyID:          "CRIT-UNBOUND-901",
		objects.FieldKeyTitle:       "Unbound active automated test criterion",
		objects.FieldKeyDescription: "Criterion used for dashboard unbound coverage.",
		objects.FieldKeyStatus:      "awaiting_verification",
		"category":                  "test",
		"validation_method":         "automated_test",
	}))
	require.NoError(t, baseSP.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyID:          "CRIT-BOUND-902",
		objects.FieldKeyTitle:       "Bound active automated test criterion",
		objects.FieldKeyDescription: "Criterion bound to completed test case.",
		objects.FieldKeyStatus:      "awaiting_verification",
		"category":                  "test",
		"validation_method":         "automated_test",
	}))
	require.NoError(t, baseSP.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindTestCase,
		objects.FieldKeyID:          "TST-COMP-901",
		objects.FieldKeyTitle:       "Completed test case",
		objects.FieldKeyDescription: "Test case in complete status.",
		objects.FieldKeyStatus:      objects.ObjectStatusComplete,
		objects.FieldKeyCriteriaRefs: []string{
			"CRIT-BOUND-902",
		},
	}))

	// Test parseDashboardOptions errors and watch duration fallback.
	rawCmd := &cobra.Command{Use: "dashboard"}
	_, err := parseDashboardOptions(rawCmd)
	require.Error(t, err)
	require.Error(t, runDashboardCmd(rawCmd, nil, nil))

	dashCmd := NewDashboardCmd()
	require.NoError(t, dashCmd.Flags().Set("view", ""))
	require.NoError(t, dashCmd.Flags().Set("watch", "not-a-duration"))
	opts, err := parseDashboardOptions(dashCmd)
	require.NoError(t, err)
	assert.Equal(t, "active", opts.viewMode)
	assert.Equal(t, 2*time.Second, opts.watchInterval)

	// Test structured JSON output via runDashboardCmd.
	var buf bytes.Buffer
	dashJSON := NewDashboardCmd()
	prepareCycle140Cmd(dashJSON, &buf)
	dashJSON.Flags().StringP("format", "f", "json", "")
	require.NoError(t, dashJSON.Flags().Set("format", "json"))
	proc := newBoundaryTestProcessor(t, root, baseSP)
	require.NoError(t, runDashboardCmd(dashJSON, nil, proc))
	assert.Contains(t, buf.String(), `"dashboard"`)

	// Test scanFromStorageLocked with nil secCtx and empty projectRoot, plus testCaseStatusPriority branches.
	s := NewDashboardState()
	require.NoError(t, s.ScanFromStorageWithSecurity(ctx, baseSP, nil))
	assert.Equal(t, 3, testCaseStatusPriority(objects.ObjectStatusComplete))
	assert.Equal(t, 4, testCaseStatusPriority(objects.ObjectStatusArchived))
	assert.Equal(t, 5, testCaseStatusPriority("custom"))
}

func TestTestBoundary_DashboardWarmAndWatchMode(t *testing.T) {
	root, baseSP, ctx, secCtx := setupTestBoundaryEnv(t)
	proc := newBoundaryTestProcessor(t, root, baseSP)
	s := NewDashboardState()

	// Test WarmLiteFile failure when storage List fails.
	failSP := newBoundaryFailListStorage(baseSP, errors.New("list error"))
	require.Error(t, WarmLiteFile(ctx, root, failSP))
	s.scanUnboundCriteriaLocked(ctx, failSP, secCtx, makeStorageReader(ctx, failSP, secCtx), false)

	// Test runDashboardWatchMode with failing writer and fast ticker cancellation.
	writeWatchANSI(failingIOWriter{err: errors.New("write failed")}, "\033[H")
	renderDashboardWatchFrame(failingIOWriter{err: errors.New("write failed")}, s, "active")

	watchCtx, watchCancel := context.WithCancel(ctx)
	cw := &cancelAfterWritesWriter{limit: 3, cancel: watchCancel}
	watchCmd := NewDashboardCmd()
	watchCmd.SetOut(cw)
	// Block .zqk/state with a file to hit SaveToLiteFile warning inside watch tick.
	statePath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.RemoveAll(statePath))
	require.NoError(t, fileutil.WriteFile(statePath, []byte("block"), paths.FilePerm644))
	err := runDashboardWatchMode(watchCtx, watchCmd, proc, s, dashboardOptions{
		watchInterval: 2 * time.Millisecond,
		viewMode:      "active",
	})
	require.NoError(t, err)
}

func TestTestBoundary_DashboardViewsAndDoD(t *testing.T) {
	// 1. isGeneratedDiscoveryInventory edge cases.
	assert.False(t, isGeneratedDiscoveryInventory(nil))
	assert.False(t, isGeneratedDiscoveryInventory(&TestCaseModel{
		ID:          "TST-GO-1234abcd",
		Description: "Discovered automated test in go at pkg/foo_test.go:10",
		Lineage:     &LineageChain{RootObject: &LineageNode{ID: "GOAL-1"}},
	}))

	// 2. ValidateTPMDefinitionOfDone write errors & broken/unbound formatting.
	s := NewDashboardState()
	s.TestCaseOrder = []string{"TST-NIL", "TST-BAD", "TST-ARC"}
	s.TestCases["TST-NIL"] = nil
	s.TestCases["TST-BAD"] = &TestCaseModel{
		ID:      "TST-BAD",
		Title:   "Broken",
		Status:  objects.ObjectStatusArchived,
		Lineage: &LineageChain{IsIntact: false},
	}
	s.TestCases["TST-ARC"] = &TestCaseModel{
		ID:      "TST-ARC",
		Title:   "Active Broken",
		Status:  objects.ObjectStatusActive,
		Lineage: &LineageChain{IsIntact: false, BrokenReason: "missing root"},
	}
	s.UnboundTestCriteria = []*UnboundCriterionModel{
		nil,
		{ID: "CRIT-DRAFT", Status: objects.ObjectStatusDraft},
		{ID: "CRIT-ACT", Title: "Unbound Active", Status: objects.ObjectStatusActive, Category: "test", ValidationMethod: "automated_test"},
	}
	require.Error(t, s.ValidateTPMDefinitionOfDone(&bytes.Buffer{}, failingIOWriter{err: errors.New("errOut fail")}))

	sClean := NewDashboardState()
	require.Error(t, sClean.ValidateTPMDefinitionOfDone(failingIOWriter{err: errors.New("out fail")}, &bytes.Buffer{}))

	// 3. Render view sections, archived TC, failed criterion, >3 criteria wrap, 0 criteria, directGoalRefs lineage.
	sRender := NewDashboardState()
	sRender.TestCaseOrder = []string{"TST-ARCH", "TST-FAIL"}
	sRender.TestCases["TST-ARCH"] = &TestCaseModel{
		ID:     "TST-ARCH",
		Status: objects.ObjectStatusArchived,
	}
	sRender.TestCases["TST-FAIL"] = &TestCaseModel{
		ID:     "TST-FAIL",
		Status: objects.ObjectStatusActive,
		Criteria: []*CriterionState{
			{ID: "C1", Status: "failed"},
			{ID: "C2", Status: "in_progress"},
			{ID: "C3", Status: "complete"},
			{ID: "C4", Status: "originated"},
		},
		TotalCriteria:      4,
		CompletedCriteria:  1,
		RemainingOpenCount: 3,
	}
	sRender.UnboundTestCriteria = []*UnboundCriterionModel{
		{ID: "CRIT-DONE", Title: "Done Crit", Status: objects.ObjectStatusComplete, Category: "test"},
	}
	var renderBuf bytes.Buffer
	require.NoError(t, sRender.Render(&renderBuf, false, "regression"))
	assert.Contains(t, renderBuf.String(), "ACTIVE WORKING SET")

	chainDirect := resolveLineageChain(func(string) map[string]any { return nil }, nil, nil, []string{"GOAL-99"})
	assert.True(t, chainDirect.IsIntact)
	chainNoInter := resolveLineageChain(func(id string) map[string]any {
		if id == "GOAL-99" {
			return map[string]any{objects.FieldKeyID: "GOAL-99"}
		}
		return nil
	}, nil, nil, nil)
	assert.False(t, chainNoInter.IsIntact)
}

func TestTestBoundary_RunWithPagerEdges(t *testing.T) {
	// runWithPager branches: canceled ctx, missing "less..." binary fallback, exit 1 waitErr, renderErr.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, runWithPager(canceledCtx, func(ioWriter) error { return nil }))

	t.Setenv("PAGER", "less_nonexistent_pager_xyz")
	require.NoError(t, runWithPager(context.Background(), func(ioWriter) error { return nil }))

	t.Setenv("PAGER", "sh -c 'exit 1'")
	require.Error(t, runWithPager(context.Background(), func(ioWriter) error { return nil }))

	t.Setenv("PAGER", "cat")
	require.Error(t, runWithPager(context.Background(), func(ioWriter) error { return errors.New("render boom") }))
}

func seedBoundaryObject(t *testing.T, sp storage.ObjectStorageProvider, kind, id, title, desc string, extra map[string]any) {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyKind:        kind,
		objects.FieldKeyID:          id,
		objects.FieldKeyTitle:       title,
		objects.FieldKeyDescription: desc,
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}
	for k, v := range extra {
		obj[k] = v
	}
	require.NoError(t, sp.Create(context.Background(), pkgctx.NewSystemSecurityContext(), obj))
}

func TestTestBoundary_BindErrorsAndAssistantEdges(t *testing.T) {
	root, baseSP, ctx, secCtx := setupTestBoundaryEnv(t)

	// Seed a requirement, 3 goals, a criteria, and test cases.
	for i := 1; i <= 3; i++ {
		seedBoundaryObject(t, baseSP, objects.KindGoal, fmt.Sprintf("GOAL-CORE-%03d", i), fmt.Sprintf("Core Goal %d", i), "Goal description for bind tests.", nil)
	}
	seedBoundaryObject(t, baseSP, objects.KindRequirement, "REQ-BIND-901", "Core bind requirement", "Requirement for bind tests.", nil)
	seedBoundaryObject(t, baseSP, objects.KindBacklogItem, "BLI-BIND-901", "Bind backlog item", "BLI for bind tests.", map[string]any{
		objects.FieldKeyStatus:   "planned",
		objects.FieldKeyGoalRefs: []string{"GOAL-CORE-001"},
	})
	seedBoundaryObject(t, baseSP, objects.KindTestCase, "TST-BIND-901", "Core bind test case", "Test case for bind tests.", nil)

	// 1. Flag parse error on raw command.
	require.Error(t, runBind(&cobra.Command{Use: "bind"}, nil, newBoundaryTestProcessor(t, root, baseSP)))

	// 2. LoadFromStorage error in runBind.
	failListSP := newBoundaryFailListStorage(baseSP, errors.New("list error"))
	var buf bytes.Buffer
	bindCmd := NewBindCmd()
	prepareCycle140Cmd(bindCmd, &buf)
	require.Error(t, runBind(bindCmd, nil, newBoundaryTestProcessor(t, root, failListSP)))

	// 3. executeExplicitBinding update failures (TC req update, TC bli update, REQ goal update).
	failUpdateSP := &boundaryMockStorage{
		ObjectStorageProvider: baseSP,
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			return errors.New("update failed")
		},
	}
	procFailUpdate := newBoundaryTestProcessor(t, root, failUpdateSP)
	require.Error(t, executeExplicitBinding(ctx, procFailUpdate, "TST-BIND-901", "REQ-BIND-901", "", "", false, bindCmd))
	require.Error(t, executeExplicitBinding(ctx, procFailUpdate, "TST-BIND-901", "", "", "BLI-BIND-901", false, bindCmd))
	require.NoError(t, executeExplicitBinding(ctx, procFailUpdate, "TST-BIND-901", "", "GOAL-CORE-001", "", true, bindCmd))
	// REQ update failure when TC already has REQ-BIND-901.
	require.NoError(t, baseSP.Update(ctx, secCtx, "TST-BIND-901", map[string]any{
		objects.FieldKeyRequirementRefs: []string{"REQ-BIND-901"},
	}))
	require.Error(t, executeExplicitBinding(ctx, procFailUpdate, "TST-BIND-901", "REQ-BIND-901", "GOAL-CORE-001", "", false, bindCmd))

	// 4. displayBindingAssistant with filterTCID, missing root object, and listActiveRequirementsAndGoals errors.
	state := &DashboardState{
		TestCaseOrder: []string{"TST-SKIP", "TST-BIND-901"},
		TestCases: map[string]*TestCaseModel{
			"TST-SKIP":     {ID: "TST-SKIP", Status: objects.ObjectStatusActive},
			"TST-BIND-901": {ID: "TST-BIND-901", Title: "Core", Status: objects.ObjectStatusActive, RequirementRefs: []string{"REQ-BIND-901"}, Lineage: &LineageChain{}},
		},
	}
	require.NoError(t, displayBindingAssistant(ctx, baseSP, secCtx, state, "TST-BIND-901", bindCmd))
	reqL, goalL := listActiveRequirementsAndGoals(ctx, failListSP, secCtx)
	assert.Empty(t, reqL.Objects)
	assert.Empty(t, goalL.Objects)

	// 5. executeAutoBinding with read/update errors and resolveRequirementsFromCriteria edge cases.
	require.Error(t, updateAndVerifyBoundObject(ctx, failUpdateSP, secCtx, "TST-BIND-901", map[string]any{}))
	assert.Nil(t, resolveRequirementsFromCriteria(ctx, baseSP, secCtx, []string{"", "CRIT-NONEXISTENT"}))
	reqs, via := resolveAutoBindRequirements(ctx, baseSP, secCtx, "Unmatched", map[string]any{}, nil)
	assert.Nil(t, reqs)
	assert.False(t, via)
	ranked := rankCandidates("core", []map[string]any{{objects.FieldKeyTitle: "NoID"}, {objects.FieldKeyID: "GOAL-LAUNCH-1", objects.FieldKeyTitle: "Launch"}})
	assert.Len(t, ranked, 1)

	state.TestCases["TST-UNBOUND"] = &TestCaseModel{ID: "TST-UNBOUND", Title: "Core", Status: objects.ObjectStatusActive}
	state.TestCaseOrder = append(state.TestCaseOrder, "TST-UNBOUND")
	require.NoError(t, executeAutoBinding(ctx, procFailUpdate, state, false, bindCmd))
}

func newBoundaryFailListStorage(base storage.ObjectStorageProvider, err error) storage.ObjectStorageProvider {
	return &boundaryMockStorage{
		ObjectStorageProvider: base,
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *testStorageQueryContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return nil, err
		},
	}
}

func TestTestBoundary_ImpactedRunDiscoverTUIPortAndHelpers(t *testing.T) {
	root, baseSP := setupCycle140TestProject(t)
	ctx := context.Background()
	proc := newBoundaryTestProcessor(t, root, baseSP)

	// 1. impacted.go: flag error, invalid --diff ref error, json/yaml dry-run, renderImpactedPlanTable branches.
	require.Error(t, executeTestImpactedCmd(&cobra.Command{Use: "impacted"}, proc))

	gitRoot := t.TempDir()
	initImpactedGitFixture(t, gitRoot)
	gitProc := newBoundaryTestProcessor(t, gitRoot, baseSP)
	for _, fmtVal := range []string{"json", "yaml"} {
		var buf bytes.Buffer
		impCmd := NewImpactedCmd()
		prepareCycle140Cmd(impCmd, &buf)
		require.NoError(t, impCmd.Flags().Set("diff", "HEAD"))
		require.NoError(t, impCmd.Flags().Set("dry-run", "true"))
		require.NoError(t, impCmd.Flags().Set("format", fmtVal))
		require.NoError(t, executeTestImpactedCmd(impCmd, gitProc))
	}
	var badBuf bytes.Buffer
	impBad := NewImpactedCmd()
	prepareCycle140Cmd(impBad, &badBuf)
	require.NoError(t, impBad.Flags().Set("diff", ""))
	require.Error(t, executeTestImpactedCmd(impBad, gitProc))

	var tblBuf bytes.Buffer
	renderImpactedPlanTable(&tblBuf, nil, false)
	renderImpactedPlanTable(&tblBuf, &testdiscovery.ImpactedRunResult{
		Plan: &testdiscovery.ImpactedRunPlan{
			DiffRef:          "HEAD",
			ExpandedFailOpen: true,
			FailOpenReason:   "go.mod changed",
		},
		Passed: []string{"pkg/a"},
		Failed: []string{"pkg/b"},
	}, false)
	assert.Contains(t, tblBuf.String(), "Failed: 1")

	// 2. run.go: parseTestRunOptions missing flags, list error, dry-run/test-run rendering, criteria filter.
	for _, missingFlag := range []string{"all", "dry-run", "verbose", "timeout", "criteria", "batch"} {
		rc := &cobra.Command{Use: "run"}
		for _, fn := range []string{"all", "dry-run", "verbose", "timeout", "criteria", "batch"} {
			if fn == missingFlag {
				continue
			}
			switch fn {
			case "timeout":
				rc.Flags().String(fn, "", "")
			case "criteria":
				rc.Flags().StringArray(fn, nil, "")
			default:
				rc.Flags().Bool(fn, false, "")
			}
		}
		_, _, err := parseTestRunOptions(rc)
		require.Error(t, err)
	}

	failListSP := newBoundaryFailListStorage(baseSP, errors.New("list failed"))
	_, _, err := resolveTargetTestCases(ctx, failListSP, pkgctx.NewSystemSecurityContext(), nil, true, false, nil)
	require.Error(t, err)

	var runBuf bytes.Buffer
	renderDryRunResult(&runBuf, "TST-1", &testrunner.TestRunResult{TotalCriteria: 0}, []string{"CRIT-X"})
	renderTestRunResult(&runBuf, "TST-1", &testrunner.TestRunResult{
		Status:        "failed",
		TotalCriteria: 0,
		CriteriaResults: []testrunner.CriterionRunResult{
			{CriterionID: "CRIT-1", Passed: false, ExitCode: 1, Stdout: "out line"},
		},
	}, testrunner.RunOptions{Verbose: true, CriteriaFilter: []string{"CRIT-X"}})
	assert.False(t, isRunnableTestCaseStatus(objects.ObjectStatusComplete))
	assert.True(t, testCaseMatchesCriteriaFilter(map[string]any{}, nil))
	assert.False(t, testCaseMatchesCriteriaFilter(map[string]any{}, []string{"CRIT-1"}))
}

func TestTestBoundary_DiscoverTUIPortAndCommandFlags(t *testing.T) {
	root, baseSP := setupCycle140TestProject(t)
	ctx := context.Background()

	// 1. discover.go: parseDiscoverOptions error, verbose render, sync error paths.
	_, err := parseDiscoverOptions(&cobra.Command{Use: "discover"})
	require.Error(t, err)
	require.Error(t, runDiscoverCmd(&cobra.Command{Use: "discover"}, nil, newBoundaryTestProcessor(t, root, baseSP)))

	var discBuf bytes.Buffer
	renderDiscoveredTargetsTable(&discBuf, root, []testdiscovery.DiscoveredTarget{
		{Language: "go", Path: "pkg/a_test.go", Line: 10, Function: "TestA", CriteriaRefs: []string{"CRIT-1"}, Tags: []string{"unit"}},
	}, time.Millisecond, true)
	assert.Contains(t, discBuf.String(), "Criteria: CRIT-1")

	errExistsSP := &boundaryMockStorage{
		ObjectStorageProvider: baseSP,
		existsFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (bool, error) {
			return false, errors.New("exists failed")
		},
	}
	syncDiscoveredTargetsToKernel(ctx, &discBuf, newBoundaryTestProcessor(t, root, errExistsSP), testdiscovery.NewEngine(), []testdiscovery.DiscoveredTarget{
		{Language: "", Path: "", Function: ""},
		{Language: "go", Path: "pkg/a_test.go", Line: 10, Function: "TestA"},
	})

	// 4. tui_port.go: LoadQADashboard broken lite data & scanAndPersistQADashboard nil storage / save failure.
	port := NewTUIPort()
	emptyRoot := t.TempDir()
	scanAndPersistQADashboard(ctx, NewDashboardStateWithProjectRoot(emptyRoot), emptyRoot, nil)

	litePath := LiteFilePath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(litePath), paths.DirPerm755))
	brokenLite := `{"schema_version":"1.0.0","materialized_at":"2026-12-25T00:00:00Z","test_cases":{"TST-BROKEN":{"id":"TST-BROKEN","title":"","status":"active"}},"test_case_order":["TST-BROKEN"]}`
	require.NoError(t, fileutil.WriteFile(litePath, []byte(brokenLite), paths.FilePerm644))
	_, err = port.LoadQADashboard(ctx, root, baseSP)
	require.NoError(t, err)

	// 5. identify_parallel, stream, check_contamination flag error paths.
	proc := newBoundaryTestProcessor(t, root, baseSP)
	require.Error(t, runIdentifyParallel(&cobra.Command{Use: "identify-parallel"}, nil, proc))
	require.Error(t, runTestStream(&cobra.Command{Use: "stream"}, nil, proc))
	require.Error(t, runCheckContamination(&cobra.Command{Use: "check-contamination"}, nil, proc))
}
