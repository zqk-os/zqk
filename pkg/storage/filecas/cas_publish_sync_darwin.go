//go:build darwin

package filecas

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type darwinDirSyncItem struct {
	dirPath string
	fd      *fileutil.File
}

var (
	darwinSyncQueueOnce  sync.Once
	darwinSyncQueue      chan *fileutil.File
	darwinSyncFlushCh    chan struct{}
	darwinDirSyncQueue   chan darwinDirSyncItem
	darwinDirSyncFlushCh chan struct{}
	darwinDirSyncMu      sync.Mutex
	darwinQueuedDirs     map[string]struct{}
	darwinSyncMu         sync.Mutex
	darwinSyncDrainedCh  chan struct{}
	darwinSyncPending    atomic.Int64
	darwinSyncShutdown   atomic.Bool
	darwinStrictSync     atomic.Bool
)

func addDarwinSyncPending() {
	darwinSyncMu.Lock()
	if darwinSyncPending.Add(1) == 1 {
		darwinSyncDrainedCh = make(chan struct{})
	}
	darwinSyncMu.Unlock()
}

func doneDarwinSyncPending() {
	darwinSyncMu.Lock()
	if darwinSyncPending.Add(-1) == 0 && darwinSyncDrainedCh != nil {
		close(darwinSyncDrainedCh)
		darwinSyncDrainedCh = nil
	}
	darwinSyncMu.Unlock()
}

func darwinSyncDrainChan() <-chan struct{} {
	darwinSyncMu.Lock()
	ch := darwinSyncDrainedCh
	darwinSyncMu.Unlock()
	return ch
}

// SetDarwinStrictSync configures whether Darwin CAS publishes execute synchronous fsync (TDE-F-REL-001).
func SetDarwinStrictSync(strict bool) {
	darwinStrictSync.Store(strict)
}

// IsDarwinStrictSync reports whether synchronous fsync is active for Darwin CAS publishes.
func IsDarwinStrictSync() bool {
	if darwinStrictSync.Load() {
		return true
	}
	return os.Getenv("ZQK_DARWIN_CAS_SYNC_STRICT") == "1" || os.Getenv("ZQK_CAS_STRICT_DURABILITY") == "1"
}

const (
	darwinSyncBatchMax          = 256
	darwinSyncCoalesceWindow    = 2 * time.Millisecond
	darwinSyncBulkCoalesceDelay = 25 * time.Millisecond
)

func initDarwinSyncQueue() {
	darwinSyncQueue = make(chan *fileutil.File, 1024)
	darwinSyncFlushCh = make(chan struct{}, 1)
	darwinDirSyncQueue = make(chan darwinDirSyncItem, 256)
	darwinDirSyncFlushCh = make(chan struct{}, 1)
	darwinDirSyncMu.Lock()
	darwinQueuedDirs = make(map[string]struct{})
	darwinDirSyncMu.Unlock()
	goroutinelabels.NewGoroutine("storage.darwin_cas_sync_queue", "background fsync/close of CAS publish dup FDs on darwin").
		StartSimple(func() {
			for first := range darwinSyncQueue {
				drainDarwinFileSyncBatch(first)
			}
		})
	goroutinelabels.NewGoroutine("storage.darwin_cas_dir_sync_queue", "background coalesced fsync/close of CAS publish directory FDs on darwin").
		StartSimple(func() {
			for first := range darwinDirSyncQueue {
				drainDarwinDirSyncBatch(first)
			}
		})
}

func requestDarwinSyncFlush() {
	if darwinSyncFlushCh != nil {
		select {
		case darwinSyncFlushCh <- struct{}{}:
		default:
		}
	}
	if darwinDirSyncFlushCh != nil {
		select {
		case darwinDirSyncFlushCh <- struct{}{}:
		default:
		}
	}
}

func darwinCoalesceDelay() time.Duration {
	if darwinSyncShutdown.Load() {
		return 0
	}
	if GetSkipIndexUpdateWait() {
		return darwinSyncBulkCoalesceDelay
	}
	return darwinSyncCoalesceWindow
}

func coalesceDarwinQueueBatch[T any](first T, queue <-chan T, flushCh <-chan struct{}, initCap int) []T {
	batch := make([]T, 1, initCap)
	batch[0] = first
	if delay := darwinCoalesceDelay(); delay > 0 && len(batch) < darwinSyncBatchMax {
		timer := time.NewTimer(delay)
		defer timer.Stop()
	coalesceLoop:
		for len(batch) < darwinSyncBatchMax {
			select {
			case next, ok := <-queue:
				if !ok {
					return batch
				}
				batch = append(batch, next)
			case <-flushCh:
				break coalesceLoop
			case <-timer.C:
				break coalesceLoop
			}
		}
	}
	for len(batch) < darwinSyncBatchMax {
		select {
		case next, ok := <-queue:
			if !ok {
				return batch
			}
			batch = append(batch, next)
		default:
			return batch
		}
	}
	return batch
}

// drainDarwinFileSyncBatch coalesces dup FDs from darwinSyncQueue into a bounded batch,
// issues POSIX fsync on each intermediate file, and executes a single F_FULLFSYNC barrier
// (f.Sync()) on the final file in the batch so bulk CAS writes commit durably on APFS
// without stalling concurrent Close/Link/Unlink syscalls behind N serial NVMe cache flushes.
func drainDarwinFileSyncBatch(first *fileutil.File) {
	batch := coalesceDarwinQueueBatch(first, darwinSyncQueue, darwinSyncFlushCh, 32)
	lastIdx := len(batch) - 1
	for i, f := range batch {
		if f != nil {
			var err error
			if i == lastIdx {
				err = syncAndClose(f)
			} else {
				err = fsyncAndClose(f)
			}
			if err != nil {
				logging.LogSwallowedError(err)
			}
		}
		doneDarwinSyncPending()
	}
}

func drainDarwinDirSyncBatch(first darwinDirSyncItem) {
	batch := coalesceDarwinQueueBatch(first, darwinDirSyncQueue, darwinDirSyncFlushCh, 16)
	darwinDirSyncMu.Lock()
	for _, item := range batch {
		delete(darwinQueuedDirs, item.dirPath)
	}
	darwinDirSyncMu.Unlock()

	lastIdx := len(batch) - 1
	for i, item := range batch {
		if item.fd != nil {
			var err error
			if i == lastIdx {
				err = syncAndClose(item.fd)
			} else {
				err = fsyncAndClose(item.fd)
			}
			if err != nil {
				logging.LogSwallowedError(err)
			}
		}
		doneDarwinSyncPending()
	}
}

func fsyncAndClose(f *fileutil.File) error {
	var fsyncErr error
	rawConn, connErr := f.SyscallConn()
	if connErr != nil {
		fsyncErr = f.Sync()
	} else {
		ctrlErr := rawConn.Control(func(fd uintptr) {
			for {
				_, _, errno := syscall.Syscall(syscall.SYS_FSYNC, fd, 0, 0)
				if errno == syscall.EINTR {
					continue
				}
				if errno != 0 {
					fsyncErr = errno
				}
				return
			}
		})
		if ctrlErr != nil && fsyncErr == nil {
			fsyncErr = ctrlErr
		}
	}
	closeErr := f.Close()
	return errors.Join(fsyncErr, closeErr)
}

func syncAndClose(f *fileutil.File) error {
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(syncErr, closeErr)
}

func queueOrSync(queue chan<- *fileutil.File, f *fileutil.File) error {
	isGlobalQueue := (queue == darwinSyncQueue)
	if isGlobalQueue {
		// If shutdown has been initiated, do not queue asynchronously;
		// immediately sync synchronously to guarantee durability before process exit.
		if darwinSyncShutdown.Load() {
			return syncAndClose(f)
		}
		addDarwinSyncPending()
	}
	select {
	case queue <- f:
		return nil
	default:
		// Queue pressure must not silently discard durability. Fall back to a
		// synchronous fsync so a successful publish still has crash semantics.
		err := syncAndClose(f)
		if isGlobalQueue {
			doneDarwinSyncPending()
		}
		return err
	}
}

// InitiateDarwinSyncShutdown signals that the darwin CAS sync queue is preparing for shutdown,
// forcing all subsequent publish syncs to execute synchronously.
func InitiateDarwinSyncShutdown() error {
	darwinSyncShutdown.Store(true)
	requestDarwinSyncFlush()
	return nil
}

// ResetDarwinSyncShutdownForTesting resets the shutdown flag for testing.
func ResetDarwinSyncShutdownForTesting() {
	darwinSyncShutdown.Store(false)
}

// IsDarwinSyncQueueDrained reports whether there are zero pending sync operations.
func IsDarwinSyncQueueDrained() bool {
	return darwinSyncPending.Load() == 0
}

// DarwinSyncQueuePendingCount returns the current count of pending background sync operations.
func DarwinSyncQueuePendingCount() int64 {
	return darwinSyncPending.Load()
}

// DrainDarwinSyncQueueContext waits until all pending background CAS syncs complete or ctx is cancelled.
func DrainDarwinSyncQueueContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	requestDarwinSyncFlush()
	ch := darwinSyncDrainChan()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// DrainDarwinSyncQueue waits up to timeout for all pending background CAS syncs to complete.
func DrainDarwinSyncQueue(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := DrainDarwinSyncQueueContext(ctx); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("timed out waiting for darwin CAS sync queue to drain")
		}
		return err
	}
	return nil
}

// CasPublishSyncFileOS queues asynchronous background fsync on macOS to prevent
// stalling synchronous CAS publishes on F_FULLFSYNC while ensuring background durability (K:F-L-RELIABILITY-001).
func CasPublishSyncFileOS(f *fileutil.File) error {
	if f == nil {
		return nil
	}
	if IsDarwinStrictSync() {
		return f.Sync()
	}
	darwinSyncQueueOnce.Do(initDarwinSyncQueue)
	dupFD, err := fileutil.Open(f.Name())
	if err != nil {
		return err
	}
	return queueOrSync(darwinSyncQueue, dupFD)
}

// queueOrSyncDir enqueues a directory FD for coalesced background fsync on macOS.
// When the same dirPath is already queued (not yet started by the worker), the pending
// sync is guaranteed to execute strictly after this rename, so we close the redundant FD
// immediately. Falls back to synchronous fsync on shutdown or queue pressure.
func queueOrSyncDir(queue chan<- darwinDirSyncItem, dirPath string, dirFD *fileutil.File) error {
	isGlobalQueue := (queue == darwinDirSyncQueue)
	if isGlobalQueue {
		darwinDirSyncMu.Lock()
		if darwinSyncShutdown.Load() {
			darwinDirSyncMu.Unlock()
			return syncAndClose(dirFD)
		}
		if _, alreadyQueued := darwinQueuedDirs[dirPath]; alreadyQueued {
			darwinDirSyncMu.Unlock()
			return dirFD.Close()
		}
		darwinQueuedDirs[dirPath] = struct{}{}
		addDarwinSyncPending()
		darwinDirSyncMu.Unlock()
	}
	select {
	case queue <- darwinDirSyncItem{dirPath: dirPath, fd: dirFD}:
		return nil
	default:
		if isGlobalQueue {
			darwinDirSyncMu.Lock()
			delete(darwinQueuedDirs, dirPath)
			darwinDirSyncMu.Unlock()
		}
		err := syncAndClose(dirFD)
		if isGlobalQueue {
			doneDarwinSyncPending()
		}
		return err
	}
}

func isDarwinPathAlreadyQueued(path string) bool {
	darwinDirSyncMu.Lock()
	_, queued := darwinQueuedDirs[path]
	darwinDirSyncMu.Unlock()
	return queued
}

// CasPublishSyncFileCoalescedOS queues a path-coalesced background fsync on macOS for
// append-only stream segment files so rapid appends to the same segment do not stall on
// redundant per-record F_FULLFSYNC calls while preserving durability via DrainDarwinSyncQueue
// and synchronous fsync under IsDarwinStrictSync() or shutdown.
func CasPublishSyncFileCoalescedOS(f *fileutil.File) error {
	if f == nil {
		return nil
	}
	if IsDarwinStrictSync() || darwinSyncShutdown.Load() {
		return f.Sync()
	}
	darwinSyncQueueOnce.Do(initDarwinSyncQueue)
	filePath := f.Name()
	if isDarwinPathAlreadyQueued(filePath) {
		return nil
	}
	dupFD, err := fileutil.Open(filePath)
	if err != nil {
		return err
	}
	return queueOrSyncDir(darwinDirSyncQueue, filePath, dupFD)
}

// CasPublishSyncDirOS persists the rename's directory entry on macOS.
// Uses coalesced asynchronous directory fsync by default (drained via DrainDarwinSyncQueue)
// and falls back to synchronous SyncDir under strict durability mode or shutdown.
func CasPublishSyncDirOS(dirPath string) error {
	if IsDarwinStrictSync() || darwinSyncShutdown.Load() {
		return fileutil.SyncDir(dirPath)
	}
	darwinSyncQueueOnce.Do(initDarwinSyncQueue)
	if isDarwinPathAlreadyQueued(dirPath) {
		return nil
	}
	dirFD, err := fileutil.Open(dirPath)
	if err != nil {
		return err
	}
	return queueOrSyncDir(darwinDirSyncQueue, dirPath, dirFD)
}
