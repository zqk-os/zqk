package file

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

// DefaultStaleLockTTL is the default duration after which an unattended lock is considered stale.
const DefaultStaleLockTTL = 5 * time.Minute

// deadPIDReclaimGrace prevents reclaimIfStale from unlinking a freshly acquired lock
// when a previous holder exited moments earlier and a live process now holds flock
// before its own writeOwnershipMetadata call flushes to disk.
const deadPIDReclaimGrace = 2 * time.Second

// LockMetadata captures provenance information stored inside a file lock.
type LockMetadata struct {
	PID       int       `json:"pid"`
	CreatedAt time.Time `json:"created_at"`
	JobID     string    `json:"job_id,omitempty"`
}

// ReadLockMetadata parses LockMetadata from a lock file, supporting both JSON and plaintext PID formats.
func ReadLockMetadata(path string) (*LockMetadata, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return &LockMetadata{}, nil
	}

	var meta LockMetadata
	if jsonErr := json.Unmarshal(data, &meta); jsonErr == nil && meta.PID != 0 {
		return &meta, nil
	}

	// Plain integer fallback
	if pid, parseErr := strconv.Atoi(trimmed); parseErr == nil && pid > 0 {
		return &LockMetadata{
			PID: pid,
		}, nil
	}

	return &LockMetadata{}, nil
}

// WriteLockMetadata writes metadata into the lock file in place (preserving the flock inode)
// with owner-only permissions.
func WriteLockMetadata(path string, meta *LockMetadata) error {
	if meta == nil {
		return nil
	}
	data, err := marshalLockMetadata(meta)
	if err != nil {
		return err
	}
	return fileutil.WriteFile(path, data, paths.FilePerm600)
}

func marshalLockMetadata(meta *LockMetadata) ([]byte, error) {
	data, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// FileLockConfig allows configuring file lock behavior
type FileLockConfig struct {
	// EarlyBailoutThreshold is the maximum wait time before suggesting early bailout
	// If set to 0, early bailout is disabled
	EarlyBailoutThreshold time.Duration

	// EnableMetrics enables metrics collection (default: true)
	EnableMetrics bool

	// StaleLockTTL is the duration after which an unattended lock is considered stale.
	// Default is DefaultStaleLockTTL (5m).
	StaleLockTTL time.Duration
}

// FileLock provides cross-process file locking using flock
// This ensures atomic operations on shared file-based resources
type FileLock struct {
	file     *fileutil.File
	filePath string
	mu       sync.Mutex // Protects file operations within this process
	locked   bool
	config   FileLockConfig
}

// NewFileLock creates a new file lock for the given file path
// The file will be created if it doesn't exist
func NewFileLock(filePath string) (*FileLock, error) {
	return NewFileLockWithConfig(filePath, FileLockConfig{
		EnableMetrics: true,
	})
}

// NewFileLockWithConfig creates a new file lock with custom configuration
func NewFileLockWithConfig(filePath string, config FileLockConfig) (*FileLock, error) {
	// Create directory if it doesn't exist
	dir := filepath.Dir(filePath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return nil, errfmt.Newf(ConstMiscFailedToCreateLockDirectory).Wrap(err)
	}

	// Open or create the lock file
	file, err := fileutil.OpenFile(filePath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
	if err != nil {
		return nil, errfmt.Newf(ConstMiscFailedToOpenLockFile).Wrap(err)
	}

	// Set defaults
	if config.EarlyBailoutThreshold == 0 {
		config.EarlyBailoutThreshold = 0 // Disabled by default
	}
	if config.StaleLockTTL == 0 {
		config.StaleLockTTL = DefaultStaleLockTTL
	}

	return &FileLock{
		file:     file,
		filePath: filePath,
		locked:   false,
		config:   config,
	}, nil
}

func (fl *FileLock) initLockMetrics() (time.Time, *FileLockMetrics) {
	start := time.Now()
	metrics := GetFileLockMetrics()
	if fl.config.EnableMetrics {
		metrics.RecordContentionAttempt()
	}
	return start, metrics
}

// Lock acquires an exclusive lock on the file (blocking)
// Returns an error if the lock cannot be acquired
func (fl *FileLock) Lock() error {
	start, metrics := fl.initLockMetrics()

	return concurrency.RunInLockWithLogger(
		&fl.mu,
		locknames.LockNameFileLockLock,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if fl.locked {
				if fl.config.EnableMetrics {
					metrics.RecordFailure()
				}
				return errfmt.Errorf(ConstMiscFileLockAlreadyHeld)
			}

			for {
				if fl.file == nil {
					if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
						if fl.config.EnableMetrics {
							metrics.RecordFailure()
						}
						return errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
					}
				}

				// Try non-blocking acquisition first to allow stale lock reclamation
				err := syscallutil.FileFlock(fl.file, syscallutil.LockEx|syscallutil.LockNB)
				if err == nil {
					if fl.verifyInodeLocked() {
						fl.recordLockAcquired(start, metrics)
						return nil
					}
					if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
						if fl.config.EnableMetrics {
							metrics.RecordFailure()
						}
						return errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
					}
					continue
				}
				if errors.Is(err, syscallutil.EWouldBlock) {
					if fl.config.StaleLockTTL > 0 && fl.reclaimIfStale() {
						fl.recordLockAcquired(start, metrics)
						return nil
					}
					if !fl.verifyInodeLocked() {
						if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
							if fl.config.EnableMetrics {
								metrics.RecordFailure()
							}
							return errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
						}
						continue
					}
				}

				// Use flock for advisory locking (works across processes)
				err = syscallutil.FileFlock(fl.file, syscallutil.LockEx)
				if err != nil {
					if fl.config.EnableMetrics {
						metrics.RecordFailure()
					}
					return errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(err)
				}

				if fl.verifyInodeLocked() {
					fl.recordLockAcquired(start, metrics)
					return nil
				}
				if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
					if fl.config.EnableMetrics {
						metrics.RecordFailure()
					}
					return errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
				}
			}
		},
	)
}

// verifyInodeLocked verifies that fl.file still refers to the live inode at fl.filePath.
// Prevents the POSIX unlink-on-unlock split-inode race where a waiter acquires flock on an
// unlinked inode while another process creates and locks a new inode at the same path.
func (fl *FileLock) verifyInodeLocked() bool {
	if fl.filePath == "" {
		return true
	}
	if fl.file == nil {
		return false
	}
	return fileutil.SameInode(fl.filePath, fl.file)
}

func (fl *FileLock) reopenLockFileLocked() error {
	if fl.file != nil {
		logging.LogSwallowedError(syscallutil.FileFlock(fl.file, syscallutil.LockUn))
		logging.LogSwallowedError(fl.file.Close())
		fl.file = nil
	}
	newFile, err := fileutil.OpenFile(fl.filePath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
	if err != nil {
		return err
	}
	fl.file = newFile
	return nil
}

func (fl *FileLock) writeOwnershipMetadata() {
	if fl.file == nil {
		return
	}
	meta := LockMetadata{
		PID:       os.Getpid(),
		CreatedAt: time.Now().UTC(),
	}
	data, err := json.Marshal(&meta)
	if err != nil {
		return
	}
	data = append(data, '\n')
	if err := fl.file.Truncate(0); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	if _, err := fl.file.Seek(0, 0); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	if _, err := fl.file.Write(data); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	logging.LogSwallowedError(fl.file.Sync())
}

func (fl *FileLock) clearOwnershipMetadata() {
	if fl.file == nil {
		return
	}
	if err := fl.file.Truncate(0); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	logging.LogSwallowedError(fl.file.Sync())
}

func (fl *FileLock) recordLockAcquired(start time.Time, metrics *FileLockMetrics) {
	if fl.config.EnableMetrics {
		metrics.RecordAcquisition(time.Since(start))
		metrics.IncrementHolders()
	}
	fl.locked = true
	fl.writeOwnershipMetadata()
}

func (fl *FileLock) isLockStaleLocked() bool {
	info, err := fileutil.Stat(fl.filePath)
	if err != nil {
		return false
	}

	meta, readErr := ReadLockMetadata(fl.filePath)
	isDeadProcess := false
	if readErr == nil && meta != nil && meta.PID > 0 {
		if !syscallutil.IsProcessAlive(meta.PID) {
			isDeadProcess = true
		}
	}

	now := time.Now()
	lockTime := info.ModTime()
	if meta != nil && !meta.CreatedAt.IsZero() {
		lockTime = meta.CreatedAt
	}
	grace := deadPIDReclaimGrace
	if fl.config.StaleLockTTL > 0 && fl.config.StaleLockTTL < grace {
		grace = fl.config.StaleLockTTL
	}
	if isDeadProcess && now.Sub(lockTime) < grace {
		isDeadProcess = false
	}
	isExpired := fl.config.StaleLockTTL > 0 && now.Sub(lockTime) > fl.config.StaleLockTTL

	return isDeadProcess || isExpired
}

// reclaimIfStale checks if the lock file at fl.filePath is stale (dead owning PID or age > StaleLockTTL)
// and if so, coordinates via a short-lived flock sidecar to atomically break and reclaim the lock
// without split-inode races across concurrent reclaimers.
func (fl *FileLock) reclaimIfStale() bool {
	if fl.filePath == "" || fl.config.StaleLockTTL <= 0 {
		return false
	}
	if !fl.isLockStaleLocked() {
		return false
	}

	coordPath := fl.filePath + ".reclaim"
	coord, ok := syscallutil.AcquireCoordinatorLock(coordPath, paths.FilePerm600)
	if !ok {
		return false
	}
	defer syscallutil.ReleaseCoordinatorLock(coordPath, coord)

	// Re-verify inode identity and staleness under the coordinator lock so we never
	// unlink a fresh lock file just created by another reclaimer or holder.
	if fl.file != nil && !fl.verifyInodeLocked() {
		logging.LogSwallowedError(fl.reopenLockFileLocked())
		return false
	}
	if !fl.isLockStaleLocked() {
		return false
	}

	// If the stale lock became available in-place, acquire it without unlinking.
	if fl.file != nil {
		if err := syscallutil.FileFlock(fl.file, syscallutil.LockEx|syscallutil.LockNB); err == nil {
			if fl.verifyInodeLocked() {
				fl.writeOwnershipMetadata()
				return true
			}
			logging.LogSwallowedError(syscallutil.FileFlock(fl.file, syscallutil.LockUn))
			logging.LogSwallowedError(fl.reopenLockFileLocked())
			return false
		}
	}

	// Break and reclaim the stale lock by unlinking under the coordinator lock.
	if fl.file != nil {
		logging.LogSwallowedError(fl.file.Close())
		fl.file = nil
	}
	if remErr := fileutil.Remove(fl.filePath); remErr != nil && !fileutil.IsNotExist(remErr) {
		logging.LogSwallowedError(fl.reopenLockFileLocked())
		return false
	}

	newFile, err := fileutil.OpenFile(fl.filePath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
	if err != nil {
		return false
	}
	fl.file = newFile

	lockErr := syscallutil.FileFlock(fl.file, syscallutil.LockEx|syscallutil.LockNB)
	if lockErr != nil {
		return false
	}
	if !fl.verifyInodeLocked() {
		logging.LogSwallowedError(syscallutil.FileFlock(fl.file, syscallutil.LockUn))
		return false
	}
	// Persist fresh ownership metadata before releasing the coordinator lock so subsequent
	// contenders inspecting the new inode never mistake it for the prior stale lock.
	fl.writeOwnershipMetadata()
	return true
}

// TryLock attempts to acquire an exclusive lock (non-blocking)
// Returns true if the lock was acquired, false if it's already held
func (fl *FileLock) TryLock() (bool, error) {
	start, metrics := fl.initLockMetrics()

	var acquired bool
	var lockErr error
	err := concurrency.RunInLockWithLogger(
		&fl.mu, locknames.LockNameFileLockTryLock, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if fl.locked {
				if fl.config.EnableMetrics {
					metrics.RecordFailure()
				}
				lockErr = errfmt.Errorf(ConstMiscFileLockAlreadyHeld)
				return nil
			}

			const maxInodeRetries = 5
			for range maxInodeRetries {
				if fl.file == nil {
					if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
						if fl.config.EnableMetrics {
							metrics.RecordFailure()
						}
						lockErr = errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
						return nil
					}
				}
				// Use LOCK_NB (non-blocking) flag
				err := syscallutil.FileFlock(fl.file, syscallutil.LockEx|syscallutil.LockNB)
				if err != nil {
					if errors.Is(err, syscallutil.EWouldBlock) {
						if fl.config.StaleLockTTL > 0 && fl.reclaimIfStale() {
							fl.recordLockAcquired(start, metrics)
							acquired = true
							return nil
						}
						if !fl.verifyInodeLocked() {
							if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
								if fl.config.EnableMetrics {
									metrics.RecordFailure()
								}
								lockErr = errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
								return nil
							}
							continue
						}
						if fl.config.EnableMetrics {
							metrics.RecordContention()
						}
						return nil // Lock is held by another process
					}
					if fl.config.EnableMetrics {
						metrics.RecordFailure()
					}
					lockErr = errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(err)
					return nil
				}

				if fl.verifyInodeLocked() {
					fl.recordLockAcquired(start, metrics)
					acquired = true
					return nil
				}
				// Lock file was unlinked/replaced while we were waiting; reopen and retry.
				if reopenErr := fl.reopenLockFileLocked(); reopenErr != nil {
					if fl.config.EnableMetrics {
						metrics.RecordFailure()
					}
					lockErr = errfmt.Newf(ConstMiscFailedToAcquireFileLock).Wrap(reopenErr)
					return nil
				}
			}

			if fl.config.EnableMetrics {
				metrics.RecordContention()
			}
			return nil
		},
	)
	if err != nil {
		return false, err
	}
	if lockErr != nil {
		return false, lockErr
	}
	return acquired, nil
}

const (
	initialLockRetryBackoff = 5 * time.Millisecond
	maxLockRetryBackoff     = 100 * time.Millisecond
)

// jitteredLockBackoff applies equal jitter in [backoff/2, backoff]
// capped at remaining so concurrent processes break lock-step convoys without overshooting deadline.
func jitteredLockBackoff(backoff, remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	sleep := backoff
	if half := backoff / 2; half > 0 {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			logging.LogSwallowedError(err)
			sleep = half
		} else {
			jitter := binary.LittleEndian.Uint64(buf[:]) % uint64(half+1)
			if jitter <= math.MaxInt64 {
				sleep = half + time.Duration(jitter)
			} else {
				sleep = half
			}
		}
	}
	if sleep > remaining {
		return remaining
	}
	return sleep
}

// LockWithTimeout attempts to acquire a lock with a timeout
// Returns an error if the lock cannot be acquired within the timeout
// If EarlyBailoutThreshold is configured and exceeded, returns an error suggesting early bailout
func (fl *FileLock) LockWithTimeout(timeout time.Duration) error {
	start, metrics := fl.initLockMetrics()

	deadline := time.Now().Add(timeout)
	backoff := initialLockRetryBackoff

	for {
		acquired, err := fl.TryLock()
		if err != nil && err.Error() != ConstMiscFileLockAlreadyHeld {
			if fl.config.EnableMetrics {
				metrics.RecordFailure()
			}
			return err
		}
		if acquired {
			// Record wait time (time spent before successful acquisition)
			waitTime := time.Since(start)
			if fl.config.EnableMetrics {
				metrics.RecordWaitTime(waitTime)
			}
			return nil
		}

		// Check for early bailout threshold
		elapsed := time.Since(start)
		if fl.config.EarlyBailoutThreshold > 0 && elapsed > fl.config.EarlyBailoutThreshold {
			if fl.config.EnableMetrics {
				metrics.RecordTimeout(elapsed)
			}
			return errfmt.Errorf(ConstMiscEarlyBailoutLockContentionDetectedAfterV, elapsed, fl.config.EarlyBailoutThreshold)
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			waitTime := time.Since(start)
			if fl.config.EnableMetrics {
				metrics.RecordTimeout(waitTime)
			}
			return errfmt.Errorf(ConstMiscTimeoutWaitingForFileLockAfterV, timeout)
		}

		time.Sleep(jitteredLockBackoff(backoff, remaining))
		backoff *= 2
		if backoff > maxLockRetryBackoff {
			backoff = maxLockRetryBackoff
		}
	}
}

// Unlock releases the file lock
func (fl *FileLock) Unlock() error {
	metrics := GetFileLockMetrics()

	var unlockErr error
	err := concurrency.RunInLockWithLogger(
		&fl.mu,
		locknames.LockNameFileLockUnlock,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if !fl.locked {
				return errfmt.Errorf(ConstMiscFileLockNotHeld)
			}

			fl.clearOwnershipMetadata()
			unlockErr = syscallutil.FileFlock(fl.file, syscallutil.LockUn)
			if unlockErr != nil {
				return errfmt.Newf(ConstMiscFailedToReleaseFileLock).Wrap(unlockErr)
			}

			if fl.config.EnableMetrics {
				metrics.DecrementHolders()
			}
			fl.locked = false
			return nil
		},
	)
	if err != nil {
		return err
	}
	return unlockErr
}

// Close closes the lock file
// This also releases the lock if it's still held
func (fl *FileLock) Close() error {
	metrics := GetFileLockMetrics()
	var fileToClose *fileutil.File

	err := concurrency.RunInLockWithLogger(
		&fl.mu,
		locknames.LockNameFileLockClose,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if fl.locked {
				fl.clearOwnershipMetadata()
				logging.LogSwallowedError(syscallutil.FileFlock(fl.file, syscallutil.LockUn))
				if fl.config.EnableMetrics {
					metrics.DecrementHolders()
				}
				fl.locked = false
			}
			fileToClose = fl.file
			fl.file = nil
			return nil
		},
	)
	if err != nil {
		return err
	}

	if fileToClose == nil {
		return os.ErrClosed
	}
	return fileToClose.Close()
}

// IsLocked returns whether the lock is currently held
func (fl *FileLock) IsLocked() bool {
	var locked bool
	logging.LogSwallowedError(concurrency.RunInLockOrLog(
		&fl.mu,
		locknames.LockNameFileLockIsLocked,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			locked = fl.locked
			return nil
		},
	))
	return locked
}

// WithLock executes a function while holding the file lock
// This is a convenience method that ensures proper lock/unlock
func (fl *FileLock) WithLock(fn func() error) error {
	if err := fl.Lock(); err != nil {
		return err
	}
	defer func() {
		logging.LogSwallowedError(fl.Unlock())
	}()
	return fn()
}

// WithLockTimeout executes a function while holding the file lock (with timeout)
func (fl *FileLock) WithLockTimeout(timeout time.Duration, fn func() error) error {
	if err := fl.LockWithTimeout(timeout); err != nil {
		return err
	}
	defer func() {
		var _err_82484516 = fl.Unlock()
		if _err_82484516 != //nolint:errcheck // Lock cleanup errors are non-critical
			nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, _err_82484516).Log()
		}
	}()
	return fn()
}
