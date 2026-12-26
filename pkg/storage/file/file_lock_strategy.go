package file

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// FileLockStrategy defines how file locks should be acquired, managed, and cleaned up
// Different strategies can be used for different scenarios (index files, cache files, etc.)
type FileLockStrategy interface {
	// AcquireLock acquires a file lock using the strategy's approach
	// Returns a LockHandle that must be released via ReleaseLock()
	AcquireLock(lockPath string, timeout time.Duration) (LockHandle, error)

	// CleanupStaleLocks removes stale lock files before acquiring new locks
	// This prevents accumulation of lock files from crashed processes
	CleanupStaleLocks(lockPath string) error

	// Name returns a human-readable name for this strategy
	Name() string
}

// LockHandle represents an acquired file lock that must be released
type LockHandle interface {
	// Release releases the lock and performs any necessary cleanup
	Release() error

	// IsLocked returns whether the lock is currently held
	IsLocked() bool
}

// fileLockHandle implements LockHandle for FileLock instances
type fileLockHandle struct {
	fileLock     *FileLock
	lockPath     string
	resourceType string // Type of resource being locked (index, cache, object_file, etc.)
	strategyName string // Name of the strategy used
	acquiredAt   time.Time
	cleanup      func() error // Strategy-specific cleanup function
}

func (h *fileLockHandle) Release() error {
	if h.fileLock == nil {
		return nil
	}

	// Calculate lock duration for metrics
	lockDuration := time.Since(h.acquiredAt)

	// Perform strategy-specific cleanup (e.g., remove lock file) BEFORE releasing
	// the flock so we never unlink a subsequent holder's newly created lock inode.
	if h.cleanup != nil {
		if err := h.cleanup(); err != nil {
			// Log but don't fail - cleanup errors are non-critical
			logging.LogSwallowedError(err)
		}
	}

	// Close releases the flock() lock
	if err := h.fileLock.Close(); err != nil {
		return errfmt.Newf(ConstMiscFailedToCloseFileLock).Wrap(err)
	}

	// Record metrics
	metrics := GetFileLockStrategyMetrics()
	metrics.RecordAcquisition(h.strategyName, h.resourceType, lockDuration)

	return nil
}

func (h *fileLockHandle) IsLocked() bool {
	if h.fileLock == nil {
		return false
	}
	return h.fileLock.IsLocked()
}

// AutoCleanupStrategy automatically removes lock files after release
// This prevents lock file accumulation and git confusion
type AutoCleanupStrategy struct {
	StaleLockThreshold time.Duration // Lock files older than this are considered stale
}

// NewAutoCleanupStrategy creates a new auto-cleanup file lock strategy
func NewAutoCleanupStrategy() *AutoCleanupStrategy {
	return &AutoCleanupStrategy{
		StaleLockThreshold: 1 * time.Minute, // Default: 1 minute
	}
}

// NewAutoCleanupStrategyWithThreshold creates a strategy with custom stale threshold
func NewAutoCleanupStrategyWithThreshold(threshold time.Duration) *AutoCleanupStrategy {
	return &AutoCleanupStrategy{
		StaleLockThreshold: threshold,
	}
}

func (s *AutoCleanupStrategy) Name() string {
	return "auto-cleanup"
}

func cleanupStaleLockFile(lockPath string, staleThreshold time.Duration) error {
	stat, err := fileutil.Stat(lockPath)
	if fileutil.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToStatLockFile).Wrap(err)
	}

	if time.Since(stat.ModTime()) > staleThreshold {
		if err := fileutil.Remove(lockPath); err != nil && !fileutil.IsNotExist(err) {
			return errfmt.Newf(ConstMiscFailedToRemoveStaleLockFile).Wrap(err)
		}
	}
	return nil
}

func determineLockResourceType(lockPath string) string {
	base := filepath.Base(lockPath)
	dir := filepath.Dir(lockPath)

	if strings.Contains(base, ".index.lock") {
		return "index"
	}
	if strings.Contains(dir, "cache") || strings.Contains(base, "cache") {
		return "cache"
	}
	if strings.Contains(dir, paths.ProjectDataDir) || strings.Contains(dir, "_internal") {
		return "system_object"
	}
	if strings.Contains(dir, "process") {
		return "public_object"
	}
	return "file"
}

func acquireLockWithStrategy(strategy FileLockStrategy, lockPath string, timeout time.Duration, cleanupFn func() error) (LockHandle, error) {
	cleanupStart := time.Now()
	if err := strategy.CleanupStaleLocks(lockPath); err == nil {
		if cleanupTime := time.Since(cleanupStart); cleanupTime > 0 {
			GetFileLockStrategyMetrics().RecordStaleCleanup(cleanupTime)
		}
	}

	resourceType := determineLockResourceType(lockPath)

	fileLock, err := NewFileLock(lockPath)
	if err != nil {
		GetFileLockStrategyMetrics().RecordFailure(strategy.Name(), resourceType)
		return nil, errfmt.Newf(ConstMiscFailedToCreateFileLock).Wrap(err)
	}

	if err := fileLock.LockWithTimeout(timeout); err != nil {
		logging.LogSwallowedError(fileLock.Close())
		metrics := GetFileLockStrategyMetrics()
		if strings.Contains(err.Error(), "timeout") {
			metrics.RecordTimeout(strategy.Name(), resourceType)
		} else {
			metrics.RecordFailure(strategy.Name(), resourceType)
		}
		return nil, errfmt.Newf(ConstMiscFailedToAcquireLock).Wrap(err)
	}

	return &fileLockHandle{
		fileLock:     fileLock,
		lockPath:     lockPath,
		resourceType: resourceType,
		strategyName: strategy.Name(),
		acquiredAt:   time.Now(),
		cleanup:      cleanupFn,
	}, nil
}

func (s *AutoCleanupStrategy) CleanupStaleLocks(lockPath string) error {
	return cleanupStaleLockFile(lockPath, s.StaleLockThreshold)
}

func (s *AutoCleanupStrategy) AcquireLock(lockPath string, timeout time.Duration) (LockHandle, error) {
	return acquireLockWithStrategy(s, lockPath, timeout, func() error {
		// Remove lock file after releasing lock to prevent accumulation
		if err := fileutil.Remove(lockPath); err != nil && !fileutil.IsNotExist(err) {
			// Non-critical cleanup - return nil to allow operation to succeed
			return nil
		}
		return nil
	})
}

func (s *AutoCleanupStrategy) determineResourceType(lockPath string) string {
	return determineLockResourceType(lockPath)
}

// PersistentLockStrategy keeps lock files after release (for debugging/monitoring)
// Use this when you want to track lock usage patterns
type PersistentLockStrategy struct {
	StaleLockThreshold time.Duration
}

// NewPersistentLockStrategy creates a strategy that keeps lock files
func NewPersistentLockStrategy() *PersistentLockStrategy {
	return &PersistentLockStrategy{
		StaleLockThreshold: 1 * time.Minute,
	}
}

func (s *PersistentLockStrategy) Name() string {
	return "persistent"
}

func (s *PersistentLockStrategy) CleanupStaleLocks(lockPath string) error {
	return cleanupStaleLockFile(lockPath, s.StaleLockThreshold)
}

func (s *PersistentLockStrategy) AcquireLock(lockPath string, timeout time.Duration) (LockHandle, error) {
	return acquireLockWithStrategy(s, lockPath, timeout, func() error {
		// Don't remove lock file - keep it for monitoring.
		// Update modification time to indicate it's still active.
		now := time.Now()
		if err := fileutil.Chtimes(lockPath, now, now); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Error(ErrMsgSwallowedError, err).Log()
		}
		return nil
	})
}

func (s *PersistentLockStrategy) determineResourceType(lockPath string) string {
	return determineLockResourceType(lockPath)
}

// WithFileLock executes a function while holding a file lock using the specified strategy
// This is a convenience function that ensures proper lock acquisition and cleanup
func WithFileLock(strategy FileLockStrategy, lockPath string, timeout time.Duration, fn func() error) error {
	handle, err := strategy.AcquireLock(lockPath, timeout)
	if err != nil {
		return errfmt.Newf(ConstMiscFailedToAcquireLock).Wrap(err)
	}
	defer func() {
		if releaseErr := handle.Release(); releaseErr != nil {
			// Log but don't fail - cleanup errors are non-critical
			logging.LogSwallowedError(releaseErr)
		}
	}()

	return fn()
}
