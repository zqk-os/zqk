package system

import (
	stdcontext "context"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck/asynccheck"
)

// fileStorageDiscovery is the interface used for strategy-based discovery (avoids importing storage in tests).
type fileStorageDiscovery interface {
	ListPathsForDiscovery(ctx stdcontext.Context, kind string) ([]storage.PathWithID, error)
}

// calculateMaxConcurrentWorkers calculates the maximum number of concurrent workers (delegates to asynccheck)
func calculateMaxConcurrentWorkers(numKinds int) int {
	return asynccheck.CalculateMaxConcurrentWorkers(numKinds)
}

func discoverFilesForKind(ctx stdcontext.Context, projectRoot, kindDir, kind string, logger logging.Logger, storageProvider storage.ObjectStorageProvider) ([]scannedFile, time.Duration, error) {
	kindStartTime := time.Now()
	var files []scannedFile
	var err error
	if fileStorage, ok := storageProvider.(fileStorageDiscovery); ok {
		paths, listErr := fileStorage.ListPathsForDiscovery(ctx, kind)
		if listErr == nil {
			files = make([]scannedFile, 0, len(paths))
			for _, p := range paths {
				if storage.IsObjectDraftPlanePath(projectRoot, p.Path) {
					continue
				}
				files = append(files, scannedFile{ObjectID: p.ID, Kind: kind, Path: p.Path})
			}
		} else {
			logging.Fluent(logger).Debug("Storage discovery failed, falling back to directory scan").
				Kind(kind).
				WithError(listErr).
				Log()
		}
	}
	if files == nil {
		files, err = scanObjectFilesWithContext(ctx, kindDir, kind, logger, storageProvider)
	}
	return files, time.Since(kindStartTime), err
}

func resolveFallbackTargetFiles(projectRoot, kind string, targetIDs []string, storageProvider storage.ObjectStorageProvider) []scannedFile {
	fileStorage := extractFileStorage(storageProvider)
	if fileStorage == nil {
		return nil
	}
	var files []scannedFile
	for _, id := range targetIDs {
		path, err := fileStorage.GetFilePathForObject(id, kind)
		if err == nil && path != emptyValue {
			if storage.IsObjectDraftPlanePath(projectRoot, path) {
				continue
			}
			files = append(files, scannedFile{ObjectID: id, Kind: kind, Path: path})
		}
	}
	return files
}

// processKindForDiscovery processes a single kind for object discovery
// Note: Goroutine label should be set by the caller using NewGoroutine()
// Note: Semaphore is managed by the caller via WithPreCleanup()
func processKindForDiscovery(projectRoot, kind string, targetIDs []string, logger logging.Logger, filesChan chan<- []scannedFile, sem chan struct{}, ctx stdcontext.Context, storageProvider storage.ObjectStorageProvider, profile string) error {
	select {
	case <-ctx.Done():
		logging.Fluent(logger).Debug("Discovery cancelled before starting").
			Kind(kind).
			WithError(ctx.Err()).
			Log()
		emitDiscoveryCancellationEventViaCoordinator(
			ctx, projectRoot, storageProvider, kind,
			"before_start", 0, ctx.Err(), profile)
		return ctx.Err()
	default:
	}

	kindDir := getKindDirectory(projectRoot, kind)
	if kindDir == emptyValue {
		return nil
	}

	files, kindDuration, err := discoverFilesForKind(ctx, projectRoot, kindDir, kind, logger, storageProvider)
	if err != nil {
		logging.Fluent(logger).Debug("Error scanning object files").
			Kind(kind).
			WithError(err).
			String("duration", kindDuration.String()).
			Log()
		return nil
	}

	if kindDuration > 10*time.Second {
		logging.Fluent(logger).Info("Kind discovery took longer than expected").
			Kind(kind).
			Int("files_found", len(files)).
			String("duration", kindDuration.String()).
			Log()
	}

	if len(targetIDs) > 0 {
		files = filterFilesByIDs(files, targetIDs)
		if len(files) == 0 {
			files = resolveFallbackTargetFiles(projectRoot, kind, targetIDs, storageProvider)
		}
	}

	if len(files) > 0 {
		select {
		case filesChan <- files:
		case <-ctx.Done():
			logging.Fluent(logger).Debug("Discovery cancelled before sending results").
				Kind(kind).
				Int("files_count", len(files)).
				WithError(ctx.Err()).
				Log()
			emitDiscoveryCancellationEventViaCoordinator(
				ctx, projectRoot, storageProvider, kind,
				"before_send_results", len(files), ctx.Err(), profile)
			return ctx.Err()
		}
	}

	return nil
}

// filterFilesByIDs filters files by target IDs (delegates to asynccheck)
func filterFilesByIDs(files []scannedFile, targetIDs []string) []scannedFile {
	return asynccheck.FilterFilesByIDs(files, targetIDs)
}

// collectDiscoveryResults collects results from the files channel (delegates to asynccheck)
func collectDiscoveryResults(filesChan <-chan []scannedFile) []scannedFile {
	return asynccheck.CollectDiscoveryResults(filesChan)
}
