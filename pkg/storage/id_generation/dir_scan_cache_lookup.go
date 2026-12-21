package id_generation

import (
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

func lookupDirScanCache(cacheKey, lockName string, readDetails bool) (cached *dirScanResult, exists bool, scanTime time.Time, cachedMaxSeq int) {
	_ = concurrency.RunInRLockOrLog(
		&dirScanCacheLock, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			var ok bool
			cached, ok = dirScanCache[cacheKey]
			exists = ok
			if readDetails && exists {
				_ = concurrency.RunInRLockOrLog(
					&cached.mu, locknames.LockNameBatchGeneratorScanCacheRead, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
					func() error {
						scanTime = cached.scanTime
						cachedMaxSeq = cached.maxSequence
						return nil
					},
				)
			}
			return nil
		},
	)
	return cached, exists, scanTime, cachedMaxSeq
}
