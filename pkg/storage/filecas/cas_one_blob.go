package filecas

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	casSweepLockTTL     = 15 * time.Second
	casSweepLockTimeout = 30 * time.Second
)

var (
	kindSweepLocksMu sync.Mutex
	kindSweepLocks   = make(map[string]*sync.Mutex)
)

func getKindSweepMutex(dir string) *sync.Mutex {
	kindSweepLocksMu.Lock()
	defer kindSweepLocksMu.Unlock()
	m, ok := kindSweepLocks[dir]
	if !ok {
		m = &sync.Mutex{}
		kindSweepLocks[dir] = m
	}
	return m
}

// WithSweepLock acquires an in-process mutex and a directory-level cross-process flock
// (with inode verification and fail-closed timeout) to serialize CAS read-modify-write
// and identity commits across processes.
//
// Inode verification inside file.FileLock ensures that unlinking the lock file before
// unlocking cannot split inodes across concurrent waiters (fixes #1534).
func (cas *ContentAddressableStorage) WithSweepLock(fn func() error) error {
	mu := getKindSweepMutex(cas.kindDir)
	mu.Lock()
	defer mu.Unlock()

	lockPath := filepath.Join(cas.kindDir, ".cas_sweep.lock")
	fl, err := file.NewFileLockWithConfig(lockPath, file.FileLockConfig{
		EnableMetrics: true,
		StaleLockTTL:  casSweepLockTTL,
	})
	if err != nil {
		return errfmt.Newf("failed to initialize CAS sweep lock %s", lockPath).Wrap(err)
	}

	if lockErr := fl.LockWithTimeout(casSweepLockTimeout); lockErr != nil {
		if closeErr := fl.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return errfmt.Newf("failed to acquire CAS sweep lock %s (retryable)", lockPath).Wrap(lockErr)
	}

	defer func() {
		// Unlink while STILL holding LOCK_EX so no subsequent holder's lock inode can be unlinked.
		// Concurrent waiters that opened this inode will detect the unlink via FileLock's inode
		// check, reopen lockPath, and serialize cleanly on the new inode.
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

	return fn()
}

// ensureExactlyOneLiveCASBlob deletes every live hash YAML for objectID except
// keeperHash.yaml, then fails closed if keeperHash.yaml is missing or a second blob
// is still on disk.
// Call after a successful CAS write under WithSweepLock, before Update returns.
func ensureExactlyOneLiveCASBlob(objectID, keeperHash, kindDir string) error {
	if objectID == emptyValue || keeperHash == emptyValue || kindDir == emptyValue {
		return nil
	}
	keeperBase := keeperHash + ".yaml"
	blobs := listLiveCASBlobsForObjectID(objectID, kindDir)
	var keeperPath string
	var extras []string
	for _, p := range blobs {
		if filepath.Base(p) == keeperBase {
			keeperPath = p
		} else {
			extras = append(extras, p)
		}
	}
	// Fail-closed guard (#1534): NEVER delete sibling blobs unless keeperHash.yaml is
	// verified present on disk. Otherwise two racing writers could delete each other's
	// blobs and leave 0 live files.
	// Fall back to direct filename lookup in kindDir/buckets when a deduplicated or raw
	// payload's embedded YAML id differs from objectID.
	if keeperPath == emptyValue {
		keeperPath = findCASBlobByFilename(keeperBase, kindDir)
	}
	if keeperPath == emptyValue {
		return errfmt.Errorf("CAS identity commit refused: keeper blob %s for %s missing on disk (%d sibling(s) preserved)", keeperBase, objectID, len(extras))
	}
	if _, statErr := fileutil.Stat(keeperPath); statErr != nil {
		return errfmt.Newf("CAS identity commit refused: keeper blob %s for %s not readable on disk", keeperBase, objectID).Wrap(statErr)
	}
	if len(extras) == 0 {
		return nil
	}

	for _, p := range extras {
		if err := RemoveOrphanCASHashFileSync(p); err != nil {
			return err
		}
		InvalidateCasHashFilePeekCache(filepath.Base(p))
	}

	// Double-check after cleanup: keeper MUST still exist and zero extras may remain.
	var remainingExtras []string
	keeperPresent := false
	for _, p := range listLiveCASBlobsForObjectID(objectID, kindDir) {
		if filepath.Base(p) == keeperBase {
			keeperPresent = true
		} else {
			remainingExtras = append(remainingExtras, p)
		}
	}
	if !keeperPresent {
		keeperPresent = findCASBlobByFilename(keeperBase, kindDir) != emptyValue
	}
	if !keeperPresent {
		return errfmt.Errorf("CAS update left 0 live blobs for %s (keeper %s vanished after cleanup)", objectID, keeperHash)
	}
	if len(remainingExtras) > 0 {
		return errfmt.Errorf("CAS update left %d extra blob(s) for %s (keeper %s): %s", len(remainingExtras), objectID, keeperHash, strings.Join(remainingExtras, ", "))
	}
	return nil
}

func findCASBlobByFilename(keeperBase, kindDir string) string {
	if keeperBase == emptyValue || kindDir == emptyValue {
		return emptyValue
	}
	direct := filepath.Join(kindDir, keeperBase)
	if info, err := fileutil.Stat(direct); err == nil && !info.IsDir() {
		return direct
	}
	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return emptyValue
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := filepath.Join(kindDir, e.Name(), keeperBase)
		if info, statErr := fileutil.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate
		}
	}
	return emptyValue
}

func listLiveCASBlobsForObjectID(objectID, kindDir string) []string {
	if objectID == emptyValue || kindDir == emptyValue {
		return nil
	}
	var out []string
	scanDir := func(dir string) {
		entries, err := fileutil.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !CasHashFilenameRe.MatchString(name) {
				continue
			}
			p := filepath.Join(dir, name)
			if CasHashFilePeekObjectID(p) == objectID {
				out = append(out, p)
			}
		}
	}

	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			scanDir(filepath.Join(kindDir, e.Name()))
		} else if CasHashFilenameRe.MatchString(e.Name()) {
			p := filepath.Join(kindDir, e.Name())
			if CasHashFilePeekObjectID(p) == objectID {
				out = append(out, p)
			}
		}
	}
	return out
}
