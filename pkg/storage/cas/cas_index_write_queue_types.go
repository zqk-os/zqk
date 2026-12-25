package cas

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

// ListingIndexBatchEventListener is an observer interface for receiving batch processing events
// from a ListingIndexWriteQueue instance without creating Go package import cycles.
type ListingIndexBatchEventListener interface {
	OnListingIndexBatchEvent(
		ctx context.Context,
		projectRoot string,
		storageProvider CASFacade,
		kind string,
		batchSize int,
		duration time.Duration,
		status string,
		err error,
	)
}

// ListingIndexBatchEventFunc is an adapter to allow the use of ordinary functions as ListingIndexBatchEventListeners.
type ListingIndexBatchEventFunc func(
	ctx context.Context,
	projectRoot string,
	storageProvider CASFacade,
	kind string,
	batchSize int,
	duration time.Duration,
	status string,
	err error,
)

// OnListingIndexBatchEvent calls f(ctx, projectRoot, storageProvider, kind, batchSize, duration, status, err).
func (f ListingIndexBatchEventFunc) OnListingIndexBatchEvent(
	ctx context.Context,
	projectRoot string,
	storageProvider CASFacade,
	kind string,
	batchSize int,
	duration time.Duration,
	status string,
	err error,
) {
	f(ctx, projectRoot, storageProvider, kind, batchSize, duration, status, err)
}

// ListingIndexBatchEventCallback is a callback function type for emitting batch processing events.
// Deprecated: Prefer registering a ListingIndexBatchEventListener on the ListingIndexWriteQueue instance.
type ListingIndexBatchEventCallback func(
	ctx context.Context,
	projectRoot string,
	storageProvider CASFacade,
	kind string,
	batchSize int,
	duration time.Duration,
	status string,
	err error,
)

var (
	globalListingIndexBatchEventCallback       atomic.Pointer[ListingIndexBatchEventCallback]
	globalListingIndexCallbacksRegisteredTotal atomic.Int64
	globalListingIndexCallbacksTriggeredTotal  atomic.Int64
)

// GetListingIndexCallbackStats returns lifetime counters for callbacks registered and triggered.
func GetListingIndexCallbackStats() (registered, triggered int64) {
	return globalListingIndexCallbacksRegisteredTotal.Load(), globalListingIndexCallbacksTriggeredTotal.Load()
}

// SetListingIndexBatchEventCallback sets the callback for emitting batch processing events
// This should be called by the CLI layer to wire up coordinator integration
// Thread-safe
func SetListingIndexBatchEventCallback(callback ListingIndexBatchEventCallback) {
	globalListingIndexCallbacksRegisteredTotal.Add(1)
	if callback == nil {
		globalListingIndexBatchEventCallback.Store(nil)
		return
	}
	ptr := new(ListingIndexBatchEventCallback)
	*ptr = callback
	globalListingIndexBatchEventCallback.Store(ptr)
}

// getListingIndexBatchEventCallback returns the current callback (if set)
// Thread-safe
func getListingIndexBatchEventCallback() ListingIndexBatchEventCallback {
	ptr := globalListingIndexBatchEventCallback.Load()
	if ptr == nil {
		return nil
	}
	globalListingIndexCallbacksTriggeredTotal.Add(1)
	return *ptr
}

// ListingIndexStateChangeEventCallback is a callback for emitting CAS index queue state change events via coordinator.
// changeType is e.g. ConstStreamProjectRootSet or "storage_set". Set by the CLI layer for coordinator integration.
type ListingIndexStateChangeEventCallback func(
	ctx context.Context,
	projectRoot string,
	storageProvider CASFacade,
	changeType string,
)

var (
	globalListingIndexStateChangeEventCallback atomic.Pointer[ListingIndexStateChangeEventCallback]
)

// SetListingIndexStateChangeEventCallback sets the callback for state change events.
// This should be called by the CLI layer to wire up coordinator integration. Thread-safe.
func SetListingIndexStateChangeEventCallback(callback ListingIndexStateChangeEventCallback) {
	if callback == nil {
		globalListingIndexStateChangeEventCallback.Store(nil)
		return
	}
	ptr := new(ListingIndexStateChangeEventCallback)
	*ptr = callback
	globalListingIndexStateChangeEventCallback.Store(ptr)
}

// getListingIndexStateChangeEventCallback returns the current state change callback (if set). Thread-safe.
func getListingIndexStateChangeEventCallback() ListingIndexStateChangeEventCallback {
	ptr := globalListingIndexStateChangeEventCallback.Load()
	if ptr == nil {
		return nil
	}
	return *ptr
}

const (
	// casIndexBatchSize is the maximum number of index updates to process in a single batch
	casIndexBatchSize = 100
	// casIndexBatchTimeout is the maximum time to wait before processing a batch (even if not full)
	// Reduced from 120ms to 5ms to prevent Nagle-like delays in sequential object creation (e.g. system init).
	// This ensures FlushKindContext and related operations don't stall for long periods.
	casIndexBatchTimeout = 5 * time.Millisecond
	// casIndexIdleTimeout is the time to wait with empty queue before shutting down worker
	casIndexIdleTimeout = 5 * time.Minute
)

// indexUpdateRequest represents a single CAS index update request (set or remove)
type indexUpdateRequest struct {
	objectID    string
	hash        string
	bucketKey   string     // from bucket strategy at create time; empty = base dir (set only)
	createdAt   string     // RFC3339 for high-volume kinds (enables OldestIDs); empty = not set
	remove      bool       // if true, remove mapping for objectID; hash is ignored
	done        chan error // Optional: channel to signal completion
	opCallback  concurrency.OperationCallback
	operationID string
	startedAt   time.Time
}

// CASIndexTarget defines the CAS capabilities required by ListingIndexWriteQueue workers.
type CASIndexTarget interface {
	GetKindDir() string
	GetIndex() *filecas.IDIndex
}

// CASStoreTarget aliases filecas.ContentAddressableStorage so ListingIndexWriteQueue
// satisfies filecas.IndexWriteQueue while decoupling concrete package-qualified parameters.
type CASStoreTarget = filecas.ContentAddressableStorage

func normalizeCASIndexTarget(cas CASIndexTarget) CASIndexTarget {
	if cas == nil {
		return nil
	}
	if raw, ok := cas.(*filecas.ContentAddressableStorage); ok && raw == nil {
		return nil
	}
	return cas
}

// indexQueue manages batched writes for a single kind's CAS index
// Implements the "On-Demand Worker" pattern (wake-on-work with idle shutdown)
type indexQueue struct {
	parentQueue      *ListingIndexWriteQueue
	kind             string
	queue            chan *indexUpdateRequest
	flushReqCh       chan struct{}
	cas              CASIndexTarget
	batchSize        int
	timeout          time.Duration
	workerRunning    atomic.Int32 // Atomic flag to track if worker is currently running
	workerProcessing atomic.Int32 // Atomic flag to track if worker is actively processing a batch
	pendingItems     atomic.Int64 // Atomic flag to track number of pending items
	enqueuedTotal    atomic.Int64 // Atomic counter for lifetime enqueued items
	processedTotal   atomic.Int64 // Atomic counter for lifetime processed items
	mu               sync.RWMutex // Protects cas field updates
	sendMu           sync.RWMutex // Synchronizes enqueue sends with Shutdown channel close
	closed           atomic.Bool  // Atomic so canReuseQueue/isClosedOrClosing stay race-free vs Shutdown (F-CONC-012)
	closing          atomic.Bool  // Set before Shutdown acquires sendMu.Lock to unblock full-channel sends
	closingCh        chan struct{}
	closingInitOnce  sync.Once
	closingOnce      sync.Once
	projectRoot      atomic.Value // Stores string (lock-free reads)
	storage          atomic.Value // Stores CASFacade (lock-free reads)
	secCtx           *pkgctx.SecurityContext
	ctx              context.Context
	cancel           context.CancelFunc
	wgManager        WaitGroupManager // Centralized WaitGroup management
	queueID          string           // Unique ID for this queue (for WaitGroupManager)
}

func (iq *indexQueue) ensureClosingCh() chan struct{} {
	iq.closingInitOnce.Do(func() {
		if iq.closingCh == nil {
			iq.closingCh = make(chan struct{})
		}
	})
	return iq.closingCh
}

func (iq *indexQueue) beginClosing() {
	iq.closing.Store(true)
	ch := iq.ensureClosingCh()
	iq.closingOnce.Do(func() {
		close(ch)
	})
}

func (iq *indexQueue) requestFlush() {
	if iq == nil || iq.flushReqCh == nil {
		return
	}
	select {
	case iq.flushReqCh <- struct{}{}:
	default:
	}
}

// isClosedOrClosing reports whether Shutdown has begun or finished closing the
// send channel. Used by Enqueue to reject sends that would race with close(queue).
// Safe without sendMu: both flags are atomic (F-CONC-012).
func (iq *indexQueue) isClosedOrClosing() bool {
	return iq.closed.Load() || iq.closing.Load()
}

// ListingIndexWriteQueue manages batched writes to CAS indexes for all kinds
// This prevents race conditions by serializing index updates through a single writer per kind
type ListingIndexWriteQueue struct {
	queues      map[string]*indexQueue
	mu          sync.RWMutex // Protects queues map
	projectRoot atomic.Value // Stores string (lock-free reads)
	storage     atomic.Value // Stores CASFacade (lock-free reads)
	secCtx      *pkgctx.SecurityContext
	// SkipShutdownCoordinatorCheck when true skips the global coordinator check in enqueue.
	// Set on queues created for tests so one test's global shutdown does not fail another test's updates.
	SkipShutdownCoordinatorCheck atomic.Bool

	listenersMu sync.RWMutex
	listeners   []ListingIndexBatchEventListener
}

func (q *ListingIndexWriteQueue) modifyListeners(listener ListingIndexBatchEventListener, action func()) {
	if listener == nil || q == nil {
		return
	}
	q.listenersMu.Lock()
	defer q.listenersMu.Unlock()
	action()
}

// RegisterBatchEventListener registers an observer to receive batch processing events from this write queue instance.
func (q *ListingIndexWriteQueue) RegisterBatchEventListener(listener ListingIndexBatchEventListener) {
	q.modifyListeners(listener, func() {
		q.listeners = append(q.listeners, listener)
	})
}

// UnregisterBatchEventListener removes an observer from this write queue instance.
func (q *ListingIndexWriteQueue) UnregisterBatchEventListener(listener ListingIndexBatchEventListener) {
	q.modifyListeners(listener, func() {
		filtered := q.listeners[:0]
		for _, l := range q.listeners {
			if l != listener {
				filtered = append(filtered, l)
			}
		}
		q.listeners = filtered
	})
}

// getListeners returns a snapshot of registered batch event listeners.
func (q *ListingIndexWriteQueue) getListeners() []ListingIndexBatchEventListener {
	if q == nil {
		return nil
	}
	q.listenersMu.RLock()
	defer q.listenersMu.RUnlock()
	if len(q.listeners) == 0 {
		return nil
	}
	res := make([]ListingIndexBatchEventListener, len(q.listeners))
	copy(res, q.listeners)
	return res
}

var (
	globalListingIndexWriteQueue *ListingIndexWriteQueue
	globalCASQueueOnce           sync.Once
)

// ListingIndexWriteQueueFactory returns a CAS index write queue for the given project root.
// When the default factory is nil, GetListingIndexWriteQueueForProjectRoot uses the global singleton.
// Tests can set a factory that returns one queue per project root for isolation (no contention).
type ListingIndexWriteQueueFactory func(projectRoot string) *ListingIndexWriteQueue

var (
	defaultCASQueueFactory   ListingIndexWriteQueueFactory
	defaultCASQueueFactoryMu sync.RWMutex
)

// SetListingIndexWriteQueueFactory sets the factory used to obtain a write queue per project root.
// When f is nil, the process uses the global singleton (production behavior).
// For tests, use SetListingIndexWriteQueueFactoryToPerProjectRoot() so each project root gets its own queue.
func SetListingIndexWriteQueueFactory(f ListingIndexWriteQueueFactory) {
	if err := concurrency.RunInLockWithLogger(&defaultCASQueueFactoryMu, locknames.LockNameListingIndexSetFactory, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		defaultCASQueueFactory = f
		return nil
	}); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ConstStreamFailedToSetListingIndexWriteQueueFactoryValN, err).Log()
	}
}

// GetListingIndexWriteQueueForProjectRoot returns the batched writer that materializes per-kind
// listing indexes after writes (so List() observes new objects). The CAS* name is historical;
// behavior is the storage-layer listing contract, not a promise of a particular on-disk CAS layout
// to callers.
// If a factory is set, it returns factory(projectRoot). Otherwise returns the global singleton.
func GetListingIndexWriteQueueForProjectRoot(projectRoot string) *ListingIndexWriteQueue {
	var f ListingIndexWriteQueueFactory
	if err := concurrency.RunInRLock(&defaultCASQueueFactoryMu, func() error {
		f = defaultCASQueueFactory
		return nil
	}); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ConstStreamFailedToGetListingIndexWriteQueueFactoryValN, err).Log()
	}
	if f != nil {
		return f(projectRoot)
	}
	return GetGlobalListingIndexWriteQueue()
}

var perProjectRootQueuesMu sync.Mutex
var perProjectRootQueues = make(map[string]*ListingIndexWriteQueue)
var retiredProjectRoots = make(map[string]struct{})

// SetListingIndexWriteQueueFactoryToPerProjectRoot sets the factory to one that returns a dedicated
// queue per project root. Use in test setup so each test's storage has its own queue (no contention).
func SetListingIndexWriteQueueFactoryToPerProjectRoot() {
	SetListingIndexWriteQueueFactory(func(projectRoot string) *ListingIndexWriteQueue {
		var q *ListingIndexWriteQueue
		if err := concurrency.RunInLock(&perProjectRootQueuesMu, func() error {
			if existing, ok := perProjectRootQueues[projectRoot]; ok {
				q = existing
				return nil
			}
			if _, retired := retiredProjectRoots[projectRoot]; retired {
				newQ := NewListingIndexWriteQueueForTest()
				if shutdownErr := newQ.Shutdown(); shutdownErr != nil {
					logging.LogSwallowedError(shutdownErr)
				}
				q = newQ
				return nil
			}
			newQ := NewListingIndexWriteQueueForTest()
			perProjectRootQueues[projectRoot] = newQ
			q = newQ
			return nil
		}); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ConstStreamFailedToSetListingIndexWriteQueueFactoryFor, err).Log()
		}
		return q
	})
}

const constErrFailedToRemoveQueue = "Failed to remove listing index write queue for project root: %v"

// RemoveListingIndexWriteQueueForProjectRoot removes the queue for a given project root.
func RemoveListingIndexWriteQueueForProjectRoot(projectRoot string) {
	if err := concurrency.RunInLock(&perProjectRootQueuesMu, func() error {
		if q, ok := perProjectRootQueues[projectRoot]; ok {
			if shutdownErr := q.Shutdown(); shutdownErr != nil {
				logging.LogSwallowedError(shutdownErr)
			}
			delete(perProjectRootQueues, projectRoot)
		}
		if projectRoot != "" {
			retiredProjectRoots[projectRoot] = struct{}{}
		}
		return nil
	}); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(constErrFailedToRemoveQueue, err).Log()
	}
}

// ResetListingIndexWriteQueuesForTesting drains and removes all queues and clears retired roots.
func ResetListingIndexWriteQueuesForTesting() {
	if err := concurrency.RunInLock(&perProjectRootQueuesMu, func() error {
		for root, q := range perProjectRootQueues {
			if shutdownErr := q.Shutdown(); shutdownErr != nil {
				logging.LogSwallowedError(shutdownErr)
			}
			delete(perProjectRootQueues, root)
		}
		clear(retiredProjectRoots)
		return nil
	}); err != nil {
		logging.LogSwallowedError(err)
	}
}

// NewListingIndexWriteQueue creates a new CAS index write queue (not registered with shutdown coordinator).
// Used by the per-project-root factory so tests get isolated queues.
func NewListingIndexWriteQueue() *ListingIndexWriteQueue {
	return &ListingIndexWriteQueue{
		queues: make(map[string]*indexQueue),
		secCtx: pkgctx.NewSystemSecurityContext(),
	}
}

// NewListingIndexWriteQueueForTest creates a queue that skips the global shutdown coordinator check in enqueue.
// Use in the per-project-root factory so test queues are not failed by another test's global shutdown.
func NewListingIndexWriteQueueForTest() *ListingIndexWriteQueue {
	q := NewListingIndexWriteQueue()
	q.SkipShutdownCoordinatorCheck.Store(true)
	return q
}

// GetGlobalListingIndexWriteQueue returns the global CAS index write queue instance.
// Thread-safe singleton pattern. Prefer GetListingIndexWriteQueueForProjectRoot(projectRoot) so
// tests can use a factory for per-project-root queues.
func GetGlobalListingIndexWriteQueue() *ListingIndexWriteQueue {
	globalCASQueueOnce.Do(func() {
		globalListingIndexWriteQueue = NewListingIndexWriteQueue()
		// Register with shutdown coordinator so InitiateShutdown() propagates to all queues
		coordinator := GlobalShutdownCoordinator
		if coordinator != nil {
			coordinator.RegisterQueue(globalListingIndexWriteQueue)
		}
	})
	return globalListingIndexWriteQueue
}

// SetProjectRoot sets the project root for coordination events
// Uses atomic.Value for lock-free reads (replaces mutex)
func (q *ListingIndexWriteQueue) SetProjectRoot(projectRoot string) {
	if q.GetProjectRoot() == projectRoot {
		return
	}
	q.projectRoot.Store(projectRoot)
	callback := getListingIndexStateChangeEventCallback()
	if callback != nil && projectRoot != emptyValue {
		storageProvider := q.GetStorage()
		goroutinelabels.NewGoroutine(ConstStreamCasIndexStateChangeEvent, ConstStreamEmittingStateChangeProjectRootSet).
			StartSimple(func() {
				callback(pkgctx.NewSystemContext(), projectRoot, storageProvider, ConstStreamProjectRootSet)
			})
	}
}

// GetProjectRoot returns the project root (lock-free read)
func (q *ListingIndexWriteQueue) GetProjectRoot() string {
	if val := q.projectRoot.Load(); val != nil {
		return val.(string)
	}
	return ""
}

// SetStorage sets the storage provider for coordination events
// Uses atomic.Value for lock-free reads (replaces mutex)
func (q *ListingIndexWriteQueue) SetStorage(storage CASFacade) {
	if q.GetStorage() == storage {
		return
	}
	q.storage.Store(storage)
	callback := getListingIndexStateChangeEventCallback()
	if callback != nil && storage != nil {
		projectRoot := q.GetProjectRoot()
		if projectRoot != emptyValue {
			goroutinelabels.NewGoroutine(ConstStreamCasIndexStateChangeEvent, ConstStreamEmittingStateChangeStorageSet).
				StartSimple(func() {
					callback(pkgctx.NewSystemContext(), projectRoot, storage, "storage_set")
				})
		}
	}
}

// GetStorage returns the storage provider (lock-free read)
func (q *ListingIndexWriteQueue) GetStorage() CASFacade {
	if val := q.storage.Load(); val != nil {
		return val.(CASFacade)
	}
	return nil
}

// getProjectRoot returns the project root (lock-free read)
func (iq *indexQueue) getProjectRoot() string {
	if val := iq.projectRoot.Load(); val != nil {
		return val.(string)
	}
	return ""
}

// getStorage returns the storage provider (lock-free read)
func (iq *indexQueue) getStorage() CASFacade {
	if val := iq.storage.Load(); val != nil {
		return val.(CASFacade)
	}
	return nil
}
