package storage

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func (f *FileObjectStorage) listCASPathGeneral(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter, effectiveLimit int, cacheable bool, cas casListReader, _ *logging.EventLogger) (*QueryResult, error) {
	ids, idToPath, err := f.resolveCASListCandidateIDs(ctx, filter, cas)
	if err != nil {
		return nil, err
	}

	parsedObjects, err := f.readCASListParsedObjects(ctx, filter, cas, idToPath, ids)
	if err != nil {
		return nil, err
	}

	filteredObjects := make([]*objects.ParsedObject, 0, len(parsedObjects))
	for _, parsed := range parsedObjects {
		if f.matchesFiltersParsed(parsed, filter.Filters) {
			filteredObjects = append(filteredObjects, parsed)
		}
	}

	when.When(func() bool { return filter.SortBy != emptyValue }).Then(func() {
		crud.SortParsedObjectsSlice(filteredObjects, filter.SortBy, filter.SortAsc)
	}).OrElse(func() {
		crud.SortParsedObjectsSlice(filteredObjects, objects.FieldKeyID, true)
	}).Run()

	return f.finalizeCASListQueryResult(secCtx, storageCtx, filter, effectiveLimit, cacheable, filteredObjects), nil
}

func (f *FileObjectStorage) resolveCASListCandidateIDs(ctx context.Context, filter ListFilter, cas casListReader) ([]string, map[string]string, error) {
	casIDs, err := cas.ListIDs()
	if err != nil {
		return nil, nil, errfmt.Newf(ConstStreamFailedToListIdsFromContentAddressableStorage).Wrap(err)
	}
	if len(casIDs) == 0 {
		if scanErr := f.EnsureCASIndexPopulatedFromScan(ctx, filter.Kind); scanErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, scanErr).Log()
		}
		casIDs, err = cas.ListIDs()
		if err != nil {
			return nil, nil, errfmt.Newf(ConstStreamFailedToListIdsFromContentAddressableStorage).Wrap(err)
		}
	}
	when.When(func() bool { return len(casIDs) > 0 }).Then(func() {
		diskCount, countErr := f.getCachedDiskCountOrScan(filter.Kind)
		if countErr == nil && diskCount > len(casIDs)+casIndexReconcileDelta {
			f.triggerBackgroundCASIndexRefresh(filter.Kind)
		}
	}).Run()

	kindDir, err := f.resolveKindDir(filter.Kind)
	if err != nil {
		return nil, nil, err
	}
	idSet := make(map[string]bool)
	var idToPath map[string]string

	explicitIDs := crud.IdsFromListFilter(filter.Filters)
	if len(explicitIDs) > 0 {
		for _, id := range explicitIDs {
			idSet[id] = true
		}
	} else {
		idToPath = f.populateCASListIDSet(filter, kindDir, casIDs, idSet)
	}

	f.applyWriteBehindToListIDSet(filter.Kind, idSet)

	casIDSet := make(map[string]bool, len(casIDs))
	for _, id := range casIDs {
		casIDSet[id] = true
	}
	f.dropDraftPlaneOnlyIDs(filter.Kind, idSet, casIDSet)

	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, idToPath, nil
}

func (f *FileObjectStorage) populateCASListIDSet(filter ListFilter, kindDir string, casIDs []string, idSet map[string]bool) map[string]string {
	candidateRefIDs := f.resolveCandidateRefIDsForList(filter, casIDs)
	addCandidate := func(id string) {
		if candidateRefIDs == nil || candidateRefIDs[id] {
			idSet[id] = true
		}
	}

	for _, id := range casIDs {
		addCandidate(id)
	}

	var idToPath map[string]string
	if !StreamStorageEnabledForKind(filter.Kind) && (len(casIDs) == 0 || zqkenv.TestAllowCASFallthrough().Get() == "1") {
		when.When(func() bool { return f.usesBucketedStorage(filter.Kind, kindDir) }).Then(func() {
			idToPath = f.ScanIDBasedFilesRecursive(kindDir, filter.Kind)
			for id := range idToPath {
				addCandidate(id)
			}
		}).OrElse(func() {
			for _, id := range f.scanIDBasedFiles(kindDir, filter.Kind) {
				addCandidate(id)
			}
		}).Run()
	}
	if StreamStorageEnabledForKind(filter.Kind) {
		for _, id := range f.listStreamIDsForKind(filter.Kind) {
			addCandidate(id)
		}
	}
	return idToPath
}

func (f *FileObjectStorage) resolveCandidateRefIDsForList(filter ListFilter, casIDs []string) map[string]bool {
	refFilterIDs := crud.ReferenceValuesFromListFilter(filter.Filters)
	if len(refFilterIDs) == 0 {
		return nil
	}
	if f.projectRoot != emptyValue {
		ensureReverseReferenceIndexLoaded(f.projectRoot)
	}
	revIndex := GetGlobalReverseReferenceIndex()
	if revIndex == nil || !revIndex.IsReady() {
		return nil
	}
	candidateRefIDs := make(map[string]bool)
	for _, refID := range refFilterIDs {
		for _, depID := range revIndex.GetDependents(refID) {
			candidateRefIDs[depID] = true
		}
	}
	for _, id := range casIDs {
		if candidateRefIDs[id] {
			return candidateRefIDs
		}
	}
	return nil
}

func (f *FileObjectStorage) applyWriteBehindToListIDSet(kind string, idSet map[string]bool) {
	writeBuf := f.loadWriteBuffer()
	if writeBuf == nil {
		return
	}
	for _, id := range writeBuf.ListPendingIDs(kind) {
		idSet[id] = true
	}
	for id := range writeBuf.PendingDeletesForKind(kind) {
		delete(idSet, id)
	}
}

func (f *FileObjectStorage) readCASListParsedObjects(ctx context.Context, filter ListFilter, cas casListReader, idToPath map[string]string, ids []string) ([]*objects.ParsedObject, error) {
	runtimeDeltaEnabled := !f.StreamStorageEnabledForKind(filter.Kind) && f.RuntimeDeltaEnabledForKind(f.projectRoot, filter.Kind)
	var parsedObjects []*objects.ParsedObject
	_, err := WithListCountSlot(ctx, func(listCtx context.Context) (struct{}, error) {
		pool := newListIDWorkerPool(ids)
		for w := 0; w < pool.numWorkers; w++ {
			pool.newWorker(ConstStreamFileStorageListCasRead, ConstStreamListCasWorker, w).StartSimple(func() {
				for id := range pool.workCh {
					select {
					case <-listCtx.Done():
						return
					default:
					}
					result := f.readSingleCASListObject(filter.Kind, cas, idToPath, id, runtimeDeltaEnabled)
					select {
					case <-listCtx.Done():
						return
					case pool.results <- result:
					}
				}
			})
		}
		pool.startCloser(ConstStreamFileStorageListCasResultsCloser, ConstStreamWaitingForListCasWorkersAndClosingResultsChannel)

		parsedObjects = make([]*objects.ParsedObject, 0, len(ids))
		for r := range pool.results {
			if r.parsed != nil {
				parsedObjects = append(parsedObjects, r.parsed)
			}
		}
		return struct{}{}, listCtx.Err()
	})
	return parsedObjects, err
}

func (f *FileObjectStorage) readSingleCASListObject(kind string, cas casListReader, idToPath map[string]string, id string, runtimeDeltaEnabled bool) casParseResult {
	var result casParseResult
	hash, hashErr := cas.GetHashForID(id)
	if hashErr != nil && !IsExpectedMissingErr(hashErr) {
		logging.LogSwallowedError(hashErr)
	}
	if hash != "" {
		if cached, ok := GetGlobalParseCache().Get(hash); ok {
			result.parsed = cached.Clone()
			if runtimeDeltaEnabled {
				result.parsed.Raw = f.MaterializeCasYAMLMapAfterLoad(f.projectRoot, kind, id, result.parsed.Raw)
			} else if result.parsed.Raw != nil {
				result.parsed.Raw[objects.FieldKeyKind] = kind
			}
			if objID, ok := result.parsed.Raw[objects.FieldKeyID].(string); ok {
				result.parsed.ID = objID
			}
			return result
		}
	}

	obj := f.loadCASOrDiskFallbackObject(kind, cas, idToPath, id)
	if obj == nil {
		return result
	}
	if runtimeDeltaEnabled {
		obj = f.MaterializeCasYAMLMapAfterLoad(f.projectRoot, kind, id, obj)
	} else {
		obj[objects.FieldKeyKind] = kind
	}
	parsed, parseErr := objects.ParseObject(obj)
	if parseErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, parseErr).Log()
	}
	when.When(func() bool { return parsed != nil }).Then(func() {
		result.parsed = parsed
		if hash != "" {
			GetGlobalParseCache().Put(hash, parsed)
		}
	}).OrElse(func() {
		result.parsed = &objects.ParsedObject{Raw: obj}
	}).Run()
	return result
}

func (f *FileObjectStorage) loadCASOrDiskFallbackObject(kind string, cas casListReader, idToPath map[string]string, id string) map[string]any {
	var obj map[string]any
	data, err := cas.Read(id)
	if err == nil {
		if unmarshalErr := yaml.Unmarshal(data, &obj); unmarshalErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, unmarshalErr).Log()
		}
		return obj
	}
	if !errors.Is(err, ErrObjectNotFound) && !strings.Contains(err.Error(), "not found") {
		return nil
	}
	filePath := ""
	if idToPath != nil {
		filePath = idToPath[id]
	}
	if filePath == emptyValue {
		var pathErr error
		filePath, pathErr = f.getObjectFilePath(id, kind)
		if pathErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, pathErr).Log()
		}
	}
	if filePath != emptyValue && !IsObjectDraftPlanePath(f.projectRoot, filePath) {
		var readErr error
		obj, readErr = f.readObjectFileFast(filePath)
		if readErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, readErr).Log()
		}
	}
	return obj
}

func (f *FileObjectStorage) finalizeCASListQueryResult(secCtx *pkgctx.SecurityContext, storageCtx *StorageContext, filter ListFilter, effectiveLimit int, cacheable bool, filteredObjects []*objects.ParsedObject) *QueryResult {
	objectList := make([]map[string]any, len(filteredObjects))
	for i, parsed := range filteredObjects {
		objectList[i] = parsed.ToMap()
	}
	objectList = deduplicateObjectListByID(objectList)

	result := &QueryResult{
		Objects: []map[string]any{},
		Groups:  make(map[string][]map[string]any),
		Meta:    map[string]any{"total_count": len(filteredObjects)},
	}

	if filter.GroupBy != emptyValue && storageCtx != nil && storageCtx.EnableGrouping {
		grouped := crud.GroupObjects(objectList, filter.GroupBy, storageCtx.MaxGroupSize)
		result.Groups = grouped
		result.Meta["total_groups"] = len(grouped)
		objectList = crud.FlattenGroups(grouped)
	}

	if filter.Offset > 0 || effectiveLimit > 0 {
		start := filter.Offset
		if start > len(objectList) {
			start = len(objectList)
		}
		end := start + effectiveLimit
		if end > len(objectList) || effectiveLimit == 0 {
			end = len(objectList)
		}
		objectList = objectList[start:end]
	}

	keystoreDir := objects.GetDirectoryFromKind(objects.KindKeystoreEntry)
	if keystoreDir != emptyValue && objects.GetDirectoryFromKind(filter.Kind) == keystoreDir {
		filteredKeystore := []map[string]any{}
		for _, obj := range objectList {
			entryAccountID, _ := obj[objects.FieldKeyAccountID].(string)
			userOwnsEntry := entryAccountID != emptyValue && entryAccountID == secCtx.AccountID
			isAdmin := slices.Contains(secCtx.Roles, "admin")
			if userOwnsEntry || isAdmin || secCtx.AccountID == pkgctx.SystemAccountID {
				filteredKeystore = append(filteredKeystore, f.applyKeystoreAccessControl(obj, secCtx))
			}
		}
		objectList = filteredKeystore
	}

	projectAndSetResultObjects(filter.Kind, filter, result, objectList)

	skipCacheEmpty := filter.Kind == objects.KindAuditEvent && crud.ListFilterIsOnlyCreatedAtRange(filter.Filters) && len(objectList) == 0
	if cacheable && effectiveLimit > 0 && !skipCacheEmpty {
		SetListCache(f.projectRoot, &filter, effectiveLimit, result)
	}
	return result
}
