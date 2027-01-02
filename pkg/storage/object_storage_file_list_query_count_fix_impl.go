package storage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/storage/crud"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var streamMapPool = sync.Pool{
	New: func() any {
		m := make(map[string]any)
		return &m
	},
}

// DefaultMaxStreamListLimit is the upper bound on segment objects returned when limit <= 0 to prevent unbounded memory exhaustion.
const DefaultMaxStreamListLimit = 10000

func initWorkerPool(itemCount, maxWorkers int) (int, *sync.WaitGroup) {
	actualWorkers := min(itemCount, maxWorkers)
	var wg sync.WaitGroup
	wg.Add(actualWorkers)
	return actualWorkers, &wg
}

func scanStreamSegmentFile(ctx context.Context, path string, onLine func(line []byte) bool) {
	file, err := fileutil.Open(path)
	if err != nil {
		return
	}
	defer closeCloserOrLog(file)

	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, DefaultStreamScanBufferSize)
	scanner.Buffer(buf, MaxStreamScanBufferSize)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		if !onLine(line) {
			return
		}
	}
	if err := scanner.Err(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (f *FileObjectStorage) decodeAndMatchStreamLine(line []byte, filters map[string]any, deletedMap, liveSet map[string]bool, retainOnMatch bool) (map[string]any, bool) {
	mp := streamMapPool.Get().(*map[string]any)
	full := *mp
	clear(full)
	if err := json.Unmarshal(line, &full); err != nil {
		streamMapPool.Put(mp)
		return nil, false
	}

	// Restore compressed field keys
	registry := GetFieldRegistry(f.projectRoot)
	full = registry.RestoreFieldKeys(full)
	decodeStreamRecordTimestamps(full)

	id := objects.GetString(full, objects.FieldKeyID)
	if id == emptyValue || deletedMap[id] || !liveSet[id] {
		streamMapPool.Put(mp)
		return nil, false
	}

	parsed, parseErr := objects.ParseObject(full)
	if parseErr != nil || parsed == nil {
		if parseErr != nil {
			logging.LogSwallowedError(parseErr)
		}
		streamMapPool.Put(mp)
		return nil, false
	}

	matched := f.matchesFiltersParsed(parsed, filters)
	if !matched || !retainOnMatch {
		streamMapPool.Put(mp)
		return nil, matched
	}
	return full, true
}

func lineContainsAllSubstrings(line []byte, requiredSubstrings [][]byte) bool {
	for _, sub := range requiredSubstrings {
		if !bytes.Contains(line, sub) {
			return false
		}
	}
	return true
}

func buildRequiredFilterSubstrings(filters map[string]any) [][]byte {
	var requiredSubstrings [][]byte
	for _, val := range filters {
		if strVal, ok := val.(string); ok && strVal != "" {
			// In JSON, string values will be enclosed in quotes
			requiredSubstrings = append(requiredSubstrings, []byte("\""+strVal+"\""))
		}
	}
	return requiredSubstrings
}

type streamListWorkerResult struct {
	objects []map[string]any
	total   int
}

func (f *FileObjectStorage) runStreamListWorker(
	ctx context.Context,
	workCh <-chan string,
	filter ListFilter,
	effectiveLimit int,
	requiredSubstrings [][]byte,
	deletedMap, liveSet map[string]bool,
	collected *atomic.Int32,
) streamListWorkerResult {
	var workerObjects []map[string]any
	workerTotal := 0
	for path := range workCh {
		if ctx.Err() != nil {
			break
		}
		if int(collected.Load()) >= effectiveLimit {
			break
		}
		scanStreamSegmentFile(ctx, path, func(line []byte) bool {
			if int(collected.Load()) >= effectiveLimit {
				return false
			}
			if len(requiredSubstrings) > 0 && !lineContainsAllSubstrings(line, requiredSubstrings) {
				return true
			}
			full, matched := f.decodeAndMatchStreamLine(line, filter.Filters, deletedMap, liveSet, len(workerObjects) < effectiveLimit)
			if matched {
				workerTotal++
				if full != nil {
					full[objects.FieldKeyKind] = filter.Kind
					workerObjects = append(workerObjects, full)
					collected.Add(1)
				}
			}
			return true
		})
	}
	return streamListWorkerResult{objects: workerObjects, total: workerTotal}
}

func (f *FileObjectStorage) prepareStreamListInputs(filter ListFilter, limit int) (int, []string, error) {
	effectiveLimit := limit
	if effectiveLimit < 0 {
		effectiveLimit = math.MaxInt32
	} else if effectiveLimit == 0 {
		effectiveLimit = DefaultMaxStreamListLimit
	}
	segDir, err := GetStreamSegmentDir(f.projectRoot, filter.Kind)
	if err != nil {
		return 0, nil, err
	}
	entries, err := fileutil.ReadDir(segDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return effectiveLimit, nil, nil
		}
		return 0, nil, err
	}
	segments := f.filterStreamSegmentFiles(entries, segDir, filter.Filters)
	// Newest date/PID shards first so a bounded Limit can stop without opening history.
	// TRACK: follow-up in kernel backlog
	sort.Slice(segments, func(i, j int) bool {
		return filepath.Base(segments[i]) > filepath.Base(segments[j])
	})
	return effectiveLimit, segments, nil
}

// listStreamSegmentsWithLimit lists matching objects in stream segments using a parallel worker pool, up to a limit.
func (f *FileObjectStorage) listStreamSegmentsWithLimit(ctx context.Context, _ *pkgctx.SecurityContext, filter ListFilter, limit int) ([]map[string]any, int, error) {
	effectiveLimit, segments, err := f.prepareStreamListInputs(filter, limit)
	if err != nil || len(segments) == 0 {
		return nil, 0, err
	}

	listCtx, releaseSlot, workCh, maxWorkers, slotErr := prepareStreamSegmentWorkerPool(ctx, segments)
	if slotErr != nil {
		return nil, 0, slotErr
	}
	defer releaseSlot()
	ctx = listCtx

	results := make(chan streamListWorkerResult, maxWorkers)
	actualWorkers, wg := initWorkerPool(len(segments), maxWorkers)
	requiredSubstrings := buildRequiredFilterSubstrings(filter.Filters)
	bud := goroutinelabels.DefaultBudget()
	deletedMap, liveSet := f.loadStreamDeletedAndLiveSets(filter.Kind)
	var collected atomic.Int32

	for i := 0; i < actualWorkers; i++ {
		builder := goroutinelabels.NewGoroutine(ConstStreamStreamListWorker, ConstStreamScanningSegmentForList).
			WithContext(ctx).
			WithWaitGroup(wg)
		if bud != nil {
			builder = builder.WithBudget(bud)
		}
		builder.StartSimple(func() {
			defer wg.Done()
			results <- f.runStreamListWorker(ctx, workCh, filter, effectiveLimit, requiredSubstrings, deletedMap, liveSet, &collected)
		})
	}

	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine(ConstStreamStreamListWaiter, ConstStreamWaitingForStreamListWorkers).
		WithContext(ctx).
		WithCleanup(func() {
			close(results)
			close(waitDone)
		}).
		StartSimple(func() { wg.Wait() })

	var allObjects []map[string]any
	totalCount := 0
	outcome, waitTimeout := awaitStreamSegmentWorkers(ctx, waitDone)
	switch outcome {
	case streamSegmentWaitCompleted:
		for res := range results {
			totalCount += res.total
			allObjects = append(allObjects, res.objects...)
		}
	case streamSegmentWaitTimedOut:
		return nil, 0, errfmt.Errorf(ConstStreamStreamListWaitTimeoutExceededVal, waitTimeout)
	case streamSegmentWaitCanceled:
		return nil, 0, ctx.Err()
	}

	if len(filter.Filters) == 0 {
		totalCount = max(totalCount, countLiveStreamUniverse(liveSet, deletedMap))
	}
	return allObjects, totalCount, nil
}

func countLiveStreamUniverse(liveSet, deletedMap map[string]bool) int {
	universe := 0
	for id := range liveSet {
		if id != emptyValue && !deletedMap[id] {
			universe++
		}
	}
	return universe
}

func compileStatusPreFilterRegex(filters map[string]any) *regexp.Regexp {
	status := objects.GetString(filters, objects.FieldKeyStatus)
	if status == "" {
		return nil
	}
	// Support both uncompressed "status" and compressed 0x08 key.
	pattern := "(\"" + objects.FieldKeyStatus + "\"|\"\\x00\\x08\"):\"" + regexp.QuoteMeta(status) + "\""
	return regexp.MustCompile(pattern)
}

func (f *FileObjectStorage) runStreamCountWorker(
	ctx context.Context,
	workCh <-chan string,
	filters map[string]any,
	preFilterRegex *regexp.Regexp,
	deletedMap, liveSet map[string]bool,
) int {
	workerTotal := 0
	for path := range workCh {
		if ctx.Err() != nil {
			break
		}
		scanStreamSegmentFile(ctx, path, func(line []byte) bool {
			if preFilterRegex != nil && !preFilterRegex.Match(line) {
				return true
			}
			if _, matched := f.decodeAndMatchStreamLine(line, filters, deletedMap, liveSet, false); matched {
				workerTotal++
			}
			return true
		})
	}
	return workerTotal
}

// countStreamSegmentsWithFilters counts matching objects in stream segments using a parallel worker pool and raw byte pre-filtering.
func (f *FileObjectStorage) countStreamSegmentsWithFilters(ctx context.Context, _ *pkgctx.SecurityContext, filter ListFilter) (int, error) {
	_, segments, err := f.prepareStreamListInputs(filter, 0)
	if err != nil || len(segments) == 0 {
		return 0, err
	}

	listCtx, releaseSlot, workCh, maxWorkers, slotErr := prepareStreamSegmentWorkerPool(ctx, segments)
	if slotErr != nil {
		return 0, slotErr
	}
	defer releaseSlot()
	ctx = listCtx

	results := make(chan int, maxWorkers)
	actualWorkers, wg := initWorkerPool(len(segments), maxWorkers)
	preFilterRegex := compileStatusPreFilterRegex(filter.Filters)
	bud := goroutinelabels.DefaultBudget()
	deletedMap, liveSet := f.loadStreamDeletedAndLiveSets(filter.Kind)

	for i := 0; i < actualWorkers; i++ {
		builder := goroutinelabels.NewGoroutine(ConstStreamStreamCountWorker, ConstStreamScanningSegmentForCount).
			WithContext(ctx).
			WithWaitGroup(wg)
		if bud != nil {
			builder = builder.WithBudget(bud)
		}
		builder.StartSimple(func() {
			defer wg.Done()
			results <- f.runStreamCountWorker(ctx, workCh, filter.Filters, preFilterRegex, deletedMap, liveSet)
		})
	}

	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine(ConstStreamStreamCountWaiter, ConstStreamWaitingForStreamCountWorkers).
		WithContext(ctx).
		WithCleanup(func() {
			close(results)
			close(waitDone)
		}).
		StartSimple(func() { wg.Wait() })

	totalCount := 0
	outcome, waitTimeout := awaitStreamSegmentWorkers(ctx, waitDone)
	switch outcome {
	case streamSegmentWaitCompleted:
		for count := range results {
			totalCount += count
		}
	case streamSegmentWaitTimedOut:
		return totalCount, errfmt.Errorf(ConstStreamStreamCountWaitTimeoutExceededVal, waitTimeout)
	case streamSegmentWaitCanceled:
		return totalCount, ctx.Err()
	}

	return totalCount, nil
}

func (f *FileObjectStorage) filterStreamSegmentFiles(entries []fileutil.DirEntry, segDir string, filters map[string]any) []string {
	timeRange := f.extractTimeRangeFromFilters(filters)

	var segments []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		if timeRange != nil && (!timeRange.start.IsZero() || !timeRange.end.IsZero()) {
			parts := strings.Split(entry.Name(), "_")
			if len(parts) > 0 {
				if t, err := time.Parse("2006-01-02", parts[0]); err == nil {
					if !timeRange.end.IsZero() && t.After(timeRange.end) {
						continue
					}
					if !timeRange.start.IsZero() && t.Add(24*time.Hour).Before(timeRange.start) {
						continue
					}
				}
			}
		}
		segments = append(segments, filepath.Join(segDir, entry.Name()))
	}
	return segments
}

func prepareStreamSegmentWorkerPool(ctx context.Context, segments []string) (context.Context, func(), <-chan string, int, error) {
	listCtx, releaseSlot, slotErr := AcquireListCountContext(ctx)
	if slotErr != nil {
		return nil, nil, nil, 0, slotErr
	}
	workCh, maxWorkers := createSegmentWorkChannel(segments, getListReadWorkers())
	return listCtx, releaseSlot, workCh, maxWorkers, nil
}

func (f *FileObjectStorage) loadStreamDeletedAndLiveSets(kind string) (map[string]bool, map[string]bool) {
	deletedMap := crud.LoadStreamDeletedSetFast(f.projectRoot, kind)
	liveSet := LiveStreamIDSet(f.projectRoot, kind)
	return deletedMap, liveSet
}
