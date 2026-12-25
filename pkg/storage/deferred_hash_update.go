package storage

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DeferredHashManager manages deferred hash updates for objects
// Hashes are only computed and updated after all pending operations on an object are complete
type DeferredHashManager struct {
	storage         ObjectStorageProvider
	pendingOps      map[string]*PendingObjectOps // objectID -> pending operations
	mu              sync.RWMutex
	bgWG            sync.WaitGroup
	logger          *logging.EventLogger
	updateInterval  time.Duration // How often to check for objects ready for hash update
	cleanupInterval time.Duration // How often to cleanup old completed operations

	registeredTotal atomic.Int64
	processedTotal  atomic.Int64
}

// PendingObjectOps tracks pending operations for an object
type PendingObjectOps struct {
	ObjectID   string
	ObjectKind string
	FilePath   string
	Operations []string // Operation IDs that affect this object
	LastUpdate time.Time
	mu         sync.RWMutex
}

// NewDeferredHashManager creates a new deferred hash manager
func NewDeferredHashManager(storage ObjectStorageProvider) *DeferredHashManager {
	return &DeferredHashManager{
		storage:         storage,
		pendingOps:      make(map[string]*PendingObjectOps),
		logger:          logging.NewEventLogger(pkgctx.NewSystemContext()),
		updateInterval:  5 * time.Second,  // Check every 5 seconds
		cleanupInterval: 30 * time.Second, // Cleanup every 30 seconds
	}
}

// GetDeferredHashStats returns lifetime counters for registered and processed deferred operations.
func (dhm *DeferredHashManager) GetDeferredHashStats() (registered, processed int64) {
	return dhm.registeredTotal.Load(), dhm.processedTotal.Load()
}

// RegisterOperation registers a pending operation that affects an object
// This should be called before any operation that modifies an object
func (dhm *DeferredHashManager) RegisterOperation(objectID, objectKind, filePath, operationID string) {
	var pending *PendingObjectOps
	runStorageLock(&dhm.mu, locknames.LockNameDeferredHashRegisterGet, func() {
		var exists bool
		pending, exists = dhm.pendingOps[objectID]
		if !exists {
			pending = &PendingObjectOps{
				ObjectID:   objectID,
				ObjectKind: objectKind,
				FilePath:   filePath,
				Operations: make([]string, 0),
				LastUpdate: time.Now(),
			}
			dhm.pendingOps[objectID] = pending
		}
	})

	// Update pending operations (nested lock)
	runStorageLock(&pending.mu, locknames.LockNameDeferredHashRegisterUpdate, func() {
		for _, opID := range pending.Operations {
			if opID == operationID {
				return
			}
		}
		pending.Operations = append(pending.Operations, operationID)
		pending.LastUpdate = time.Now()
		dhm.registeredTotal.Add(1)
	})
}

func (dhm *DeferredHashManager) getPendingOps(objectID, lockName string) (*PendingObjectOps, bool) {
	var pending *PendingObjectOps
	var exists bool
	runStorageRLock(&dhm.mu, lockName, func() {
		pending, exists = dhm.pendingOps[objectID]
	})
	return pending, exists
}

func (dhm *DeferredHashManager) deletePendingOps(objectID, lockName string) {
	runStorageLock(&dhm.mu, lockName, func() {
		delete(dhm.pendingOps, objectID)
	})
}

// CompleteOperation marks an operation as complete
// If this was the last pending operation for an object, triggers hash update
func (dhm *DeferredHashManager) CompleteOperation(objectID, operationID string) error {
	pending, exists := dhm.getPendingOps(objectID, locknames.LockNameDeferredHashCompleteGet)
	if !exists {
		// No pending operations - object is ready for hash update
		return dhm.updateHashAndCache(pkgctx.NewSystemContext(), objectID, "", "")
	}

	var objectKind, filePath string
	var shouldUpdate bool
	// Update pending operations (nested lock)
	runStorageLock(&pending.mu, locknames.LockNameDeferredHashCompleteUpdate, func() {
		newOps := make([]string, 0, len(pending.Operations))
		for _, opID := range pending.Operations {
			if opID != operationID {
				newOps = append(newOps, opID)
			}
		}
		pending.Operations = newOps

		// If no more pending operations, update hash and cache
		if len(pending.Operations) == 0 {
			shouldUpdate = true
			objectKind = pending.ObjectKind
			filePath = pending.FilePath
		}
	})

	if shouldUpdate {
		// Remove from map and update hash (outside locks)
		dhm.deletePendingOps(objectID, locknames.LockNameDeferredHashCompleteDelete)
		return dhm.updateHashAndCache(pkgctx.NewSystemContext(), objectID, objectKind, filePath)
	}

	return nil
}

// updateHashAndCache computes and updates the integrity hash and ID cache for an object
// This is the final step after all operations are complete
func (dhm *DeferredHashManager) updateHashAndCache(ctx context.Context, objectID, objectKind, filePath string) error {
	// If file path not provided, infer it
	if filePath == emptyValue {
		// Try to get file path from storage
		// For file storage, we can infer from object ID and kind
		if fileStorage, ok := dhm.storage.(*FileObjectStorage); ok {
			var err error
			filePath, err = fileStorage.getObjectFilePath(objectID, objectKind)
			if err != nil {
				return errfmt.Errorf(ConstMiscFailedToGetFilePathForObjectSW, objectID, err)
			}
		} else {
			return errfmt.Errorf(ConstMiscCannotInferFilePathForNonFileStorage)
		}
	}

	// Read file content
	fileData, err := fileutil.ReadFile(filePath)
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToReadFileForHashCalculation).Wrap(err)
	}

	// Calculate hash
	hash := dhm.calculateHash(fileData)

	// Update hash registry
	if fileStorage, ok := dhm.storage.(*FileObjectStorage); ok {
		kind := objectKind
		if kind == emptyValue {
			// Infer kind from file path using storage's ID validator
			if err := fileStorage.idValidator.LoadPatterns(); err == nil {
				kind = fileStorage.idValidator.InferKindFromID(objectID)
			}
			if kind == emptyValue {
				// Fallback: try to infer from directory structure
				dir := filepath.Dir(filePath)
				// Extract kind from directory (e.g., .zqk/process/backlog -> backlog_item)
				// This is a simplified inference
				baseDir := filepath.Base(dir)
				kind = baseDir // Simplified - may need mapping
			}
		}

		hashRegistry := NewHashRegistry(pkgctx.NewSystemContext(), kind, filepath.Dir(filePath))
		if err := hashRegistry.Load(); err != nil {
			// Hash registry doesn't exist yet - will be created on save
			logging.LogSwallowedError(err)
		}

		filename := filepath.Base(filePath)
		hashRegistry.SetHash(filename, hash)

		// Save hash registry with retry (critical for integrity - must succeed)
		if err := fileStorage.saveHashRegistryWithRetry(hashRegistry, objectID, filename, hash); err != nil {
			return errfmt.Newf(ConstMiscFailedToPersistHashRegistry).Wrap(err)
		}

		// Update ID cache
		if err := dhm.updateIDCache(ctx, objectID, objectKind, filePath); err != nil {
			// Log warning but don't fail - ID cache is best effort
			StorageLog(dhm.logger.Logger()).Warn(LogEventStorageDeferredHashIDCacheUpdateFailedWarn).
				ObjectID(objectID).
				WithError(err).
				Log()
		}

		StorageLog(dhm.logger.Logger()).Info(LogEventStorageDeferredHashUpdatedIntegrityInfo).
			ObjectID(objectID).
			Kind(kind).
			String("hash", hash).
			Log()

		dhm.processedTotal.Add(1)
		return nil
	}

	return errfmt.Errorf(ConstMiscDeferredHashUpdateOnlySupportedForFileSt)
}

// updateIDCache updates the object ID cache for an object
func (dhm *DeferredHashManager) updateIDCache(ctx context.Context, objectID, objectKind, filePath string) error {
	// Use existing cache operation handler if available
	if handler := GetCacheOperationHandler(); handler != nil {
		cacheCtx := pkgctx.WithCacheUpdate(ctx, objectID, objectKind, filePath)
		// Extract CacheContext from context
		if cacheCtxValue := pkgctx.GetCacheContext(cacheCtx); cacheCtxValue != nil {
			return handler(cacheCtxValue)
		}
	}
	return nil
}

// calculateHash calculates SHA256 hash of content
func (dhm *DeferredHashManager) calculateHash(content []byte) string {
	if fileStorage, ok := dhm.storage.(*FileObjectStorage); ok {
		return fileStorage.calculateHash(content)
	}
	// Fallback implementation - use shared hash calculation function
	// This ensures consistency even when storage is not FileObjectStorage
	return CalculateSHA256Hash(content)
}

// GetPendingOperations returns the number of pending operations for an object
func (dhm *DeferredHashManager) GetPendingOperations(objectID string) int {
	pending, exists := dhm.getPendingOps(objectID, locknames.LockNameDeferredHashGetPendingManager)
	if !exists {
		return 0
	}

	var count int
	runStorageRLock(&pending.mu, locknames.LockNameDeferredHashGetPendingOps, func() {
		count = len(pending.Operations)
	})
	return count
}

// IsObjectReady returns true if an object has no pending operations and is ready for hash update
func (dhm *DeferredHashManager) IsObjectReady(objectID string) bool {
	return dhm.GetPendingOperations(objectID) == 0
}

// StartBackgroundProcessor starts a background goroutine that periodically
// checks for objects ready for hash update and processes them
func (dhm *DeferredHashManager) StartBackgroundProcessor(ctx context.Context) {
	if dhm == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	goroutinelabels.NewGoroutine(ConstMiscDeferredHashManagerProcessor, ConstMiscProcessingDeferredHashUpdatesAndCleanup).
		WithWaitGroup(&dhm.bgWG).
		StartWithContext(ctx, func(ctx context.Context) error {
			ticker := time.NewTicker(dhm.updateInterval)
			defer ticker.Stop()

			cleanupTicker := time.NewTicker(dhm.cleanupInterval)
			defer cleanupTicker.Stop()

			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
					dhm.processReadyObjects(ctx)
				case <-cleanupTicker.C:
					dhm.cleanupOldOperations()
				}
			}
		})
}

// WaitBackgroundProcessor blocks until all background processor goroutines
// started on this DeferredHashManager have exited after ctx cancellation.
func (dhm *DeferredHashManager) WaitBackgroundProcessor() {
	if dhm == nil {
		return
	}
	dhm.bgWG.Wait()
}

// processReadyObjects processes objects that are ready for hash update
func (dhm *DeferredHashManager) processReadyObjects(ctx context.Context) {
	var readyObjects []*PendingObjectOps
	runStorageRLock(&dhm.mu, locknames.LockNameDeferredHashProcessReadyCollect, func() {
		readyObjects = make([]*PendingObjectOps, 0)
		for _, pending := range dhm.pendingOps {
			runStorageRLock(&pending.mu, locknames.LockNameDeferredHashProcessReadyCheck, func() {
				if len(pending.Operations) == 0 {
					readyObjects = append(readyObjects, pending)
				}
			})
		}
	})

	// Process ready objects
	for _, pending := range readyObjects {
		dhm.deletePendingOps(pending.ObjectID, locknames.LockNameDeferredHashProcessReadyDelete)

		// Update hash and cache
		if err := dhm.updateHashAndCache(ctx, pending.ObjectID, pending.ObjectKind, pending.FilePath); err != nil {
			StorageLog(dhm.logger.Logger()).Error(LogEventStorageDeferredHashUpdateReadyFailedErr, err).
				ObjectID(pending.ObjectID).
				Log()
		}
	}
}

// cleanupOldOperations removes old completed operations from tracking
func (dhm *DeferredHashManager) cleanupOldOperations() {
	cutoff := time.Now().Add(-1 * time.Hour) // Remove operations older than 1 hour
	type staleObjectRef struct {
		objectID   string
		objectKind string
		filePath   string
	}
	var staleObjects []staleObjectRef
	runStorageLock(&dhm.mu, locknames.LockNameDeferredHashCleanupCopy, func() {
		staleObjects = make([]staleObjectRef, 0)
		for objectID, pending := range dhm.pendingOps {
			var lastUpdate time.Time
			runStorageRLock(&pending.mu, locknames.LockNameDeferredHashCleanupCheck, func() {
				lastUpdate = pending.LastUpdate
			})

			if lastUpdate.Before(cutoff) {
				staleObjects = append(staleObjects, staleObjectRef{
					objectID:   objectID,
					objectKind: pending.ObjectKind,
					filePath:   pending.FilePath,
				})
			}
		}
	})

	// Process stale objects (outside lock)
	for _, stale := range staleObjects {
		// Force hash update
		if err := dhm.updateHashAndCache(pkgctx.NewSystemContext(), stale.objectID, stale.objectKind, stale.filePath); err != nil {
			StorageLog(dhm.logger.Logger()).Warn(LogEventStorageDeferredHashForceStaleFailedWarn).
				ObjectID(stale.objectID).
				WithError(err).
				Log()
		}

		// Remove from map
		dhm.deletePendingOps(stale.objectID, locknames.LockNameDeferredHashCleanupRemove)
	}
}

// Global deferred hash manager instance
var globalDeferredHashManager *DeferredHashManager
var globalDeferredHashManagerOnce sync.Once

// GetDeferredHashManager returns the global deferred hash manager instance
func GetDeferredHashManager(storage ObjectStorageProvider) *DeferredHashManager {
	globalDeferredHashManagerOnce.Do(func() {
		globalDeferredHashManager = NewDeferredHashManager(storage)
	})
	return globalDeferredHashManager
}
