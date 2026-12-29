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

// withClaimLock serializes claim and release of one task across goroutines and
// OS processes. Storage Update already flocks the object, but TryClaim's
// occupancy check happens before that write; without this lock two processes
// can both observe an empty claimed_by and both report success (GH #3688).
func withClaimLock(ctx context.Context, sp storage.ObjectStorageProvider, taskID, projectRoot string, fn func() error) error {
	root := claimProjectRoot(sp, projectRoot)
	mu := getClaimMutex(claimLockKey(root, taskID))
	mu.Lock()
	defer mu.Unlock()

	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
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
	fl, err := file.NewFileLockWithConfig(lockPath, file.FileLockConfig{
		EnableMetrics: true,
		StaleLockTTL:  claimLockTTL,
	})
	if err != nil {
		return errfmt.Newf("initialize claim lock for %s", taskID).Wrap(err)
	}

	timeout := claimLockTimeout
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				if closeErr := fl.Close(); closeErr != nil {
					logging.LogSwallowedError(closeErr)
				}
				return ctx.Err()
			}
			if remaining < timeout {
				timeout = remaining
			}
		}
	}

	if lockErr := fl.LockWithTimeout(timeout); lockErr != nil {
		if closeErr := fl.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return errfmt.Newf("acquire claim lock for %s", taskID).Wrap(lockErr)
	}
	defer releaseClaimFileLock(fl, lockPath)
	return fn()
}

func releaseClaimFileLock(fl *file.FileLock, lockPath string) {
	if rmErr := fileutil.Remove(lockPath); rmErr != nil && !fileutil.IsNotExist(rmErr) {
		logging.LogSwallowedError(rmErr)
	}
	if unlockErr := fl.Unlock(); unlockErr != nil {
		logging.LogSwallowedError(unlockErr)
	}
	if closeErr := fl.Close(); closeErr != nil {
		logging.LogSwallowedError(closeErr)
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
