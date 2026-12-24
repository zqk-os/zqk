package resourcehygiene

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/operational"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/file"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

// DefaultLockStaleAge is the default age at which a lock file without a holder is considered stale.
const DefaultLockStaleAge = 5 * time.Minute

// DefaultTempOrphanAge is the default age at which a temporary file is considered orphaned.
const DefaultTempOrphanAge = 30 * time.Minute

// IsTempFileName reports whether the base name looks like a temporary artifact.
func IsTempFileName(name string) bool {
	return strings.HasSuffix(name, ".tmp") ||
		strings.Contains(name, ".tmp-") ||
		strings.Contains(name, ".tmp.") ||
		strings.HasPrefix(name, ".tmp-") ||
		strings.HasSuffix(name, ".yaml.tmp") ||
		strings.HasPrefix(name, "pclimits-")
}

// shouldSkipHygieneDir reports whether a directory inside .zqk should be skipped
// during hygiene scans (immutable CAS/blob/WAL/git internals).
func shouldSkipHygieneDir(name string) bool {
	return name == "cas" || name == "blobs" || name == "wal" || name == ".git"
}

// walkZQKHygieneFiles walks non-internal files inside .zqk, skipping immutable
// CAS/blob/WAL/git directories and unreadable entries.
func walkZQKHygieneFiles(zqkDir string, visit func(path string, d fs.DirEntry) error) error {
	return filepath.WalkDir(zqkDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if d.IsDir() {
			if shouldSkipHygieneDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		return visit(path, d)
	})
}

// IsLockFileName reports whether the base name looks like a lock file.
func IsLockFileName(name string) bool {
	return strings.HasSuffix(name, ".lock")
}

// InspectIOResources collects point-in-time I/O metrics, open file descriptors,
// volume capacity, directory storage breakdown, and hygiene anomalies.
func InspectIOResources(ctx context.Context, projectRoot string) (*IOResourceTelemetry, error) {
	now := time.Now().UTC()
	report := &IOResourceTelemetry{
		CapturedAt:        now.Format(time.RFC3339),
		ZqkChildren:       make(map[string]ChildFolderUsage),
		StaleLockPaths:    []string{},
		OrphanedTempPaths: []string{},
		OrphanedProcesses: []string{},
	}

	openFDs, maxFDs, fdErr := GetProcessFDUsage()
	if fdErr != nil {
		logging.LogSwallowedError(fdErr)
	}
	report.OpenFileDescriptors = openFDs
	report.MaxFileDescriptors = maxFDs

	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return report, nil
	}

	populateFilesystemSnapshot(ctx, projectRoot, report)

	zqkDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	scanZQKHygieneAnomalies(projectRoot, zqkDir, now, report)

	cnt, orphanProcs, reapErr := ReapOrphanedProcesses(projectRoot, true)
	if reapErr != nil {
		logging.LogSwallowedError(reapErr)
	}
	report.OrphanedProcessCount = cnt
	if len(orphanProcs) > 0 {
		report.OrphanedProcesses = orphanProcs
	}

	if health, err := LoadStewardHealthSummary(projectRoot); err == nil && health != nil {
		report.StewardHealth = health
	}

	return report, nil
}

func populateFilesystemSnapshot(ctx context.Context, projectRoot string, report *IOResourceTelemetry) {
	snap, snapErr := operational.RunFilesystemProjectSnapshot(ctx, projectRoot, operational.FSSnapshotScopeZqk)
	if snapErr != nil {
		logging.LogSwallowedError(snapErr)
	}
	if snap == nil {
		return
	}
	report.TotalZqkFiles = snap.TotalFiles
	report.TotalZqkBytes = snap.TotalBytes
	if snap.Volume != nil {
		report.VolumeTotalBytes = snap.Volume.TotalBytes
		report.VolumeAvailableBytes = snap.Volume.AvailableBytes
	}
	for child, st := range snap.ZqkByChild {
		if st != nil {
			report.ZqkChildren[child] = ChildFolderUsage{
				Files: st.Files,
				Bytes: st.Bytes,
			}
		}
	}
}

func scanZQKHygieneAnomalies(projectRoot, zqkDir string, now time.Time, report *IOResourceTelemetry) {
	lockCutoff := now.Add(-DefaultLockStaleAge)
	tempCutoff := now.Add(-DefaultTempOrphanAge)

	walkErr := walkZQKHygieneFiles(zqkDir, func(path string, d fs.DirEntry) error {
		name := d.Name()
		if IsLockFileName(name) {
			inspectLockFileAnomaly(projectRoot, path, d, now, lockCutoff, report)
			return nil
		}
		if IsTempFileName(name) {
			inspectTempFileAnomaly(projectRoot, path, d, tempCutoff, report)
		}
		return nil
	})
	if walkErr != nil {
		logging.LogSwallowedError(walkErr)
	}

	report.StaleLocksCount = len(report.StaleLockPaths)
	report.ForeignLocksCount = len(report.ForeignLockPaths)
	report.OrphanedTempCount = len(report.OrphanedTempPaths)
}

func inspectLockFileAnomaly(
	projectRoot, path string,
	d fs.DirEntry,
	now, lockCutoff time.Time,
	report *IOResourceTelemetry,
) {
	slashPath := filepath.ToSlash(path)
	if strings.Contains(slashPath, "/state/daemon_locks/") {
		// Local daemon locks are managed by singleton flock; however, a daemon lock
		// whose recorded project_root belongs to another project (#1455) is a foreign
		// copied lock and must be flagged in Layer 4 hygiene telemetry.
		if isForeign, _, errForeign := singleton.IsForeignLockFile(path, projectRoot); errForeign == nil && isForeign {
			relPath := relativeReapPath(projectRoot, path)
			report.StaleLockPaths = append(report.StaleLockPaths, relPath)
			report.ForeignLockPaths = append(report.ForeignLockPaths, relPath)
		}
		return
	}

	// Scheduler job & state locks intentionally preserve durable POSIX flock inodes
	// across runs (see TestJobLock_FlockDurabilityAndInodePreservation); only flag
	// them when lock metadata proves a dead PID left them behind (#1316).
	isDurableSchedulerFlock := strings.Contains(slashPath, "/scheduler/locks/") ||
		strings.Contains(slashPath, "/scheduler/state/locks/")
	info, ok := statDirEntryBestEffort(d)
	if !ok {
		return
	}

	staleCutoff := lockStaleCutoff(d.Name(), now, lockCutoff)
	isDeadProcess, isAged := evaluateLockStaleness(path, info, staleCutoff)
	if isDurableSchedulerFlock && !isDeadProcess {
		return
	}
	if !isDeadProcess && !isAged {
		return
	}
	if !isLockUnheldOrDead(path, isDeadProcess) {
		return
	}
	report.StaleLockPaths = append(report.StaleLockPaths, relativeReapPath(projectRoot, path))
}

func lockStaleCutoff(name string, now, defaultCutoff time.Time) time.Time {
	if name == ".cas_sweep.lock" {
		casSweepCutoff := now.Add(-15 * time.Second)
		if casSweepCutoff.Before(defaultCutoff) {
			return casSweepCutoff
		}
	}
	return defaultCutoff
}

func evaluateLockStaleness(path string, info fs.FileInfo, staleCutoff time.Time) (bool, bool) {
	meta, readErr := file.ReadLockMetadata(path)
	isDeadProcess := readErr == nil && meta != nil && meta.PID > 0 && !syscallutil.IsProcessAlive(meta.PID)

	lockTime := info.ModTime()
	if meta != nil && !meta.CreatedAt.IsZero() {
		lockTime = meta.CreatedAt
	}
	return isDeadProcess, lockTime.Before(staleCutoff)
}

func isLockUnheldOrDead(path string, isDeadProcess bool) bool {
	// Verify whether the lock is held by a live process before declaring it stale.
	fileHandle, errOpen := fileutil.OpenFile(path, fileutil.O_RDWR, paths.FilePerm600)
	if errOpen != nil {
		logging.LogSwallowedError(errOpen)
		return false
	}
	flockErr := syscallutil.FileFlock(fileHandle, syscallutil.LockEx|syscallutil.LockNB)
	if flockErr != nil && !isDeadProcess {
		// Actively held by a live process: not stale!
		closeCloserBestEffort(fileHandle)
		return false
	}
	if unlockErr := syscallutil.FileFlock(fileHandle, syscallutil.LockUn); unlockErr != nil {
		logging.LogSwallowedError(unlockErr)
	}
	closeCloserBestEffort(fileHandle)
	return true
}

func inspectTempFileAnomaly(
	projectRoot, path string,
	d fs.DirEntry,
	tempCutoff time.Time,
	report *IOResourceTelemetry,
) {
	info, ok := statDirEntryBestEffort(d)
	if !ok || !info.ModTime().Before(tempCutoff) {
		return
	}
	report.OrphanedTempPaths = append(report.OrphanedTempPaths, relativeReapPath(projectRoot, path))
}
