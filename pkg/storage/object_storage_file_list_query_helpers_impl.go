package storage

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

func (f *FileObjectStorage) countFromCASIndex(ctx context.Context, kind string, kindDir string) (int, error) {
	cas, err := f.getContentAddressableStorage(kind)
	if err != nil {
		return 0, errfmt.Newf(ErrMsgGetCAS).Wrap(err)
	}
	casIDs, err := cas.ListIDs()
	if err != nil {
		return 0, errfmt.Newf(ConstStreamFailedToListIdsFromContentAddressableStorage).Wrap(err)
	}

	if len(casIDs) == 0 {
		if n, handled := f.countFromDiskCacheFastPath(kind, kindDir); handled {
			return n, nil
		}
		if scanErr := f.EnsureCASIndexPopulatedFromScan(ctx, kind); scanErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, scanErr).Log()
		}
		casIDs, err = cas.ListIDs()
		if err != nil {
			return 0, errfmt.Newf(ConstStreamFailedToListIdsFromContentAddressableStorage).Wrap(err)
		}
	}

	if isHighVolumeKindForCount(kind) && len(casIDs) >= highVolumeCASCountFastPathThreshold {
		n := len(casIDs)
		if StreamStorageEnabledForKind(kind) {
			n += len(ListStreamIDsFromPersistentRegistry(f.projectRoot, kind))
		}
		return n, nil
	}

	if diskCount, diskErr := f.getCachedDiskCountOrScan(kind); diskErr == nil && diskCount > len(casIDs)+casIndexReconcileDelta {
		if scanErr := f.EnsureCASIndexPopulatedFromScan(ctx, kind); scanErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, scanErr).Log()
		}
		casIDs, err = cas.ListIDs()
		if err != nil {
			return 0, errfmt.Newf(ConstStreamFailedToListIdsAfterReconciliation).Wrap(err)
		}
	}

	idSet := make(map[string]bool, len(casIDs))
	for _, id := range casIDs {
		idSet[id] = true
	}
	if !StreamStorageEnabledForKind(kind) && len(casIDs) == 0 {
		if _, err := fileutil.Stat(kindDir); err == nil {
			f.collectLegacyIDsIntoSet(kind, kindDir, idSet)
		}
	}
	casAndLegacy := len(idSet)
	if StreamStorageEnabledForKind(kind) {
		streamCount := len(ListStreamIDsFromPersistentRegistry(f.projectRoot, kind))
		return casAndLegacy + streamCount, nil
	}
	return casAndLegacy, nil
}

func (f *FileObjectStorage) countFromDiskCacheFastPath(kind, kindDir string) (int, bool) {
	cachedCount, cacheErr := f.getCachedDiskCountOrScan(kind)
	if cacheErr != nil || cachedCount <= 0 {
		return 0, false
	}
	f.triggerBackgroundCASIndexRefresh(kind)
	idSet := make(map[string]bool)
	if !StreamStorageEnabledForKind(kind) {
		f.collectLegacyIDsIntoSet(kind, kindDir, idSet)
	}
	n := cachedCount + len(idSet)
	if StreamStorageEnabledForKind(kind) {
		n += len(ListStreamIDsFromPersistentRegistry(f.projectRoot, kind))
	}
	return n, true
}

func (f *FileObjectStorage) collectLegacyIDsIntoSet(kind, kindDir string, idSet map[string]bool) {
	when.When(func() bool { return f.usesBucketedStorage(kind, kindDir) }).Then(func() {
		for id := range f.ScanIDBasedFilesRecursive(kindDir, kind) {
			idSet[id] = true
		}
	}).OrElse(func() {
		for _, id := range f.scanIDBasedFiles(kindDir, kind) {
			idSet[id] = true
		}
	}).Run()
}

func isHighVolumeKindForCount(kind string) bool {
	return kind == objects.KindAuditEvent || (len(kind) > 7 && kind[len(kind)-7:] == "_metric")
}

// countFiles counts files in a directory without parsing
// Uses the same unified traversal logic as collectFilePaths
func (f *FileObjectStorage) countFiles(ctx context.Context, kindDir string, _ bool) (int, error) {
	return WithListCountSlotInt(ctx, func(listCtx context.Context) (int, error) {
		filePaths, err := f.collectFilePaths(listCtx, kindDir, nil, nil)
		if err != nil {
			if fileutil.IsNotExist(err) {
				return 0, nil
			}
			return 0, err
		}
		return len(filePaths), nil
	})
}

// countWithFilters counts objects matching filters
// This is similar to List() but only counts, doesn't load objects
//
//nolint:gocritic // Internal helper; filter passed by value for consistency with interface
func (f *FileObjectStorage) countWithFilters(ctx context.Context, kindDir string, filter ListFilter, _ bool) (int, error) {
	return WithListCountSlotInt(ctx, func(listCtx context.Context) (int, error) {
		timeRange := f.extractTimeRangeFromFilters(filter.Filters)
		filePaths, err := f.collectFilePaths(listCtx, kindDir, timeRange, nil)
		if err != nil {
			if fileutil.IsNotExist(err) {
				return 0, nil
			}
			return 0, errfmt.Newf(ConstStreamFailedToCollectFilePaths).Wrap(err)
		}
		maxWorkers := getListReadWorkers()
		numWorkers := calcBoundedWorkerCount(len(filePaths), maxWorkers)
		if numWorkers == 0 {
			return 0, nil
		}
		results := make(chan bool, maxWorkers*2)
		workCh := make(chan string, len(filePaths))
		for _, p := range filePaths {
			select {
			case <-listCtx.Done():
				return 0, listCtx.Err()
			case workCh <- p:
			}
		}
		close(workCh)

		f.startCountFilterWorkers(listCtx, workCh, len(filePaths), filter, numWorkers, results)

		count := 0
		for match := range results {
			if match {
				count++
			}
		}
		if err := listCtx.Err(); err != nil {
			return 0, err
		}
		return count, nil
	})
}

func (f *FileObjectStorage) startCountFilterWorkers(listCtx context.Context, workCh <-chan string, totalFiles int, filter ListFilter, numWorkers int, results chan bool) {
	var countWg sync.WaitGroup
	countWg.Add(numWorkers)
	countBud := goroutinelabels.DefaultBudget()
	var processedFiles int64
	progressFn := pkgctx.GetValidationProgress(listCtx)
	lastProgressTime := time.Now()
	var progressMu sync.Mutex

	for w := 0; w < numWorkers; w++ {
		countWorkerBuilder := goroutinelabels.NewGoroutine(ConstStreamFileStorageCountFile, ConstStreamCountFilterWorker)
		if countBud != nil {
			countWorkerBuilder = countWorkerBuilder.WithBudget(countBud)
		}
		countWorkerBuilder.StartSimple(func() {
			defer countWg.Done()
			for filePath := range workCh {
				select {
				case <-listCtx.Done():
					return
				default:
				}
				curProcessed := atomic.AddInt64(&processedFiles, 1)
				if curProcessed%100 == 0 {
					process.TouchMeaningfulActivity()
				}
				if progressFn != nil && (curProcessed%250 == 0 || curProcessed == 1) {
					progressMu.Lock()
					if curProcessed == 1 || time.Since(lastProgressTime) >= 1*time.Second {
						lastProgressTime = time.Now()
						progressFn("storage.count", fmt.Sprintf("Filtering %s objects (%d/%d evaluated)...", filter.Kind, curProcessed, totalFiles))
					}
					progressMu.Unlock()
				}
				matches := f.evaluateCountFilterPath(listCtx, filePath, filter)
				select {
				case <-listCtx.Done():
					return
				case results <- matches:
				}
			}
		})
	}

	closeResultsWhenDone(listCtx, &countWg, results)
}

func (f *FileObjectStorage) evaluateCountFilterPath(listCtx context.Context, filePath string, filter ListFilter) bool {
	if IsObjectDraftPlanePath(f.projectRoot, filePath) {
		return false
	}
	obj, err := f.readObjectFile(listCtx, filePath)
	if err != nil {
		return false
	}
	idVal, _ := obj[objects.FieldKeyID].(string)
	obj = f.MaterializeCasYAMLMapAfterLoad(f.projectRoot, filter.Kind, idVal, obj)
	parsed, err := objects.ParseObject(obj)
	if err != nil {
		parsed = &objects.ParsedObject{Raw: obj}
	}
	return f.matchesFiltersParsed(parsed, filter.Filters)
}

func closeResultsWhenDone(listCtx context.Context, countWg *sync.WaitGroup, results chan bool) {
	countCloserBud := goroutinelabels.DefaultBudget()
	var closeOnce sync.Once
	closeResults := func() { closeOnce.Do(func() { close(results) }) }
	wgDone := make(chan struct{})
	goroutinelabels.NewGoroutine(ConstStreamFileStorageCountWaiter, ConstStreamWaitingForCountWorkers).StartSimple(func() {
		countWg.Wait()
		close(wgDone)
	})
	countCloserBuilder := goroutinelabels.NewGoroutine(ConstStreamFileStorageCountResultsCloser, ConstStreamWaitingForCountWorkersAndClosingResultsChannel).
		WithCleanup(closeResults)
	if countCloserBud != nil {
		countCloserBuilder = countCloserBuilder.WithBudget(countCloserBud)
	}
	countCloserBuilder.StartSimple(func() {
		select {
		case <-listCtx.Done():
			closeResults()
		case <-wgDone:
			closeResults()
		}
	})
}

// createClosedWorkChannel creates a closed channel containing all items.
func createClosedWorkChannel(items []string) <-chan string {
	ch := make(chan string, len(items))
	for _, item := range items {
		ch <- item
	}
	close(ch)
	return ch
}

// calcBoundedWorkerCount determines actual worker count bounded by item count and maximum allowed workers.
func calcBoundedWorkerCount(itemCount, maxWorkers int) int {
	if itemCount < maxWorkers {
		return itemCount
	}
	return maxWorkers
}

// extractTimeRangeFromFilters extracts time range from created_at filters
