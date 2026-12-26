package storage

import (
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

func runStorageLock(mu sync.Locker, lockName string, fn func()) {
	if err := concurrency.RunInLockWithLogger(
		mu,
		lockName,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func runStorageRLock(mu *sync.RWMutex, lockName string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		mu,
		lockName,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}
