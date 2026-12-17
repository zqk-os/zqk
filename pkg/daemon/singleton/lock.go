package singleton

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	strutil "github.com/zqk-os/zqk/pkg/stringutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

// ErrDaemonAlreadyRunning indicates that a daemon instance is already active for this project root.
type ErrDaemonAlreadyRunning struct {
	DaemonName  string
	ProjectRoot string
	PID         int
	LockPath    string
}

func (e *ErrDaemonAlreadyRunning) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("daemon %q is already running for project root %q (PID: %d)", e.DaemonName, e.ProjectRoot, e.PID)
	}
	return fmt.Sprintf("daemon %q is already running for project root %q", e.DaemonName, e.ProjectRoot)
}

// DaemonLock represents an exclusive lock held by an active daemon for a specific project root.
// The lock uses non-blocking advisory file locking (flock) which is automatically released
// by the operating system kernel when the owning process exits or terminates.
type DaemonLock struct {
	DaemonName  string
	ProjectRoot string
	LockPath    string
	PID         int
	mu          sync.Mutex
	file        *fileutil.File
}

// LockMetadata holds the key-value metadata recorded inside a daemon lock file.
type LockMetadata struct {
	PID         int
	DaemonName  string
	ProjectRoot string
	StartedAt   string
}

// CanonicalProjectRoot resolves symlinks (falling back to filepath.Abs + filepath.Clean)
// so two paths referring to the same project directory compare equal.
func CanonicalProjectRoot(p string) string {
	cleaned := process.CleanProjectRootForMatch(p)
	if cleaned == "" {
		return ""
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	return cleaned
}

// IsForeignLock reports whether a daemon lock's recorded project_root belongs to
// a different project than currentProjectRoot. Empty roots return false so legacy
// lock files without project_root metadata are not falsely classified as foreign.
func IsForeignLock(lockProjectRoot, currentProjectRoot string) bool {
	lockCanon := CanonicalProjectRoot(lockProjectRoot)
	currCanon := CanonicalProjectRoot(currentProjectRoot)
	if lockCanon == "" || currCanon == "" {
		return false
	}
	return lockCanon != currCanon
}

// ReadLockMetadata reads and parses the metadata stored in a daemon lock file at lockPath.
func ReadLockMetadata(lockPath string) (*LockMetadata, error) {
	f, err := fileutil.OpenFile(lockPath, fileutil.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	meta := parseLockMetadata(f)
	if closeErr := f.Close(); closeErr != nil {
		return &meta, closeErr
	}
	return &meta, nil
}

// IsForeignLockFile inspects lockPath and reports whether it records a non-empty project_root
// whose canonical path does not match currentProjectRoot.
func IsForeignLockFile(lockPath, currentProjectRoot string) (bool, *LockMetadata, error) {
	meta, err := ReadLockMetadata(lockPath)
	if err != nil {
		return false, nil, err
	}
	return IsForeignLock(meta.ProjectRoot, currentProjectRoot), meta, nil
}

// LockFilePath returns the canonical lock file path for a named daemon under projectRoot.
func LockFilePath(projectRoot string, daemonName string) string {
	cleanRoot := filepath.Clean(projectRoot)
	cleanName := strings.ToLower(strings.TrimSpace(daemonName))
	return filepath.Join(cleanRoot, paths.ProjectDataDir, paths.StateDir, "daemon_locks", cleanName+".lock")
}

// validateDaemonName ensures daemonName is a single safe filename segment and
// cannot escape .zqk/state/daemon_locks/ via path traversal or separators.
func validateDaemonName(name string) error {
	if name == "." || name == ".." || strings.Contains(name, "..") ||
		strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, '\x00') {
		return errfmt.Errorf("invalid daemon name %q: must not contain path separators, '..', or NUL bytes", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errfmt.Errorf("invalid daemon name %q: must not contain control characters", name)
		}
	}
	return nil
}

// AcquireDaemonLock attempts to acquire an exclusive lock for daemonName under projectRoot.
// If another instance of the daemon is already running, it returns *ErrDaemonAlreadyRunning.
// Foreign lock files (recorded project_root != CanonicalProjectRoot(projectRoot)) are treated
// as stale/invalid and safely replaced with a fresh lock for the current project.
// Invariant: only a single instance of any particular daemon may run per project root.
func AcquireDaemonLock(projectRoot string, daemonName string) (*DaemonLock, error) {
	if err := strutil.ErrorOnBlank(projectRoot, "project root cannot be empty"); err != nil {
		return nil, err
	}
	if err := strutil.ErrorOnBlank(daemonName, "daemon name cannot be empty"); err != nil {
		return nil, err
	}

	cleanRoot := CanonicalProjectRoot(projectRoot)
	cleanName := strings.ToLower(strings.TrimSpace(daemonName))
	if err := validateDaemonName(cleanName); err != nil {
		return nil, err
	}

	// Invariant: project roots must not be nested
	if err := paths.ValidateProjectRootNesting(cleanRoot); err != nil {
		return nil, fmt.Errorf("daemon lock refused: %w", err)
	}

	lockPath := LockFilePath(cleanRoot, cleanName)
	if err := fileutil.EnsureDir(filepath.Dir(lockPath)); err != nil {
		return nil, fmt.Errorf("failed to create daemon lock directory: %w", err)
	}

	f, err := openAndFlockForProject(lockPath, cleanRoot, cleanName)
	if err != nil {
		return nil, err
	}

	// Acquired exclusive lock: write ownership metadata
	currentPID := os.Getpid()
	if err := writeLockMetadata(f, currentPID, cleanName, cleanRoot); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			// ignore close error during cleanup
		}
		return nil, err
	}

	return &DaemonLock{
		DaemonName:  cleanName,
		ProjectRoot: cleanRoot,
		LockPath:    lockPath,
		PID:         currentPID,
		file:        f,
	}, nil
}

// openAndFlockForProject opens lockPath and acquires a non-blocking exclusive flock,
// verifying inode identity so a concurrent Release() unlink never causes split-inode
// two-owners races. If an existing lock is held by a foreign project (e.g. hardlinked
// or copied lock), a coordinator lock serializes unlinking the foreign inode before
// re-acquiring on a fresh local inode.
func openAndFlockForProject(lockPath, cleanRoot, cleanName string) (*fileutil.File, error) {
	const maxInodeRetries = 64
	coordPath := lockPath + ".reclaim"

	for range maxInodeRetries {
		f, err := fileutil.OpenFile(lockPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
		if err != nil {
			return nil, fmt.Errorf("failed to open daemon lock file %s: %w", lockPath, err)
		}

		flockErr := syscallutil.FileFlock(f, syscallutil.LockEx|syscallutil.LockNB)
		if flockErr == nil {
			if fileutil.SameInode(lockPath, f) {
				return f, nil
			}
			// Lock file was unlinked by a concurrent Release/reclaim before/as we locked it;
			// release this orphaned inode and retry on the live path.
			if unlockErr := syscallutil.FileFlock(f, syscallutil.LockUn); unlockErr != nil {
				// unlock error on orphaned inode cleanup
			}
			if closeErr := f.Close(); closeErr != nil {
				// close error on orphaned inode cleanup
			}
			runtime.Gosched()
			continue
		}

		// If the inode was already unlinked by a releasing holder, retry on the fresh path.
		if !fileutil.SameInode(lockPath, f) {
			if closeErr := f.Close(); closeErr != nil {
				// close error on unlinked inode retry
			}
			runtime.Gosched()
			continue
		}

		meta := parseLockMetadata(f)
		if closeErr := f.Close(); closeErr != nil {
			// file close error during lock inspection
		}

		if !IsForeignLock(meta.ProjectRoot, cleanRoot) {
			return nil, &ErrDaemonAlreadyRunning{
				DaemonName:  cleanName,
				ProjectRoot: cleanRoot,
				PID:         meta.PID,
				LockPath:    lockPath,
			}
		}

		// Lock belongs to a foreign project root: serialize replacement under a short-lived
		// coordinator lock so concurrent contenders never unlink each other's fresh local inode.
		coord, ok := syscallutil.AcquireCoordinatorLock(coordPath, paths.FilePerm600)
		if !ok {
			// Another contender is actively replacing the foreign lock; yield and observe it.
			runtime.Gosched()
			continue
		}
		f2, replaceErr := replaceForeignLockCoordinated(lockPath, cleanRoot, cleanName)
		syscallutil.ReleaseCoordinatorLock(coordPath, coord)
		if replaceErr != nil {
			return nil, replaceErr
		}
		if f2 != nil {
			return f2, nil
		}
		runtime.Gosched()
	}

	return nil, fmt.Errorf("failed to acquire stable inode for daemon lock %s after %d attempts", lockPath, maxInodeRetries)
}

func replaceForeignLockCoordinated(lockPath, cleanRoot, cleanName string) (*fileutil.File, error) {
	cur, err := fileutil.OpenFile(lockPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect foreign daemon lock file %s: %w", lockPath, err)
	}
	if flockErr := syscallutil.FileFlock(cur, syscallutil.LockEx|syscallutil.LockNB); flockErr == nil {
		if fileutil.SameInode(lockPath, cur) {
			return cur, nil
		}
		if unlockErr := syscallutil.FileFlock(cur, syscallutil.LockUn); unlockErr != nil {
			// unlock error on orphaned foreign inode cleanup
		}
		if closeErr := cur.Close(); closeErr != nil {
			// close error on orphaned foreign inode cleanup
		}
		return nil, nil
	}

	curMeta := parseLockMetadata(cur)
	stillSame := fileutil.SameInode(lockPath, cur)
	if closeErr := cur.Close(); closeErr != nil {
		// close error after foreign lock inspection
	}
	if !stillSame {
		return nil, nil
	}
	if !IsForeignLock(curMeta.ProjectRoot, cleanRoot) {
		return nil, &ErrDaemonAlreadyRunning{
			DaemonName:  cleanName,
			ProjectRoot: cleanRoot,
			PID:         curMeta.PID,
			LockPath:    lockPath,
		}
	}

	if remErr := fileutil.Remove(lockPath); remErr != nil && !fileutil.IsNotExist(remErr) {
		return nil, fmt.Errorf("failed to replace foreign daemon lock file %s: %w", lockPath, remErr)
	}
	f2, err2 := fileutil.OpenFile(lockPath, fileutil.O_CREATE|fileutil.O_RDWR, paths.FilePerm644)
	if err2 != nil {
		return nil, fmt.Errorf("failed to recreate daemon lock file %s: %w", lockPath, err2)
	}
	if flockErr2 := syscallutil.FileFlock(f2, syscallutil.LockEx|syscallutil.LockNB); flockErr2 != nil {
		existingMeta := parseLockMetadata(f2)
		if closeErr := f2.Close(); closeErr != nil {
			// close error during foreign replace contention exit
		}
		return nil, &ErrDaemonAlreadyRunning{
			DaemonName:  cleanName,
			ProjectRoot: cleanRoot,
			PID:         existingMeta.PID,
			LockPath:    lockPath,
		}
	}
	if !fileutil.SameInode(lockPath, f2) {
		if unlockErr := syscallutil.FileFlock(f2, syscallutil.LockUn); unlockErr != nil {
			// unlock error on split-inode foreign replace retry
		}
		if closeErr := f2.Close(); closeErr != nil {
			// close error on split-inode foreign replace retry
		}
		return nil, nil
	}
	return f2, nil
}

// writeLockMetadata truncates f and writes canonical daemon lock ownership metadata.
func writeLockMetadata(f *fileutil.File, pid int, daemonName, projectRoot string) error {
	if truncErr := f.Truncate(0); truncErr != nil {
		return fmt.Errorf("failed to truncate daemon lock file: %w", truncErr)
	}
	if _, seekErr := f.Seek(0, 0); seekErr != nil {
		return fmt.Errorf("failed to seek daemon lock file: %w", seekErr)
	}
	metadata := fmt.Sprintf("pid: %d\ndaemon: %s\nproject_root: %s\nstarted_at: %s\n",
		pid, daemonName, projectRoot, time.Now().UTC().Format(time.RFC3339))
	if _, writeErr := f.WriteString(metadata); writeErr != nil {
		return fmt.Errorf("failed to write daemon lock metadata: %w", writeErr)
	}
	if syncErr := f.Sync(); syncErr != nil {
		return fmt.Errorf("failed to sync daemon lock metadata: %w", syncErr)
	}
	return nil
}

// Release unlocks and cleans up the daemon lock file.
// It removes LockPath BEFORE releasing flock (and only if LockPath still resolves
// to the held inode) so a concurrent acquirer cannot lock the old inode and then
// have its live lock file unlinked underneath it.
func (l *DaemonLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	var firstErr error
	if fileutil.SameInode(l.LockPath, l.file) {
		if remErr := fileutil.Remove(l.LockPath); remErr != nil && !fileutil.IsNotExist(remErr) {
			firstErr = remErr
		}
	}
	if unlockErr := syscallutil.FileFlock(l.file, syscallutil.LockUn); unlockErr != nil && firstErr == nil {
		firstErr = unlockErr
	}
	if closeErr := l.file.Close(); closeErr != nil && firstErr == nil {
		firstErr = closeErr
	}
	l.file = nil
	return firstErr
}

// RunGuarded executes fn while holding an exclusive singleton daemon lock for daemonName under projectRoot.
// It guarantees deterministic lock acquisition, wraps any error with consistent error formatting,
// and ensures the lock is safely released on return or panic.
func RunGuarded(projectRoot string, daemonName string, fn func() error) error {
	lock, err := AcquireDaemonLock(projectRoot, daemonName)
	if err != nil {
		return errfmt.Errorf("acquire %s daemon lock: %w", daemonName, err)
	}
	defer func() {
		if relErr := lock.Release(); relErr != nil {
			// lock release failure during deferred cleanup
		}
	}()
	return fn()
}

// Guard acquires an exclusive singleton daemon lock for daemonName under projectRoot and returns a release function.
// If acquisition fails, a wrapped error is returned.
func Guard(projectRoot string, daemonName string) (func(), error) {
	lock, err := AcquireDaemonLock(projectRoot, daemonName)
	if err != nil {
		return nil, errfmt.Errorf("acquire %s daemon lock: %w", daemonName, err)
	}
	return func() {
		if relErr := lock.Release(); relErr != nil {
			// lock release failure
		}
	}, nil
}

// IsDaemonRunning checks whether daemonName is actively running under projectRoot
// by testing if its flock is held and verifying its recorded project_root matches projectRoot.
// Foreign lock files (recorded project_root != CanonicalProjectRoot(projectRoot)) are reported
// as not running. It does not modify lock contents.
func IsDaemonRunning(projectRoot string, daemonName string) (bool, int, error) {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(daemonName) == "" {
		return false, 0, nil
	}
	lockPath := LockFilePath(projectRoot, daemonName)
	const maxProbeRetries = 4
	for range maxProbeRetries {
		if _, err := fileutil.Stat(lockPath); err != nil {
			return false, 0, nil
		}

		f, err := fileutil.OpenFile(lockPath, fileutil.O_RDWR, 0)
		if err != nil {
			f, err = fileutil.OpenFile(lockPath, fileutil.O_RDONLY, 0)
			if err != nil {
				return false, 0, nil
			}
		}

		if err := syscallutil.FileFlock(f, syscallutil.LockEx|syscallutil.LockNB); err != nil {
			// Advisory lock is held by a live process: verify it is still the live inode and belongs to this project root.
			same := fileutil.SameInode(lockPath, f)
			meta := parseLockMetadata(f)
			if closeErr := f.Close(); closeErr != nil {
				// file close error on held-lock status probe
			}
			if !same {
				continue
			}
			if IsForeignLock(meta.ProjectRoot, projectRoot) {
				return false, 0, nil
			}
			return true, meta.PID, nil
		}

		// Lock was acquired -> no active daemon holding it
		if unlockErr := syscallutil.FileFlock(f, syscallutil.LockUn); unlockErr != nil {
			// unlock failure on cleanup
		}
		if closeErr := f.Close(); closeErr != nil {
			// file close error on free-lock status probe
		}
		return false, 0, nil
	}
	return false, 0, nil
}

// parseLockMetadata reads key-value metadata fields from an open lock file.
func parseLockMetadata(f *fileutil.File) LockMetadata {
	var meta LockMetadata
	if _, seekErr := f.Seek(0, 0); seekErr != nil {
		return meta
	}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case strings.HasPrefix(line, "pid:"):
			pidStr := strings.TrimSpace(strings.TrimPrefix(line, "pid:"))
			if pid, err := strconv.Atoi(pidStr); err == nil && pid > 0 {
				meta.PID = pid
			}
		case strings.HasPrefix(line, "daemon:"):
			meta.DaemonName = strings.TrimSpace(strings.TrimPrefix(line, "daemon:"))
		case strings.HasPrefix(line, "project_root:"):
			meta.ProjectRoot = strings.TrimSpace(strings.TrimPrefix(line, "project_root:"))
		case strings.HasPrefix(line, "started_at:"):
			meta.StartedAt = strings.TrimSpace(strings.TrimPrefix(line, "started_at:"))
		}
	}
	return meta
}

// ActiveDaemonPIDs returns a map of daemonName -> PID for all actively held daemon locks under projectRoot.
func ActiveDaemonPIDs(projectRoot string) (map[string]int, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return make(map[string]int), nil
	}
	locksDir := filepath.Join(filepath.Clean(projectRoot), paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	entries, err := fileutil.ReadDir(locksDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return make(map[string]int), nil
		}
		return nil, err
	}

	active := make(map[string]int)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		daemonName := strings.TrimSuffix(entry.Name(), ".lock")
		running, pid, checkErr := IsDaemonRunning(projectRoot, daemonName)
		if checkErr == nil && running && pid > 0 {
			active[daemonName] = pid
		}
	}
	return active, nil
}
