package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave6UnderlyingWrapper struct {
	ObjectStorageProvider
	inner ObjectStorageProvider
}

func (w *wave6UnderlyingWrapper) UnderlyingObjectStorageProvider() ObjectStorageProvider {
	return w.inner
}

type wave6UnwrapWrapper struct {
	ObjectStorageProvider
	inner ObjectStorageProvider
}

func (w *wave6UnwrapWrapper) Unwrap() ObjectStorageProvider {
	return w.inner
}

func seedWave6SchedulerPID(t *testing.T, root string, content string) string {
	t.Helper()
	pidPath := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerSubdir, "scheduler.pid")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(pidPath)))
	require.NoError(t, fileutil.WriteFile(pidPath, []byte(content), paths.FilePerm600))
	t.Cleanup(func() {
		if rmErr := fileutil.Remove(pidPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			t.Logf("remove scheduler.pid: %v", rmErr)
		}
	})
	return pidPath
}

func seedWave6HVCache(cache *HighVolumeEventCache, root string, entries ...*HighVolumeEventCacheEntry) {
	cache.mu.Lock()
	for _, e := range entries {
		cache.cache[e.ID] = e
	}
	cache.rebuildTimeIndex()
	cache.metadata = &HighVolumeEventCacheMetadata{
		Version:     highVolumeEventCacheVersion,
		BuildTime:   time.Now().UTC(),
		ProjectRoot: root,
		EntryCount:  len(cache.cache),
	}
	cache.mu.Unlock()
}

func TestStorageWave6FileListVal_QueryAndExistsBoundaries(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave6TestEnvWithCacheCleanup(t)
	fos, secCtx, ctx := env.fos, env.secCtx, env.ctx

	_, err := fos.Query(ctx, secCtx, &StorageContext{}, Query{Type: QueryTypeCypher, Kind: objects.KindGoal})
	require.Error(t, err)
	res, err := fos.Query(ctx, secCtx, &StorageContext{}, Query{Type: QueryTypeFilter, Kind: objects.KindGoal})
	require.NoError(t, err)
	require.NotNil(t, res)
	_, err = fos.Query(ctx, secCtx, &StorageContext{}, Query{Type: QueryTypeFilter, Kind: "unknown_wave6_kind"})
	require.Error(t, err)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = fos.Exists(canceledCtx, secCtx, "GOAL-1")
	require.Error(t, err)
	_, err = fos.Exists(ctx, secCtx, "NOT-A-VALID-ID-W6")
	require.Error(t, err)
	deniedSec := &SecurityContext{AccountID: "acct-denied", Permissions: []string{}}
	_, err = fos.Exists(ctx, deniedSec, "GOAL-W6-1")
	require.Error(t, err)

	exists, err := fos.Exists(ctx, secCtx, "account-wave6user")
	require.NoError(t, err)
	require.False(t, exists)

	cmdMetric := CreateCleanupTestCommandMetricForTest("CMD-W6-EX-01", time.Now().UTC())
	require.NoError(t, fos.Create(ctx, secCtx, cmdMetric))
	exists, err = fos.Exists(ctx, secCtx, "CMD-W6-EX-01")
	require.NoError(t, err)
	require.True(t, exists)
}

func TestStorageWave6FileListVal_ExistsCASDraftAndCachePaths(t *testing.T) {
	env := newWave6TestEnvWithCacheCleanup(t)
	fos, secCtx, ctx := env.fos, env.secCtx, env.ctx

	cachedFile := filepath.Join(t.TempDir(), "GOAL-W6-CACHE.yaml")
	require.NoError(t, fileutil.WriteFile(cachedFile, []byte("id: GOAL-W6-CACHE\n"), paths.FilePerm644))
	SetCacheChecker(func(id string) (string, bool) {
		if id == "GOAL-W6-CACHE" {
			return cachedFile, true
		}
		return "", false
	})
	ok, err := fos.Exists(ctx, secCtx, "GOAL-W6-CACHE")
	require.NoError(t, err)
	require.True(t, ok)
	SetCacheChecker(nil)

	cas, err := fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	require.NoError(t, cas.Create("GOAL-W6-CAS1", []byte("id: GOAL-W6-CAS1\nkind: goal\n")))
	ok, err = fos.Exists(ctx, secCtx, "GOAL-W6-CAS1")
	require.NoError(t, err)
	require.True(t, ok)

	casPath, err := cas.GetFilePathForID("GOAL-W6-CAS1")
	require.NoError(t, err)
	require.NoError(t, fileutil.Remove(casPath))
	ok, err = fos.Exists(ctx, secCtx, "GOAL-W6-CAS1")
	require.NoError(t, err)
	require.False(t, ok)

	cas.GetIndex().SetErasePending("GOAL-W6-ERASE", "evt-1")
	ok, err = fos.Exists(ctx, secCtx, "GOAL-W6-ERASE")
	require.NoError(t, err)
	require.True(t, ok)
	cas.GetIndex().ClearErasePending("GOAL-W6-ERASE")

	draftID := "DOC-W6-DRAFT-01"
	draftPath := fos.objectDraftPlanePath(objects.KindDocEntry, draftID)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(draftPath)))
	require.NoError(t, fileutil.WriteFile(draftPath, []byte("id: "+draftID+"\n"), paths.FilePerm644))
	ok, err = fos.Exists(ctx, secCtx, draftID)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestStorageWave6FileListVal_CountAndHighVolumeCachePipeline(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave6TestEnv(t)
	tmpDir, fos, secCtx, ctx := env.root, env.fos, env.secCtx, env.ctx
	t.Cleanup(ResetGlobalHighVolumeEventCacheForTesting)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err := fos.Count(canceledCtx, secCtx, ListFilter{Kind: objects.KindGoal})
	require.Error(t, err)
	_, err = fos.Count(ctx, &SecurityContext{AccountID: "denied"}, ListFilter{Kind: objects.KindGoal})
	require.Error(t, err)
	_, err = fos.Count(ctx, secCtx, ListFilter{Kind: "unknown_wave6_kind"})
	require.Error(t, err)

	cmdMetric := CreateCleanupTestCommandMetricForTest("CMD-W6-CNT-01", time.Now().UTC())
	require.NoError(t, fos.Create(ctx, secCtx, cmdMetric))
	cnt, err := fos.Count(ctx, secCtx, ListFilter{Kind: objects.KindCommandMetric})
	require.NoError(t, err)
	require.GreaterOrEqual(t, cnt, 1)
	_, err = fos.Count(ctx, secCtx, ListFilter{Kind: objects.KindCommandMetric, Filters: map[string]any{"command": "test"}})
	require.NoError(t, err)

	_, err = fos.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	require.NoError(t, err)
	_, err = fos.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal, Filters: map[string]any{"status": "active"}})
	require.NoError(t, err)

	ResetGlobalHighVolumeEventCacheForTesting()
	cache := GetGlobalHighVolumeEventCache()
	now := time.Now().UTC().Truncate(time.Second)
	seedWave6HVCache(cache, tmpDir, &HighVolumeEventCacheEntry{
		ID: "SCH-W6-1", Kind: objects.KindSchedulerJob, CreatedAt: now, Exists: true,
	})

	cnt, err = fos.Count(ctx, secCtx, ListFilter{Kind: objects.KindSchedulerJob})
	require.NoError(t, err)
	require.Equal(t, 1, cnt)

	cnt, err = fos.Count(ctx, secCtx, ListFilter{
		Kind: objects.KindSchedulerJob,
		Filters: map[string]any{
			objects.FieldKeyCreatedAt: map[string]any{
				"$gte": now.Add(-time.Hour).Format(time.RFC3339),
				"$lte": now.Add(time.Hour).Format(time.RFC3339),
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, 1, cnt)

	_, err = fos.Count(ctx, secCtx, ListFilter{Kind: objects.KindSchedulerJob, Filters: map[string]any{"status": "pending"}})
	require.NoError(t, err)
}

func TestStorageWave6FileListVal_HighVolumeCacheHelpersAndStaleInvalidation(t *testing.T) {
	env := newWave6TestEnv(t)
	tmpDir, fos := env.root, env.fos
	t.Cleanup(ResetGlobalHighVolumeEventCacheForTesting)

	_, err := normalizeHighVolumeCacheCount(&pipeline.Context{}, "wrong-type")
	require.Error(t, err)
	out, err := commitHighVolumeCacheCount(&pipeline.Context{}, "wrong-type")
	require.NoError(t, err)
	require.False(t, out.(*hvCacheCountOutcome).used)

	out, err = commitHighVolumeCacheCount(&pipeline.Context{}, &hvCacheCountDecision{
		kind: objects.KindSchedulerJob, cache: NewHighVolumeEventCache(), canUseCache: true,
		timeFilter: map[string]any{"$gte": "not-a-timestamp"},
	})
	require.NoError(t, err)
	require.False(t, out.(*hvCacheCountOutcome).used)

	s, e, ok := parseCreatedAtWindow(map[string]any{"$gt": "2026-01-01T00:00:00Z"})
	require.True(t, ok)
	require.False(t, s.IsZero())
	require.False(t, e.IsZero())
	_, _, ok = parseCreatedAtWindow(map[string]any{"$lt": "2026-01-02T00:00:00Z"})
	require.True(t, ok)
	_, _, ok = parseCreatedAtWindow(map[string]any{"$gte": "bad"})
	require.False(t, ok)

	cache := NewHighVolumeEventCache()
	now := time.Now().UTC()
	staleEntries := make([]*HighVolumeEventCacheEntry, 0, highVolumeCacheStaleDelta+2)
	for i := range highVolumeCacheStaleDelta + 2 {
		staleEntries = append(staleEntries, &HighVolumeEventCacheEntry{
			ID: fmt.Sprintf("SCH-STALE-%d", i), Kind: objects.KindSchedulerJob, CreatedAt: now, Exists: true,
		})
	}
	seedWave6HVCache(cache, tmpDir, staleEntries...)
	fos.invalidateHighVolumeCacheIfStale(cache, objects.KindSchedulerJob)
	require.False(t, cache.IsPopulatedForProject(tmpDir))

	cas, err := fos.getContentAddressableStorage(objects.KindSchedulerJob)
	require.NoError(t, err)
	require.NoError(t, cas.Create("SCH-IDX-1", []byte("id: SCH-IDX-1\nkind: scheduler_job\n")))
	require.NoError(t, cas.Create("SCH-IDX-2", []byte("id: SCH-IDX-2\nkind: scheduler_job\n")))
	cache2 := NewHighVolumeEventCache()
	seedWave6HVCache(cache2, tmpDir)
	fos.invalidateHighVolumeCacheIfStale(cache2, objects.KindSchedulerJob)
	require.False(t, cache2.IsPopulatedForProject(tmpDir))
}

func TestStorageWave6FileListVal_ValidationHelpersCacheAndRules(t *testing.T) {
	env := newWave6TestEnv(t)
	fos, ctx := env.fos, env.ctx
	withWave6CacheCheckerCleanup(t)

	SetCacheChecker(nil)
	obj := map[string]any{
		objects.FieldKeyID: "BLI-W6-1",
		"goal_ref":         "GOAL-W6-PENDING",
		"goal_refs":        []any{"GOAL-W6-DISK", ""},
		"milestone_refs":   []string{"MS-W6-PENDING"},
		"commit_ref":       "abc1234",
		"empty_ref":        nil,
	}
	require.False(t, fos.detectBatchCreationFromCache(ctx, obj, objects.KindBacklogItem))

	existingFile := filepath.Join(t.TempDir(), "existing.yaml")
	require.NoError(t, fileutil.WriteFile(existingFile, []byte("id: GOAL-W6-DISK\n"), paths.FilePerm644))
	SetCacheChecker(func(id string) (string, bool) {
		switch id {
		case "GOAL-W6-DISK":
			return existingFile, true
		case "GOAL-W6-PENDING":
			return filepath.Join(t.TempDir(), "not-yet-written.yaml"), true
		default:
			return "", false
		}
	})
	require.True(t, fos.detectBatchCreationFromCache(ctx, obj, objects.KindBacklogItem))

	require.True(t, fos.isReferenceInBatchCache("GOAL-W6-DISK", "GOAL-W6-DISK", "goal_ref"))
	require.True(t, fos.isReferenceInBatchCache("GOAL-W6-PENDING", "GOAL-W6-PENDING", "goal_ref"))
	require.False(t, fos.isReferenceInBatchCache("GOAL-W6-NONE", "GOAL-W6-NONE", "goal_ref"))
	SetCacheChecker(func(id string) (string, bool) { return "", true })
	require.True(t, fos.isReferenceInBatchCache("ANY", "ANY", "goal_ref"))
	SetCacheChecker(nil)
	require.False(t, fos.isReferenceInBatchCache("ANY", "ANY", "goal_ref"))

	cfg := &BlockingCheckConfig{
		ValidationTierBlocking: &ValidationTierBlockingConfig{
			BlockingTiers:     []int{1},
			RuleToTierMapping: map[string]int{"r_block": 1, "r_warn": 3},
		},
	}
	nonBlocking := getNonBlockingValidationErrors([]validation.ValidationError{
		{Rule: "r_block", Message: "hard"},
		{Rule: "r_warn", Message: "soft"},
	}, cfg, objects.KindGoal, "create")
	require.Len(t, nonBlocking, 1)
	require.Equal(t, "r_warn", nonBlocking[0].Rule)

	fos.registerValidationError(ctx, map[string]any{}, objects.KindGoal, "r_warn", "no id")
	fos.registerValidationError(ctx, map[string]any{objects.FieldKeyID: "GOAL-1"}, objects.KindGoal, "r_warn", "with id")
}

func TestStorageWave6FileListVal_ValidateReferencesAndTargetStates(t *testing.T) {
	env := newWave6TestEnv(t)
	fos := env.fos

	k, id := fos.resolveReferenceKindAndID("account:alice")
	require.Equal(t, objects.KindAccount, k)
	require.Equal(t, "account:alice", id)

	k, id = fos.resolveReferenceKindAndID("goal:GOAL-W6-1")
	require.Equal(t, objects.KindGoal, k)
	require.Equal(t, "GOAL-W6-1", id)

	k, resolvedID := fos.resolveReferenceKindAndID("zqk:GOAL-W6-1")
	require.Equal(t, "", k)
	require.Equal(t, "zqk:GOAL-W6-1", resolvedID)
	require.True(t, isNamespaceLayerPrefix("zqk"))

	require.True(t, fos.isLenientCodeRefWorkItem(objects.KindCodeReference, objects.FieldKeyBacklogItemRefs, "BLI-W6-1"))
	require.False(t, fos.isLenientCodeRefWorkItem(objects.KindCodeReference, "other_ref", "BLI-W6-1"))
	require.False(t, fos.isLenientCodeRefWorkItem(objects.KindGoal, objects.FieldKeyBacklogItemRefs, "BLI-W6-1"))
	require.False(t, fos.isLenientCodeRefWorkItem(objects.KindCodeReference, objects.FieldKeyBacklogItemRefs, "NOT-AN-ID"))

	require.NoError(t, fos.validateReferences(map[string]any{
		objects.FieldKeyID:        "CJE-W6-1",
		objects.FieldKeyObjectRef: "BLI-MISSING-99",
		"commit_ref":              "deadbeef",
		"unknown_ref":             "not-a-kernel-id",
		"nil_ref":                 nil,
	}, objects.KindChangeJournalEntry))

	draftID := "DOC-W6-XPLANE"
	draftPath := fos.objectDraftPlanePath(objects.KindDocEntry, draftID)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(draftPath)))
	require.NoError(t, fileutil.WriteFile(draftPath, []byte("id: "+draftID+"\nkind: doc_entry\nstatus: draft\n"), paths.FilePerm644))
	casBLI, err := fos.getContentAddressableStorage(objects.KindBacklogItem)
	require.NoError(t, err)
	require.NoError(t, casBLI.Create("BLI-W6-ACTIVE", []byte("id: BLI-W6-ACTIVE\nkind: backlog_item\nstatus: in_progress\n")))
	err = fos.checkCrossPlaneReferenceAllowed(
		map[string]any{objects.FieldKeyID: "BLI-W6-ACTIVE", objects.FieldKeyStatus: "in_progress", objects.FieldKeyDescription: "desc"},
		objects.KindBacklogItem, "doc_entry_ref", draftID, objects.KindDocEntry, draftID,
	)
	require.Error(t, err)

	// Lenient code_reference with existing BLI file on disk + validateReferences duplicate & strategic ref paths.
	casGoal, err := fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	require.NoError(t, casGoal.Create("GOAL-W6-STRATEGIC", []byte("id: GOAL-W6-STRATEGIC\nkind: goal\nstatus: active\n")))
	require.True(t, fos.isLenientCodeRefWorkItem(objects.KindCodeReference, objects.FieldKeyBacklogItemRefs, "BLI-W6-ACTIVE"))
	require.NoError(t, fos.validateReferences(map[string]any{
		objects.FieldKeyID:  "CREF-W6-1",
		"backlog_item_refs": []string{"BLI-W6-ACTIVE", "BLI-W6-ACTIVE"},
		"goal_ref":          "GOAL-W6-STRATEGIC",
	}, objects.KindCodeReference))

	existDir := t.TempDir()
	diagExist := buildMissingReferenceDiagnosticError("BLI-1", objects.KindBacklogItem, "backlog_item_ref", filepath.Join(existDir, "BLI-1.yaml"))
	require.Error(t, diagExist)
	diagMissing := buildMissingReferenceDiagnosticError("BLI-1", objects.KindBacklogItem, "backlog_item_ref", filepath.Join(existDir, "no-such-dir", "BLI-1.yaml"))
	require.Error(t, diagMissing)

	// verifyReferenceFileExists: valid file, missing file, unknown kind error, and directory path error.
	require.NoError(t, fos.verifyReferenceFileExists("BLI-W6-ACTIVE", "BLI-W6-ACTIVE", objects.KindBacklogItem, "backlog_item_ref"))
	require.Error(t, fos.verifyReferenceFileExists("BLI-W6-NOFILE", "BLI-W6-NOFILE", objects.KindBacklogItem, "backlog_item_ref"))
	require.Error(t, fos.verifyReferenceFileExists("UNK-1", "UNK-1", "unknown_wave6_kind", "bad_ref"))
	withWave6CacheCheckerCleanup(t)
	SetCacheChecker(func(id string) (string, bool) {
		if id == "BLI-W6-ISDIR" {
			return existDir, true
		}
		return "", false
	})
	require.Error(t, fos.verifyReferenceFileExists("BLI-W6-ISDIR", "BLI-W6-ISDIR", objects.KindBacklogItem, "backlog_item_ref"))
	SetCacheChecker(nil)

	casCrit, err := fos.getContentAddressableStorage(objects.KindCriteria)
	require.NoError(t, err)
	require.NoError(t, casCrit.Create("CRIT-W6-ARCH", []byte("id: CRIT-W6-ARCH\nkind: criteria\nstatus: archived\n")))
	require.NoError(t, casCrit.Create("CRIT-W6-REJ", []byte("id: CRIT-W6-REJ\nkind: criteria\nstatus: rejected\n")))

	casTC, err := fos.getContentAddressableStorage(objects.KindTestCase)
	require.NoError(t, err)
	require.NoError(t, casTC.Create("TST-W6-ERR", []byte("id: TST-W6-ERR\nkind: test_case\nstatus: error\n")))

	activeSubj := map[string]any{objects.FieldKeyID: "BLI-W6-ACTIVE", objects.FieldKeyStatus: "in_progress", objects.FieldKeyCriteriaRefs: []string{"CRIT-W6-ARCH"}}
	require.Error(t, fos.validateReferences(activeSubj, objects.KindBacklogItem))
	require.Error(t, fos.validateReferencedTargetState(activeSubj, objects.KindBacklogItem, objects.FieldKeyCriteriaRefs, objects.KindCriteria, "CRIT-W6-REJ"))
	require.Error(t, fos.validateReferencedTargetState(activeSubj, objects.KindBacklogItem, objects.FieldKeyTestCaseRefs, objects.KindTestCase, "TST-W6-ERR"))
	doneSubj := map[string]any{objects.FieldKeyID: "BLI-W6-DONE", objects.FieldKeyStatus: objects.ObjectStatusComplete}
	require.NoError(t, fos.validateReferencedTargetState(doneSubj, objects.KindBacklogItem, objects.FieldKeyCriteriaRefs, objects.KindCriteria, "CRIT-W6-ARCH"))
	require.NoError(t, fos.validateReferencedTargetState(activeSubj, objects.KindBacklogItem, "other_ref", objects.KindGoal, "GOAL-1"))
}

func assertWave6EmptyKindMtimes(t *testing.T, fos *FileObjectStorage, kind string) {
	t.Helper()
	mt, bmt, err := fos.getKindDirMtimes(kind)
	require.NoError(t, err)
	require.Equal(t, int64(0), mt)
	require.Nil(t, bmt)
}

func TestStorageWave6FileListVal_DiscoveryHelpersAndCASRefresh(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave6TestEnv(t)
	fos, ctx := env.fos, env.ctx

	cnt, err := fos.countHashNamedFilesInKindDir(objects.KindCommandMetric)
	require.NoError(t, err)
	require.Equal(t, 0, cnt)
	cnt, err = fos.countHashNamedFilesInKindDir("unknown_wave6_kind")
	require.NoError(t, err)
	require.Equal(t, 0, cnt)

	cnt, err = fos.getCachedDiskCountOrScan(objects.KindCommandMetric)
	require.NoError(t, err)
	require.Equal(t, 0, cnt)

	goalDir := fos.GetKindDir(objects.KindGoal)
	require.NoError(t, fileutil.RemoveAll(goalDir))
	assertWave6EmptyKindMtimes(t, fos, objects.KindGoal)

	pathsOut, err := fos.ListPathsForDiscovery(ctx, objects.KindGoal)
	require.NoError(t, err)
	require.Nil(t, pathsOut)
	_, err = fos.ListPathsForDiscovery(ctx, "unknown_wave6_kind")
	require.Error(t, err)

	auditDir := fos.GetKindDir(objects.KindAuditEvent)
	bucketDir := filepath.Join(auditDir, "2026-06")
	require.NoError(t, fileutil.EnsureDir(bucketDir))
	hashFile := filepath.Join(bucketDir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.yaml")
	require.NoError(t, fileutil.WriteFile(hashFile, []byte("id: AUD-W6-1\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(auditDir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.yaml"), []byte("id: AUD-W6-2\n"), paths.FilePerm644))
	fos.bucketedCache.Delete(auditDir)

	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "false")
	diskCount, err := fos.getCachedDiskCountOrScan(objects.KindAuditEvent)
	require.NoError(t, err)
	require.Equal(t, 2, diskCount)
	cachedCount, err := fos.getCachedDiskCountOrScan(objects.KindAuditEvent)
	require.NoError(t, err)
	require.Equal(t, 2, cachedCount)

	require.False(t, mtimesMatch(nil, 1, nil))
	require.False(t, mtimesMatch(&casCountCacheEntry{KindDirMtime: 1}, 2, nil))
	require.False(t, mtimesMatch(&casCountCacheEntry{KindDirMtime: 1, BucketMtimes: map[string]int64{"a": 1}}, 1, nil))
	require.False(t, mtimesMatch(&casCountCacheEntry{KindDirMtime: 1, BucketMtimes: map[string]int64{"a": 1}}, 1, map[string]int64{"a": 2}))
	require.True(t, mtimesMatch(&casCountCacheEntry{KindDirMtime: 1, BucketMtimes: map[string]int64{"a": 1}}, 1, map[string]int64{"a": 1}))

	cas, err := fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	require.NoError(t, cas.Create("GOAL-W6-DISC1", []byte("id: GOAL-W6-DISC1\nkind: goal\n")))
	require.NoError(t, cas.Create("GOAL-W6-DISC2", []byte("id: GOAL-W6-DISC2\nkind: goal\n")))
	disc2Path, err := cas.GetFilePathForID("GOAL-W6-DISC2")
	require.NoError(t, err)
	require.NoError(t, fileutil.Remove(disc2Path))

	discovered, err := fos.ListPathsForDiscovery(ctx, objects.KindGoal)
	require.NoError(t, err)
	require.Len(t, discovered, 1)

	fos.triggerBackgroundCASIndexRefresh(objects.KindGoal)
	fos.triggerBackgroundCASIndexRefresh(objects.KindGoal)
}

func TestStorageWave6FileListVal_DiscoveryErrorQueueAndLegacyBranches(t *testing.T) {
	env := newWave6TestEnv(t)
	fos, ctx := env.fos, env.ctx

	// Missing kind dir & unknown kind mtimes.
	goalDir := fos.GetKindDir(objects.KindGoal)
	require.NoError(t, fileutil.RemoveAll(goalDir))
	cnt, err := fos.countHashNamedFilesInKindDir(objects.KindGoal)
	require.NoError(t, err)
	require.Equal(t, 0, cnt)
	assertWave6EmptyKindMtimes(t, fos, "unknown_wave6_kind")

	// ENOTDIR via regular file as processDir triggers non-NotExist Stat errors.
	regFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(regFile, []byte("x"), paths.FilePerm644))
	badFS := &FileObjectStorage{processDir: regFile, projectRoot: env.root}
	_, err = badFS.countHashNamedFilesInKindDir(objects.KindGoal)
	require.Error(t, err)
	_, _, err = badFS.getKindDirMtimes(objects.KindGoal)
	require.Error(t, err)
	_, err = badFS.getCachedDiskCountOrScan(objects.KindGoal)
	require.Error(t, err)
	_, err = badFS.ListPathsForDiscovery(ctx, objects.KindGoal)
	require.Error(t, err)

	// Regular file at kindDir triggers ReadDir failures in countHashNamedFilesInKindDir, getCachedDiskCountOrScan, getKindDirMtimes.
	require.NoError(t, fileutil.WriteFile(goalDir, []byte("file"), paths.FilePerm644))
	_, err = fos.countHashNamedFilesInKindDir(objects.KindGoal)
	require.Error(t, err)
	_, err = fos.getCachedDiskCountOrScan(objects.KindGoal)
	require.Error(t, err)
	statInfo, err := fileutil.Stat(goalDir)
	require.NoError(t, err)
	fos.bucketedCache.Store(goalDir, bucketedCacheEntry{bucketed: true, mtime: statInfo.ModTime().UnixNano()})
	_, _, err = fos.getKindDirMtimes(objects.KindGoal)
	require.Error(t, err)
	fos.bucketedCache.Delete(goalDir)
	require.NoError(t, fileutil.Remove(goalDir))

	// Legacy discovery helper + CAS init error in ListPathsForDiscovery + background refresh error.
	require.NoError(t, fileutil.EnsureDir(goalDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "GOAL-W6-LEG1.yaml"), []byte("id: GOAL-W6-LEG1\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, ".hidden.yaml"), []byte("id: bad\n"), paths.FilePerm644))
	legPaths, err := fos.listPathsForDiscoveryLegacy(ctx, objects.KindGoal, goalDir, logging.NewEventLogger(ctx))
	require.NoError(t, err)
	require.NotEmpty(t, legPaths)

	fos.triggerBackgroundCASIndexRefresh("unknown_wave6_kind")
}

func TestStorageWave6FileListVal_CLIDurabilityAndProviderUnwrap(t *testing.T) {
	t.Setenv(zqkenv.StreamStorageEnabled().Name(), "true")
	env := newWave6TestEnv(t)
	tmpDir, fos := env.root, env.fos

	flushCtx, cancel := DurabilityFlushContext()
	defer cancel()
	_, hasDeadline := flushCtx.Deadline()
	require.True(t, hasDeadline)

	emptyFS := &FileObjectStorage{}
	require.NoError(t, emptyFS.EnsureCLIObjectMutationVisible(flushCtx, nil))
	require.NoError(t, EnsureCLIObjectMutationVisibleForProvider(flushCtx, fos, "", nil))

	require.NoError(t, fos.EnsureCLIObjectMutationVisible(flushCtx, nil))
	require.NoError(t, fos.EnsureCLIObjectMutationVisible(flushCtx, []string{"", objects.KindGoal, objects.KindCommandMetric}))

	buf := NewObjectWriteBuffer()
	buf.Enqueue(OpCreate, objects.KindGoal, "GOAL-W6-BUF", 1, []byte("id: GOAL-W6-BUF\n"))
	prevBuf := fos.loadWriteBuffer()
	fos.storeWriteBuffer(buf)
	t.Cleanup(func() { fos.storeWriteBuffer(prevBuf) })
	canceledCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	require.Error(t, fos.EnsureCLIObjectMutationVisible(canceledCtx, []string{objects.KindGoal}))
	fos.storeWriteBuffer(prevBuf)

	batching := &BatchingObjectStorage{ObjectStorageProvider: fos}
	hybrid := NewHybridObjectStorage(fos, &metricStubStorage{})
	factory := &StorageFactory{defaultStorage: fos, providers: map[string]ObjectStorageProvider{}}
	routing := NewRoutingObjectStorage(factory)
	u1 := &wave6UnderlyingWrapper{inner: batching}
	u2 := &wave6UnwrapWrapper{inner: hybrid}

	require.NotEmpty(t, unwrapProvidersForMutationFlush(u1, []string{objects.KindGoal}))
	require.NotEmpty(t, unwrapProvidersForMutationFlush(u2, []string{objects.KindGoal}))
	require.NotEmpty(t, unwrapProvidersForMutationFlush(routing, []string{"", objects.KindGoal}))

	require.NoError(t, EnsureCLIObjectMutationVisibleForProvider(flushCtx, u1, tmpDir, []string{objects.KindGoal}))

	// Wrapped provider propagates EnsureCLIObjectMutationVisible error.
	errBuf := NewObjectWriteBuffer()
	errBuf.Enqueue(OpCreate, objects.KindGoal, "GOAL-W6-ERR", 1, []byte("id: GOAL-W6-ERR\n"))
	fos.storeWriteBuffer(errBuf)
	require.Error(t, EnsureCLIObjectMutationVisibleForProvider(canceledCtx, u1, tmpDir, []string{objects.KindGoal}))
	fos.storeWriteBuffer(prevBuf)

	require.False(t, isSchedulerRunning(tmpDir))
	require.NoError(t, EnsureCLIObjectMutationVisibleForProvider(flushCtx, &metricStubStorage{}, tmpDir, []string{objects.KindGoal}))

	seedWave6SchedulerPID(t, tmpDir, "not-an-int")
	require.False(t, isSchedulerRunning(tmpDir))

	// Seed a CAS goal & flush index so darwin visibility check succeeds immediately.
	cas, err := fos.getContentAddressableStorage(objects.KindGoal)
	require.NoError(t, err)
	require.NoError(t, cas.Create("GOAL-W6-VIS1", []byte("id: GOAL-W6-VIS1\nkind: goal\n")))
	require.NoError(t, fos.EnsureCLIObjectMutationVisible(flushCtx, []string{objects.KindGoal}))

	seedWave6SchedulerPID(t, tmpDir, fmt.Sprintf("%d:meta", os.Getpid()))
	require.True(t, isSchedulerRunning(tmpDir))
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shortCancel()

	// Real write-behind worker drain with hadBufferedWork=true and running scheduler PID.
	drainBuf := NewObjectWriteBuffer()
	worker := NewObjectWriteBehindWorker(drainBuf, nil, tmpDir, fos)
	require.NoError(t, worker.Start(context.Background()))
	prevWorker := fos.loadWriteBehindWorker()
	fos.storeWriteBuffer(drainBuf)
	fos.storeWriteBehindWorker(worker)
	t.Cleanup(func() {
		fos.storeWriteBuffer(prevBuf)
		fos.storeWriteBehindWorker(prevWorker)
		worker.Stop()
	})
	drainBuf.Enqueue(OpDelete, objects.KindGoal, "GOAL-W6-DRAIN1", 1, nil)
	require.NoError(t, fos.EnsureCLIObjectMutationVisible(shortCtx, []string{objects.KindGoal}))

	require.NoError(t, EnsureCLIObjectMutationVisibleForProvider(shortCtx, &metricStubStorage{}, tmpDir, []string{"", objects.KindGoal}))
}
