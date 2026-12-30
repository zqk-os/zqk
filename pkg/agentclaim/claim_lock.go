package agentclaim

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
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	claimLockTimeout = 30 * time.Second
	claimLockTTL     = 60 * time.Second
)

var (
	claimLocksMu sync.Mutex
	claimLocks   = make(map[string]*sync.Mutex)
)

type projectRootProvider interface {
	GetProjectRoot() string
}

func claimProjectRoot(sp storage.ObjectStorageProvider, explicit string) string {
	if root := strings.TrimSpace(explicit); root != "" {
		return root
	}
	if rooted, ok := sp.(projectRootProvider); ok {
		return strings.TrimSpace(rooted.GetProjectRoot())
	}
	return ""
}

func claimLockKey(root, taskID string) string {
	return root + "|" + taskID
}

func getClaimMutex(key string) *sync.Mutex {
	claimLocksMu.Lock()
	defer claimLocksMu.Unlock()
	mu, ok := claimLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		claimLocks[key] = mu
	}
	return mu
}

func claimLockPath(root, taskID string) string {
	sum := sha256.Sum256([]byte(taskID))
	return filepath.Join(paths.StateDirPath(root), "locks", "claim_"+hex.EncodeToString(sum[:8])+".lock")
}

func claimLockContextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func holdClaimMutex(mu *sync.Mutex) func() {
	mu.Lock()
	return mu.Unlock
}

// withClaimLock serializes claim and release of one task across goroutines and
// OS processes. Storage Update already flocks the object, but TryClaim's
// occupancy check happens before that write; without this lock two processes
// can both observe an empty claimed_by and both report success (GH #3688).
func withClaimLock(ctx context.Context, sp storage.ObjectStorageProvider, taskID, projectRoot string, fn func() error) error {
	if err := claimLockContextErr(ctx); err != nil {
		return err
	}
	root := claimProjectRoot(sp, projectRoot)
	unlock := holdClaimMutex(getClaimMutex(claimLockKey(root, taskID)))
	defer unlock()
	if err := claimLockContextErr(ctx); err != nil {
		return err
	}
	if root == "" {
		return fn()
	}
	return withClaimFileLock(ctx, root, taskID, fn)
}

func withClaimFileLock(ctx context.Context, root, taskID string, fn func() error) error {
	lockPath := claimLockPath(root, taskID)
	if mkErr := fileutil.MkdirAll(filepath.Dir(lockPath), paths.DirPerm755); mkErr != nil {
		return errfmt.Newf("create claim lock directory for %s", taskID).Wrap(mkErr)
	}
	wait, waitErr := claimLockWait(ctx)
	if waitErr != nil {
		return waitErr
	}
	fl, err := openClaimFileLock(lockPath, taskID)
	if err != nil {
		return err
	}
	if lockErr := fl.LockWithTimeout(wait); lockErr != nil {
		closeClaimFileLock(fl)
		return errfmt.Newf("acquire claim lock for %s", taskID).Wrap(lockErr)
	}
	defer dropClaimFileLock(fl, lockPath)
	return fn()
}

func openClaimFileLock(lockPath, taskID string) (*file.FileLock, error) {
	fl, err := file.NewFileLockWithConfig(lockPath, file.FileLockConfig{
		EnableMetrics: true,
		StaleLockTTL:  claimLockTTL,
	})
	if err != nil {
		return nil, errfmt.Newf("initialize claim lock for %s", taskID).Wrap(err)
	}
	return fl, nil
}

func claimLockWait(ctx context.Context) (time.Duration, error) {
	if ctx == nil {
		return claimLockTimeout, nil
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return claimLockTimeout, nil
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, ctx.Err()
	}
	if remaining < claimLockTimeout {
		return remaining, nil
	}
	return claimLockTimeout, nil
}

func dropClaimFileLock(fl *file.FileLock, lockPath string) {
	unlinkClaimLockFile(lockPath)
	closeClaimFileLock(fl)
}

func unlinkClaimLockFile(lockPath string) {
	if err := fileutil.Remove(lockPath); err != nil && !fileutil.IsNotExist(err) {
		logging.LogSwallowedError(err)
	}
}

func closeClaimFileLock(fl *file.FileLock) {
	if fl == nil {
		return
	}
	if err := fl.Unlock(); err != nil {
		logging.LogSwallowedError(err)
	}
	if err := fl.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func explicitClaimRoot(opts []ClaimOptions) string {
	if len(opts) == 0 {
		return ""
	}
	return opts[0].ProjectRoot
}

func explicitReleaseRoot(projectRoot []string) string {
	if len(projectRoot) == 0 {
		return ""
	}
	return projectRoot[0]
}
