package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

type failingTestCaseListProvider struct {
	storage.ObjectStorageProvider
	failKind string
	err      error
}

func (f *failingTestCaseListProvider) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if filter.Kind == f.failKind {
		return nil, f.err
	}
	return f.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

type forwardCriterionRefsProvider struct {
	storage.ObjectStorageProvider
	critID          string
	testCaseIDs     []any
	hideTestCaseAll bool
}

func (p *forwardCriterionRefsProvider) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	obj, err := p.ObjectStorageProvider.Read(ctx, secCtx, id)
	if err != nil || id != p.critID {
		return obj, err
	}
	cloned := make(map[string]any, len(obj)+1)
	for k, v := range obj {
		cloned[k] = v
	}
	cloned[objects.FieldKeyTestCaseRefs] = p.testCaseIDs
	return cloned, nil
}

func (p *forwardCriterionRefsProvider) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if p.hideTestCaseAll && filter.Kind == objects.KindTestCase {
		return &storage.QueryResult{Objects: nil}, nil
	}
	return p.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func newIsolatedLifecycleTestStorage(t *testing.T) (string, storage.ObjectStorageProvider) {
	t.Helper()
	t.Setenv("ZQK_TEST_BYPASS_GITEVIDENCE", "1")
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	t.Setenv("ZQK_PROJECT_ROOT", proj.Root)
	return proj.Root, proj.FileStorage
}

func TestTryEmitForTestCasesContainingCriterion_IdempotentAndRequiresAllCriteriaTerminal(t *testing.T) {
	projectRoot, realStorage := newIsolatedLifecycleTestStorage(t)
	ctx := context.Background()
	sysCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	getStorage := func(string) (storage.ObjectStorageProvider, bool) { return realStorage, true }

	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "GOAL-IDEMP-001",
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyDescription: "Goal idempotent test",
		objects.FieldKeyStatus:      statusActive,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-IDEMP-1",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion idempotent check 1",
		objects.FieldKeyStatus:      statusComplete,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-IDEMP-2",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion idempotent check 2",
		objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:           "REQ-IDEMP-001",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyDescription:  "Req idempotent test",
		objects.FieldKeyStatus:       statusActive,
		objects.FieldKeyGoalRefs:     []any{"GOAL-IDEMP-001"},
		objects.FieldKeyCriteriaRefs: []any{"CRIT-IDEMP-1", "CRIT-IDEMP-2"},
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:                 "TST-IDEMP-001",
		objects.FieldKeyKind:               objects.KindTestCase,
		objects.FieldKeyDescription:        "Test idempotent test",
		objects.FieldKeyStatus:             statusActive,
		objects.FieldKeyRequirementRefs:    []any{"REQ-IDEMP-001"},
		objects.FieldKeyCriteriaRefs:       []any{"CRIT-IDEMP-1", "CRIT-IDEMP-2"},
		objects.FieldKeyRemainingOpenCount: 2,
	})

	// Simulate double-invocation for the same criterion (e.g., storage lifecycle hook + runner post-loop).
	TryEmitForTestCasesContainingCriterion(ctx, projectRoot, "CRIT-IDEMP-1", getStorage)
	TryEmitForTestCasesContainingCriterion(ctx, projectRoot, "CRIT-IDEMP-1", getStorage)

	tcObj, err := realStorage.Read(sysCtx, secCtx, "TST-IDEMP-001")
	if err != nil {
		t.Fatalf("read test_case: %v", err)
	}
	if tcObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("test_case must stay active while CRIT-IDEMP-2 is open, got %v", tcObj[objects.FieldKeyStatus])
	}
	if rem, ok := remainingOpenCountFrom(tcObj); !ok || rem != 1 {
		t.Fatalf("expected remaining_open_count=1 after idempotent reconciliation, got %d (ok=%v)", rem, ok)
	}

	reqObj, err := realStorage.Read(sysCtx, secCtx, "REQ-IDEMP-001")
	if err != nil {
		t.Fatalf("read requirement: %v", err)
	}
	if reqObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("requirement must stay active on partial pass, got %v", reqObj[objects.FieldKeyStatus])
	}
	goalObj, err := realStorage.Read(sysCtx, secCtx, "GOAL-IDEMP-001")
	if err != nil {
		t.Fatalf("read goal: %v", err)
	}
	if goalObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("goal must stay active on partial pass, got %v", goalObj[objects.FieldKeyStatus])
	}

	// Now complete CRIT-IDEMP-2 -> test_case, requirement, and goal cascade cleanly.
	bgCtx := pkgctx.WithLifecycleBreakGlass(sysCtx, "complete second criterion")
	if err := realStorage.Update(bgCtx, secCtx, "CRIT-IDEMP-2", map[string]any{objects.FieldKeyStatus: statusComplete}); err != nil {
		t.Fatalf("complete CRIT-IDEMP-2: %v", err)
	}
	TryEmitForTestCasesContainingCriterion(ctx, projectRoot, "CRIT-IDEMP-2", getStorage)

	tcObj, _ = realStorage.Read(sysCtx, secCtx, "TST-IDEMP-001")
	if tcObj[objects.FieldKeyStatus] != statusComplete {
		t.Fatalf("expected test_case complete after all criteria complete, got %v", tcObj[objects.FieldKeyStatus])
	}
	reqObj, _ = realStorage.Read(sysCtx, secCtx, "REQ-IDEMP-001")
	if reqObj[objects.FieldKeyStatus] != statusComplete {
		t.Fatalf("expected requirement complete after all criteria & test_cases complete, got %v", reqObj[objects.FieldKeyStatus])
	}
	goalObj, _ = realStorage.Read(sysCtx, secCtx, "GOAL-IDEMP-001")
	if goalObj[objects.FieldKeyStatus] != statusComplete {
		t.Fatalf("expected goal complete after requirement completes, got %v", goalObj[objects.FieldKeyStatus])
	}
}

func TestTryEmitForTestCasesContainingCriterion_ForwardTestCaseRefs(t *testing.T) {
	projectRoot, realStorage := newIsolatedLifecycleTestStorage(t)
	ctx := context.Background()
	sysCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	wrapped := &forwardCriterionRefsProvider{
		ObjectStorageProvider: realStorage,
		critID:                "CRIT-FWD-1",
		testCaseIDs:           []any{"TST-FWD-001"},
		hideTestCaseAll:       true,
	}
	getStorage := func(string) (storage.ObjectStorageProvider, bool) { return wrapped, true }

	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-FWD-1",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion forward ref test 1",
		objects.FieldKeyStatus:      statusComplete,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-FWD-2",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion forward ref test 2",
		objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:           "TST-FWD-001",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyDescription:  "Test case forward ref 1",
		objects.FieldKeyStatus:       statusActive,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-FWD-1", "CRIT-FWD-2"},
	})

	TryEmitForTestCasesContainingCriterion(ctx, projectRoot, "CRIT-FWD-1", getStorage)

	tcObj, err := realStorage.Read(sysCtx, secCtx, "TST-FWD-001")
	if err != nil {
		t.Fatalf("read TST-FWD-001: %v", err)
	}
	if tcObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("expected TST-FWD-001 active while CRIT-FWD-2 open, got %v", tcObj[objects.FieldKeyStatus])
	}
	if rem, ok := remainingOpenCountFrom(tcObj); !ok || rem != 1 {
		t.Fatalf("expected remaining_open_count=1 via forward test_case_refs, got %d (ok=%v)", rem, ok)
	}
}

func TestTryEmitAllCriteriaCompleteForRequirement_FailClosedOnListErrorAndForwardTestCaseRefs(t *testing.T) {
	projectRoot, realStorage := newIsolatedLifecycleTestStorage(t)
	ctx := context.Background()
	sysCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-REQ-FC-1",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion fail-closed check 1",
		objects.FieldKeyStatus:      statusComplete,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:          "TST-REQ-FC-OPEN",
		objects.FieldKeyKind:        objects.KindTestCase,
		objects.FieldKeyDescription: "Test case fail-closed open",
		objects.FieldKeyStatus:      statusActive,
	})
	mustCreateCASVisible(t, realStorage, sysCtx, secCtx, map[string]any{
		objects.FieldKeyID:           "REQ-REQ-FC-1",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyDescription:  "Requirement fail-closed check 1",
		objects.FieldKeyStatus:       statusActive,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-REQ-FC-1"},
	})

	// 1. Forward test_case_refs pointing to an open test_case must block requirement completion.
	wrappedForward := &forwardCriterionRefsProvider{
		ObjectStorageProvider: realStorage,
		critID:                "REQ-REQ-FC-1",
		testCaseIDs:           []any{"TST-REQ-FC-OPEN"},
	}
	getWrapped := func(string) (storage.ObjectStorageProvider, bool) { return wrappedForward, true }
	TryEmitAllCriteriaCompleteForRequirement(ctx, projectRoot, "REQ-REQ-FC-1", getWrapped)

	reqObj, _ := realStorage.Read(sysCtx, secCtx, "REQ-REQ-FC-1")
	if reqObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("expected REQ-REQ-FC-1 to stay active when forward test_case_refs is active, got %v", reqObj[objects.FieldKeyStatus])
	}

	// 2. Complete the forward test_case, then simulate provider.List(KindTestCase) failure -> must fail closed!
	bgCtx := pkgctx.WithLifecycleBreakGlass(sysCtx, "complete forward test case")
	if err := realStorage.Update(bgCtx, secCtx, "TST-REQ-FC-OPEN", map[string]any{objects.FieldKeyStatus: statusComplete}); err != nil {
		t.Fatalf("complete TST-REQ-FC-OPEN: %v", err)
	}
	failingProvider := &failingTestCaseListProvider{
		ObjectStorageProvider: realStorage,
		failKind:              objects.KindTestCase,
		err:                   errors.New("simulated list error"),
	}
	getFailing := func(string) (storage.ObjectStorageProvider, bool) { return failingProvider, true }
	TryEmitAllCriteriaCompleteForRequirement(ctx, projectRoot, "REQ-REQ-FC-1", getFailing)

	reqObj, _ = realStorage.Read(sysCtx, secCtx, "REQ-REQ-FC-1")
	if reqObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("expected REQ-REQ-FC-1 to stay active when List(KindTestCase) errors, got %v", reqObj[objects.FieldKeyStatus])
	}
}

func TestApplyDependencyRefEvent_RequirementAndGoalGatedOnAllChildren(t *testing.T) {
	projectRoot, realStorage := newIsolatedLifecycleTestStorage(t)
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.NewEventLogger(ctx)

	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "GOAL-GATE-MULTI",
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyDescription: "Goal gate multi",
		objects.FieldKeyStatus:      statusActive,
	})
	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-GATE-1",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion gate check 1",
		objects.FieldKeyStatus:      statusComplete,
	})
	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-GATE-2",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyDescription: "Criterion gate check 2",
		objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
	})
	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:           "REQ-GATE-1",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyDescription:  "Requirement gate check 1",
		objects.FieldKeyStatus:       statusActive,
		objects.FieldKeyGoalRefs:     []any{"GOAL-GATE-MULTI"},
		objects.FieldKeyCriteriaRefs: []any{"CRIT-GATE-1", "CRIT-GATE-2"},
	})
	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:           "REQ-GATE-2",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyDescription:  "Requirement gate check 2",
		objects.FieldKeyStatus:       statusActive,
		objects.FieldKeyGoalRefs:     []any{"GOAL-GATE-MULTI"},
		objects.FieldKeyCriteriaRefs: []any{"CRIT-GATE-1"},
	})
	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "TST-GATE-1",
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyDescription:     "Test gate 1",
		objects.FieldKeyStatus:          statusComplete,
		objects.FieldKeyRequirementRefs: []any{"REQ-GATE-1"},
		objects.FieldKeyCriteriaRefs:    []any{"CRIT-GATE-1"},
	})

	runSuffix := fmt.Sprintf("%d", time.Now().UnixNano())
	baseVer := time.Now().UTC()
	t.Cleanup(func() {
		dependencyEventStamps.Lock()
		delete(dependencyEventStamps.latest, "REQ-GATE-1")
		delete(dependencyEventStamps.latest, "GOAL-GATE-MULTI")
		dependencyEventStamps.Unlock()
	})

	// 1. Even if TST-GATE-1 sends test_case->complete shockwave to REQ-GATE-1, CRIT-GATE-2 is still open -> REQ-GATE-1 must NOT complete.
	applyDependencyRefEvent(ctx, logger, realStorage, DependencyRefEvent{
		ProjectRoot: projectRoot,
		EventID:     "evt-req-partial-" + runSuffix,
		Version:     baseVer.Add(1 * time.Nanosecond).Format(time.RFC3339Nano),
		TargetID:    "REQ-GATE-1",
		TriggerID:   "TST-GATE-1",
		TriggerKind: objects.KindTestCase,
		FromState:   statusActive,
		ToState:     statusComplete,
	})

	req1, _ := realStorage.Read(ctx, secCtx, "REQ-GATE-1")
	if req1[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("REQ-GATE-1 must NOT complete while CRIT-GATE-2 is open, got %v", req1[objects.FieldKeyStatus])
	}

	// 2. Completing REQ-GATE-2 while REQ-GATE-1 is still active must NOT complete GOAL-GATE-MULTI.
	bgCtx := pkgctx.WithLifecycleBreakGlass(ctx, "complete REQ-GATE-2 for goal multi-req test")
	mustCreateCASVisible(t, realStorage, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "TST-GATE-2",
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyDescription:     "Test gate 2",
		objects.FieldKeyStatus:          statusComplete,
		objects.FieldKeyRequirementRefs: []any{"REQ-GATE-2"},
		objects.FieldKeyCriteriaRefs:    []any{"CRIT-GATE-1"},
	})
	if err := realStorage.Update(bgCtx, secCtx, "REQ-GATE-2", map[string]any{objects.FieldKeyStatus: statusComplete}); err != nil {
		t.Fatalf("complete REQ-GATE-2: %v", err)
	}
	applyDependencyRefEvent(ctx, logger, realStorage, DependencyRefEvent{
		ProjectRoot: projectRoot,
		EventID:     "evt-goal-partial-" + runSuffix,
		Version:     baseVer.Add(2 * time.Nanosecond).Format(time.RFC3339Nano),
		TargetID:    "GOAL-GATE-MULTI",
		TriggerID:   "REQ-GATE-2",
		TriggerKind: objects.KindRequirement,
		FromState:   statusActive,
		ToState:     statusComplete,
	})

	goalObj, _ := realStorage.Read(ctx, secCtx, "GOAL-GATE-MULTI")
	if goalObj[objects.FieldKeyStatus] != statusActive {
		t.Fatalf("GOAL-GATE-MULTI must NOT complete while REQ-GATE-1 is active, got %v", goalObj[objects.FieldKeyStatus])
	}

	// 3. Complete CRIT-GATE-2 and REQ-GATE-1 -> now GOAL-GATE-MULTI completes!
	if err := realStorage.Update(bgCtx, secCtx, "CRIT-GATE-2", map[string]any{objects.FieldKeyStatus: statusComplete}); err != nil {
		t.Fatalf("complete CRIT-GATE-2: %v", err)
	}
	applyDependencyRefEvent(ctx, logger, realStorage, DependencyRefEvent{
		ProjectRoot: projectRoot,
		EventID:     "evt-req-complete-" + runSuffix,
		Version:     baseVer.Add(3 * time.Nanosecond).Format(time.RFC3339Nano),
		TargetID:    "REQ-GATE-1",
		TriggerID:   "TST-GATE-1",
		TriggerKind: objects.KindTestCase,
		FromState:   statusActive,
		ToState:     statusComplete,
	})
	req1, _ = realStorage.Read(ctx, secCtx, "REQ-GATE-1")
	if !strings.EqualFold(req1[objects.FieldKeyStatus].(string), statusComplete) {
		t.Fatalf("expected REQ-GATE-1 complete once all criteria & test_cases complete, got %v", req1[objects.FieldKeyStatus])
	}
	applyDependencyRefEvent(ctx, logger, realStorage, DependencyRefEvent{
		ProjectRoot: projectRoot,
		EventID:     "evt-goal-complete-" + runSuffix,
		Version:     baseVer.Add(4 * time.Nanosecond).Format(time.RFC3339Nano),
		TargetID:    "GOAL-GATE-MULTI",
		TriggerID:   "REQ-GATE-1",
		TriggerKind: objects.KindRequirement,
		FromState:   statusActive,
		ToState:     statusComplete,
	})
	goalObj, _ = realStorage.Read(ctx, secCtx, "GOAL-GATE-MULTI")
	if goalObj[objects.FieldKeyStatus] != statusComplete {
		t.Fatalf("expected GOAL-GATE-MULTI complete once all requirements complete, got %v", goalObj[objects.FieldKeyStatus])
	}
}
