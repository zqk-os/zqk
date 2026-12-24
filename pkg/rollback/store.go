package rollback

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

const (
	rollbackWALFileName      = "rollback_points"
	maxRollbackLineSize      = 2 * 1024 * 1024 // 2 MiB per line
	errStoreNeedsProjectRoot = "rollback store requires non-empty project root"
	errCreateStoreDirFmt     = "create rollback store dir: %w"
	errMarshalPointFmt       = "marshal rollback point: %w"
	errPointTooLargeFmt      = "rollback point too large: %d bytes"
	errOpenStoreLockFmt      = "open rollback store lock %q: %w"
	errFlockStoreLockFmt     = "lock rollback store %q: %w"
	errFlockStoreUnlockFmt   = "unlock rollback store %q: %w"
	errCloseStoreLockFmt     = "close rollback store lock %q: %w"
	errCloseStoreFileFmt     = "close rollback store %q: %w"
	errCreateTempStoreFmt    = "create temp rollback store in %q: %w"
	storeDirPerm             = paths.DirPerm755
	storeFilePerm            = paths.FilePerm600
	scannerInitialBufSize    = 65536
	storeLockFileSuffix      = ".lock"
	tmpFilePattern           = ".tmp-*"
	windowsGOOS              = "windows"
)

var storePathLocks sync.Map // map[string]*sync.RWMutex

func storeLockKey(path string) string {
	cleanPath := filepath.Clean(path)
	if abs, err := filepath.Abs(cleanPath); err == nil {
		return abs
	}
	return cleanPath
}

func getStorePathMutex(path string) *sync.RWMutex {
	key := storeLockKey(path)
	if existing, ok := storePathLocks.Load(key); ok {
		return existing.(*sync.RWMutex)
	}
	actual, loaded := storePathLocks.LoadOrStore(key, &sync.RWMutex{})
	_ = loaded
	return actual.(*sync.RWMutex)
}

// Store is an append-only store for rollback points (JSONL file). Thread-safe; Append/Retain use exclusive per-path lock + FileFlock, List/Get use RLock.
type Store struct {
	mu          sync.RWMutex
	pathMu      *sync.RWMutex
	path        string
	projectRoot string
}

func (s *Store) lockMutex() *sync.RWMutex {
	if s.pathMu != nil {
		return s.pathMu
	}
	if s.path != emptyValue {
		return getStorePathMutex(s.path)
	}
	return &s.mu
}

func withStoreFileFlock(storePath string, fn func() error) (retErr error) {
	lockPath := storePath + storeLockFileSuffix
	if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
		return errfmt.Errorf(errCreateStoreDirFmt, err)
	}
	lockFile, err := fileutil.OpenFile(lockPath, fileutil.O_CREATE|fileutil.O_RDWR, storeFilePerm)
	if err != nil {
		return errfmt.Errorf(errOpenStoreLockFmt, lockPath, err)
	}
	defer func() {
		if closeErr := lockFile.Close(); closeErr != nil && retErr == nil {
			retErr = errfmt.Errorf(errCloseStoreLockFmt, lockPath, closeErr)
		}
	}()

	if runtime.GOOS != windowsGOOS {
		if flockErr := syscallutil.FileFlock(lockFile, syscallutil.LockEx); flockErr != nil {
			return errfmt.Errorf(errFlockStoreLockFmt, lockPath, flockErr)
		}
		defer func() {
			if unlockErr := syscallutil.FileFlock(lockFile, syscallutil.LockUn); unlockErr != nil && retErr == nil {
				retErr = errfmt.Errorf(errFlockStoreUnlockFmt, lockPath, unlockErr)
			}
		}()
	}

	return fn()
}

// NewStore creates or opens the rollback store under projectRoot/.zqk/wal/rollback_points.
func NewStore(projectRoot string) (*Store, error) {
	if projectRoot == emptyValue {
		return nil, errors.New(errStoreNeedsProjectRoot)
	}
	dir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.WalDir)
	if err := fileutil.MkdirAll(dir, storeDirPerm); err != nil {
		return nil, errfmt.Errorf(errCreateStoreDirFmt, err)
	}
	path := filepath.Join(dir, rollbackWALFileName)
	return &Store{
		pathMu:      getStorePathMutex(path),
		path:        path,
		projectRoot: projectRoot,
	}, nil
}

// Append appends a rollback point and syncs to disk.
func (s *Store) Append(p *RollbackPoint) error {
	return concurrency.RunInLockWithLogger(s.lockMutex(), LockNameRollbackStoreAppend, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		return withStoreFileFlock(s.path, func() (retErr error) {
			f, err := fileutil.OpenFile(s.path, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, storeFilePerm)
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := f.Close(); closeErr != nil && retErr == nil {
					retErr = errfmt.Errorf(errCloseStoreFileFmt, s.path, closeErr)
				}
			}()
			line, err := json.Marshal(p)
			if err != nil {
				return errfmt.Errorf(errMarshalPointFmt, err)
			}
			if len(line) > maxRollbackLineSize {
				return errfmt.Errorf(errPointTooLargeFmt, len(line))
			}
			if _, err := f.Write(line); err != nil {
				return err
			}
			if _, err := f.Write([]byte{'\n'}); err != nil {
				return err
			}
			return f.Sync()
		})
	})
}

// List reads all points and returns meta for each, most recent last. Caller can filter by time/count.
func (s *Store) List() ([]Meta, error) {
	var metas []Meta
	err := concurrency.RunInRLockWithLogger(s.lockMutex(), LockNameRollbackStoreList, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		return walutil.ScanFileLines(s.path, maxRollbackLineSize, func(line []byte) {
			var p RollbackPoint
			if err := json.Unmarshal(line, &p); err != nil {
				return
			}
			metas = append(metas, Meta{
				ID:          p.ID,
				Timestamp:   p.Timestamp,
				ScopeType:   p.ScopeType,
				ScopeID:     p.ScopeID,
				ObjectCount: len(p.ObjectStates),
			})
		})
	})
	if err != nil {
		return nil, err
	}
	return metas, nil
}

// Get finds a rollback point by ID by scanning the file.
func (s *Store) Get(id string) (*RollbackPoint, error) {
	var out *RollbackPoint
	err := concurrency.RunInRLockWithLogger(s.lockMutex(), LockNameRollbackStoreGet, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		return walutil.ScanFileLines(s.path, maxRollbackLineSize, func(line []byte) {
			if out != nil {
				return
			}
			var p RollbackPoint
			if err := json.Unmarshal(line, &p); err != nil {
				return
			}
			if p.ID == id {
				out = &p
			}
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func readAllRollbackPoints(path string) ([]RollbackPoint, bool, error) {
	var all []RollbackPoint
	missing, err := scanRollbackWAL(path, func(_ int, line []byte) bool {
		var p RollbackPoint
		if unmarshalErr := json.Unmarshal(line, &p); unmarshalErr != nil {
			return true
		}
		all = append(all, p)
		return true
	})
	if err != nil || missing {
		return nil, missing, err
	}
	return all, false, nil
}

func writeRetainedPointsAtomic(storePath string, keep []RollbackPoint) (retErr error) {
	dir := filepath.Dir(storePath)
	wt, err := fileutil.CreateTemp(dir, rollbackWALFileName+tmpFilePattern)
	if err != nil {
		return errfmt.Errorf(errCreateTempStoreFmt, dir, err)
	}
	tmpPath := wt.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			if closeErr := wt.Close(); closeErr != nil && retErr == nil {
				retErr = closeErr
			}
		}
		if !committed {
			if remErr := fileutil.Remove(tmpPath); remErr != nil && !fileutil.IsNotExist(remErr) && retErr == nil {
				retErr = remErr
			}
		}
	}()

	for _, p := range keep {
		line, err := json.Marshal(p)
		if err != nil {
			return errfmt.Errorf(errMarshalPointFmt, err)
		}
		line = append(line, '\n')
		if _, err := wt.Write(line); err != nil {
			return err
		}
	}
	if err := wt.Chmod(storeFilePerm); err != nil {
		return err
	}
	if err := wt.Sync(); err != nil {
		return err
	}
	closed = true
	if err := wt.Close(); err != nil {
		return err
	}
	if err := fileutil.Rename(tmpPath, storePath); err != nil {
		return err
	}
	committed = true
	return fileutil.SyncDir(dir)
}

// Retain rewrites the store to keep only the last keepCount points that are also within keepDuration of now.
func (s *Store) Retain(keepCount int, keepDuration time.Duration) error {
	return concurrency.RunInLockWithLogger(s.lockMutex(), LockNameRollbackStoreRetain, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		return withStoreFileFlock(s.path, func() error {
			all, missing, err := readAllRollbackPoints(s.path)
			if err != nil || missing {
				return err
			}
			now := time.Now().UTC()
			cutoff := now.Add(-keepDuration)
			var filtered []RollbackPoint
			for _, p := range all {
				if !p.Timestamp.Before(cutoff) {
					filtered = append(filtered, p)
				}
			}
			if keepCount < 0 {
				keepCount = 0
			}
			start := 0
			if len(filtered) > keepCount {
				start = len(filtered) - keepCount
			}
			keep := filtered[start:]
			if len(keep) >= len(all) {
				return nil
			}
			return writeRetainedPointsAtomic(s.path, keep)
		})
	})
}
