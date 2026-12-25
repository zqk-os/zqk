// Extracted from pkg/storage/hash_registry.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func (hr *HashRegistry) getBatchTimeout() time.Duration {
	if hr.batchTimeout > 0 {
		return hr.batchTimeout
	}
	return saveBatchTimeout
}

// startSaveWorker starts the background worker that processes save operations in batches
// Implements on-demand pattern: processes batches until idle timeout, then shuts down
// This ensures all saves are serialized and prevents race conditions
// Batches are processed when either:
//   - Batch size reaches saveBatchSize
//   - saveBatchTimeout (100ms) elapses
//
// Only the latest snapshot in each batch is saved (since each request contains the full registry snapshot)
func (hr *HashRegistry) startSaveWorker() {
	defer hr.workerRunning.Store(0)

	select {
	case <-hr.ctx.Done():
		return
	default:
	}

	hr.emitBatchEvent("start", 0, 0, 0, nil)

	batchTimeout := hr.getBatchTimeout()
	batch := make([]*saveRequest, 0, saveBatchSize)
	batchTimer := time.NewTimer(batchTimeout)
	defer batchTimer.Stop()

	idleTimer := time.NewTimer(hashRegistryIdleTimeout)
	defer idleTimer.Stop()

	lastWorkTime := time.Now()

	for {
		select {
		case <-hr.ctx.Done():
			hr.shutdownSaveWorker(batch, batchTimer, idleTimer, DescHashRegCtxCancelled)
			return

		case req, ok := <-hr.saveQueue:
			if !ok {
				hr.shutdownSaveWorker(batch, batchTimer, idleTimer, DescHashRegShutdownInit)
				return
			}
			lastWorkTime = time.Now()
			batch = hr.enqueueBatchSaveRequest(req, batch, batchTimer, idleTimer, batchTimeout)

		case <-batchTimer.C:
			if hr.ctx.Err() != nil {
				hr.shutdownSaveWorker(batch, batchTimer, idleTimer, DescHashRegCtxCancelled)
				return
			}
			if len(batch) > 0 {
				lastWorkTime = time.Now()
				hr.processBatch(batch)
				batch = batch[:0]
			} else {
				hr.emptyBatchTimerFires.Add(1)
			}

		case <-idleTimer.C:
			if hr.ctx.Err() != nil {
				hr.shutdownSaveWorker(batch, batchTimer, idleTimer, DescHashRegCtxCancelled)
				return
			}
			var exitWorker bool
			lastWorkTime, exitWorker = hr.handleSaveIdleTick(len(batch), lastWorkTime, idleTimer)
			if exitWorker {
				return
			}
		}
	}
}

func resetTimerSafe(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

func (hr *HashRegistry) shutdownSaveWorker(batch []*saveRequest, batchTimer, idleTimer *time.Timer, reason string) {
	batchTimer.Stop()
	idleTimer.Stop()
	if len(batch) > 0 {
		hr.processBatch(batch)
	}
	hr.drainQueueAndCloseChannels(errfmt.Errorf("%s", reason))
	hr.emitBatchEvent("shutdown", 0, 0, 0, nil)
}

func (hr *HashRegistry) enqueueBatchSaveRequest(req *saveRequest, batch []*saveRequest, batchTimer, idleTimer *time.Timer, batchTimeout time.Duration) []*saveRequest {
	resetTimerSafe(batchTimer, batchTimeout)
	resetTimerSafe(idleTimer, hashRegistryIdleTimeout)
	batch = append(batch, req)
	if len(batch) >= saveBatchSize {
		hr.processBatch(batch)
		batch = batch[:0]
		resetTimerSafe(batchTimer, batchTimeout)
	}
	return batch
}

func (hr *HashRegistry) handleSaveIdleTick(pendingBatchLen int, lastWorkTime time.Time, idleTimer *time.Timer) (time.Time, bool) {
	if len(hr.saveQueue) == 0 && pendingBatchLen == 0 {
		idleDuration := time.Since(lastWorkTime)
		if idleDuration >= hashRegistryIdleTimeout {
			hr.workerRunning.Store(0)
			if len(hr.saveQueue) > 0 && hr.workerRunning.CompareAndSwap(0, 1) {
				idleTimer.Reset(hashRegistryIdleTimeout)
				return lastWorkTime, false
			}
			hr.emitBatchEvent("shutdown", 0, 0, 0, nil)
			return lastWorkTime, true
		}
		idleTimer.Reset(hashRegistryIdleTimeout - idleDuration)
		return lastWorkTime, false
	}
	now := time.Now()
	idleTimer.Reset(hashRegistryIdleTimeout)
	return now, false
}

// drainQueueAndCloseChannels drains the save queue and closes all done channels
// This ensures Save() calls don't wait forever when worker exits
// Note: Queue may be closed, so we use non-blocking reads
func (hr *HashRegistry) drainQueueAndCloseChannels(err error) {

	for {
		select {
		case req, ok := <-hr.saveQueue:
			if !ok {

				return
			}

			select {
			case req.done <- err:
			default:
			}
			close(req.done)
		default:

			return
		}
	}
}

// processBatch processes a batch of save requests.
// Only the latest snapshot is persisted; we nil out other requests' .data so the GC can reclaim
// those maps immediately (reduces peak memory when batch holds many full registry copies).
func (hr *HashRegistry) processBatch(batch []*saveRequest) {
	if len(batch) == 0 {
		return
	}

	latestReq := batch[len(batch)-1]
	batchSize := len(batch)
	hashCount := len(latestReq.data)

	for i := 0; i < len(batch)-1; i++ {
		batch[i].data = nil
	}

	hr.emitBatchEvent("start", batchSize, hashCount, 0, nil)

	startTime := time.Now()
	err := hr.processSave(latestReq.data)
	duration := time.Since(startTime)

	status := "complete"
	if err != nil {
		status = "error"
	}
	hr.emitBatchEvent(status, batchSize, hashCount, duration, err)

	for _, req := range batch {

		select {
		case req.done <- err:
		default:
		}

		close(req.done)
	}
}

// processSave performs the actual file I/O to save the hash registry
// This is called by the background worker, ensuring all saves are serialized.
// Uses json.Marshal (not MarshalIndent) for speed and smaller I/O on large registries.
func (hr *HashRegistry) processSave(hashes map[string]string) error {
	if len(hashes) == 0 {
		if _, statErr := fileutil.Stat(filepath.Dir(hr.filePath)); statErr != nil && fileutil.IsNotExist(statErr) {
			return nil
		}
	}
	data, err := marshalHashRegistryPayload(hashes)
	if err != nil {
		return err
	}

	dirPath := filepath.Dir(hr.filePath)
	if err := fileutil.MkdirAll(dirPath, paths.DirPerm755); err != nil {
		return errfmt.Newf(ErrMsgCreateHashRegDir).Wrap(err)
	}

	tmpFile := hr.filePath + ".tmp"
	if err := writeHashRegistryTempFile(tmpFile, data); err != nil {
		return err
	}

	if err := hr.prepareAndRenameHashRegistry(dirPath, tmpFile); err != nil {
		removeTempFileBestEffort(tmpFile)
		return err
	}

	hr.refreshParentDirAndMtime(dirPath)
	return nil
}

func marshalHashRegistryPayload(hashes map[string]string) ([]byte, error) {
	registry := struct {
		Hashes map[string]string `json:"hashes"`
	}{
		Hashes: hashes,
	}
	data, err := json.Marshal(registry)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgMarshalHashReg).Wrap(err)
	}
	return append(data, '\n'), nil
}

func writeHashRegistryTempFile(tmpFile string, data []byte) error {
	file, err := fileutil.OpenFile(tmpFile, fileutil.O_WRONLY|fileutil.O_CREATE|fileutil.O_TRUNC, paths.FilePerm644)
	if err != nil {
		return errfmt.Newf(ErrMsgOpenTempFile).Wrap(err)
	}

	writeErr := func() error {
		defer file.Close()
		if _, err := file.Write(data); err != nil {
			return errfmt.Newf(ErrMsgWriteHashRegData).Wrap(err)
		}
		return nil
	}()
	if writeErr != nil {
		removeTempFileBestEffort(tmpFile)
		return writeErr
	}
	return nil
}

func removeTempFileBestEffort(tmpFile string) {
	if rmErr := fileutil.Remove(tmpFile); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgRemoveTempFile, rmErr).Log()
	}
}

func touchOpenDirBestEffort(dirPath string) {
	if dir, err := fileutil.Open(dirPath); err == nil {
		if closeErr := dir.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}
}

func (hr *HashRegistry) prepareAndRenameHashRegistry(dirPath, tmpFile string) error {
	if err := fileutil.MkdirAll(dirPath, paths.DirPerm755); err != nil {
		return errfmt.Newf(ErrMsgEnsureDirBeforeRename).Wrap(err)
	}
	touchOpenDirBestEffort(dirPath)
	if _, err := fileutil.Stat(dirPath); err != nil {
		return errfmt.Newf(ErrMsgDirNotAccessible).Wrap(err)
	}

	retryConfig := &RetryConfig{
		MaxAttempts:   3,
		InitialDelay:  10 * time.Millisecond,
		MaxDelay:      100 * time.Millisecond,
		BackoffFactor: 2.0,
	}

	renameErr := ExecuteSimpleRetry(hr.ctx, retryConfig, func() error {
		if mkdirErr := fileutil.MkdirAll(dirPath, paths.DirPerm755); mkdirErr != nil {
			return errfmt.Newf(ErrMsgEnsureDirHashReg).Wrap(mkdirErr)
		}
		touchOpenDirBestEffort(dirPath)
		if _, statErr := fileutil.Stat(dirPath); statErr != nil {
			return errfmt.Newf(ErrMsgDirNotAccessible).Wrap(statErr)
		}
		if _, statErr := fileutil.Stat(tmpFile); statErr != nil {
			return errfmt.Newf(ErrMsgTempFileNotExist).Wrap(statErr)
		}
		if err := fileutil.Rename(tmpFile, hr.filePath); err != nil {
			if !fileutil.IsNotExist(err) {
				removeTempFileBestEffort(tmpFile)
				return errfmt.Newf(ErrMsgRenameTempFile).Wrap(err)
			}
			return errfmt.Newf(ErrMsgRenameNotFoundRetry).Wrap(err)
		}
		return nil
	}, nil)
	if renameErr != nil {
		return errfmt.Newf(ConstMiscFailedToSaveHashRegistryAfterRetriesW).Wrap(renameErr)
	}
	return nil
}

func (hr *HashRegistry) refreshParentDirAndMtime(parentDir string) {
	now := time.Now()
	if err := fileutil.Chtimes(parentDir, now, now); err != nil {
		logging.LogSwallowedError(err)
	}
	touchOpenDirBestEffort(parentDir)

	if fileInfo, statErr := fileutil.Stat(hr.filePath); statErr == nil {
		if err := concurrency.RunInLockWithLogger(&hr.mu, locknames.LockNameHashRegistryUpdateMtime, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
			hr.fileMtime = fileInfo.ModTime()
			hr.lastLoadTime = time.Now()
			return nil
		}); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgLockFailedGen, err).Log()
		}
	}
}

// emitBatchEvent emits a batch processing event via coordinator
func (hr *HashRegistry) emitBatchEvent(
	status string,
	batchSize, hashCount int,
	duration time.Duration,
	err error,
) {
	callback := getHashRegistryEventCallback()
	if callback == nil {

		return
	}

	projectRoot := hr.GetProjectRoot()
	storage := hr.GetStorage()
	kind := hr.kind

	if projectRoot == emptyValue || storage == nil {

		return
	}

	ctx := hr.ctx

	goroutinelabels.NewGoroutine(DescHashRegCoordEvent, fmt.Sprintf(DescEmitBatchProcessEvent, kind)).
		StartSimple(func() {
			callback(
				ctx,
				projectRoot,
				storage,
				kind,
				batchSize,
				hashCount,
				duration,
				status,
				err,
			)
		})
}
