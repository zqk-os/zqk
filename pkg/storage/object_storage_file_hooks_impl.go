package storage

import (
	"context"
	"fmt"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

const defaultChangeNotificationDrainTimeout = 5 * time.Second

// changeNotificationWG tracks the active wave of asynchronous changeNotificationHandler goroutines.
// Guarded by changeNotificationMu so a fresh WaitGroup is allocated for each idle->active wave,
// preventing WaitGroup reuse panics when a bounded WaitChangeNotificationsForTest call times out
// and new notifications arrive later.
var (
	changeNotificationMu     sync.Mutex
	changeNotificationActive int
	changeNotificationWG     *sync.WaitGroup
)

func beginChangeNotificationTrack() *sync.WaitGroup {
	changeNotificationMu.Lock()
	if changeNotificationWG == nil {
		changeNotificationWG = &sync.WaitGroup{}
	}
	wg := changeNotificationWG
	changeNotificationActive++
	wg.Add(1)
	changeNotificationMu.Unlock()
	return wg
}

func endChangeNotificationTrack(wg *sync.WaitGroup) {
	changeNotificationMu.Lock()
	changeNotificationActive--
	if changeNotificationActive == 0 {
		changeNotificationWG = nil
	}
	wg.Done()
	changeNotificationMu.Unlock()
}

// WaitChangeNotificationsForTest blocks until all in-flight asynchronous changeNotificationHandler
// goroutines complete or timeout expires. Returns true when drained, or false if timeout elapsed.
func WaitChangeNotificationsForTest(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = defaultChangeNotificationDrainTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		changeNotificationMu.Lock()
		wg := changeNotificationWG
		changeNotificationMu.Unlock()
		if wg == nil {
			return true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		done := make(chan struct{})
		goroutinelabels.NewGoroutine(ConstStreamChangeNotification, "wait-change-notifications").
			AsCleanup().
			StartSimple(func() {
				wg.Wait()
				close(done)
			})
		timer := time.NewTimer(remaining)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
			return false
		}
	}
}

func SetLifecycleHookHandler(handler func(context.Context, string, string, string, map[string]any) error) {
	storeStorageHookHandler(&lifecycleHookHandler, handler)
}

func SetChangeNotificationHandler(handler func(context.Context, string, string, string, map[string]any) error) {
	storeStorageHookHandler(&changeNotificationHandler, handler)
}

// GetChangeNotificationHandler returns the registered change notification handler.
func GetChangeNotificationHandler() func(context.Context, string, string, string, map[string]any) error {
	return loadStorageHookHandler(&changeNotificationHandler)
}

// executeChangeNotification invokes the change notification handler for create/update/delete (BLI-643)
// and dispatches the mutation shockwave across InvalidationShockwaveBus synchronously.
func executeChangeNotification(ctx context.Context, operation, kind, id string, objectData map[string]any) {
	executeChangeNotificationWithPath(ctx, operation, kind, id, "", objectData)
}

// executeChangeNotificationWithPath synchronously broadcasts the mutation event to InvalidationShockwaveBus
// and invokes changeNotificationHandler asynchronously.
func executeChangeNotificationWithPath(ctx context.Context, operation, kind, id, path string, objectData map[string]any) {
	executeChangeNotificationWithHashes(ctx, operation, kind, id, path, "", objectData)
}

// executeChangeNotificationWithHashes synchronously broadcasts the mutation event with explicit oldHash
// to InvalidationShockwaveBus and invokes changeNotificationHandler asynchronously.
func executeChangeNotificationWithHashes(ctx context.Context, operation, kind, id, path, oldHash string, objectData map[string]any) {
	broadcastInvalidationShockwaveWithOldHash(ctx, operation, kind, id, path, oldHash, objectData)

	handler := loadStorageHookHandler(&changeNotificationHandler)
	if handler == nil {
		return
	}
	// Deep-clone objectData before async dispatch so concurrent caller mutations
	// cannot race with the background notification handler.
	clonedData := objects.DeepCloneMap(objectData)
	// Run asynchronously so storage path is not blocked (same pattern as lifecycle trigger)
	wg := beginChangeNotificationTrack()
	bud := goroutinelabels.DefaultBudget()
	changeBuilder := goroutinelabels.NewGoroutine(ConstStreamChangeNotification, fmt.Sprintf("%s %s %s", operation, kind, id))
	if bud != nil {
		changeBuilder = changeBuilder.WithBudget(bud)
	}
	changeBuilder.StartSimple(func() {
		defer endChangeNotificationTrack(wg)
		if err := handler(ctx, operation, kind, id, clonedData); err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Debug(LogEventStorageObjectFileChangeNotifyHandlerErrDebug).
				String("operation", operation).
				Kind(kind).
				ObjectID(id).
				WithError(err).
				Log()
		}
	})
}
