package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

type faultStorageProvider struct {
	*mockStorageProvider
	fmu             sync.Mutex
	readErr         map[string]error
	readCount       map[string]int
	failReadAfter   map[string]int
	listErr         error
	listFailKind    string
	updateErr       error
	updateErrByID   map[string]error
	conflictLeft    map[string]int
	onUpdate        chan string
	onList          chan string
	extraListByKind map[string][]map[string]any
}

func newFaultStorageProvider() *faultStorageProvider {
	return &faultStorageProvider{
		mockStorageProvider: newMockStorageProvider(),
		readErr:             make(map[string]error),
		readCount:           make(map[string]int),
		failReadAfter:       make(map[string]int),
		updateErrByID:       make(map[string]error),
		conflictLeft:        make(map[string]int),
		extraListByKind:     make(map[string][]map[string]any),
	}
}

func (f *faultStorageProvider) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	f.fmu.Lock()
	f.readCount[id]++
	cnt := f.readCount[id]
	after, hasAfter := f.failReadAfter[id]
	err := f.readErr[id]
	f.fmu.Unlock()

	if err != nil {
		return nil, err
	}
	if hasAfter && cnt > after {
		return nil, errors.New("injected read error after N")
	}
	return f.mockStorageProvider.Read(ctx, secCtx, id)
}

func (f *faultStorageProvider) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	f.fmu.Lock()
	ch := f.onUpdate
	if left := f.conflictLeft[id]; left > 0 {
		f.conflictLeft[id] = left - 1
		f.fmu.Unlock()
		return storage.ErrVersionConflict
	}
	err := f.updateErrByID[id]
	if err == nil {
		err = f.updateErr
	}
	f.fmu.Unlock()

	if ch != nil {
		ch <- id
	}
	if err != nil {
		return err
	}
	return f.mockStorageProvider.Update(ctx, secCtx, id, updates)
}

func (f *faultStorageProvider) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	f.fmu.Lock()
	ch := f.onList
	err := f.listErr
	failKind := f.listFailKind
	extra := f.extraListByKind[filter.Kind]
	f.fmu.Unlock()

	if ch != nil {
		ch <- filter.Kind
	}
	if err != nil && (failKind == "" || failKind == filter.Kind) {
		return nil, err
	}
	res, listErr := f.mockStorageProvider.List(ctx, secCtx, storageCtx, filter)
	if listErr != nil {
		return nil, listErr
	}
	if len(extra) > 0 {
		res.Objects = append(res.Objects, extra...)
	}
	return res, nil
}

func TestDependencyPropagationHandleAndPreconditions_Boundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := logging.NewEventLogger(ctx)
	root := t.TempDir()
	fp := newFaultStorageProvider()

	// HandleEvent handles missing version/timestamp/operationID and missing storage provider.
	subMissing := NewDependencyPropagationSubscriber(func(string) (storage.ObjectStorageProvider, bool) { return nil, false })
	require.NoError(t, subMissing.HandleEvent(&coordination.OperationalEvent{
		Metadata: map[string]any{
			dependencyEventProjectRootKey: root,
			objects.FieldKeyTargetID:      "PRI-MISS-1",
			dependencyEventTriggerIDKey:   "BLI-1",
		},
	}))

	// applyDependencyRefEvent: unreadable target, non-status-reactive target, terminal->non-terminal re-entry.
	applyDependencyRefEvent(ctx, logger, fp, DependencyRefEvent{ProjectRoot: root, TargetID: "PRI-ABSENT", TriggerID: "BLI-1"})
	fp.add(map[string]any{objects.FieldKeyID: "CUST-1", objects.FieldKeyKind: "unknown_non_reactive_kind", objects.FieldKeyStatus: "open"})
	applyDependencyRefEvent(ctx, logger, fp, DependencyRefEvent{ProjectRoot: root, TargetID: "CUST-1", TriggerID: "BLI-1"})

	fp.add(map[string]any{
		objects.FieldKeyID:                 "PRI-REENTER",
		objects.FieldKeyKind:               objects.KindPriorityPlan,
		objects.FieldKeyStatus:             statusInProgress,
		objects.FieldKeyRemainingOpenCount: 1,
	})
	applyDependencyRefEvent(ctx, logger, fp, DependencyRefEvent{
		ProjectRoot: root,
		TargetID:    "PRI-REENTER",
		TriggerID:   "BLI-RE-1",
		TriggerKind: objects.KindBacklogItem,
		FromState:   statusComplete,
		ToState:     statusInProgress,
	})
	rePlan, err := fp.Read(ctx, pkgctx.NewSystemSecurityContext(), "PRI-REENTER")
	require.NoError(t, err)
	assert.Equal(t, 2, rePlan[objects.FieldKeyRemainingOpenCount])

	// statusReactiveCompletionPreconditionsMet returns true immediately when target status != complete.
	assert.True(t, statusReactiveCompletionPreconditionsMet(ctx, logger, fp, map[string]any{}, objects.KindGoal, DependencyRefEvent{}, map[string]any{
		objects.FieldKeyStatus: statusInProgress,
	}))

	// goalLinkedRequirementsComplete negative boundaries, archived req, and criteria_refs.
	assert.False(t, goalLinkedRequirementsComplete(ctx, nil, nil, DependencyRefEvent{}))
	assert.False(t, goalLinkedRequirementsComplete(ctx, fp, map[string]any{}, DependencyRefEvent{}))
	assert.False(t, goalLinkedRequirementsComplete(ctx, fp, map[string]any{}, DependencyRefEvent{TargetID: "GOAL-EMPTY"}))

	fp.listErr = errors.New("list boom")
	assert.False(t, goalLinkedRequirementsComplete(ctx, fp, map[string]any{objects.FieldKeyID: "GOAL-LIST-ERR"}, DependencyRefEvent{}))
	fp.listErr = nil

	fp.add(map[string]any{objects.FieldKeyID: "REQ-ARCH", objects.FieldKeyKind: objects.KindRequirement, objects.FieldKeyStatus: objects.ObjectStatusArchived})
	fp.add(map[string]any{objects.FieldKeyID: "CRIT-G1", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: objects.ObjectStatusComplete})
	assert.False(t, goalLinkedRequirementsComplete(ctx, fp, map[string]any{
		objects.FieldKeyID:              "GOAL-MISS-REQ",
		objects.FieldKeyRequirementRefs: []any{"REQ-DOES-NOT-EXIST"},
	}, DependencyRefEvent{}))
	assert.True(t, goalLinkedRequirementsComplete(ctx, fp, map[string]any{
		objects.FieldKeyID:              "GOAL-ARCH-REQ",
		objects.FieldKeyRequirementRefs: []any{"REQ-ARCH"},
		objects.FieldKeyCriteriaRefs:    []any{"CRIT-G1"},
	}, DependencyRefEvent{}))

	// Direct guard rails on dependency helpers.
	EmitDependencyRefEvents("", objects.KindBacklogItem, "BLI-1", "a", "b", nil)
	ApplyDependencyRefEvents(ctx, logger, nil, root, objects.KindBacklogItem, "BLI-1", "a", "b", nil)
	assert.Empty(t, dependencyRefTargetIDs("BLI-1", map[string]any{objects.FieldKeyPriorityPlanRef: "BLI-1"}))
	assert.False(t, reserveDependencyEvent(DependencyRefEvent{EventID: "ev-bad-ver", Version: "not-a-timestamp", TargetID: "T1", TriggerID: "R1"}))
	assert.False(t, backlogItemStatusReadyOrLaterForLock("unknown_custom_status_xyz"))
	_, ok := statusReactiveUpdates("unknown_kind_xyz", "a", "b", "c", "d")
	assert.False(t, ok)
	_, ok = autoCompleteUpdates("unknown_kind_xyz", "a")
	assert.False(t, ok)
	u, ok := shockwaveUpdatesFromTransitions([]objects.Transition{
		{
			Auto:              true,
			From:              "active",
			To:                "in_progress",
			OnDependentStatus: &objects.DependentStatusTrigger{Kind: objects.KindBacklogItem, To: objects.StringOrSlice{"in_progress"}},
			SideEffects:       []objects.TransitionSideEffect{{Clear: "  "}, {Clear: "active_order"}},
		},
	}, "active", "", "in_progress")
	assert.True(t, ok)
	assert.Equal(t, storage.FieldUnset, u["active_order"])
}

func TestDependencyPropagationShockwaveErrorsAndMembership_Boundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := logging.NewEventLogger(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()
	root := t.TempDir()
	fp := newFaultStorageProvider()

	// applyPriorityPlanDependencyRef with empty TriggerKind and List failure in ready-or-later check.
	fp.listErr = errors.New("ready scan failed")
	applyPriorityPlanDependencyRef(ctx, logger, fp, secCtx, DependencyRefEvent{
		ProjectRoot: root, TargetID: "PRI-ERR", TriggerID: "BLI-1", FromState: "planned", ToState: statusInProgress,
	}, statusActive)
	applyOccupancyExecutionLock(ctx, logger, fp, secCtx, DependencyRefEvent{
		ProjectRoot: root, TargetID: "PRI-ERR", TriggerID: "BLI-1",
	}, statusActive)
	fp.listErr = nil

	// commitStatusReactive: Update failure releases stamp; stale/duplicate reservation is ignored.
	ver := zqktime.NowRFC3339NanoUTC()
	fp.add(map[string]any{objects.FieldKeyID: "GOAL-UPD", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: statusActive})
	fp.updateErrByID["GOAL-UPD"] = errors.New("update fail")
	evGoal := DependencyRefEvent{ProjectRoot: root, EventID: "ev-goal-upd-" + ver, Version: ver, TargetID: "GOAL-UPD", TriggerID: "REQ-1"}
	commitStatusReactive(ctx, logger, fp, secCtx, evGoal, objects.KindGoal, statusActive, map[string]any{objects.FieldKeyStatus: statusComplete})
	delete(fp.updateErrByID, "GOAL-UPD")
	commitStatusReactive(ctx, logger, fp, secCtx, evGoal, objects.KindGoal, statusActive, map[string]any{objects.FieldKeyStatus: statusComplete})
	commitStatusReactive(ctx, logger, fp, secCtx, evGoal, objects.KindGoal, statusActive, map[string]any{objects.FieldKeyStatus: statusComplete})

	// MaybeExecutionLockPlan: read failure on initial read and post-lock read.
	assert.False(t, MaybeExecutionLockPlan(ctx, logger, fp, root, "PRI-NO-EXIST"))
	fp.add(map[string]any{objects.FieldKeyID: "PRI-POST-FAIL", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive})
	fp.add(map[string]any{objects.FieldKeyID: "BLI-PF-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: statusInProgress, objects.FieldKeyPriorityPlanRef: "PRI-POST-FAIL"})
	fp.failReadAfter["PRI-POST-FAIL"] = 2
	assert.False(t, MaybeExecutionLockPlan(ctx, logger, fp, root, "PRI-POST-FAIL"))
	delete(fp.failReadAfter, "PRI-POST-FAIL")

	// commitPriorityPlanShockwave: duplicate event + update error.
	verPlan := zqktime.NowRFC3339NanoUTC()
	evPlan := DependencyRefEvent{ProjectRoot: root, EventID: "ev-pri-dup-" + verPlan, Version: verPlan, TargetID: "PRI-DUP", TriggerID: "BLI-DUP"}
	assert.True(t, reserveDependencyEvent(evPlan))
	commitPriorityPlanShockwave(ctx, logger, fp, secCtx, evPlan, statusActive, map[string]any{objects.FieldKeyStatus: statusInProgress})

	// applyOpenCountableLastChild: consume error, unset count, duplicate reservation, and Update failure.
	fp.add(map[string]any{objects.FieldKeyID: "PRI-UNSET", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusInProgress})
	assert.False(t, applyOpenCountableLastChild(ctx, logger, fp, secCtx, DependencyRefEvent{ProjectRoot: root, TargetID: "PRI-UNSET", TriggerID: "BLI-1"}, objects.KindPriorityPlan, statusInProgress))

	fp.add(map[string]any{objects.FieldKeyID: "PRI-DEC-ERR", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusInProgress, objects.FieldKeyRemainingOpenCount: 1})
	fp.updateErrByID["PRI-DEC-ERR"] = errors.New("cas dec fail")
	assert.False(t, applyOpenCountableLastChild(ctx, logger, fp, secCtx, DependencyRefEvent{ProjectRoot: root, TargetID: "PRI-DEC-ERR", TriggerID: "BLI-1"}, objects.KindPriorityPlan, statusInProgress))
	delete(fp.updateErrByID, "PRI-DEC-ERR")

	// ApplyPlanChildMembershipRemoved: nil args, missing plan, shovel-ready with remaining > 0, and commitMembershipTransition error.
	ApplyPlanChildMembershipRemoved(ctx, logger, nil, root, "PRI-1", "BLI-1")
	ApplyPlanChildMembershipRemoved(ctx, logger, fp, root, "PRI-MISSING", "BLI-1")
	fp.add(map[string]any{objects.FieldKeyID: "PRI-SHOVEL", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive})
	fp.add(map[string]any{objects.FieldKeyID: "BLI-SH-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: "planned", objects.FieldKeyPriorityPlanRef: "PRI-SHOVEL"})
	fp.add(map[string]any{objects.FieldKeyID: "BLI-SH-2", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: "planned", objects.FieldKeyPriorityPlanRef: "PRI-SHOVEL"})
	ApplyPlanChildMembershipRemoved(ctx, logger, fp, root, "PRI-SHOVEL", "BLI-SH-1")

	fp.add(map[string]any{objects.FieldKeyID: "PRI-GROOM-UNSET", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusGrooming})
	ApplyPlanChildMembershipRemoved(ctx, logger, fp, root, "PRI-GROOM-UNSET", "BLI-X")

	fp.updateErrByID["PRI-SHOVEL"] = errors.New("membership update fail")
	verMem := zqktime.NowRFC3339NanoUTC()
	evMem := DependencyRefEvent{ProjectRoot: root, EventID: "ev-mem-1-" + verMem, Version: verMem, TargetID: "PRI-SHOVEL", TriggerID: "BLI-SH-2"}
	commitMembershipTransition(ctx, logger, fp, secCtx, evMem, objects.KindPriorityPlan, statusActive, statusGrooming, map[string]any{objects.FieldKeyStatus: statusGrooming})
	delete(fp.updateErrByID, "PRI-SHOVEL")
	assert.True(t, reserveDependencyEvent(evMem))
	commitMembershipTransition(ctx, logger, fp, secCtx, evMem, objects.KindPriorityPlan, statusActive, statusGrooming, map[string]any{objects.FieldKeyStatus: statusGrooming})
}

func TestRemainingOpenCountCASAndSeeding_Boundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	fp := newFaultStorageProvider()

	fp.add(map[string]any{
		objects.FieldKeyID:                 "PRI-CAS-1",
		objects.FieldKeyKind:               objects.KindPriorityPlan,
		objects.FieldKeyStatus:             statusInProgress,
		objects.FieldKeyRemainingOpenCount: 2,
		objects.FieldKeyUpdatedAt:          "2026-01-01T00:00:00Z",
	})

	// Exhaust CAS retries via ErrVersionConflict.
	fp.conflictLeft["PRI-CAS-1"] = remainingOpenCASRetries + 2
	_, err := casDecrementRemainingOpenCount(ctx, fp, secCtx, "PRI-CAS-1")
	require.ErrorIs(t, err, storage.ErrVersionConflict)

	// Non-conflict error propagates out of consumeOpenChild.
	fp.conflictLeft["PRI-CAS-1"] = 0
	fp.updateErrByID["PRI-CAS-1"] = errors.New("disk full")
	_, handled, err := consumeOpenChild(ctx, fp, secCtx, DependencyRefEvent{TargetID: "PRI-CAS-1"})
	require.Error(t, err)
	assert.False(t, handled)
	delete(fp.updateErrByID, "PRI-CAS-1")

	// SeedRemainingOpenCountFromMembers: nil/empty, read error, test_case missing criterion, priority_plan list error & terminal child.
	require.NoError(t, SeedRemainingOpenCountFromMembers(ctx, nil, "PRI-1", false))
	require.Error(t, SeedRemainingOpenCountFromMembers(ctx, fp, "PRI-NO-SUCH", false))

	fp.add(map[string]any{
		objects.FieldKeyID:           "TST-SEED-1",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-MISSING-SEED"},
	})
	require.NoError(t, SeedRemainingOpenCountFromMembers(ctx, fp, "TST-SEED-1", true))
	tcObj, err := fp.Read(ctx, secCtx, "TST-SEED-1")
	require.NoError(t, err)
	assert.Equal(t, 1, tcObj[objects.FieldKeyRemainingOpenCount])

	fp.add(map[string]any{objects.FieldKeyID: "PRI-SEED-ERR", objects.FieldKeyKind: objects.KindPriorityPlan})
	fp.listErr = errors.New("seed list boom")
	require.Error(t, SeedRemainingOpenCountFromMembers(ctx, fp, "PRI-SEED-ERR", true))
	fp.listErr = nil

	fp.extraListByKind[objects.KindBacklogItem] = []map[string]any{{objects.FieldKeyID: "", objects.FieldKeyKind: objects.KindBacklogItem}}
	fp.add(map[string]any{objects.FieldKeyID: "BLI-TERM-SEED", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: statusComplete, objects.FieldKeyPriorityPlanRef: "PRI-SEED-ERR"})
	require.NoError(t, SeedRemainingOpenCountFromMembers(ctx, fp, "PRI-SEED-ERR", true))

	// NoteOpenCountableMemberEntered falls back to SeedRemainingOpenCountFromMembers when unset.
	fp.add(map[string]any{objects.FieldKeyID: "PRI-FALLBACK", objects.FieldKeyKind: objects.KindPriorityPlan})
	fp.add(map[string]any{objects.FieldKeyID: "BLI-FB-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: "planned", objects.FieldKeyPriorityPlanRef: "PRI-FALLBACK"})
	NoteOpenCountableMemberEntered(ctx, fp, "PRI-FALLBACK")
	fbPlan, err := fp.Read(ctx, secCtx, "PRI-FALLBACK")
	require.NoError(t, err)
	assert.Equal(t, 1, fbPlan[objects.FieldKeyRemainingOpenCount])

	// EmitTrustedRemainingOpenDrained handles WAL creation failure when projectRoot is a regular file.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	EmitTrustedRemainingOpenDrained(blocker, "PRI-1")
}

func TestCriterionEvaluationAndEmission_ErrorBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()
	fp := newFaultStorageProvider()
	getStorage := func(string) (storage.ObjectStorageProvider, bool) { return fp, true }
	noStorage := func(string) (storage.ObjectStorageProvider, bool) { return nil, false }

	// completeObjectWithUpdatesAndEmitShockwaves update error & post-update read error.
	fp.add(map[string]any{objects.FieldKeyID: "MIL-ERR", objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyStatus: statusActive})
	fp.updateErrByID["MIL-ERR"] = errors.New("upd fail")
	_, ok := completeObjectWithUpdatesAndEmitShockwaves(ctx, fp, root, objects.KindMilestone, "MIL-ERR", statusActive, "test", nil)
	assert.False(t, ok)
	delete(fp.updateErrByID, "MIL-ERR")
	fp.readErr["MIL-ERR"] = errors.New("post read fail")
	_, ok = completeObjectWithUpdatesAndEmitShockwaves(ctx, fp, root, objects.KindMilestone, "MIL-ERR", statusActive, "test", nil)
	assert.False(t, ok)
	delete(fp.readErr, "MIL-ERR")

	// forEachObjectContainingCriterion, TryEmit* negative guards.
	forEachObjectContainingCriterion(ctx, root, "", objects.KindMilestone, getStorage, func(string) {})
	forEachObjectContainingCriterion(ctx, root, "CRIT-1", objects.KindMilestone, noStorage, func(string) {})
	fp.listErr = errors.New("list fail")
	forEachObjectContainingCriterion(ctx, root, "CRIT-1", objects.KindMilestone, getStorage, func(string) {})
	_, found := collectTestCasesForCriterion(ctx, fp, "CRIT-NONE")
	assert.False(t, found)
	fp.listErr = nil

	TryEmitAllCriteriaCompleteForMilestone(ctx, root, "MIL-MISSING", getStorage)
	fp.add(map[string]any{objects.FieldKeyID: "BLI-WRONG-KIND", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: statusInProgress})
	TryEmitAllCriteriaCompleteForMilestone(ctx, root, "BLI-WRONG-KIND", getStorage)
	TryEmitAllCriteriaCompleteForMilestone(ctx, root, "MIL-ERR", getStorage)
	TryEmitAllAcceptanceCriteriaMetForBacklogItem(ctx, root, "BLI-MISSING", getStorage)
	TryEmitAllAcceptanceCriteriaMetForBacklogItem(ctx, root, "BLI-WRONG-KIND", getStorage)
	TryEmitAllBacklogItemsCompleteForMilestone(ctx, root, "MIL-MISSING", getStorage)
	fp.add(map[string]any{objects.FieldKeyID: "BLI-OPEN-M", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: statusInProgress, objects.FieldKeyMilestoneRef: "MIL-ERR"})
	TryEmitAllBacklogItemsCompleteForMilestone(ctx, root, "MIL-ERR", getStorage)

	// TryEmitForTestCasesContainingCriterion edge cases: no storage, no test cases, blank/term/empty-crit/update-err.
	TryEmitForTestCasesContainingCriterion(ctx, root, "CRIT-1", noStorage)
	fp.add(map[string]any{objects.FieldKeyID: "CRIT-EMPTY-TC", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: statusComplete})
	TryEmitForTestCasesContainingCriterion(ctx, root, "CRIT-EMPTY-TC", getStorage)
	fp.add(map[string]any{objects.FieldKeyID: "TST-TERM", objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: statusComplete, objects.FieldKeyCriteriaRefs: []any{"CRIT-EDGE"}})
	fp.add(map[string]any{objects.FieldKeyID: "TST-NOCRIT", objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: statusActive})
	fp.add(map[string]any{objects.FieldKeyID: "TST-UPD-ERR", objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: statusActive, objects.FieldKeyCriteriaRefs: []any{"CRIT-EDGE"}})
	fp.add(map[string]any{objects.FieldKeyID: "CRIT-EDGE", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: statusComplete, objects.FieldKeyTestCaseRefs: []any{" ", "TST-TERM", "TST-TERM", "TST-NOCRIT", "TST-UPD-ERR"}})
	fp.extraListByKind[objects.KindTestCase] = []map[string]any{{objects.FieldKeyID: "", objects.FieldKeyKind: objects.KindTestCase}}
	fp.updateErrByID["TST-UPD-ERR"] = errors.New("open count update fail")
	TryEmitForTestCasesContainingCriterion(ctx, root, "CRIT-EDGE", getStorage)
	delete(fp.updateErrByID, "TST-UPD-ERR")
	delete(fp.extraListByKind, objects.KindTestCase)

	// EvaluateRequirementCompletionReady & collectTestCaseIDsForRequirement & isTestCaseStatusCompleteOrArchived.
	assert.False(t, EvaluateRequirementCompletionReady(ctx, nil, nil, "", ""))
	TryEmitAllCriteriaCompleteForRequirement(ctx, root, "REQ-MISSING", getStorage)
	fp.add(map[string]any{objects.FieldKeyID: "MIL-COMP-REQ", objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyStatus: statusComplete})
	assert.True(t, EvaluateRequirementCompletionReady(ctx, fp, map[string]any{objects.FieldKeyMilestoneRef: "MIL-COMP-REQ"}, "", ""))

	fp.add(map[string]any{objects.FieldKeyID: "TST-ARCH", objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: objects.ObjectStatusArchived})
	fp.add(map[string]any{objects.FieldKeyID: "CRIT-R1", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: statusComplete, objects.FieldKeyTestCaseRefs: []any{"TST-ARCH"}})
	assert.True(t, EvaluateRequirementCompletionReady(ctx, fp, map[string]any{
		objects.FieldKeyID:           "REQ-ARCH-TC",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-R1"},
	}, "", ""))
	ids, listedOK := collectTestCaseIDsForRequirement(ctx, fp, map[string]any{objects.FieldKeyID: ""}, []string{" ", "CRIT-R1"}, "")
	assert.True(t, listedOK)
	assert.Contains(t, ids, "TST-ARCH")
	assert.False(t, EvaluateRequirementCompletionReady(ctx, fp, map[string]any{
		objects.FieldKeyID:           "REQ-MISS-TC",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-R1"},
		objects.FieldKeyTestCaseRefs: []any{"TST-UNREADABLE"},
	}, "", ""))

	fp.listErr = errors.New("crit tc list fail")
	fp.listFailKind = objects.KindTestCase
	_, listed := collectTestCaseIDsForRequirement(ctx, fp, map[string]any{objects.FieldKeyID: ""}, []string{"CRIT-R1"}, "")
	assert.False(t, listed)
}

func waitChanString(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async storage callback")
		return ""
	}
}

func TestComputeHooks_EffortUnplannedAndPromoterBoundaries(t *testing.T) {
	// Non-parallel: clears ZQK_PROJECT_ROOT/ZQK_TEST_ROOT so SignTestCaseCompletion fails deterministically.
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	fp := newFaultStorageProvider()

	fp.add(map[string]any{
		objects.FieldKeyID:            "BLI-HOOK-1",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyMilestoneRefs: []any{"MIL-1"},
	})
	updates := map[string]any{
		objects.FieldKeyEstimatedEffort: "4h",
		objects.FieldKeyActualEffort:    "2h",
	}
	ApplyComputeHooks(ctx, fp, secCtx, TransitionRequest{Kind: objects.KindBacklogItem, ID: "BLI-HOOK-1", ToStatus: statusComplete}, updates)
	assert.Contains(t, updates, objects.FieldKeyEffortVariance)

	fp.add(map[string]any{
		objects.FieldKeyID:              "BLI-HOOK-2",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyMilestoneRefs:   []string{"MIL-1"},
		objects.FieldKeyPriorityPlanRef: "PRI-1",
	})
	ApplyComputeHooks(ctx, fp, secCtx, TransitionRequest{Kind: objects.KindBacklogItem, ID: "BLI-HOOK-2", ToStatus: statusInProgress}, map[string]any{})

	// Async: unlinked BLI already tagged unplanned_work, and unlinked BLI hitting Update error.
	fp.add(map[string]any{objects.FieldKeyID: "BLI-TAGGED", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyTags: []any{"unplanned_work"}})
	ApplyComputeHooks(ctx, fp, secCtx, TransitionRequest{Kind: objects.KindBacklogItem, ID: "BLI-TAGGED", ToStatus: statusInProgress}, map[string]any{})

	updCh := make(chan string, 8)
	fpAsync := newFaultStorageProvider()
	fpAsync.onUpdate = updCh
	fpAsync.updateErr = errors.New("async update fail")
	fpAsync.add(map[string]any{objects.FieldKeyID: "BLI-UNPLANNED", objects.FieldKeyKind: objects.KindBacklogItem})
	ApplyComputeHooks(ctx, fpAsync, secCtx, TransitionRequest{Kind: objects.KindBacklogItem, ID: "BLI-UNPLANNED", ToStatus: statusInProgress}, map[string]any{})
	assert.Equal(t, "BLI-UNPLANNED", waitChanString(t, updCh))

	// Async: test_case verification_ready read failure + update failure.
	ApplyComputeHooks(ctx, fpAsync, secCtx, TransitionRequest{Kind: objects.KindTestCase, ID: "TST-MISSING-VERIFY", ToStatus: "verification_ready"}, map[string]any{})
	assert.Equal(t, "TST-MISSING-VERIFY", waitChanString(t, updCh))

	// Async: priority_plan complete active_order promoter list failure and mixed numeric types + update failure.
	listCh := make(chan string, 4)
	fpListErr := newFaultStorageProvider()
	fpListErr.onList = listCh
	fpListErr.listErr = errors.New("promoter list fail")
	ApplyComputeHooks(ctx, fpListErr, secCtx, TransitionRequest{Kind: objects.KindPriorityPlan, ID: "PRI-DONE-1", ToStatus: statusComplete}, map[string]any{})
	assert.Equal(t, objects.KindPriorityPlan, waitChanString(t, listCh))

	fpAsync.add(map[string]any{objects.FieldKeyID: "", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive, "active_order": 2})
	fpAsync.add(map[string]any{objects.FieldKeyID: "PRI-I64", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive, "active_order": int64(3)})
	fpAsync.add(map[string]any{objects.FieldKeyID: "PRI-F64", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive, "active_order": float64(4)})
	fpAsync.add(map[string]any{objects.FieldKeyID: "PRI-BAD", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive, "active_order": "nan"})
	ApplyComputeHooks(ctx, fpAsync, secCtx, TransitionRequest{Kind: objects.KindPriorityPlan, ID: "PRI-DONE-2", ToStatus: statusComplete}, map[string]any{})
	seenPromoted := map[string]bool{waitChanString(t, updCh): true, waitChanString(t, updCh): true}
	assert.True(t, seenPromoted["PRI-I64"])
	assert.True(t, seenPromoted["PRI-F64"])
}

func TestEventWALAndListener_TailPollAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	root := t.TempDir()

	// TailCursor nil receiver, nonexistent path, and large (>64KB) WAL clamping.
	var nilWAL *LifecycleEventWAL
	assert.Equal(t, int64(0), nilWAL.TailCursor().Offset)

	wal, err := NewLifecycleEventWAL(root)
	require.NoError(t, err)
	largePad := strings.Repeat("p", 2048)
	for i := 0; i < 40; i++ {
		require.NoError(t, wal.Append(&LifecycleEvent{
			EventType: EventTypeStatusTransition,
			Kind:      objects.KindBacklogItem,
			ID:        "BLI-LARGE",
			Scope:     map[string]string{"pad": largePad},
		}))
	}
	require.NoError(t, wal.Sync())
	tc := wal.TailCursor()
	assert.Greater(t, tc.Offset, int64(maxLifecycleWALLineSize))
	assert.Equal(t, int64(40), tc.Seq)

	// PollLifecycleWAL invokes onEvent + onBatchComplete and stops cleanly on ctx cancel.
	pollCtx, pollCancel := context.WithCancel(ctx)
	var batchDone bool
	PollLifecycleWAL(pollCtx, root, 5*time.Millisecond, func(ev *LifecycleEvent) {
		assert.NotNil(t, ev)
	}, func() {
		batchDone = true
		pollCancel()
	})
	assert.True(t, batchDone)

	// ReplayFromCursor skips malformed JSON lines via unmarshal error path; TailCursor on removed WAL returns zero.
	require.NoError(t, fileutil.WriteStandardFile(wal.Path(), []byte("{broken-json\n")))
	seenBroken := 0
	require.NoError(t, wal.ReplayFrom(0, func(*LifecycleEvent) error {
		seenBroken++
		return nil
	}))
	assert.Equal(t, 0, seenBroken)
	require.NoError(t, wal.Close())
	require.NoError(t, fileutil.Remove(wal.Path()))
	assert.Equal(t, int64(0), wal.TailCursor().Offset)

	// Listener: RegisterWaker on nil map, loadCheckpoint non-NotExist error (dir), waker error path.
	wakerDone := make(chan struct{}, 1)
	l := &Listener{
		projectRoot:    root,
		checkpointPath: root,
		satisfied:      make(map[string]struct{}),
		fired:          make(map[string]struct{}),
	}
	l.RegisterWaker(NewFuncCallbackWaker("err-cb", func(context.Context, *LifecycleEvent) error {
		wakerDone <- struct{}{}
		return errors.New("callback error")
	}))
	require.Error(t, l.loadCheckpoint())
	require.NoError(t, l.processEvent(&LifecycleEvent{EventType: EventTypeSchedulerCallback, ID: "JOB-ERR"}))
	<-wakerDone
}

func TestWALReconcileAndMembrane_FailClosedBoundaries(t *testing.T) {
	t.Parallel()

	recRoot := t.TempDir()
	t.Cleanup(func() {
		assert.NoError(t, CloseLifecycleWAL(recRoot))
		InvalidateWALStatusCache(recRoot)
	})
	casDir := filepath.Join(recRoot, "cas")
	require.NoError(t, fileutil.MkdirAll(casDir, paths.DirPerm755))
	validBody := []byte("id: BLI-REC-1\nkind: backlog_item\nstatus: planned\n")
	hash := storage.CalculateSHA256Hash(validBody)
	unmappedPath := filepath.Join(casDir, "unmapped.yaml")
	require.NoError(t, fileutil.WriteStandardFile(unmappedPath, validBody))

	otherBody := []byte("id: BLI-OTHER\nkind: backlog_item\nstatus: validated\n")
	otherHash := storage.CalculateSHA256Hash(otherBody)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(casDir, otherHash+".yaml"), otherBody))

	cas := storage.NewContentAddressableStorage(casDir, objects.KindBacklogItem)
	require.NoError(t, cas.GetIndex().SetMapping("BLI-OTHER", otherHash))
	require.NoError(t, cas.GetIndex().Save())

	// Missing index mapping in active CAS dir fails closed.
	elig, err := CanReconcileWALMismatch(recRoot, objects.KindBacklogItem, "BLI-REC-1", unmappedPath)
	require.NoError(t, err)
	assert.Contains(t, elig.Reason, "not mapped")

	// Stale/mismatched index hash (pointing at an existing alternate blob) fails closed.
	blobPath := filepath.Join(casDir, hash+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(blobPath, validBody))
	require.NoError(t, cas.GetIndex().SetMapping("BLI-REC-1", otherHash))
	require.NoError(t, cas.GetIndex().Save())
	elig, err = CanReconcileWALMismatch(recRoot, objects.KindBacklogItem, "BLI-REC-1", blobPath)
	require.NoError(t, err)
	assert.Contains(t, elig.Reason, "does not match active CAS index hash")

	// Matching index proceeds to WAL check ("no lifecycle WAL entry").
	require.NoError(t, cas.GetIndex().SetMapping("BLI-REC-1", hash))
	require.NoError(t, cas.GetIndex().Save())
	elig, err = CanReconcileWALMismatch(recRoot, objects.KindBacklogItem, "BLI-REC-1", blobPath)
	require.NoError(t, err)
	assert.Contains(t, elig.Reason, "no lifecycle WAL entry")

	// Unknown kind schema status fails closed.
	unknownPath := filepath.Join(recRoot, "unk.yaml")
	require.NoError(t, fileutil.WriteStandardFile(unknownPath, []byte("id: UNK-1\nkind: unknown_kind_xyz\nstatus: active\n")))
	elig, err = CanReconcileWALMismatch(recRoot, "unknown_kind_xyz", "UNK-1", unknownPath)
	require.NoError(t, err)
	assert.Contains(t, elig.Reason, "not a valid schema status")

	// Zero WAL timestamp fails closed; valid WAL reconciles with default actor/reason, then AlreadySynced.
	walDir := filepath.Join(recRoot, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(walDir, paths.DirPerm755))
	walFile := filepath.Join(walDir, lifecycleWALFileName)
	zeroEv, err := json.Marshal(LifecycleEvent{Seq: 1, EventType: EventTypeStatusTransition, Kind: objects.KindBacklogItem, ID: "BLI-REC-1", ToStatus: "validated"})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(walFile, append(zeroEv, '\n')))
	elig, err = CanReconcileWALMismatch(recRoot, objects.KindBacklogItem, "BLI-REC-1", blobPath)
	require.NoError(t, err)
	assert.Contains(t, elig.Reason, "unknown timestamp")

	timedEv, err := json.Marshal(LifecycleEvent{Seq: 2, Ts: time.Now().UTC().Add(-time.Minute), EventType: EventTypeStatusTransition, Kind: objects.KindBacklogItem, ID: "BLI-REC-1", ToStatus: "validated"})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(walFile, append(timedEv, '\n')))
	res, err := ReconcileWALFromCAS(recRoot, WALReconcileRequest{Kind: objects.KindBacklogItem, ObjectID: "BLI-REC-1", FilePath: blobPath})
	require.NoError(t, err)
	assert.True(t, res.Reconciled)
	assert.Equal(t, WALReconcileActorDefault, res.Actor)
	assert.Equal(t, WALReconcileReasonDefault, res.Reason)

	resSynced, err := ReconcileWALFromCAS(recRoot, WALReconcileRequest{Kind: objects.KindBacklogItem, ObjectID: "BLI-REC-1", FilePath: blobPath})
	require.NoError(t, err)
	assert.True(t, resSynced.AlreadySynced)

	if os.Geteuid() != 0 {
		noRead := filepath.Join(recRoot, "unreadable.yaml")
		require.NoError(t, fileutil.WriteStandardFile(noRead, validBody))
		require.NoError(t, os.Chmod(noRead, 0o000))
		t.Cleanup(func() {
			assert.NoError(t, os.Chmod(noRead, 0o644))
		})
		elig, err = CanReconcileWALMismatch(recRoot, objects.KindBacklogItem, "BLI-REC-1", noRead)
		require.NoError(t, err)
		assert.Contains(t, elig.Reason, "failed to read CAS file")
	}
}

func TestShockwavePolicyAndStageMembrane_NegativeGuards(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	lc := &objects.Lifecycle{
		Transitions: []objects.Transition{
			{From: "draft", To: "active", Shockwave: objects.ShockwavePolicy{Mode: objects.ShockwaveModeNone}},
			{From: "*", To: "archived", Shockwave: objects.ShockwavePolicy{Mode: objects.ShockwaveModeCluster}},
			{From: "active", To: "archived", Shockwave: objects.ShockwavePolicy{Mode: objects.ShockwaveModePrune}},
		},
	}
	assert.Equal(t, objects.ShockwaveModePrune, ResolveShockwavePolicy(lc, "active", "archived").Mode)
	assert.False(t, TransitionAllowed(nil, "a", "b"))
	assert.False(t, lifecycleNamesStatus(nil, "a"))
	_, err := PlanStageMembraneHop(ctx, pkgctx.NewSystemSecurityContext(), nil, nil, nil, []string{"BLI-1"}, "archived")
	require.Error(t, err)
	_, err = PlanStageMembraneHop(ctx, pkgctx.NewSystemSecurityContext(), newMockStorageProvider(), objects.GetGlobalLifecycleLoader(), nil, []string{"BLI-1"}, "")
	require.Error(t, err)
	_, err = PlanStageMembraneHop(ctx, pkgctx.NewSystemSecurityContext(), newMockStorageProvider(), objects.GetGlobalLifecycleLoader(), nil, nil, "archived")
	require.Error(t, err)
}
