package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/when"
)

const (
	// highVolumeCacheStaleDelta: if index (or disk) count exceeds cache count by this much, treat cache as stale and invalidate.
	highVolumeCacheStaleDelta = 500
	// highVolumeCacheStaleRatio: if cache count is less than indexCount/this, treat cache as stale (e.g. indexCount/2).
	highVolumeCacheStaleRatio = 2
	// casIndexReconcileDelta: if disk count exceeds CAS index count by this much, repopulate index from disk.
	casIndexReconcileDelta = 100
	// highVolumeCASCountFastPathThreshold: when index has at least this many IDs for audit_event/*_metric, skip
	// reconcile check and legacy ID-based scan so Count() stays fast (avoids 500s+ catch_up phase in aggregation).
	highVolumeCASCountFastPathThreshold = 5000
)

func (f *FileObjectStorage) Query(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, query Query) (*QueryResult, error) {
	if query.Type != QueryTypeFilter {
		return nil, errfmt.Errorf(ConstStreamFileBackendOnlySupportsFilterQueries)
	}

	// Convert query to ListFilter
	filter := ListFilter{
		Kind:    query.Kind,
		Filters: query.Parameters,
	}

	result, err := f.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return nil, err
	}

	// List already returns a QueryResult with grouping applied if requested
	return result, nil
}

// Exists checks if an object exists by ID
// More efficient than Read() as it doesn't load the object
// Checks cache first for performance, then validates against file system
func (f *FileObjectStorage) Exists(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}

	// Normalize account IDs: convert filename format (account-username) to ID format (account:username)
	// This handles cases where account IDs are passed in filename format instead of ID format
	normalizedID := id
	if strings.HasPrefix(id, "account-") && !strings.HasPrefix(id, "account:") {
		// Convert account-ide-seat-01 ->
		username := strings.TrimPrefix(id, "account-")
		normalizedID = fmt.Sprintf("account:%s", username)
	}

	// Infer kind from ID
	if err := f.idValidator.LoadPatterns(); err != nil {
		return false, errfmt.Newf(ConstStreamFailedToLoadIdPatterns).Wrap(err)
	}
	kind := f.idValidator.InferKindFromID(normalizedID)
	if kind == emptyValue {
		return false, errfmt.Errorf(ConstStreamCouldNotInferKindFromIdStr, id)
	}

	// Use normalized ID for file path lookup
	id = normalizedID

	// Check permission
	if err := f.checkPermission(secCtx, "read", kind); err != nil {
		return false, err
	}

	// Stream-backed kinds: resolve path from stream registry only; no CAS.
	if StreamStorageEnabledForKind(kind) {
		return f.existsStreamBacked(ctx, id, kind)
	}

	if cachedLivePath(id) != emptyValue {
		return true, nil
	}

	// For CAS-enabled kinds, check the CAS index first so "not found" returns (false, nil)
	// instead of an error (getObjectFilePath returns error for non-existing CAS objects).
	if f.usesContentAddressableStorage(kind) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		cas, err := f.getContentAddressableStorage(kind)
		if err == nil {
			// Erase tombstone linger: Exists stays true
			// during erase shockwave until FINALIZE blob GC.
			if cas.IsErasePending(id) {
				return true, nil
			}
			_, hashErr := cas.GetHashForID(id)
			if hasHash := hashErr == nil; !hasHash {
				return f.existsOnDraftPlaneAndCoupleCache(kind, id), nil
			}
			// Index can list an ID after the hash file was removed; existence requires on-disk file.
			_, pathErr := cas.GetFilePathForID(id)
			if pathErr == nil {
				return true, nil
			}
			return f.existsOnDraftPlaneAndCoupleCache(kind, id), nil
		}
		if f.objectDraftPlaneExists(kind, id) {
			return true, nil
		}
		// CAS kind but could not get CAS instance (e.g. kind dir missing). Do not call
		// getObjectFilePath—it would error for missing IDs. Treat as not found.
		return false, nil
	}

	// Get file path (for non-CAS kinds or CAS fallback)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	filePath, err := f.getObjectFilePath(id, kind)
	if err != nil {
		return false, err
	}

	// For non-CAS kinds, check file existence
	// Note: We don't check cache here because:
	// 1. Cache is primarily for reference checking in the check command
	// 2. File system is the source of truth
	// 3. fileutil.Stat() is very fast (just metadata, no file content read)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return fileExistsOnDisk(filePath, ConstStreamFailedToCheckFileExistence)
}

func (f *FileObjectStorage) existsOnDraftPlaneAndCoupleCache(kind, id string) bool {
	if !f.objectDraftPlaneExists(kind, id) {
		return false
	}
	if cacheErr := coupleObjectIDCacheLivePath(id, kind, f.objectDraftPlanePath(kind, id)); cacheErr != nil {
		logging.LogSwallowedError(cacheErr)
	}
	return true
}

// Count counts objects matching the filter
// More efficient than List() as it doesn't load objects into memory
// Uses high-volume event cache for fast counts when available
//
// Count counts objects matching the filter
// More efficient than List() as it doesn't load objects into memory
// Uses high-volume event cache for fast counts when available
//
//nolint:gocritic // Interface requires value semantics for ListFilter
//nolint:gocritic // Interface requires value semantics for ListFilter
func (f *FileObjectStorage) Count(ctx context.Context, secCtx *pkgctx.SecurityContext, filter ListFilter) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := f.checkPermission(secCtx, "read", filter.Kind); err != nil {
		return 0, err
	}

	f.refreshCASKindIfStale(filter.Kind)

	if IsHighVolumeKindForCache(filter.Kind) {
		if count, ok := f.tryHighVolumeCacheCount(ctx, filter); ok {
			return count + f.draftPlaneOnlyMatchingCount(ctx, filter), nil
		}
	}

	if StreamStorageEnabledForKind(filter.Kind) {
		return f.countStreamBackedKind(ctx, secCtx, filter)
	}

	dirName := objects.GetDirectoryFromKind(filter.Kind)
	if dirName == emptyValue {
		return 0, errfmt.Errorf(ConstStreamUnknownObjectKindStr, filter.Kind)
	}

	kindDir := filepath.Join(f.processDir, dirName)
	usesBucketing := f.usesBucketedStorage(filter.Kind, kindDir)

	var (
		n        int
		countErr error
	)
	if len(filter.Filters) == 0 {
		if f.usesContentAddressableStorage(filter.Kind) {
			n, countErr = f.countFromCASIndex(ctx, filter.Kind, kindDir)
		} else {
			n, countErr = f.countFiles(ctx, kindDir, usesBucketing)
		}
	} else {
		n, countErr = f.countWithFilters(ctx, kindDir, filter, usesBucketing)
	}
	if countErr != nil {
		return 0, countErr
	}
	return n + f.draftPlaneOnlyMatchingCount(ctx, filter), nil
}

func (f *FileObjectStorage) tryHighVolumeCacheCount(ctx context.Context, filter ListFilter) (int, bool) {
	cache := GetGlobalHighVolumeEventCache()
	if cache == nil || !cache.IsPopulatedForProject(f.projectRoot) {
		return 0, false
	}
	f.invalidateHighVolumeCacheIfStale(cache, filter.Kind)
	if !cache.IsPopulatedForProject(f.projectRoot) {
		return 0, false
	}
	return f.runHighVolumeCacheCountPipeline(ctx, filter, cache)
}

func (f *FileObjectStorage) invalidateHighVolumeCacheIfStale(cache *HighVolumeEventCache, kind string) {
	kindDir := filepath.Join(f.processDir, objects.GetDirectoryFromKind(kind))
	if kindDir == emptyValue || !f.usesContentAddressableStorage(kind) {
		return
	}
	cas, err := f.getContentAddressableStorage(kind)
	if err != nil || cas == nil {
		return
	}
	indexIDs, listErr := cas.ListIDs()
	if listErr != nil {
		return
	}
	indexCount := len(indexIDs)
	cacheCount := cache.CountByKind(kind)
	if indexCount > 0 && (cacheCount < indexCount/highVolumeCacheStaleRatio || indexCount > cacheCount+highVolumeCacheStaleDelta || cacheCount > indexCount+highVolumeCacheStaleDelta) {
		cache.InvalidateForProject(f.projectRoot)
		return
	}
	if indexCount == 0 {
		diskCount, diskErr := f.getCachedDiskCountOrScan(kind)
		if diskErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, diskErr).Log()
		}
		if diskCount > cacheCount+highVolumeCacheStaleDelta || cacheCount > diskCount+highVolumeCacheStaleDelta {
			cache.InvalidateForProject(f.projectRoot)
		}
	}
}

type hvCacheCountInput struct {
	filter ListFilter
	cache  *HighVolumeEventCache
}

type hvCacheCountDecision struct {
	kind         string
	cache        *HighVolumeEventCache
	canUseCache  bool
	timeFilter   map[string]any
	haveTimeSpec bool
}

type hvCacheCountOutcome struct {
	used  bool
	count int
}

func (f *FileObjectStorage) runHighVolumeCacheCountPipeline(ctx context.Context, filter ListFilter, cache *HighVolumeEventCache) (int, bool) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	pl := pipeline.NewBuilder(ConstStreamHighVolumeCacheCount, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage(pipeline.StageIngest, func(pctx *pipeline.Context, payload any) (any, error) {
			return payload, nil
		}).
		AddStage(pipeline.StageNormalize, normalizeHighVolumeCacheCount).
		AddStage(pipeline.StageCommit, commitHighVolumeCacheCount).
		AddStage(pipeline.StageFinalize, func(pctx *pipeline.Context, payload any) (any, error) {
			return payload, nil
		}).
		Build()

	out, runErr := pl.Run(&pipeline.Context{Ctx: ctx, Outcome: make(map[string]any)}, &hvCacheCountInput{filter: filter, cache: cache})
	if runErr == nil {
		if oc, ok := out.(*hvCacheCountOutcome); ok && oc != nil && oc.used {
			return oc.count, true
		}
	}
	return 0, false
}

func normalizeHighVolumeCacheCount(_ *pipeline.Context, payload any) (any, error) {
	in, ok := nildecode.DecodeNonNilPayload[*hvCacheCountInput](payload)
	if !ok {
		return nil, errfmt.Errorf(ConstStreamNormalizeExpectedCachecountinputGotType, payload)
	}
	canUseCache := true
	var timeFilter map[string]any
	if filters := in.filter.Filters; filters != nil {
		tf, tfOK := filters[objects.FieldKeyCreatedAt].(map[string]any)
		when.When(func() bool { return tfOK }).Then(func() {
			timeFilter = tf
		}).OrElse(func() {
			if len(filters) > 1 || (len(filters) == 1 && filters[objects.FieldKeyCreatedAt] == nil) {
				canUseCache = false
			}
		}).Run()
	}
	return &hvCacheCountDecision{
		kind:         in.filter.Kind,
		cache:        in.cache,
		canUseCache:  canUseCache,
		timeFilter:   timeFilter,
		haveTimeSpec: timeFilter != nil,
	}, nil
}

func commitHighVolumeCacheCount(_ *pipeline.Context, payload any) (any, error) {
	in, ok := nildecode.DecodeNonNilPayload[*hvCacheCountDecision](payload)
	if !ok || in.cache == nil || !in.canUseCache {
		return &hvCacheCountOutcome{used: false}, nil
	}
	if in.timeFilter == nil {
		return &hvCacheCountOutcome{used: true, count: in.cache.CountByKind(in.kind)}, nil
	}

	startTime, endTime, valid := parseCreatedAtWindow(in.timeFilter)
	if !valid {
		return &hvCacheCountOutcome{used: false}, nil
	}
	return &hvCacheCountOutcome{used: true, count: in.cache.CountByTimeWindow(startTime, endTime)}, nil
}

func parseCreatedAtWindow(timeFilter map[string]any) (time.Time, time.Time, bool) {
	var startTime, endTime time.Time
	for _, op := range []struct {
		key       string
		isEnd     bool
		exclusive bool
	}{
		{key: "$lt", isEnd: true},
		{key: "$lte", isEnd: true},
		{key: "$gte"},
		{key: "$gt", exclusive: true},
	} {
		raw := objects.GetString(timeFilter, op.key)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			continue
		}
		switch {
		case op.isEnd:
			endTime = t
		case op.exclusive:
			startTime = t.Add(time.Nanosecond)
		default:
			startTime = t
		}
	}
	if startTime.IsZero() && endTime.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	if endTime.IsZero() {
		endTime = time.Now().UTC().Add(24 * time.Hour)
	}
	return startTime, endTime, true
}

func (f *FileObjectStorage) countStreamBackedKind(ctx context.Context, secCtx *pkgctx.SecurityContext, filter ListFilter) (int, error) {
	if len(filter.Filters) == 0 {
		casAndLegacy := 0
		if f.usesContentAddressableStorage(filter.Kind) {
			casIDs, casErr := f.getContentAddressableStorageIDs(filter.Kind)
			if casErr != nil {
				logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, casErr).Log()
			}
			casAndLegacy = len(casIDs)
		}
		streamCount := len(ListStreamIDsFromPersistentRegistry(f.projectRoot, filter.Kind))
		return casAndLegacy + streamCount, nil
	}
	return f.countStreamSegmentsWithFilters(ctx, secCtx, filter)
}

// countFromCASIndex counts objects using the CAS index and legacy ID-named files (same as List).
// Optimized for performance: when index is empty, uses cached disk count and triggers background refresh
// instead of blocking on full directory scan. This keeps Count() responsive (e.g. "zqk object count" over 78 kinds).
