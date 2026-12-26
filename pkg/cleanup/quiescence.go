package cleanup

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultQuietWindow is the minimum age of the newest tree mtime (including
	// -wal/-shm/.lock/.jsonl) before a vendor path may be considered quiescent.
	DefaultQuietWindow = 3 * time.Second

	// QuiescenceByteDeltaInterval is the WAL-aware stability poll window.
	QuiescenceByteDeltaInterval = 500 * time.Millisecond

	pragmaBusyTimeout = "PRAGMA busy_timeout = 0"
	beginImmediate    = "BEGIN IMMEDIATE"
	rollbackSQL       = "ROLLBACK"

	errNilSQLiteDB = "cleanup: nil sqlite db for lock probe"
)

// ErrSQLiteBusy is returned when Gate 4 cannot acquire a non-blocking write lock.
var ErrSQLiteBusy = errfmt.Errorf("cleanup: sqlite busy; deferring mutation")

// agentProcPattern matches coding-agent process command lines for targeted FD scans.
const agentProcPattern = "agy|language_server|Antigravity|cursor-agent|Cursor|claude"

var agentProcRegexp = regexp.MustCompile(agentProcPattern)

// openAgentFDsFn overrides HasOpenAgentFDs for deterministic fail-closed tests.
// Production uses the platform agent FD scan. Pass nil via SetOpenAgentFDsProbe to restore.
var openAgentFDsFn func(ctx context.Context, targetRoot string) (bool, error)

// afterQuiescenceSnapshot1Fn is a test-only hook invoked right after Gate 3's initial tree snapshot
// and before the byte-delta stability wait.
var afterQuiescenceSnapshot1Fn func()

// SetOpenAgentFDsProbe overrides the Gate 2/3 agent FD scan used by HasOpenAgentFDs.
// Pass nil to restore the platform implementation.
func SetOpenAgentFDsProbe(fn func(ctx context.Context, targetRoot string) (bool, error)) {
	openAgentFDsFn = fn
}

type treeSnapshot struct {
	totalBytes int64
	latestMod  time.Time
}

// HasOpenAgentFDs reports whether any coding-agent process holds an open FD under targetRoot.
// Linux uses /proc/{pid}/fd; Darwin uses pgrep + lsof -p (never lsof +D).
func HasOpenAgentFDs(ctx context.Context, targetRoot string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if openAgentFDsFn != nil {
		return openAgentFDsFn(ctx, targetRoot)
	}
	cleanRoot, err := resolveTargetRoot(targetRoot)
	if err != nil {
		return false, err
	}
	if cleanRoot == "" {
		return false, nil
	}
	prefix := cleanRoot + string(os.PathSeparator)

	switch runtime.GOOS {
	case "linux":
		return hasOpenAgentFDsLinux(cleanRoot, prefix)
	case "darwin":
		return hasOpenAgentFDsDarwin(ctx, cleanRoot, prefix)
	default:
		return false, nil
	}
}

func resolveTargetRoot(targetRoot string) (string, error) {
	targetRoot = strings.TrimSpace(targetRoot)
	if targetRoot == "" {
		return "", nil
	}
	cleanRoot, err := filepath.EvalSymlinks(targetRoot)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return "", nil
		}
		cleanRoot = filepath.Clean(targetRoot)
		if _, statErr := fileutil.Stat(cleanRoot); statErr != nil {
			if fileutil.IsNotExist(statErr) {
				return "", nil
			}
			return "", statErr
		}
	}
	return cleanRoot, nil
}

func pathUnderRoot(cleanRoot, openPath string) bool {
	if cleanRoot == "" || openPath == "" {
		return false
	}
	if openPath == cleanRoot {
		return true
	}
	prefix := cleanRoot + string(os.PathSeparator)
	return strings.HasPrefix(openPath, prefix)
}

func snapshotTree(root string) (treeSnapshot, error) {
	var snap treeSnapshot
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if fileutil.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			logging.LogSwallowedError(infoErr)
			return nil
		}
		if info.ModTime().After(snap.latestMod) {
			snap.latestMod = info.ModTime()
		}
		if !d.IsDir() {
			snap.totalBytes += info.Size()
		}
		return nil
	})
	return snap, err
}

// WaitPathQuiescent implements Gate 3: quiet-window mtime age plus zero byte/mtime
// delta across QuiescenceByteDeltaInterval, then a final agent FD scan.
func WaitPathQuiescent(ctx context.Context, root string, quietWindow time.Duration) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if quietWindow <= 0 {
		quietWindow = DefaultQuietWindow
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return true, nil
	}
	if _, err := fileutil.Stat(root); err != nil {
		if fileutil.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}

	s1, err := snapshotTree(root)
	if err != nil {
		return false, err
	}
	if s1.latestMod.IsZero() {
		return true, nil
	}
	if time.Since(s1.latestMod) < quietWindow {
		return false, nil
	}
	if afterQuiescenceSnapshot1Fn != nil {
		afterQuiescenceSnapshot1Fn()
	}

	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-time.After(QuiescenceByteDeltaInterval):
	}

	s2, err := snapshotTree(root)
	if err != nil {
		return false, err
	}
	if s1.totalBytes != s2.totalBytes || !s1.latestMod.Equal(s2.latestMod) {
		return false, nil
	}

	busy, err := HasOpenAgentFDs(ctx, root)
	if err != nil {
		return false, err
	}
	return !busy, nil
}

// ProbeSQLiteUnlocked implements Gate 4 lock-probe readiness using
// PRAGMA busy_timeout=0 and BEGIN IMMEDIATE. Callers must supply a DB opened
// with a SQLite driver; a busy result is wrapped as ErrSQLiteBusy.
func ProbeSQLiteUnlocked(ctx context.Context, db *sql.DB) (probeErr error) {
	ctx, probeErr = prepareSQLiteContext(ctx, db)
	if probeErr != nil {
		return probeErr
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return errfmt.Errorf("%w: %v", ErrSQLiteBusy, err)
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil && probeErr == nil {
			probeErr = cerr
		}
	}()

	if _, err := conn.ExecContext(ctx, pragmaBusyTimeout); err != nil {
		return errfmt.Errorf("%w: %v", ErrSQLiteBusy, err)
	}
	if _, err := conn.ExecContext(ctx, beginImmediate); err != nil {
		return errfmt.Errorf("%w: %v", ErrSQLiteBusy, err)
	}
	if _, err := conn.ExecContext(ctx, rollbackSQL); err != nil {
		return err
	}
	return nil
}

// matchesAgentProcess reports whether process identity text matches the vendor-agent pattern.
func matchesAgentProcess(identity string) bool {
	return agentProcRegexp.MatchString(identity)
}

// IsSQLiteBusy reports whether err is (or wraps) ErrSQLiteBusy.
func IsSQLiteBusy(err error) bool {
	return errors.Is(err, ErrSQLiteBusy)
}
