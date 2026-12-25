package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	objectUpdateLockTTL     = 60 * time.Second
	objectUpdateLockTimeout = 60 * time.Second
)

var (
	objectUpdateLocksMu sync.Mutex
	objectUpdateLocks   = make(map[string]*sync.Mutex)
)

func getObjectUpdateMutex(lockPath string) *sync.Mutex {
	objectUpdateLocksMu.Lock()
	defer objectUpdateLocksMu.Unlock()
	m, ok := objectUpdateLocks[lockPath]
	if !ok {
		m = &sync.Mutex{}
		objectUpdateLocks[lockPath] = m
	}
	return m
}

func (f *FileObjectStorage) objectUpdateLockPath(id string) string {
	sum := sha256.Sum256([]byte(id))
	lockName := "object_update_" + hex.EncodeToString(sum[:8]) + ".lock"
	if root := strings.TrimSpace(f.projectRoot); root != emptyValue {
		return filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "locks", lockName)
	}
	if pdir := strings.TrimSpace(f.processDir); pdir != emptyValue {
		return filepath.Join(filepath.Dir(pdir), paths.StateDir, "locks", lockName)
	}
	return ""
}

// withObjectUpdateLock acquires an in-process mutex and a per-object cross-process flock
// (with inode verification) to serialize read-modify-write updates to the same object ID
// across goroutines and OS processes (fixes #1912).
//
// Lock ordering: always acquired strictly outside filecas.WithSweepLock (.cas_sweep.lock).
func (f *FileObjectStorage) withObjectUpdateLock(ctx context.Context, id string, fn func() error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	lockPath := f.objectUpdateLockPath(id)
	if lockPath == emptyValue {
		return fn()
	}

	mu := getObjectUpdateMutex(lockPath)
	mu.Lock()
	defer mu.Unlock()

	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if mkErr := fileutil.MkdirAll(filepath.Dir(lockPath), paths.DirPerm755); mkErr != nil {
		return errfmt.Newf("failed to create object update lock directory for %s", id).Wrap(mkErr)
	}

	fl, err := file.NewFileLockWithConfig(lockPath, file.FileLockConfig{
		EnableMetrics: true,
		StaleLockTTL:  objectUpdateLockTTL,
	})
	if err != nil {
		return errfmt.Newf("failed to initialize object update lock for %s", id).Wrap(err)
	}

	lockTimeout := objectUpdateLockTimeout
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				if closeErr := fl.Close(); closeErr != nil {
					logging.LogSwallowedError(closeErr)
				}
				return ctx.Err()
			}
			if remaining < lockTimeout {
				lockTimeout = remaining
			}
		}
	}

	if lockErr := fl.LockWithTimeout(lockTimeout); lockErr != nil {
		if closeErr := fl.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return errfmt.Newf("failed to acquire object update lock for %s (retryable)", id).Wrap(lockErr)
	}

	defer func() {
		// Unlink while STILL holding LOCK_EX so no subsequent holder's inode can be unlinked.
		if rmErr := fileutil.Remove(lockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			logging.LogSwallowedError(rmErr)
		}
		if unlockErr := fl.Unlock(); unlockErr != nil {
			logging.LogSwallowedError(unlockErr)
		}
		if closeErr := fl.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	f.refreshCASIndexBeforeUpdate(id)
	return fn()
}

// refreshCASIndexBeforeUpdate ensures any cached CAS index for id's kind reloads on-disk
// changes committed by another process while this process waited on the object update lock.
func (f *FileObjectStorage) refreshCASIndexBeforeUpdate(id string) {
	if f.idValidator == nil || f.casCache == nil {
		return
	}
	if loadErr := f.idValidator.LoadPatterns(); loadErr != nil {
		logging.LogSwallowedError(loadErr)
	}
	kind := f.idValidator.InferKindFromID(id)
	if kind == emptyValue {
		return
	}
	if cas, err := f.getContentAddressableStorage(kind); err == nil && cas != nil {
		cas.RefreshIfStale()
	}
}
