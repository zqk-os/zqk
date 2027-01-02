package storage

import (
	"context"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// (same class of miss as reverse-reference-index before SaveCache-on-mutate).
const highVolumeEventPersistDebounce = 250 * time.Millisecond

var (
	hvePersistMu    sync.Mutex
	hvePersistTimer *time.Timer
	hvePersistWg    sync.WaitGroup
)

func resolveHighVolumeEventProjectRoot(projectRoot string) string {
	bound := reverseReferenceBoundProjectRoot()
	if projectRoot == emptyValue {
		projectRoot = bound
	}
	if projectRoot == emptyValue {
		return emptyValue
	}
	if isTestProjectRootUnbound(projectRoot) {
		return emptyValue
	}
	if bound != emptyValue && !isProjectRootEquivalent(bound, projectRoot) {
		return emptyValue
	}
	return projectRoot
}

func scheduleHighVolumeEventCachePersist(projectRoot string) {
	root := resolveHighVolumeEventProjectRoot(projectRoot)
	if root == emptyValue {
		return
	}
	hvePersistMu.Lock()
	defer hvePersistMu.Unlock()
	if hvePersistTimer != nil {
		if hvePersistTimer.Stop() {
			hvePersistWg.Done()
		}
		hvePersistTimer = nil
	}
	hvePersistWg.Add(1)
	timerReady := make(chan *time.Timer, 1)
	hvePersistTimer = time.AfterFunc(highVolumeEventPersistDebounce, func() {
		defer hvePersistWg.Done()

		<-timerReady
		hvePersistMu.Lock()
		timerActive := (hvePersistTimer != nil)
		hvePersistTimer = nil
		hvePersistMu.Unlock()
		if !timerActive || resolveHighVolumeEventProjectRoot(root) == emptyValue {
			return
		}
		SaveHighVolumeEventCache(root)
	})
	timerReady <- hvePersistTimer
}

// StopHighVolumeEventCachePersistForTest cancels any pending debounce timer for tests.
func StopHighVolumeEventCachePersistForTest(projectRoot string) {
	// Hold the write lock only while unbinding, so an in-flight SaveCache finishes
	// first. Waiting for the debounce callback while holding this lock would
	// deadlock if that callback is blocked entering SaveCache.
	highVolumeEventSaveMu.Lock()
	if projectRoot != emptyValue {
		markTestProjectRootUnbound(projectRoot)
	} else if bound := reverseReferenceBoundProjectRoot(); bound != emptyValue {
		markTestProjectRootUnbound(bound)
	}
	highVolumeEventSaveMu.Unlock()
	hvePersistMu.Lock()
	if hvePersistTimer != nil {
		if hvePersistTimer.Stop() {
			hvePersistWg.Done()
		}
		hvePersistTimer = nil
	}
	hvePersistMu.Unlock()
	hvePersistWg.Wait()
}

// FlushPendingHighVolumeEventCachePersist flushes a pending debounced save synchronously
// (or waits if a timer callback is already in flight). No-op when no timer is pending.
func FlushPendingHighVolumeEventCachePersist() {
	hvePersistMu.Lock()
	old := hvePersistTimer
	hvePersistTimer = nil
	hvePersistMu.Unlock()
	if old == nil {
		hvePersistWg.Wait()
		return
	}
	if old.Stop() {
		hvePersistWg.Done()
		if root := resolveHighVolumeEventProjectRoot(emptyValue); root != emptyValue {
			SaveHighVolumeEventCache(root)
		}
		return
	}
	hvePersistWg.Wait()
}

// updateHighVolumeEventCacheOnCreate updates the high-volume event cache when an audit event is created
func updateHighVolumeEventCacheOnCreate(_ context.Context, storageProvider ObjectStorageProvider, eventID string, instance map[string]any, _ *AuditEventOptions) {
	cache := GetGlobalHighVolumeEventCache()

	var createdAt time.Time
	if s := objects.GetString(instance, objects.FieldKeyCreatedAt); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			createdAt = t
		}
	}
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	entry := &HighVolumeEventCacheEntry{
		ID:        eventID,
		Kind:      objects.KindAuditEvent,
		CreatedAt: createdAt,
		EventType: objects.GetString(instance, objects.FieldKeyEventType),
		Status:    objects.GetString(instance, objects.FieldKeyStatus),
		Exists:    true,
	}

	projectRoot := emptyValue
	if fileStorage, ok := storageProvider.(*FileObjectStorage); ok {
		projectRoot = fileStorage.projectRoot
		if path, err := fileStorage.GetFilePathForObject(eventID, objects.KindAuditEvent); err == nil {
			entry.FilePath = path
		}
	}
	cache.Set(entry)
	scheduleHighVolumeEventCachePersist(projectRoot)
}

// updateHighVolumeEventCacheOnBulkDelete invalidates cache entries for deleted events
func updateHighVolumeEventCacheOnBulkDelete(eventIDs []string) {
	cache := GetGlobalHighVolumeEventCache()
	for _, id := range eventIDs {
		cache.Invalidate(id)
	}
	scheduleHighVolumeEventCachePersist(emptyValue)
}

// updateHighVolumeEventCacheOnDelete invalidates a single cache entry
func updateHighVolumeEventCacheOnDelete(eventID string) {
	cache := GetGlobalHighVolumeEventCache()
	cache.Invalidate(eventID)
	scheduleHighVolumeEventCachePersist(emptyValue)
}

// EnsureHighVolumeEventCacheReady ensures the cache is built and ready for use
func EnsureHighVolumeEventCacheReady(ctx context.Context, projectRoot string, storageProvider ObjectStorageProvider, forceRebuild bool) error {
	cache := GetGlobalHighVolumeEventCache()
	if !forceRebuild && cache.IsPopulatedForProject(projectRoot) {
		return nil
	}

	// Try to load from disk first
	if !forceRebuild {
		loaded, err := cache.LoadCache(projectRoot)
		if err == nil && loaded {
			return nil
		}
	}

	// Rebuild if load failed or forced
	return cache.BuildCache(ctx, projectRoot, storageProvider)
}

// SaveHighVolumeEventCache saves the global high-volume event cache to disk for the given project.
func SaveHighVolumeEventCache(projectRoot string) {
	if projectRoot == emptyValue || isTestProjectRootUnbound(projectRoot) {
		return
	}
	cache := GetGlobalHighVolumeEventCache()
	// Always persist when scheduled: SaveCache creates metadata if missing so incremental
	// Set/Invalidate after CUD is durable across CLI processes (not only after BuildCache).
	if err := cache.SaveCache(projectRoot); err != nil {
		logger := logging.GetLoggerFromProfile("system")
		StorageLog(logger).Warn("Failed to save high-volume event cache").
			ProjectRoot(projectRoot).
			WithError(err).
			Log()
	}
}
