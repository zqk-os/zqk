package storage

import (
	"context"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

// StorageOrchestrator coordinates operations across multiple storage backends
// Tracks pending operations to prevent undesirable actions on objects with pending updates
type StorageOrchestrator struct {
	backends    map[string]ObjectStorageProvider // backend name -> provider
	pendingOps  map[string]*PendingStorageOps    // objectID -> pending operations across all backends
	mu          sync.RWMutex
	logger      *logging.EventLogger
	hashManager *DeferredHashManager
}

// PendingStorageOps tracks pending operations for an object across all storage backends
type PendingStorageOps struct {
	ObjectID   string
	BackendOps map[string][]string // backend name -> list of operation IDs
	LastUpdate time.Time
	mu         sync.RWMutex
}

// NewStorageOrchestrator creates a new storage orchestrator
func NewStorageOrchestrator() *StorageOrchestrator {
	return &StorageOrchestrator{
		backends:   make(map[string]ObjectStorageProvider),
		pendingOps: make(map[string]*PendingStorageOps),
		logger:     logging.NewEventLogger(pkgctx.NewSystemContext()),
	}
}

// RegisterBackend registers a storage backend with the orchestrator
func (so *StorageOrchestrator) RegisterBackend(name string, backend ObjectStorageProvider) {
	runStorageLock(&so.mu, locknames.LockNameStorageOrchestratorRegisterBackend, func() {
		so.backends[name] = backend
		if _, ok := backend.(*FileObjectStorage); ok {
			if so.hashManager == nil {
				so.hashManager = GetDeferredHashManager(backend)
			}
		}
	})
}

// GetBackend returns a storage backend by name
func (so *StorageOrchestrator) GetBackend(name string) (ObjectStorageProvider, error) {
	var backend ObjectStorageProvider
	var exists bool
	runStorageRLock(&so.mu, locknames.LockNameStorageOrchestratorGetBackend, func() {
		backend, exists = so.backends[name]
	})
	if !exists {
		return nil, errfmt.Errorf(ConstMiscBackendNotFoundS, name)
	}
	return backend, nil
}

// GetDefaultBackend returns the default storage backend (file storage)
func (so *StorageOrchestrator) GetDefaultBackend() (ObjectStorageProvider, error) {
	var result ObjectStorageProvider
	var found bool
	runStorageRLock(&so.mu, locknames.LockNameStorageOrchestratorGetDefaultBackend, func() {
		for name, backend := range so.backends {
			if _, ok := backend.(*FileObjectStorage); ok {
				result = backend
				found = true
				return
			}
			if name != emptyValue && !found {
				result = backend
				found = true
			}
		}
	})
	if !found {
		return nil, errfmt.Errorf(ConstMiscNoStorageBackendAvailable)
	}
	return result, nil
}

func (so *StorageOrchestrator) getPendingOpsLocked(objectID, lockName string) (*PendingStorageOps, bool) {
	var pending *PendingStorageOps
	var exists bool
	runStorageRLock(&so.mu, lockName, func() {
		pending, exists = so.pendingOps[objectID]
	})
	return pending, exists
}

// RegisterOperation registers a pending operation that affects an object
func (so *StorageOrchestrator) RegisterOperation(backendName, objectID, operationID string) {
	var pending *PendingStorageOps
	runStorageLock(&so.mu, locknames.LockNameStorageOrchestratorRegisterOperation, func() {
		var exists bool
		pending, exists = so.pendingOps[objectID]
		if !exists {
			pending = &PendingStorageOps{
				ObjectID:   objectID,
				BackendOps: make(map[string][]string),
				LastUpdate: time.Now(),
			}
			so.pendingOps[objectID] = pending
		}
	})

	runStorageLock(&pending.mu, locknames.LockNamePendingStorageOpsRegister, func() {
		if pending.BackendOps[backendName] == nil {
			pending.BackendOps[backendName] = make([]string, 0)
		}
		for _, opID := range pending.BackendOps[backendName] {
			if opID == operationID {
				return
			}
		}
		pending.BackendOps[backendName] = append(pending.BackendOps[backendName], operationID)
		pending.LastUpdate = time.Now()
	})
}

// CompleteOperation marks an operation as complete
func (so *StorageOrchestrator) CompleteOperation(backendName, objectID, operationID string) error {
	ctx := pkgctx.NewSystemContext()
	pending, exists := so.getPendingOpsLocked(objectID, locknames.LockNameStorageOrchestratorCompleteOpCheck)
	if !exists {
		return so.updateHashIfReady(ctx, objectID)
	}

	var allComplete bool
	runStorageLock(&pending.mu, locknames.LockNameStorageOrchestratorCompleteOpUpdate, func() {
		if backendOps, ok := pending.BackendOps[backendName]; ok {
			newOps := make([]string, 0, len(backendOps))
			for _, opID := range backendOps {
				if opID != operationID {
					newOps = append(newOps, opID)
				}
			}
			if len(newOps) == 0 {
				delete(pending.BackendOps, backendName)
			} else {
				pending.BackendOps[backendName] = newOps
			}
		}
		allComplete = true
		for _, backendOps := range pending.BackendOps {
			if len(backendOps) > 0 {
				allComplete = false
				break
			}
		}
	})

	if allComplete {
		runStorageLock(&so.mu, locknames.LockNameStorageOrchestratorCompleteOpRemove, func() {
			delete(so.pendingOps, objectID)
		})
		return so.updateHashIfReady(ctx, objectID)
	}

	return nil
}

// HasPendingOperations returns true if an object has pending operations in any backend
func (so *StorageOrchestrator) HasPendingOperations(objectID string) bool {
	pending, exists := so.getPendingOpsLocked(objectID, locknames.LockNameStorageOrchestratorHasPendingCheck)
	if !exists {
		return false
	}
	var hasPending bool
	runStorageRLock(&pending.mu, locknames.LockNameStorageOrchestratorHasPendingScan, func() {
		for _, backendOps := range pending.BackendOps {
			if len(backendOps) > 0 {
				hasPending = true
				break
			}
		}
	})
	return hasPending
}

// GetPendingOperations returns the list of pending operations for an object across all backends
func (so *StorageOrchestrator) GetPendingOperations(objectID string) map[string][]string {
	var result map[string][]string
	runStorageRLock(&so.mu, locknames.LockNameStorageOrchestratorGetPending, func() {
		pending, exists := so.pendingOps[objectID]
		if !exists {
			result = make(map[string][]string)
			return
		}
		runStorageRLock(&pending.mu, locknames.LockNameStorageOrchestratorGetPendingNested, func() {
			result = make(map[string][]string)
			for backend, ops := range pending.BackendOps {
				result[backend] = make([]string, len(ops))
				copy(result[backend], ops)
			}
		})
	})
	return result
}

// PreventOperation prevents an operation if the object has pending operations
// Returns error if operation should be prevented
func (so *StorageOrchestrator) PreventOperation(objectID, operationType string) error {
	if so.HasPendingOperations(objectID) {
		pending := so.GetPendingOperations(objectID)
		return errfmt.Errorf(ConstMiscCannotPerformSOnObjectSPendingOperations,
			operationType, objectID, pending)
	}
	return nil
}

// updateHashIfReady updates the hash for an object if it's ready (no pending operations)
func (so *StorageOrchestrator) updateHashIfReady(_ context.Context, objectID string) error {
	// Only update hash for file storage backends
	if so.hashManager == nil {
		return nil // No hash manager available
	}

	// Check if object is ready (no pending operations in hash manager)
	if !so.hashManager.IsObjectReady(objectID) {
		return nil // Still has pending operations in hash manager
	}

	// Hash manager will handle the update
	return nil
}

// GetBackendForObject determines which backend(s) manage an object
func (so *StorageOrchestrator) GetBackendForObject(objectID string) []string {
	var backends []string
	runStorageRLock(&so.mu, locknames.LockNameStorageOrchestratorGetBackendForObject, func() {
		backends = make([]string, 0)
		for name := range so.backends {
			if _, ok := so.backends[name].(*FileObjectStorage); ok {
				backends = append(backends, name)
			}
		}
	})
	return backends
}

// Global storage orchestrator instance
var globalStorageOrchestrator *StorageOrchestrator
var globalStorageOrchestratorOnce sync.Once

// GetStorageOrchestrator returns the global storage orchestrator instance
func GetStorageOrchestrator() *StorageOrchestrator {
	globalStorageOrchestratorOnce.Do(func() {
		globalStorageOrchestrator = NewStorageOrchestrator()
	})
	return globalStorageOrchestrator
}
