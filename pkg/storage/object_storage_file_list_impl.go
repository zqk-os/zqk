package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/zqk-os/zqk/pkg/storage/crud"
	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

type listStorageContext = pkgctx.StorageContext

type nonCASParseResult struct {
	parsed *objects.ParsedObject
	err    error
}

func deduplicateObjectListByID(objectList []map[string]any) []map[string]any {
	finalSeenIDs := make(map[string]bool, len(objectList))
	deduplicatedList := make([]map[string]any, 0, len(objectList))
	for _, obj := range objectList {
		objID := objects.GetString(obj, objects.FieldKeyID)
		if objID != emptyValue {
			if !finalSeenIDs[objID] {
				finalSeenIDs[objID] = true
				deduplicatedList = append(deduplicatedList, obj)
			}
		} else {
			deduplicatedList = append(deduplicatedList, obj)
		}
	}
	return deduplicatedList
}

func projectAndSetResultObjects(kind string, filter ListFilter, result *QueryResult, objectList []map[string]any) {
	objectList = applyListFieldProjection(kind, filter, objectList)
	result.Objects = objectList
	projectQueryResultGroups(kind, filter, result)
	result.Meta[ConstStreamReturnedCount] = len(objectList)
}

func (f *FileObjectStorage) ListImpl(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *listStorageContext, filter ListFilter) (*QueryResult, error) {
	if err := f.checkPermission(secCtx, "read", filter.Kind); err != nil {
		return nil, err
	}

	// Revalidate CAS index against disk before checking list cache so out-of-process
	// mutations (CLI/hooks/subagents) immediately invalidate stale list entries.
	f.refreshCASKindIfStale(filter.Kind)

	cacheable := filter.Kind != objects.KindKeystoreEntry
	effectiveLimit := crud.EffectiveListLimit(&filter, storageCtx)
	if cacheable && effectiveLimit > 0 {
		if cached, ok := GetListCache(f.projectRoot, &filter, effectiveLimit); ok {
			return cached, nil
		}
	}

	eventLogger := logging.NewEventLogger(ctx)
	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainOperationStartingDebug).
		Kind(filter.Kind).
		Log()

	if StreamStorageEnabledForKind(filter.Kind) {
		return f.listStreamBackedOnly(ctx, secCtx, storageCtx, filter, effectiveLimit, cacheable, eventLogger)
	}
	if f.usesContentAddressableStorage(filter.Kind) {
		return f.listCASPath(ctx, secCtx, storageCtx, filter, effectiveLimit, cacheable, eventLogger)
	}

	return f.listNonCASPath(ctx, secCtx, storageCtx, filter, effectiveLimit, cacheable, eventLogger)
}

func (f *FileObjectStorage) listNonCASPath(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *listStorageContext, filter ListFilter, effectiveLimit int, cacheable bool, eventLogger *logging.EventLogger) (*QueryResult, error) {
	kindDir, err := f.resolveKindDir(filter.Kind)
	if err != nil {
		return nil, err
	}
	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainOperationDebug).
		String("kind_dir", kindDir).
		String("process_dir", f.processDir).
		String("dir_name", filepath.Base(kindDir)).
		Log()

	if _, statErr := fileutil.Stat(kindDir); statErr != nil {
		if fileutil.IsNotExist(statErr) {
			return f.emptyNonCASListResult(filter, effectiveLimit, cacheable, kindDir, eventLogger), nil
		}
		return nil, errfmt.Newf(ConstStreamFailedToStatKindDirectory).Wrap(statErr)
	}

	listCtx, releaseSlot, err := AcquireListCountContext(ctx)
	if err != nil {
		return nil, err
	}
	defer releaseSlot()

	filePaths, err := f.resolveNonCASFilePaths(listCtx, filter, kindDir, eventLogger)
	if err != nil {
		return nil, err
	}
	if listCtx.Err() != nil {
		return nil, listCtx.Err()
	}

	results, err := f.parseNonCASFilesParallel(listCtx, filePaths, filter, eventLogger)
	if err != nil {
		return nil, err
	}

	parsedObjects, seenIDs, err := collectParsedListResults(listCtx, results, len(filePaths), eventLogger)
	if err != nil {
		return nil, err
	}

	parsedObjects = f.mergeNonCASWriteBehind(parsedObjects, seenIDs, filter.Kind)
	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainCollectedParsedSortDebug).
		Int("object_count", len(parsedObjects)).
		Int("unique_ids", len(seenIDs)).
		Log()

	return f.finalizeNonCASListResult(secCtx, storageCtx, filter, effectiveLimit, cacheable, parsedObjects), nil
}

func (f *FileObjectStorage) emptyNonCASListResult(filter ListFilter, effectiveLimit int, cacheable bool, kindDir string, eventLogger *logging.EventLogger) *QueryResult {
	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainKindDirMissingDebug).
		String("kind_dir", kindDir).
		Log()
	emptyResult := &QueryResult{
		Objects: []map[string]any{},
		Groups:  make(map[string][]map[string]any),
		Meta:    map[string]any{"total_count": 0},
	}
	if cacheable && effectiveLimit > 0 {
		SetListCache(f.projectRoot, &filter, effectiveLimit, emptyResult)
	}
	return emptyResult
}

func (f *FileObjectStorage) resolveNonCASFilePaths(listCtx context.Context, filter ListFilter, kindDir string, eventLogger *logging.EventLogger) ([]string, error) {
	var bucketStrategy BucketStrategy
	if filter.Kind != objects.KindBucketingStrategy && filter.Kind != objects.KindSynonym {
		if registry := f.getBucketStrategyRegistry(listCtx); registry != nil {
			if strategy, stratErr := registry.GetStrategyForKind(listCtx, filter.Kind); stratErr == nil {
				bucketStrategy = strategy
			}
		}
	}

	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainCollectingFilePathsDebug).
		Kind(filter.Kind).
		String("kind_dir", kindDir).
		String("has_strategy", fmt.Sprintf("%v", bucketStrategy != nil)).
		Log()

	timeRange := f.extractTimeRangeFromFilters(filter.Filters)
	filePaths, err := f.collectFilePathsWithStrategy(listCtx, filter.Kind, kindDir, bucketStrategy, timeRange, eventLogger)
	if err != nil {
		return nil, errfmt.Newf(ConstStreamFailedToCollectFilePaths).Wrap(err)
	}

	return deduplicateNormalizedPaths(filePaths), nil
}

func deduplicateNormalizedPaths(filePaths []string) []string {
	seenPaths := make(map[string]bool, len(filePaths))
	deduplicatedPaths := make([]string, 0, len(filePaths))
	for _, path := range filePaths {
		absPath, err := filepath.Abs(path)
		if err != nil {
			absPath = path
		}
		absPath = filepath.Clean(absPath)
		if !seenPaths[absPath] {
			seenPaths[absPath] = true
			deduplicatedPaths = append(deduplicatedPaths, path)
		}
	}
	return deduplicatedPaths
}

func (f *FileObjectStorage) parseNonCASFilesParallel(listCtx context.Context, filePaths []string, filter ListFilter, eventLogger *logging.EventLogger) (<-chan nonCASParseResult, error) {
	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainParallelReadStartDebug).
		Int("file_count", len(filePaths)).
		Log()

	listMaxWorkers := getListReadWorkers()
	results := make(chan nonCASParseResult, listMaxWorkers*2)
	numWorkers := listMaxWorkers
	if len(filePaths) < numWorkers {
		numWorkers = len(filePaths)
	}
	if numWorkers == 0 {
		StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainNoFilePathsDebug).Log()
		close(results)
		return results, nil
	}

	workCh := make(chan string, len(filePaths))
	for _, p := range filePaths {
		select {
		case <-listCtx.Done():
			return nil, listCtx.Err()
		case workCh <- p:
		}
	}
	close(workCh)

	var listWg sync.WaitGroup
	fileListBud := goroutinelabels.DefaultBudget()
	for w := 0; w < numWorkers; w++ {
		parseBuilder := goroutinelabels.NewGoroutine(
			ConstStreamFileStorageParseFile,
			ConstStreamListFileWorker,
		).WithWaitGroup(&listWg)
		if w > 0 && fileListBud != nil {
			parseBuilder = parseBuilder.WithBudget(fileListBud)
		}
		parseBuilder.StartSimple(func() {
			f.runNonCASParseWorker(listCtx, workCh, results, filter)
		})
	}

	goroutinelabels.NewGoroutine(ConstStreamFileStorageListResultsCloser, ConstStreamWaitingForListWorkersAndClosingResultsChannel).
		WithCleanup(func() {
			close(results)
		}).
		StartSimple(func() {
			listWg.Wait()
			StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainWorkersCompletedDebug).Log()
		})

	return results, nil
}

func (f *FileObjectStorage) runNonCASParseWorker(listCtx context.Context, workCh <-chan string, results chan<- nonCASParseResult, filter ListFilter) {
	for filePathCopy := range workCh {
		select {
		case <-listCtx.Done():
			select {
			case results <- nonCASParseResult{nil, listCtx.Err()}:
			case <-listCtx.Done():
				return
			}
			continue
		default:
		}
		parsed, err := f.parseSingleNonCASFile(filePathCopy, filter)
		select {
		case results <- nonCASParseResult{parsed: parsed, err: err}:
		case <-listCtx.Done():
			return
		}
	}
}

func (f *FileObjectStorage) parseSingleNonCASFile(filePath string, filter ListFilter) (*objects.ParsedObject, error) {
	if IsObjectDraftPlanePath(f.projectRoot, filePath) {
		return nil, nil
	}
	obj, err := f.readObjectFileFast(filePath)
	if err != nil {
		return nil, err
	}
	parsed, err := objects.ParseObject(obj)
	if err != nil {
		parsed = &objects.ParsedObject{Raw: obj}
	}
	objKind, ok := parsed.GetField(objects.FieldKeyKind)
	if !ok || objKind == nil {
		if rawKind := objects.GetString(parsed.Raw, objects.FieldKeyKind); rawKind != emptyValue {
			objKind = rawKind
		}
	}
	if objKindStr, isStr := objKind.(string); isStr && objKindStr != filter.Kind {
		return nil, nil
	}
	if !f.matchesFiltersParsed(parsed, filter.Filters) {
		return nil, nil
	}
	return parsed, nil
}

func collectParsedListResults(listCtx context.Context, results <-chan nonCASParseResult, totalFiles int, eventLogger *logging.EventLogger) ([]*objects.ParsedObject, map[string]bool, error) {
	StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainCollectingResultsDebug).
		Int("file_count", totalFiles).
		Log()

	parsedObjects := make([]*objects.ParsedObject, 0)
	seenIDs := make(map[string]bool)
	collectedCount := 0
	for {
		select {
		case <-listCtx.Done():
			StorageLog(eventLogger.Logger()).Warn(LogEventStorageListMainContextCancelledCollectWarn).
				Int("collected", collectedCount).
				Int("expected", totalFiles).
				Log()
			return nil, nil, listCtx.Err()
		case result, ok := <-results:
			if !ok {
				StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainAllResultsCollectedDebug).
					Int(ConstStreamTotalCollected, collectedCount).
					Int("total_files", totalFiles).
					Log()
				return parsedObjects, seenIDs, nil
			}
			collectedCount++
			if collectedCount%10 == 0 {
				StorageLog(eventLogger.Logger()).Debug(LogEventStorageListMainCollectingResultsDebug).
					Int("collected", collectedCount).
					Int("total_files", totalFiles).
					Log()
			}
			if result.err != nil {
				StorageLog(eventLogger.Logger()).Warn(LogEventStorageListMainFailedReadFileWarn).
					WithError(result.err).
					Log()
				continue
			}
			if result.parsed != nil {
				idStr := extractParsedObjectID(result.parsed)
				if idStr == emptyValue || !seenIDs[idStr] {
					if idStr != emptyValue {
						seenIDs[idStr] = true
					}
					parsedObjects = append(parsedObjects, result.parsed)
				}
			}
		}
	}
}

func extractParsedObjectID(parsed *objects.ParsedObject) string {
	objID, ok := parsed.GetField(objects.FieldKeyID)
	if ok && objID != nil {
		if str, isStr := objID.(string); isStr {
			return str
		}
		return fmt.Sprintf("%v", objID)
	}
	if rawID := objects.GetString(parsed.Raw, objects.FieldKeyID); rawID != emptyValue {
		return rawID
	}
	if rawID := parsed.Raw[objects.FieldKeyID]; rawID != nil {
		return fmt.Sprintf("%v", rawID)
	}
	return emptyValue
}

func (f *FileObjectStorage) mergeNonCASWriteBehind(parsedObjects []*objects.ParsedObject, seenIDs map[string]bool, kind string) []*objects.ParsedObject {
	writeBuf := f.loadWriteBuffer()
	if writeBuf == nil {
		return parsedObjects
	}
	deletes := writeBuf.PendingDeletesForKind(kind)
	for _, id := range writeBuf.ListPendingIDs(kind) {
		if seenIDs[id] {
			continue
		}
		op := writeBuf.GetPending(kind, id)
		if op == nil || len(op.Data) == 0 {
			continue
		}
		var obj map[string]any
		if err := yaml.Unmarshal(op.Data, &obj); err != nil {
			continue
		}
		obj[objects.FieldKeyKind] = kind
		parsed, parseErr := objects.ParseObject(obj)
		if parseErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, parseErr).Log()
			parsed = &objects.ParsedObject{Raw: obj}
		}
		seenIDs[id] = true
		parsedObjects = append(parsedObjects, parsed)
	}
	if len(deletes) == 0 {
		return parsedObjects
	}
	filtered := parsedObjects[:0]
	for _, p := range parsedObjects {
		idStr := extractParsedObjectID(p)
		if idStr != emptyValue && deletes[idStr] {
			continue
		}
		filtered = append(filtered, p)
	}
	return filtered
}

func (f *FileObjectStorage) finalizeNonCASListResult(secCtx *pkgctx.SecurityContext, storageCtx *listStorageContext, filter ListFilter, effectiveLimit int, cacheable bool, parsedObjects []*objects.ParsedObject) *QueryResult {
	when.When(func() bool { return filter.SortBy != emptyValue }).Then(func() {
		crud.SortParsedObjectsSlice(parsedObjects, filter.SortBy, filter.SortAsc)
	}).OrElse(func() {
		crud.SortParsedObjectsSlice(parsedObjects, objects.FieldKeyID, true)
	}).Run()

	objectList := make([]map[string]any, len(parsedObjects))
	for i, parsed := range parsedObjects {
		objectList[i] = parsed.ToMap()
	}
	objectList = deduplicateObjectListByID(objectList)

	result := &QueryResult{
		Objects: []map[string]any{},
		Groups:  make(map[string][]map[string]any),
		Meta:    map[string]any{"total_count": len(objectList)},
	}

	if filter.GroupBy != emptyValue && storageCtx != nil && storageCtx.EnableGrouping {
		grouped := crud.GroupObjects(objectList, filter.GroupBy, storageCtx.MaxGroupSize)
		result.Groups = grouped
		result.Meta["total_groups"] = len(grouped)
		objectList = crud.FlattenGroups(grouped)
	}

	if filter.Offset > 0 || effectiveLimit > 0 {
		objectList = paginateObjectList(objectList, filter.Offset, effectiveLimit)
	}

	if filter.Kind == objects.KindKeystoreEntry {
		objectList = f.filterKeystoreListObjects(objectList, secCtx)
	}

	projectAndSetResultObjects(filter.Kind, filter, result, objectList)
	if cacheable && effectiveLimit > 0 {
		SetListCache(f.projectRoot, &filter, effectiveLimit, result)
	}
	return result
}

func paginateObjectList(objectList []map[string]any, offset, effectiveLimit int) []map[string]any {
	start := offset
	if start > len(objectList) {
		start = len(objectList)
	}
	end := start + effectiveLimit
	if end > len(objectList) || effectiveLimit == 0 {
		end = len(objectList)
	}
	return objectList[start:end]
}

func (f *FileObjectStorage) filterKeystoreListObjects(objectList []map[string]any, secCtx *pkgctx.SecurityContext) []map[string]any {
	filteredObjects := make([]map[string]any, 0, len(objectList))
	isAdmin := false
	isSystem := false
	var accountID string
	if secCtx != nil {
		accountID = secCtx.AccountID
		isSystem = secCtx.AccountID == pkgctx.SystemAccountID
		for _, role := range secCtx.Roles {
			if role == "admin" {
				isAdmin = true
				break
			}
		}
	}
	for _, obj := range objectList {
		entryAccountID := objects.GetString(obj, objects.FieldKeyAccountID)
		userOwnsEntry := entryAccountID != emptyValue && entryAccountID == accountID
		if userOwnsEntry || isAdmin || isSystem {
			filteredObjects = append(filteredObjects, f.applyKeystoreAccessControl(obj, secCtx))
		}
	}
	return filteredObjects
}
