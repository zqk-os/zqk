package observer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	filelock "github.com/zqk-os/zqk/pkg/storage/file"
)

const observerStreamLockTimeout = 30 * time.Second

// observerStreamLockPath places the lock file in the process temporary
// directory, keyed by the absolute stream path. Lock files then stay out of
// project state directories, including protected repository state during tests.
func observerStreamLockPath(streamPath string) (string, error) {
	abs, err := filepath.Abs(streamPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return filepath.Join(os.TempDir(), "zqk-observer-stream-locks", hex.EncodeToString(sum[:])+".lock"), nil
}

// lockObserverStreamFiles acquires exclusive cross-process locks for the given
// stream files in path order and returns a function that releases them.
func lockObserverStreamFiles(eventPaths ...string) (func(), error) {
	pathsToLock := make([]string, 0, len(eventPaths))
	seen := map[string]struct{}{}
	for _, p := range eventPaths {
		if p == "" {
			continue
		}
		lockPath, err := observerStreamLockPath(p)
		if err != nil {
			return nil, fmt.Errorf("observer stream: resolve lock for %s: %w", p, err)
		}
		if _, ok := seen[lockPath]; ok {
			continue
		}
		seen[lockPath] = struct{}{}
		pathsToLock = append(pathsToLock, lockPath)
	}
	sort.Strings(pathsToLock)

	locks := make([]filelock.LockHandle, 0, len(pathsToLock))
	release := func() {
		for i := len(locks) - 1; i >= 0; i-- {
			if err := locks[i].Release(); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	}
	strategy := filelock.NewAutoCleanupStrategy()
	for _, lockPath := range pathsToLock {
		handle, err := strategy.AcquireLock(lockPath, observerStreamLockTimeout)
		if err != nil {
			release()
			return nil, fmt.Errorf("observer stream: acquire lock %s: %w", lockPath, err)
		}
		locks = append(locks, handle)
	}
	return release, nil
}

func observerProjectStreamPath(projectRoot string) string {
	return paths.ObserverStreamEventsPath(projectRoot)
}
