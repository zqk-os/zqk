// Extracted from pkg/storage/id_generation/batch_generator.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package id_generation

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// scanDirectory scans the directory to find the highest existing sequence number
// CRITICAL: Releases generator lock during file I/O to prevent blocking other generators
// Uses per-directory scan lock to prevent concurrent scans of the same directory
// Must be called with g.mu locked, but releases lock for I/O
// NOTE: Uses direct mutex unlock/lock because it releases the lock before I/O and re-acquires
// it after, which doesn't fit the timeout wrapper pattern (wrapper expects to manage full lifecycle)
func (g *BatchIDGenerator) scanDirectory() error {
	ctx := g.ctx
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}

	g.ensurePattern()
	cacheKey := fmt.Sprintf("%s:%s", g.kindDir, g.prefix)

	// Check cache first (fast path, no I/O)
	if g.applyCachedSequence(cacheKey, locknames.LockNameBatchGeneratorScanCacheCheck, locknames.LockNameBatchGeneratorScanCacheRead) {
		return nil
	}

	dirLock := getDirScanLock(ctx, cacheKey)
	return concurrency.RunInLockWithLogger(
		dirLock, locknames.LockNameBatchGeneratorDirScan, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			// Double-check cache after acquiring directory lock (another goroutine may have scanned)
			if g.applyCachedSequence(cacheKey, locknames.LockNameBatchGeneratorScanCacheDoubleCheck, locknames.LockNameBatchGeneratorScanCacheRead2) {
				return nil
			}

			entries, err := g.readDirEntriesWithRetry(ctx)
			if err != nil {
				return err
			}

			maxSeq := g.computeMaxSequence(ctx, entries)

			runInLockLogged(&dirScanCacheLock, locknames.LockNameBatchGeneratorUpdateCache, func() {
				dirScanCache[cacheKey] = &dirScanResult{
					maxSequence: maxSeq,
					scanTime:    time.Now(),
				}
			})

			if maxSeq > g.lastSequence {
				g.lastSequence = maxSeq
			}

			return nil
		},
	)
}

func (g *BatchIDGenerator) applyCachedSequence(cacheKey, mapLockName, entryLockName string) bool {
	exists, scanTime, cachedMaxSeq := lookupDirScanCache(cacheKey, mapLockName, entryLockName)
	if !exists || time.Since(scanTime) >= dirScanConfig.CacheTTL {
		return false
	}
	if cachedMaxSeq > g.lastSequence {
		g.lastSequence = cachedMaxSeq
	}
	return true
}

var (
	readDirFn          = fileutil.ReadDir
	waitRetryBackoffFn = waitRetryBackoff
)

func (g *BatchIDGenerator) readDirEntriesWithRetry(ctx context.Context) ([]fileutil.DirEntry, error) {
	config := dirScanConfig
	var lastErr error
	delay := config.RetryInitialDelay

	for attempt := 0; attempt < config.RetryMaxAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, errfmt.Newf(ConstDirectoryReadCancelled).Wrap(ctx.Err())
		}

		readEntries, readErr, retryable := readDirWithTimeout(ctx, g.kindDir, attempt, config)
		if readErr == nil {
			return readEntries, nil
		}
		if !retryable {
			return nil, readErr
		}
		lastErr = readErr

		if attempt == config.RetryMaxAttempts-1 {
			break
		}
		if err := waitRetryBackoffFn(ctx, delay); err != nil {
			return nil, err
		}
		delay = time.Duration(float64(delay) * config.RetryBackoffFactor)
		if delay > config.RetryMaxDelay {
			delay = config.RetryMaxDelay
		}
	}

	return nil, errfmt.Errorf(ConstDirectoryReadFailedAfterDAttemptsW, config.RetryMaxAttempts, lastErr)
}

func readDirWithTimeout(ctx context.Context, kindDir string, attempt int, config *DirectoryScanConfig) ([]fileutil.DirEntry, error, bool) {
	type readDirResult struct {
		entries []fileutil.DirEntry
		err     error
	}
	resultChan := make(chan readDirResult, 1)

	readDir := readDirFn
	goroutinelabels.NewGoroutine(ConstBatchGeneratorReaddirTimeout, fmt.Sprintf("reading directory %s with timeout (attempt %d/%d)", kindDir, attempt+1, config.RetryMaxAttempts)).
		WithContext(ctx).
		StartSimple(func() {
			readEntries, readErr := readDir(kindDir)
			resultChan <- readDirResult{entries: readEntries, err: readErr}
		})

	readDirTimer := time.NewTimer(config.ReadDirTimeout)
	defer func() {
		if !readDirTimer.Stop() {
			select {
			case <-readDirTimer.C:
			default:
			}
		}
	}()

	select {
	case result := <-resultChan:
		if result.err == nil || fileutil.IsNotExist(result.err) {
			return result.entries, nil, false
		}
		return nil, result.err, isRetryableReadDirError(result.err)
	case <-readDirTimer.C:
		return nil, errfmt.Errorf(ConstDirectoryReadTimeoutForSAfterVDirectoryMayHaveTooManyFiles, kindDir, config.ReadDirTimeout), true
	case <-ctx.Done():
		return nil, errfmt.Newf(ConstDirectoryReadCancelled).Wrap(ctx.Err()), false
	}
}

func waitRetryBackoff(ctx context.Context, delay time.Duration) error {
	retryTimer := time.NewTimer(delay)
	defer func() {
		if !retryTimer.Stop() {
			select {
			case <-retryTimer.C:
			default:
			}
		}
	}()

	select {
	case <-ctx.Done():
		return errfmt.Newf(ConstDirectoryReadCancelled).Wrap(ctx.Err())
	case <-retryTimer.C:
		return nil
	}
}

func (g *BatchIDGenerator) computeMaxSequence(ctx context.Context, entries []fileutil.DirEntry) int {
	maxSeq := g.startAt - 1
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := filepath.Ext(entry.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		filenameID := strings.TrimSuffix(entry.Name(), ".yaml")
		filenameID = strings.TrimSuffix(filenameID, ".yml")
		maxSeq = g.maxSeqFromID(filenameID, maxSeq)
	}

	if g.casProvider != nil {
		casIDs, err := g.casProvider(ctx, g.kind, g.kindDir, g.prefix)
		if err == nil {
			for _, casID := range casIDs {
				maxSeq = g.maxSeqFromID(casID, maxSeq)
			}
		}
	}
	return maxSeq
}

func (g *BatchIDGenerator) maxSeqFromID(id string, currentMax int) int {
	matches := g.seqPattern.FindStringSubmatch(id)
	if len(matches) <= 1 {
		return currentMax
	}
	seq, err := strconv.Atoi(matches[1])
	if err == nil && seq > currentMax {
		return seq
	}
	return currentMax
}

// isRetryableReadDirError determines if a ReadDir error is retryable
// Per architecture: timeout errors and temporary errors are retryable
func isRetryableReadDirError(err error) bool {
	if err == nil {
		return false
	}

	errStr := err.Error()

	if strings.Contains(errStr, "timeout") || strings.Contains(errStr, "deadline") {
		return true
	}

	if strings.Contains(errStr, "temporary") {
		return true
	}

	if strings.Contains(errStr, "permission") || strings.Contains(errStr, "not found") {
		return false
	}

	return false
}
