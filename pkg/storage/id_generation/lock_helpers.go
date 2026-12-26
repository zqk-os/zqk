package id_generation

import (
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

func runInLockLogged(mu sync.Locker, lockName string, fn func()) {
	if err := concurrency.RunInLockOrLog(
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

func runInRLockLogged(mu *sync.RWMutex, lockName string, fn func()) {
	if err := concurrency.RunInRLockOrLog(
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
