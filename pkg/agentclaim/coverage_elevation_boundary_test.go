package agentclaim

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type customErrClaimStore struct {
	*claimMemStore
	failList      bool
	nilList       bool
	failUpdateID  string
	failUpdateAll bool
	omitCreatedID bool
	personas      []map[string]any
}

type claimStorageCtxAlias = pkgctx.StorageContext

func (s *customErrClaimStore) List(ctx context.Context, sec *pkgctx.SecurityContext, _ *claimStorageCtxAlias, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.failList {
		return nil, errfmt.Errorf("list unavailable")
	}
	if s.nilList {
		return nil, nil
	}
	if filter.Kind == objects.KindPersona && len(s.personas) > 0 {
		return &storage.QueryResult{Objects: s.personas}, nil
	}
	return s.claimMemStore.List(ctx, sec, nil, filter)
}

func (s *customErrClaimStore) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.failUpdateAll || (s.failUpdateID != "" && id == s.failUpdateID) {
		return errfmt.Errorf("update rejected for %s", id)
	}
	return s.claimMemStore.Update(ctx, sec, id, updates)
}

func (s *customErrClaimStore) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	if s.omitCreatedID {
		delete(obj, objects.FieldKeyID)
		return nil
	}
	return s.claimMemStore.Create(ctx, sec, obj)
}

func setupClaimLifecycleTest(t *testing.T) (context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, objects.GetGlobalLifecycleLoader().EnsureReady(ctx))
	return ctx, pkgctx.NewSystemSecurityContext()
}

func cleanupWALDirOnFinish(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		if err := fileutil.RemoveAll(dir); err != nil && !fileutil.IsNotExist(err) {
			t.Logf("cleanup %s: %v", dir, err)
		}
	})
}

func newTempRootWithQueueFlush(t *testing.T) string {
	t.Helper()
	t.Parallel()
	root := t.TempDir()
	t.Cleanup(func() { GetGlobalCheckinWriteQueue().FlushWait() })
	return root
}

func setupGitClaimTest(t *testing.T) (context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	ctx, sec := setupClaimLifecycleTest(t)
	t.Setenv("ZQK_TEST_BYPASS_GITEVIDENCE", "")
	origGit := gitOutput
	t.Cleanup(func() { gitOutput = origGit })
	return ctx, sec
}

func TestCoverageElevation_CheckinAndFallbackWALBoundaries(t *testing.T) {
	root := newTempRootWithQueueFlush(t)

	require.Error(t, ArmCheckin("", "ATK-WAL-1", "seat-1", objects.KindAgentTask, time.Minute))
	require.Error(t, ArmCheckin(root, "", "seat-1", objects.KindAgentTask, time.Minute))
	require.NoError(t, ClearCheckin("", "ATK-WAL-1"))
	require.NoError(t, ClearCheckin(root, ""))

	taskNoHolder := "ATK-WAL-NOHOLDER"
	cleanupWALDirOnFinish(t, filepath.Dir(fallbackWALPath(root, taskNoHolder)))
	require.NoError(t, ArmCheckin(root, taskNoHolder, "", objects.KindAgentTask, 0))
	loaded, err := LoadCheckin(root, taskNoHolder)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, int(DefaultCheckinCadence.Seconds()), loaded.CadenceSeconds)

	walOnlyRoot := t.TempDir()
	walOnlyID := "ATK-WAL-CACHE-ONLY"
	walCache.Store(walCacheKey(walOnlyRoot, walOnlyID), &CheckinTimer{
		TaskID:         walOnlyID,
		ClaimedBy:      "seat-wal",
		CadenceSeconds: 120,
		ExpiresAt:      time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
	})
	t.Cleanup(func() {
		walCache.Delete(walCacheKey(walOnlyRoot, walOnlyID))
	})
	fromCache, err := LoadCheckin(walOnlyRoot, walOnlyID)
	require.NoError(t, err)
	require.NotNil(t, fromCache)
	assert.Equal(t, "seat-wal", fromCache.ClaimedBy)

	diskWALRoot := t.TempDir()
	diskWALID := "ATK-WAL-DISK"
	walPath := fallbackWALPath(diskWALRoot, diskWALID)
	t.Cleanup(func() {
		walCache.Delete(walCacheKey(diskWALRoot, diskWALID))
	})
	cleanupWALDirOnFinish(t, filepath.Dir(walPath))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(walPath), paths.DirPerm755))
	diskTimer := &CheckinTimer{
		TaskID:         diskWALID,
		ClaimedBy:      "seat-disk-wal",
		CadenceSeconds: 3600,
		ExpiresAt:      time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
	}
	raw, err := json.Marshal(diskTimer)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(walPath, raw, paths.FilePerm644))

	gotWAL := loadFallbackWALTimer(diskWALRoot, diskWALID)
	require.NotNil(t, gotWAL)
	assert.Equal(t, "seat-disk-wal", gotWAL.ClaimedBy)

	checkinPath := CheckinTimerPath(diskWALRoot, diskWALID)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(checkinPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(checkinPath, []byte("{corrupt"), paths.FilePerm644))
	require.NoError(t, RenewCheckin(diskWALRoot, diskWALID))
	GetGlobalCheckinWriteQueue().FlushWait()
	repaired, err := LoadCheckin(diskWALRoot, diskWALID)
	require.NoError(t, err)
	require.NotNil(t, repaired)
	assert.True(t, repaired.DegradedMode)
	assert.NotEmpty(t, repaired.LastCheckinAt)

	walCache.Delete(walCacheKey(diskWALRoot, diskWALID))
	require.NoError(t, fileutil.WriteFile(walPath, []byte("{bad-wal"), paths.FilePerm644))
	assert.Nil(t, loadFallbackWALTimer(diskWALRoot, diskWALID))

	blockedWALRoot := t.TempDir()
	blockedParent := filepath.Dir(fallbackWALPath(blockedWALRoot, "ATK-BLOCKED"))
	cleanupWALDirOnFinish(t, blockedParent)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(blockedParent), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(blockedParent, []byte("file-blocker"), paths.FilePerm644))
	persistFallbackWAL(blockedWALRoot, "ATK-BLOCKED", &CheckinTimer{TaskID: "ATK-BLOCKED"})
}

func TestCoverageElevation_WriteQueueFlushAndTombstonePaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	q := &CheckinWriteQueue{
		items:      make(map[string]checkinWriteRequest),
		flushing:   make(map[string]checkinWriteRequest),
		tombstones: make(map[string]struct{}),
		shutdownCh: make(chan chan struct{}),
		doneCh:     make(chan struct{}),
	}

	taskID := "ATK-FLUSH-TOMB"
	path := CheckinTimerPath(root, taskID)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(`{"task_id":"ATK-FLUSH-TOMB"}`), paths.FilePerm644))
	q.mu.Lock()
	q.tombstones[path] = struct{}{}
	q.items[path] = checkinWriteRequest{projectRoot: root, timer: &CheckinTimer{TaskID: taskID}}
	q.mu.Unlock()
	q.flush()
	assert.False(t, fileutil.Exists(path))

	dirTimerPath := CheckinTimerPath(root, "ATK-FLUSH-DIR")
	require.NoError(t, fileutil.MkdirAll(dirTimerPath, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dirTimerPath, "keep"), []byte("1"), paths.FilePerm644))
	removeTombstonedTimer(dirTimerPath)
	assert.True(t, fileutil.Exists(dirTimerPath))

	q2 := &CheckinWriteQueue{
		items:      make(map[string]checkinWriteRequest),
		flushing:   make(map[string]checkinWriteRequest),
		tombstones: make(map[string]struct{}),
		shutdownCh: make(chan chan struct{}),
		doneCh:     make(chan struct{}),
	}
	errRoot := t.TempDir()
	hourglassBlocker := filepath.Dir(CheckinTimerPath(errRoot, "ATK-ERR"))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(hourglassBlocker), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(hourglassBlocker, []byte("blocker"), paths.FilePerm644))
	q2.Enqueue(errRoot, &CheckinTimer{TaskID: "ATK-ERR"})
	q2.flush()

	tombRoot := t.TempDir()
	tombID := "ATK-GLOBAL-TOMB"
	tombPath := CheckinTimerPath(tombRoot, tombID)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(tombPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(tombPath, []byte(`{"task_id":"ATK-GLOBAL-TOMB"}`), paths.FilePerm644))
	GetGlobalCheckinWriteQueue().Tombstone(tombPath)
	got, err := LoadCheckin(tombRoot, tombID)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestCoverageElevation_TryClaimParentAndTrunkFreshness(t *testing.T) {
	ctx, sec := setupGitClaimTest(t)

	store := &customErrClaimStore{
		claimMemStore: newClaimMemStore(
			map[string]any{objects.FieldKeyID: "ZZZ-UNKNOWN-1"},
			map[string]any{
				objects.FieldKeyID:     "BLI-TERM-PARENT",
				objects.FieldKeyKind:   objects.KindBacklogItem,
				objects.FieldKeyStatus: objects.ObjectStatusComplete,
			},
			map[string]any{
				objects.FieldKeyID:             "ATK-TERM-CHILD",
				objects.FieldKeyStatus:         objects.ObjectStatusApproved,
				objects.FieldKeyBacklogItemRef: "BLI-TERM-PARENT",
			},
			map[string]any{
				objects.FieldKeyID:             "ATK-MISSING-PARENT",
				objects.FieldKeyStatus:         objects.ObjectStatusApproved,
				objects.FieldKeyBacklogItemRef: "BLI-DOES-NOT-EXIST",
			},
			map[string]any{
				objects.FieldKeyID:              "ATK-LIVE-1",
				objects.FieldKeyStatus:          objects.ObjectStatusApproved,
				objects.FieldKeyEstimatedEffort: "4h",
			},
		),
	}

	_, err := TryClaim(ctx, store, sec, "ZZZ-UNKNOWN-1", "seat-a")
	require.Error(t, err)

	res, err := TryClaim(ctx, store, sec, "ATK-TERM-CHILD", "seat-a")
	require.Error(t, err)
	assert.Equal(t, "parent_terminal", res.Reason)

	res, err = TryClaim(ctx, store, sec, "ATK-MISSING-PARENT", "seat-a")
	require.Error(t, err)
	assert.Equal(t, "parent_terminal", res.Reason)

	root := t.TempDir()
	defer GetGlobalCheckinWriteQueue().FlushWait()

	for _, failCmd := range []string{"merge-base", "main", "HEAD"} {
		target := failCmd
		gitOutput = func(_ string, args ...string) (string, error) {
			if (target == "merge-base" && len(args) > 0 && args[0] == "merge-base") ||
				(len(args) >= 2 && args[0] == "rev-parse" && args[1] == target) {
				return "", errfmt.Errorf("git %s failed", target)
			}
			return "sha", nil
		}
		res, err = TryClaim(ctx, store, sec, "ATK-LIVE-1", "seat-a", ClaimOptions{ProjectRoot: root})
		require.Error(t, err)
		assert.Equal(t, "stale_branch", res.Reason)
	}

	gitOutput = func(_ string, args ...string) (string, error) {
		switch {
		case len(args) > 0 && args[0] == "merge-base":
			return "base-sha", nil
		case len(args) >= 2 && args[0] == "rev-parse" && args[1] == "main":
			return "main-sha", nil
		case len(args) >= 2 && args[0] == "rev-parse" && args[1] == "HEAD":
			return "head-sha", nil
		default:
			return "feature/x", nil
		}
	}
	res, err = TryClaim(ctx, store, sec, "ATK-LIVE-1", "seat-a", ClaimOptions{ProjectRoot: root})
	require.Error(t, err)
	assert.Equal(t, "stale_branch", res.Reason)
}

func TestCoverageElevation_TryClaimSuccessReleaseAndProvenance(t *testing.T) {
	ctx, sec := setupGitClaimTest(t)

	root := t.TempDir()
	defer GetGlobalCheckinWriteQueue().FlushWait()

	store := &customErrClaimStore{
		claimMemStore: newClaimMemStore(
			map[string]any{
				objects.FieldKeyID:              "ATK-LIVE-1",
				objects.FieldKeyStatus:          objects.ObjectStatusApproved,
				objects.FieldKeyEstimatedEffort: "4h",
			},
		),
	}

	gitOutput = func(_ string, args ...string) (string, error) {
		if len(args) >= 3 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" {
			return "integration/plan-250", nil
		}
		return "same-sha", nil
	}
	res, err := TryClaim(ctx, store, sec, "ATK-LIVE-1", "seat-a", ClaimOptions{
		ProjectRoot:          root,
		EstimatedEffort:      "6h",
		ForRef:               "BLI-FOR-1",
		CVSRef:               "CVS-1",
		ExitWhenCVSCompleted: true,
		HourglassOn:          true,
	})
	require.NoError(t, err)
	assert.True(t, res.Claimed)
	assert.Equal(t, "claimed", res.Reason)

	obj, err := store.Read(ctx, sec, "ATK-LIVE-1")
	require.NoError(t, err)
	assert.Equal(t, "6h", obj[objects.FieldKeyEstimatedEffort])
	assert.Equal(t, "integration/plan-250", obj[objects.FieldKeyBranchName])

	store.failUpdateID = "ATK-LIVE-1"
	res, err = TryClaim(ctx, store, sec, "ATK-LIVE-1", "seat-a", ClaimOptions{ProjectRoot: root})
	require.NoError(t, err)
	assert.True(t, res.Claimed)
	assert.Equal(t, "already_held", res.Reason)

	_, err = Release(ctx, store, sec, "ATK-LIVE-1", "seat-a", false, root)
	require.Error(t, err)

	armCheckin([]ClaimOptions{{ProjectRoot: root}}, "", "seat-a", objects.KindAgentTask)

	provStore := &customErrClaimStore{
		claimMemStore: newClaimMemStore(
			map[string]any{
				objects.FieldKeyID:              "BLI-PROV-1",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyPriorityPlanRef: "PRI-PROV-1",
			},
			map[string]any{
				objects.FieldKeyID:   "PRI-PROV-1",
				objects.FieldKeyKind: objects.KindPriorityPlan,
			},
		),
	}
	gitOutput = func(_ string, args ...string) (string, error) {
		if len(args) >= 3 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" {
			return "HEAD", nil
		}
		return "sha", nil
	}
	stampClaimProvenance(ctx, provStore, sec, map[string]any{objects.FieldKeyTitle: "BLI-PROV-1"}, []ClaimOptions{{ProjectRoot: root}})

	gitOutput = func(_ string, args ...string) (string, error) {
		if len(args) >= 3 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" {
			return "integration/prov", nil
		}
		return "", errfmt.Errorf("head sha missing")
	}
	stampClaimProvenance(ctx, provStore, sec, map[string]any{objects.FieldKeyTitle: "BLI-PROV-1"}, []ClaimOptions{{ProjectRoot: root}})

	provStore.failUpdateID = "BLI-PROV-1"
	gitOutput = func(_ string, args ...string) (string, error) {
		if len(args) >= 3 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" {
			return "integration/prov", nil
		}
		return "prov-sha", nil
	}
	stampClaimProvenance(ctx, provStore, sec, map[string]any{objects.FieldKeyTitle: "BLI-PROV-1"}, []ClaimOptions{{ProjectRoot: root}})
	priObj, err := provStore.Read(ctx, sec, "PRI-PROV-1")
	require.NoError(t, err)
	assert.Equal(t, "integration/prov", priObj[objects.FieldKeyBranchName])
}

func TestCoverageElevation_EnsurePoolAndFallbackBoundaries(t *testing.T) {
	t.Parallel()
	ctx, sec := setupClaimLifecycleTest(t)
	root := t.TempDir()
	defer GetGlobalCheckinWriteQueue().FlushWait()

	assert.False(t, IsFallbackOccupancy(nil))
	assert.True(t, IsFallbackOccupancy(map[string]any{
		objects.FieldKeyDescription: "marker occupancy_fallback_v1",
	}))

	errStore := &customErrClaimStore{claimMemStore: newClaimMemStore(), failList: true}
	_, err := HasClaimableATK(ctx, errStore, sec)
	require.Error(t, err)

	nilStore := &customErrClaimStore{claimMemStore: newClaimMemStore(), nilList: true}
	has, err := HasClaimableATK(ctx, nilStore, sec)
	require.NoError(t, err)
	assert.False(t, has)

	skipStore := &customErrClaimStore{
		claimMemStore: newClaimMemStore(
			map[string]any{objects.FieldKeyID: "", objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyStatus: objects.ObjectStatusApproved},
			map[string]any{objects.FieldKeyID: "ATK-PROPOSED", objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyStatus: objects.ObjectStatusProposed},
			map[string]any{objects.FieldKeyID: "ATK-DONE", objects.FieldKeyKind: objects.KindAgentTask, objects.FieldKeyStatus: objects.ObjectStatusArchived},
		),
	}
	has, err = HasClaimableATK(ctx, skipStore, nil)
	require.NoError(t, err)
	assert.False(t, has)

	poolStore := newClaimMemStore(
		map[string]any{
			objects.FieldKeyID:        "ATK-HELD",
			objects.FieldKeyKind:      objects.KindAgentTask,
			objects.FieldKeyStatus:    objects.ObjectStatusApproved,
			objects.FieldKeyClaimedBy: "other-seat",
		},
		map[string]any{
			objects.FieldKeyID:     "ATK-FREE-NEXT",
			objects.FieldKeyKind:   objects.KindAgentTask,
			objects.FieldKeyStatus: objects.ObjectStatusApproved,
		},
	)
	gotID, err := ClaimNextOccupiable(ctx, poolStore, sec, "seat-next", "ATK-HELD", "")
	require.NoError(t, err)
	assert.Equal(t, "ATK-FREE-NEXT", gotID)

	_, minted, err := ReclaimOrMintFallback(ctx, newClaimMemStore(map[string]any{
		objects.FieldKeyID:     "ATK-REAL",
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	}), sec, "seat-fb", root)
	require.NoError(t, err)
	assert.False(t, minted)

	stampStore := newClaimMemStore(map[string]any{
		objects.FieldKeyID:          "ATK-STAMPED",
		objects.FieldKeyKind:        objects.KindAgentTask,
		objects.FieldKeyStatus:      objects.ObjectStatusApproved,
		objects.FieldKeyTitle:       FallbackOccupancyTitle,
		objects.FieldKeyDescription: "occupancy_fallback_v1",
	})
	require.NoError(t, writeFallbackStamp(root, "seat-stamp", "ATK-STAMPED"))
	gotID, minted, err = ReclaimOrMintFallback(ctx, stampStore, sec, "seat-stamp", root)
	require.NoError(t, err)
	assert.False(t, minted)
	assert.Equal(t, "ATK-STAMPED", gotID)

	assert.Equal(t, objects.ConstPersonaOrchestratorAlpha, fallbackAssigneePersonaRef(ctx, nil, sec))
	personaStore := &customErrClaimStore{
		claimMemStore: newClaimMemStore(),
		personas:      []map[string]any{{objects.FieldKeyID: "PER-CUSTOM-ENG"}},
	}
	assert.Equal(t, "PER-CUSTOM-ENG", fallbackAssigneePersonaRef(ctx, personaStore, sec))

	noIDStore := &customErrClaimStore{claimMemStore: newClaimMemStore(), omitCreatedID: true}
	_, err = mintFallbackATK(ctx, noIDStore, sec, "seat-noid")
	require.Error(t, err)

	raceStore := newCycle162ErrStore()
	raceStore.claimRaceWinner = "someone-else"
	_, minted, err = ReclaimOrMintFallback(ctx, raceStore, sec, "seat-race", root)
	require.Error(t, err)
	assert.True(t, minted)
}

func TestCoverageElevation_GateAndSeatClaimIndexBoundaries(t *testing.T) {
	root := newTempRootWithQueueFlush(t)

	require.Error(t, UpsertSeatClaim("", "seat-1", "ATK-1"))
	require.NoError(t, RemoveSeatClaim("", "seat-1", "ATK-1"))
	require.NoError(t, RemoveSeatClaim(root, "seat-1", ""))
	require.NoError(t, RemoveSeatClaim(root, "seat-missing", "ATK-1"))

	require.NoError(t, UpsertSeatClaim(root, "seat-multi", "ATK-M1"))
	require.NoError(t, UpsertSeatClaim(root, "seat-multi", "ATK-M2"))
	require.NoError(t, RemoveSeatClaim(root, "seat-multi", "ATK-M1"))
	ids, err := LiveClaimIDs(root, "seat-multi")
	require.NoError(t, err)
	assert.Equal(t, []string{"ATK-M2"}, ids)

	corruptSeatPath := SeatClaimIndexPath(root, "seat-corrupt")
	require.NoError(t, fileutil.WriteFile(corruptSeatPath, []byte("{bad-json"), paths.FilePerm644))
	require.Error(t, RemoveSeatClaim(root, "seat-corrupt", "ATK-1"))
	require.NoError(t, UpsertSeatClaim(root, "seat-corrupt", "ATK-RECOVERED"))

	emptyRoot := t.TempDir()
	require.NoError(t, removeTaskFromAllSeatIndexes(emptyRoot, "ATK-1"))
	claimsDir := filepath.Dir(SeatClaimIndexPath(root, "_"))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(claimsDir, "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(claimsDir, "note.txt"), []byte("ignored"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(claimsDir, "bad.json"), []byte("{bad"), paths.FilePerm644))
	require.NoError(t, RemoveSeatClaim(root, "", "ATK-M2"))

	q := GetGlobalCheckinWriteQueue()
	qFlushPath := CheckinTimerPath(root, "ATK-Q-FLUSH")
	q.mu.Lock()
	q.flushing[qFlushPath] = checkinWriteRequest{
		projectRoot: root,
		timer:       &CheckinTimer{TaskID: "ATK-Q-FLUSH", ClaimedBy: "seat-queue-live"},
	}
	q.mu.Unlock()
	t.Cleanup(func() {
		q.mu.Lock()
		delete(q.flushing, qFlushPath)
		q.mu.Unlock()
	})
	liveQ, err := LiveClaimIDs(root, "seat-queue-live")
	require.NoError(t, err)
	assert.Contains(t, liveQ, "ATK-Q-FLUSH")

	emptyIDs, err := LiveClaimIDs("", "seat-1")
	require.NoError(t, err)
	assert.Nil(t, emptyIDs)

	badHourglassRoot := t.TempDir()
	hourglassDir := filepath.Dir(CheckinTimerPath(badHourglassRoot, "_"))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(hourglassDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(hourglassDir, []byte("not-a-dir"), paths.FilePerm644))
	_, err = LiveClaimIDs(badHourglassRoot, "seat-any")
	require.Error(t, err)
	_, err = GateWrite(badHourglassRoot, "seat-any", GateOptions{})
	require.Error(t, err)

	assert.False(t, interruptAssigned(nil, root, "seat-1", "ATK-1", ReasonAutoAssigned, false))
	blockedClaimsRoot := t.TempDir()
	claimsBlocker := filepath.Dir(SeatClaimIndexPath(blockedClaimsRoot, "_"))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(claimsBlocker), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(claimsBlocker, []byte("blocker"), paths.FilePerm644))
	var dec GateDecision
	assert.True(t, interruptAssigned(&dec, blockedClaimsRoot, "seat-1", "ATK-1", ReasonAutoAssigned, false))
	assert.True(t, strings.Contains(dec.Message, "ATK-1"))
}
