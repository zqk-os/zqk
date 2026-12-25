package id_generation

import (
	"time"
)

func lookupDirScanCache(cacheKey, mapLockName, entryLockName string) (exists bool, scanTime time.Time, cachedMaxSeq int) {
	var cached *dirScanResult
	runInRLockLogged(&dirScanCacheLock, mapLockName, func() {
		var ok bool
		cached, ok = dirScanCache[cacheKey]
		exists = ok
		if exists && entryLockName != emptyValue {
			runInRLockLogged(&cached.mu, entryLockName, func() {
				scanTime = cached.scanTime
				cachedMaxSeq = cached.maxSequence
			})
		}
	})
	return exists, scanTime, cachedMaxSeq
}
