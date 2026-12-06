package objectidcache

import (
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

// CacheAuditFunc records cache mutation audit events. Optional; nil is a no-op.
type CacheAuditFunc func(eventType, targetID, targetKind, targetPath, operation, severity, profile string)

type CacheSaveObserver func(projectRoot string, entryCount int, saveDuration time.Duration)
type CacheBuildObserver func(projectRoot, operation string, entryCount int, forceRebuild bool, buildDuration time.Duration)
type CacheHitObserver func(id string, logger logging.Logger)
type CacheMissObserver func(id string, cacheSize int, logger logging.Logger)

var (
	cacheObserverMu sync.RWMutex
	cacheAudit      CacheAuditFunc
	onCacheSave     CacheSaveObserver
	onCacheBuild    CacheBuildObserver
	onCacheHit      CacheHitObserver
	onCacheMiss     CacheMissObserver
)

// SetCacheAuditFunc installs the CLI audit emitter (createCacheAuditEvent).
func SetCacheAuditFunc(fn CacheAuditFunc) {
	cacheObserverMu.Lock()
	cacheAudit = fn
	cacheObserverMu.Unlock()
}

// SetCacheLifecycleObservers installs optional CLI coordinator + strategy callbacks.
func SetCacheLifecycleObservers(save CacheSaveObserver, build CacheBuildObserver, hit CacheHitObserver, miss CacheMissObserver) {
	cacheObserverMu.Lock()
	onCacheSave = save
	onCacheBuild = build
	onCacheHit = hit
	onCacheMiss = miss
	cacheObserverMu.Unlock()
}

func getCacheLifecycleObservers() (CacheSaveObserver, CacheBuildObserver, CacheHitObserver, CacheMissObserver) {
	cacheObserverMu.RLock()
	save, build, hit, miss := onCacheSave, onCacheBuild, onCacheHit, onCacheMiss
	cacheObserverMu.RUnlock()
	return save, build, hit, miss
}

func getCacheSaveObserver() CacheSaveObserver {
	cacheObserverMu.RLock()
	fn := onCacheSave
	cacheObserverMu.RUnlock()
	return fn
}

func getCacheBuildObserver() CacheBuildObserver {
	cacheObserverMu.RLock()
	fn := onCacheBuild
	cacheObserverMu.RUnlock()
	return fn
}

func getCacheHitObserver() CacheHitObserver {
	cacheObserverMu.RLock()
	fn := onCacheHit
	cacheObserverMu.RUnlock()
	return fn
}

func getCacheMissObserver() CacheMissObserver {
	cacheObserverMu.RLock()
	fn := onCacheMiss
	cacheObserverMu.RUnlock()
	return fn
}

func emitCacheAudit(eventType, targetID, targetKind, targetPath, operation, severity, profile string) {
	cacheObserverMu.RLock()
	fn := cacheAudit
	cacheObserverMu.RUnlock()
	if fn != nil {
		fn(eventType, targetID, targetKind, targetPath, operation, severity, profile)
	}
}
