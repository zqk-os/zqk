package storage

import (
	"context"
	"path/filepath"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

func (f *FileObjectStorage) listCASPath(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter, effectiveLimit int, cacheable bool, eventLogger *logging.EventLogger) (*QueryResult, error) {
	cas, err := f.getContentAddressableStorage(filter.Kind)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}

	if res, handled, err := f.listHighVolumeCacheTimeWindow(ctx, filter, effectiveLimit, cacheable, eventLogger); handled || err != nil {
		return res, err
	}
	if res, handled, err := f.listAuditEventDateRange(ctx, filter, effectiveLimit, cacheable); handled || err != nil {
		return res, err
	}
	if res, handled, err := f.listHighVolumeCacheOlderThan(ctx, filter, effectiveLimit); handled || err != nil {
		return res, err
	}
	if res, handled, err := f.listCASOldestIDs(ctx, idxFromCAS(cas), filter, effectiveLimit, cacheable); handled || err != nil {
		return res, err
	}

	return f.listCASPathGeneral(ctx, secCtx, storageCtx, filter, effectiveLimit, cacheable, cas, eventLogger)
}

type wave5CASIndexGetter interface {
	GetIndex() *filecas.IDIndex
}

func idxFromCAS(cas wave5CASIndexGetter) *filecas.IDIndex {
	if cas == nil {
		return nil
	}
	return cas.GetIndex()
}

func (f *FileObjectStorage) listHighVolumeCacheTimeWindow(ctx context.Context, filter ListFilter, effectiveLimit int, cacheable bool, eventLogger *logging.EventLogger) (*QueryResult, bool, error) {
	if !IsHighVolumeKindForCache(filter.Kind) || filter.SortBy != objects.FieldKeyCreatedAt || !filter.SortAsc ||
		!crud.ListFilterIsOnlyCreatedAtRange(filter.Filters) {
		return nil, false, nil
	}
	cache := GetGlobalHighVolumeEventCache()
	if cache == nil || !cache.IsPopulatedForProject(f.projectRoot) {
		return nil, false, nil
	}
	startTime, endTime, ok := crud.ParseCreatedAtRangeFromFilters(filter.Filters)
	if !ok {
		return nil, false, nil
	}
	requestCount := filter.Offset + effectiveLimit
	if effectiveLimit == 0 {
		requestCount = 0
	}
	eventIDs := cache.QueryByTimeWindow(startTime, endTime, requestCount)
	if len(eventIDs) <= filter.Offset {
		StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainHVTimeWindowCacheSparseDebug).
			Int("cache_ids", len(eventIDs)).
			Int("offset", filter.Offset).
			Log()
		return nil, false, nil
	}

	pageIDs := slicePageIDs(eventIDs, filter.Offset, effectiveLimit)
	objectList, err := f.loadCASListPageByIDs(ctx, filter, pageIDs)
	if err != nil {
		return nil, true, err
	}
	result := buildProjectedQueryResult(filter.Kind, filter, objectList, len(eventIDs))
	if cacheable && effectiveLimit > 0 {
		SetListCache(f.projectRoot, &filter, effectiveLimit, result)
	}
	return result, true, nil
}

func (f *FileObjectStorage) listAuditEventDateRange(ctx context.Context, filter ListFilter, effectiveLimit int, cacheable bool) (*QueryResult, bool, error) {
	if filter.Kind != objects.KindAuditEvent || filter.SortBy != objects.FieldKeyCreatedAt || !filter.SortAsc ||
		!crud.ListFilterIsOnlyCreatedAtRange(filter.Filters) {
		return nil, false, nil
	}
	startTime, endTime, ok := crud.ParseCreatedAtRangeFromFilters(filter.Filters)
	if !ok {
		return nil, false, nil
	}
	dirName := objects.GetDirectoryFromKind(filter.Kind)
	if dirName == emptyValue {
		return nil, false, nil
	}
	kindDir := filepath.Join(f.processDir, dirName)
	pathsInRange := f.walkBucketedStorageByDateRange(ctx, kindDir, startTime, endTime)
	if len(pathsInRange) == 0 {
		return nil, false, nil
	}
	EmitListCountWaitProgress(ctx)
	listCtx, err := AcquireListCountSlot(ctx)
	if err != nil {
		return nil, true, err
	}
	defer ReleaseListCountSlot(ctx)
	objectList, listErr := f.listObjectsFromPaths(listCtx, pathsInRange, filter.Kind, filter.Filters)
	if listErr != nil {
		return nil, true, listErr
	}
	result := sortSliceAndBuildQueryResult(filter, effectiveLimit, objectList)
	if cacheable && effectiveLimit > 0 && len(result.Objects) > 0 {
		SetListCache(f.projectRoot, &filter, effectiveLimit, result)
	}
	return result, true, nil
}

func (f *FileObjectStorage) listHighVolumeCacheOlderThan(ctx context.Context, filter ListFilter, effectiveLimit int) (*QueryResult, bool, error) {
	if !IsHighVolumeKindForCache(filter.Kind) || filter.SortBy != objects.FieldKeyCreatedAt || !filter.SortAsc {
		return nil, false, nil
	}
	cutoff, ok := crud.ParseCreatedAtOlderThan(filter.Filters)
	if !ok {
		return nil, false, nil
	}
	cache := GetGlobalHighVolumeEventCache()
	if cache == nil || !cache.IsPopulatedForProject(f.projectRoot) {
		return nil, false, nil
	}
	requestCount := computeOlderThanCacheRequestCount(filter.Offset, effectiveLimit)
	eventIDs := cache.QueryOlderThan(cutoff, requestCount)
	if len(eventIDs) == 0 {
		return nil, false, nil
	}
	objectList, err := f.loadCASListPageByIDs(ctx, filter, eventIDs)
	if err != nil {
		return nil, true, err
	}
	return sortSliceAndBuildQueryResult(filter, effectiveLimit, objectList), true, nil
}

func (f *FileObjectStorage) listCASOldestIDs(ctx context.Context, idx *filecas.IDIndex, filter ListFilter, effectiveLimit int, cacheable bool) (*QueryResult, bool, error) {
	if effectiveLimit <= 0 || filter.SortBy != objects.FieldKeyCreatedAt || !filter.SortAsc || StreamStorageEnabledForKind(filter.Kind) || idx == nil {
		return nil, false, nil
	}
	oldest := idx.OldestIDs(filter.Offset + effectiveLimit)
	if len(oldest) <= filter.Offset {
		return nil, false, nil
	}
	ids := slicePageIDs(oldest, filter.Offset, effectiveLimit)
	objectList, err := f.loadCASListPageByIDs(ctx, filter, ids)
	if err != nil {
		return nil, true, err
	}
	sortObjects(objectList, objects.FieldKeyCreatedAt, true)
	result := buildProjectedQueryResult(filter.Kind, filter, objectList, len(objectList))
	if cacheable && effectiveLimit > 0 {
		SetListCache(f.projectRoot, &filter, effectiveLimit, result)
	}
	return result, true, nil
}

func (f *FileObjectStorage) loadCASListPageByIDs(ctx context.Context, filter ListFilter, ids []string) ([]map[string]any, error) {
	cas, err := f.getContentAddressableStorage(filter.Kind)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}
	EmitListCountWaitProgress(ctx)
	listCtx, err := AcquireListCountSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer ReleaseListCountSlot(ctx)
	return f.listAuditEventsByIDs(listCtx, cas, filter.Kind, ids, filter.Filters)
}

func sortSliceAndBuildQueryResult(filter ListFilter, effectiveLimit int, objectList []map[string]any) *QueryResult {
	sortObjects(objectList, objects.FieldKeyCreatedAt, true)
	totalCount := len(objectList)
	objectList = sliceObjectPage(objectList, filter.Offset, effectiveLimit)
	return buildProjectedQueryResult(filter.Kind, filter, objectList, totalCount)
}

func slicePageIDs(ids []string, offset, limit int) []string {
	page := ids[offset:]
	if limit > 0 && len(page) > limit {
		return page[:limit]
	}
	return page
}

func sliceObjectPage(objs []map[string]any, offset, limit int) []map[string]any {
	total := len(objs)
	start := offset
	if start > total {
		start = total
	}
	end := start + limit
	if limit == 0 || end > total {
		end = total
	}
	return objs[start:end]
}

func computeOlderThanCacheRequestCount(offset, effectiveLimit int) int {
	requestCount := offset + effectiveLimit
	if effectiveLimit == 0 {
		return 2000
	}
	if requestCount < 2000 {
		requestCount *= 2
		if requestCount > 2000 {
			requestCount = 2000
		}
	}
	return requestCount
}

func buildProjectedQueryResult(kind string, filter ListFilter, objectList []map[string]any, totalCount int) *QueryResult {
	projected := applyListFieldProjection(kind, filter, objectList)
	return &QueryResult{
		Objects: projected,
		Groups:  make(map[string][]map[string]any),
		Meta:    map[string]any{"total_count": totalCount, ConstStreamReturnedCount: len(projected)},
	}
}

var _ = time.RFC3339
