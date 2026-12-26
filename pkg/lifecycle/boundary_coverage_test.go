package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWALReconcileHelpersAndIntegrity_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	// extractHexHashFromFilename rejects non-yaml, wrong length, and non-hex; lowercases valid 64-hex.
	assert.Empty(t, extractHexHashFromFilename("not-yaml.txt"))
	assert.Empty(t, extractHexHashFromFilename("short.yaml"))
	assert.Empty(t, extractHexHashFromFilename(strings.Repeat("g", 64)+".yaml"))
	upperHash := strings.Repeat("A", 64)
	assert.Equal(t, strings.ToLower(upperHash), extractHexHashFromFilename(upperHash+".yaml"))

	// findCASIndexDir locates index in same dir, parent dir, or returns empty.
	root := t.TempDir()
	childDir := filepath.Join(root, "sub")
	require.NoError(t, fileutil.MkdirAll(childDir, paths.DirPerm755))
	objFile := filepath.Join(childDir, "obj.yaml")
	assert.Empty(t, findCASIndexDir(objFile, objects.KindBacklogItem))

	parentIdx := filepath.Join(root, "."+objects.KindBacklogItem+".index")
	require.NoError(t, fileutil.WriteStandardFile(parentIdx, []byte("{}")))
	assert.Equal(t, root, findCASIndexDir(objFile, objects.KindBacklogItem))

	childIdx := filepath.Join(childDir, "."+objects.KindBacklogItem+".index")
	require.NoError(t, fileutil.WriteStandardFile(childIdx, []byte("{}")))
	assert.Equal(t, childDir, findCASIndexDir(objFile, objects.KindBacklogItem))

	// lifecycleLoaderForProject uses local specs/lifecycles dir when present and falls back to global loader.
	assert.NotNil(t, lifecycleLoaderForProject(""))
	lcDir := filepath.Join(root, paths.ProjectDataDir, "specs", "lifecycles")
	require.NoError(t, fileutil.MkdirAll(lcDir, paths.DirPerm755))
	assert.NotNil(t, lifecycleLoaderForProject(root))

	// LookupLatestWALState / scanLifecycleWALStatuses handle empty args, missing WAL, malformed lines, and filters.
	_, found, err := LookupLatestWALState("", objects.KindBacklogItem, "BLI-1")
	require.NoError(t, err)
	assert.False(t, found)

	walDir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(walDir, paths.DirPerm755))
	walPath := filepath.Join(walDir, lifecycleWALFileName)

	evValid := LifecycleEvent{
		Seq:       2,
		Ts:        time.Now().UTC(),
		EventType: EventTypeStatusTransition,
		Kind:      objects.KindBacklogItem,
		ID:        "BLI-WAL-1",
		ToStatus:  "planned",
	}
	evOtherType := LifecycleEvent{Seq: 1, Ts: time.Now().UTC(), EventType: "other_event", Kind: objects.KindBacklogItem, ID: "BLI-WAL-1", ToStatus: "draft"}
	evMissingFields := LifecycleEvent{Seq: 3, Ts: time.Now().UTC(), EventType: EventTypeStatusTransition, Kind: "", ID: "BLI-WAL-1", ToStatus: "complete"}
	b1, err := json.Marshal(evOtherType)
	require.NoError(t, err)
	b2, err := json.Marshal(evValid)
	require.NoError(t, err)
	b3, err := json.Marshal(evMissingFields)
	require.NoError(t, err)

	walBody := "\n{not-json\n" + string(b1) + "\n" + string(b2) + "\n" + string(b3) + "\n"
	require.NoError(t, fileutil.WriteStandardFile(walPath, []byte(walBody)))

	InvalidateWALStatusCache("")
	st, found, err := LookupLatestWALStatus(root, objects.KindBacklogItem, "BLI-WAL-1")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "planned", st)

	// Second lookup hits cache; nonexistent WAL returns nil map cleanly.
	stCached, foundCached, err := LookupLatestWALStatus(root, objects.KindBacklogItem, "BLI-WAL-1")
	require.NoError(t, err)
	assert.True(t, foundCached)
	assert.Equal(t, "planned", stCached)
	states, err := scanLifecycleWALStatuses(filepath.Join(root, "missing.wal"))
	require.NoError(t, err)
	assert.Nil(t, states)
}

func TestCanReconcileWALMismatch_AdversarialRejectionMatrix(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Missing required arguments and missing/directory/empty CAS files fail closed without error.
	elig, err := CanReconcileWALMismatch("", objects.KindBacklogItem, "BLI-1", "a.yaml")
	require.NoError(t, err)
	assert.False(t, elig.Eligible)
	assert.Contains(t, elig.Reason, "required")

	elig, err = CanReconcileWALMismatch(root, objects.KindBacklogItem, "BLI-1", "")
	require.NoError(t, err)
	assert.False(t, elig.Eligible)

	elig, err = CanReconcileWALMismatch(root, objects.KindBacklogItem, "BLI-1", "missing.yaml")
	require.NoError(t, err)
	assert.False(t, elig.Eligible)
	assert.Contains(t, elig.Reason, "unavailable")

	dirPath := filepath.Join(root, "adir")
	require.NoError(t, fileutil.MkdirAll(dirPath, paths.DirPerm755))
	elig, err = CanReconcileWALMismatch(root, objects.KindBacklogItem, "BLI-1", dirPath)
	require.NoError(t, err)
	assert.False(t, elig.Eligible)
	assert.Contains(t, elig.Reason, "directory")

	emptyFile := filepath.Join(root, "empty.yaml")
	require.NoError(t, fileutil.WriteStandardFile(emptyFile, nil))
	elig, err = CanReconcileWALMismatch(root, objects.KindBacklogItem, "BLI-1", emptyFile)
	require.NoError(t, err)
	assert.False(t, elig.Eligible)
	assert.Contains(t, elig.Reason, "empty")

	// Tampered 64-hex hash filename fails content hash check.
	tampered := filepath.Join(root, strings.Repeat("a", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(tampered, []byte("id: BLI-1\nkind: backlog_item\nstatus: planned\n")))
	elig, err = CanReconcileWALMismatch(root, objects.KindBacklogItem, "BLI-1", tampered)
	require.NoError(t, err)
	assert.False(t, elig.Eligible)
	assert.Contains(t, elig.Reason, "does not match filename hash")

	// Invalid YAML, mismatched ID, mismatched kind, missing status, invalid schema status.
	badCases := []struct {
		name    string
		body    string
		wantSub string
	}{
		{name: "bad-yaml", body: ":\t:[\n", wantSub: "not valid YAML"},
		{name: "wrong-id", body: "id: BLI-OTHER\nkind: backlog_item\nstatus: planned\n", wantSub: "does not match expected id"},
		{name: "wrong-kind", body: "id: BLI-1\nkind: goal\nstatus: planned\n", wantSub: "does not match expected kind"},
		{name: "missing-status", body: "id: BLI-1\nkind: backlog_item\n", wantSub: "missing or non-string status"},
		{name: "invalid-status", body: "id: BLI-1\nkind: backlog_item\nstatus: bogus_status_xyz\n", wantSub: "not a valid schema status"},
	}
	for _, tc := range badCases {
		p := filepath.Join(root, tc.name+".yaml")
		require.NoError(t, fileutil.WriteStandardFile(p, []byte(tc.body)))
		got, checkErr := CanReconcileWALMismatch(root, objects.KindBacklogItem, "BLI-1", p)
		require.NoError(t, checkErr, tc.name)
		assert.False(t, got.Eligible, tc.name)
		assert.Contains(t, got.Reason, tc.wantSub, tc.name)
	}
}

func TestHasCompleteLinkedMilestoneForRequirement_Boundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	assert.False(t, hasCompleteLinkedMilestoneForRequirement(ctx, nil, nil))

	provider := newMockStorageProvider()
	provider.add(map[string]any{
		objects.FieldKeyID:     "MIL-OPEN-1",
		objects.FieldKeyKind:   objects.KindMilestone,
		objects.FieldKeyStatus: "active",
	})
	provider.add(map[string]any{
		objects.FieldKeyID:     "MIL-DONE-1",
		objects.FieldKeyKind:   objects.KindMilestone,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	})

	assert.False(t, hasCompleteLinkedMilestoneForRequirement(ctx, provider, nil))
	assert.False(t, hasCompleteLinkedMilestoneForRequirement(ctx, provider, map[string]any{
		objects.FieldKeyMilestoneRefs: []any{" ", "MIL-MISSING", "MIL-OPEN-1"},
	}))
	assert.True(t, hasCompleteLinkedMilestoneForRequirement(ctx, provider, map[string]any{
		objects.FieldKeyMilestoneRef: "MIL-DONE-1",
	}))
}

func newParallelBoundaryEnv(t *testing.T) (context.Context, string) {
	t.Helper()
	t.Parallel()
	return context.Background(), t.TempDir()
}

func TestCriterionProgressAndTestCaseEmission_Boundaries(t *testing.T) {
	ctx, root := newParallelBoundaryEnv(t)
	provider := newMockStorageProvider()

	openCnt, totalCnt, allTerm := EvaluateTestCaseCriteriaProgress(ctx, nil, nil)
	assert.Equal(t, 0, openCnt)
	assert.Equal(t, 0, totalCnt)
	assert.False(t, allTerm)

	_, _, allTerm = EvaluateTestCaseCriteriaProgress(ctx, provider, map[string]any{objects.FieldKeyID: "TST-EMPTY"})
	assert.False(t, allTerm)

	provider.add(map[string]any{objects.FieldKeyID: "CRIT-DONE", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: objects.ObjectStatusComplete, objects.FieldKeyTestCaseRefs: []any{" ", "TST-MISSING", "TST-LIVE"}})
	provider.add(map[string]any{objects.FieldKeyID: "CRIT-ARCH", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: objects.ObjectStatusArchived})
	provider.add(map[string]any{objects.FieldKeyID: "CRIT-OPEN", objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: "active"})
	provider.add(map[string]any{
		objects.FieldKeyID:           "TST-LIVE",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyStatus:       "active",
		objects.FieldKeyCriteriaRefs: []any{" ", "CRIT-DONE", "CRIT-DONE", "CRIT-ARCH", "CRIT-OPEN", "CRIT-MISSING"},
	})
	tcObj, err := provider.Read(ctx, pkgctx.NewSystemSecurityContext(), "TST-LIVE")
	require.NoError(t, err)
	openCnt, totalCnt, allTerm = EvaluateTestCaseCriteriaProgress(ctx, provider, tcObj)
	assert.Equal(t, 2, openCnt)
	assert.Equal(t, 4, totalCnt)
	assert.False(t, allTerm)

	getStorage := func(string) (storage.ObjectStorageProvider, bool) { return provider, true }
	TryEmitForTestCasesContainingCriterion(ctx, root, "", getStorage)
	TryEmitForTestCasesContainingCriterion(ctx, root, "CRIT-OPEN", getStorage)

	provider.add(map[string]any{
		objects.FieldKeyID:              "TST-LIVE",
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyStatus:          "active",
		objects.FieldKeyCriteriaRefs:    []any{"CRIT-DONE", "CRIT-ARCH"},
		objects.FieldKeyRequirementRefs: []any{"REQ-LIVE"},
	})
	provider.add(map[string]any{
		objects.FieldKeyID:           "REQ-LIVE",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyStatus:       "active",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-DONE", "CRIT-ARCH"},
	})
	TryEmitForTestCasesContainingCriterion(ctx, root, "CRIT-DONE", getStorage)
	updatedTC, err := provider.Read(ctx, pkgctx.NewSystemSecurityContext(), "TST-LIVE")
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusComplete, updatedTC[objects.FieldKeyStatus])

	provider.add(map[string]any{objects.FieldKeyID: "MIL-TERM", objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyStatus: objects.ObjectStatusComplete})
	TryEmitAllBacklogItemsCompleteForMilestone(ctx, root, "MIL-TERM", getStorage)

	provider.add(map[string]any{objects.FieldKeyID: "MIL-EMPTY", objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyStatus: "active"})
	TryEmitAllBacklogItemsCompleteForMilestone(ctx, root, "MIL-EMPTY", getStorage)

	provider.add(map[string]any{objects.FieldKeyID: "MIL-READY", objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyStatus: "active"})
	provider.add(map[string]any{objects.FieldKeyID: "BLI-M1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusComplete, objects.FieldKeyMilestoneRefs: []any{"MIL-READY"}})
	TryEmitAllBacklogItemsCompleteForMilestone(ctx, root, "MIL-READY", getStorage)
	milDone, err := provider.Read(ctx, pkgctx.NewSystemSecurityContext(), "MIL-READY")
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusComplete, milDone[objects.FieldKeyStatus])
}

type boundaryCallbackWaker struct {
	name string
	err  error
	seen int
}

func (w *boundaryCallbackWaker) Name() string { return w.name }
func (w *boundaryCallbackWaker) Wake(_ context.Context, _ *LifecycleEvent) error {
	w.seen++
	return w.err
}

func TestListenerWakersDedupAndOccupancyLock_Boundaries(t *testing.T) {
	ctx, root := newParallelBoundaryEnv(t)
	wal, err := NewLifecycleEventWAL(root)
	require.NoError(t, err)

	transitionCh := make(chan TransitionRequest, 1)
	l := NewListener(
		root,
		wal,
		[]TransitionRule{
			{
				CriterionID: "crit_test",
				Kind:        objects.KindMilestone,
				IDFromScope: "milestone_id",
				ToStatus:    objects.ObjectStatusComplete,
			},
		},
		transitionCh,
		nil,
	)

	l.RegisterWaker(nil)
	okWaker := &boundaryCallbackWaker{name: "ok-waker"}
	errWaker := &boundaryCallbackWaker{name: "err-waker", err: errors.New("wake failed")}
	l.RegisterWaker(okWaker)
	l.RegisterWaker(errWaker)
	assert.Len(t, l.Wakers(), 2)
	errs := l.DispatchCallbackNow(ctx, &LifecycleEvent{EventType: EventTypeSchedulerCallback, ID: "JOB-1"})
	assert.Len(t, errs, 1)
	assert.Equal(t, 1, okWaker.seen)
	assert.Equal(t, 1, errWaker.seen)
	l.UnregisterWaker("err-waker")
	assert.Len(t, l.Wakers(), 1)

	dedup := map[string]struct{}{"a": {}, "b": {}, "c": {}, "d": {}}
	pruneDedupMap(dedup, 2)
	assert.Len(t, dedup, 2)

	l.mu.Lock()
	l.tryFireRulesLocked("other_crit", "milestone_id=MIL-1", map[string]string{"milestone_id": "MIL-1"})
	l.tryFireRulesLocked("crit_test", "empty", map[string]string{})
	l.tryFireRulesLocked("crit_test", "milestone_id=MIL-1", map[string]string{"milestone_id": "MIL-1"})
	l.tryFireRulesLocked("crit_test", "milestone_id=MIL-1", map[string]string{"milestone_id": "MIL-1"})
	l.tryFireRulesLocked("crit_test", "milestone_id=MIL-2", map[string]string{"milestone_id": "MIL-2"})
	l.mu.Unlock()
	assert.Len(t, transitionCh, 1)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, l.Run(canceledCtx), context.Canceled)

	logger := logging.NewEventLogger(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()
	provider := newMockStorageProvider()
	provider.add(map[string]any{objects.FieldKeyID: "PRI-LOCK-1", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: statusActive})
	provider.add(map[string]any{objects.FieldKeyID: "BLI-LOCK-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: statusInProgress, objects.FieldKeyPriorityPlanRef: "PRI-LOCK-1"})

	applyOccupancyExecutionLock(ctx, logger, provider, secCtx, DependencyRefEvent{TargetID: "PRI-LOCK-1"}, statusComplete)
	commitPriorityPlanShockwave(ctx, logger, provider, secCtx, DependencyRefEvent{
		EventID:   "evt-missing-target",
		TargetID:  "PRI-DOES-NOT-EXIST",
		TriggerID: "BLI-LOCK-1",
	}, statusActive, map[string]any{objects.FieldKeyStatus: statusInProgress})
	applyOccupancyExecutionLock(ctx, logger, provider, secCtx, DependencyRefEvent{
		ProjectRoot: root,
		TargetID:    "PRI-LOCK-1",
		TriggerID:   "BLI-LOCK-1",
		FromState:   "planned",
		ToState:     statusInProgress,
	}, statusActive)
	lockedPlan, err := provider.Read(ctx, secCtx, "PRI-LOCK-1")
	require.NoError(t, err)
	assert.Equal(t, statusInProgress, lockedPlan[objects.FieldKeyStatus])

	assert.False(t, applyOpenCountableLastChild(ctx, logger, provider, secCtx, DependencyRefEvent{TargetID: "PRI-LOCK-1"}, objects.KindPriorityPlan, statusInProgress))
}
