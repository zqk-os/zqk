package system

import (
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

// wave3StorageFactoryProvider injects storage factory construction for Wave 3 system helpers.
var wave3StorageFactoryProvider = storage.NewStorageFactory

// wave3CASStoreProvider injects content-addressable storage construction for Wave 3 system helpers.
var wave3CASStoreProvider = storage.NewContentAddressableStorage

// wave3CASIndexAccessor abstracts access to a CAS ID index for decoupled stale-entry remediation.
type wave3CASIndexAccessor interface {
	GetIndex() *storage.IDIndex
}

// wave3CASHandle abstracts the CAS operations required during Wave 3 auto-fix indexing and migration.
type wave3CASHandle interface {
	wave3CASIndexAccessor
	GetFilePathForID(id string) (string, error)
	Create(id string, content []byte, bucketKey ...string) error
	GetHashForID(id string) (string, error)
}

func wave3FirstString(primary, _ string) string {
	return primary
}

func wave3EnqueueGlobalCASIndexUpdate(fixKind, objectID, hash string, cas wave3CASHandle) (<-chan error, error) {
	target, ok := cas.(*storage.ContentAddressableStorage)
	if !ok {
		return nil, errfmt.Errorf("unsupported CAS handle type %T", cas)
	}
	return caspkg.GetGlobalListingIndexWriteQueue().EnqueueUpdateWithCallback(fixKind, objectID, hash, target)
}

func wave3WaitCASIndexUpdate(logger logging.Logger, done <-chan error, objectID, fixKind, hash, timeoutMsg, failMsg string) bool {
	waitTimer := time.NewTimer(casFixWaitTimeout)
	defer waitTimer.Stop()
	var updateErr error
	select {
	case updateErr = <-done:
	case <-waitTimer.C:
		logging.Fluent(logger).Warn(timeoutMsg).
			String("object_id", objectID).
			Kind(fixKind).
			String("hash", hash[:16]+"...").
			Log()
		return false
	}
	if updateErr != nil {
		logging.Fluent(logger).Warn(failMsg).
			String("object_id", objectID).
			Kind(fixKind).
			String("hash", hash[:16]+"...").
			WithError(updateErr).
			Log()
		return false
	}
	return true
}
