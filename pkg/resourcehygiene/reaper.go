package resourcehygiene

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mitchellh/go-ps"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/storage/file"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

type procEntry struct {
	pid  int
	ppid int
	exe  string
}

var (
	listProcessesHook = func() ([]procEntry, error) {
		procs, err := ps.Processes()
		if err != nil {
			return nil, err
		}
		res := make([]procEntry, len(procs))
		for i, p := range procs {
			res[i] = procEntry{pid: p.Pid(), ppid: p.PPid(), exe: p.Executable()}
		}
		return res, nil
	}
	getCommandLineHook = func(pid int) (string, error) {
		return process.ProcessCommandLine(pid), nil
	}
	killProcessHook = func(pid int, sig syscall.Signal) error {
		// Portable terminate; process-group kill is unix-only (G13 windows residual).
		_ = sig
		return syscallutil.SignalTerminate(pid)
	}
	isProcessAliveHook = func(pid int) bool {
		return syscallutil.IsProcessAlive(pid)
	}
	getProcessStartTimeHook = func(pid int) string {
		return process.ProcessStartTime(pid)
	}
	nowReaperHook = func() time.Time {
		return time.Now().UTC()
	}
	activeDaemonPIDsHook = func(projectRoot string) (map[string]int, error) {
		return singleton.ActiveDaemonPIDs(projectRoot)
	}
)

// ReapOrphanedTempFiles traverses .zqk looking for temp files older than threshold,
type reaperTarget struct {
	zqkDir string
	cutoff time.Time
	valid  bool
}

func initReaperTarget(projectRoot string, threshold, defaultThreshold time.Duration) reaperTarget {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return reaperTarget{}
	}
	if threshold <= 0 {
		threshold = defaultThreshold
	}
	return reaperTarget{
		zqkDir: filepath.Join(projectRoot, paths.ProjectDataDir),
		cutoff: time.Now().UTC().Add(-threshold),
		valid:  true,
	}
}

type reaperStats struct {
	count          int
	reclaimedBytes int64
	reaped         []string
}

func relativeReapPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return rel
}

func statDirEntryBestEffort(d fs.DirEntry) (fs.FileInfo, bool) {
	info, err := d.Info()
	if err != nil {
		logging.LogSwallowedError(err)
		return nil, false
	}
	return info, true
}

func closeCloserBestEffort(c io.Closer) {
	if c == nil {
		return
	}
	if err := c.Close(); err != nil {
		logging.LogSwallowedError(err)
	}
}

func selectRetainedLogLines(lines []string) []string {
	switch {
	case len(lines) > 10000:
		return lines[len(lines)-10000:]
	case len(lines) > 100:
		return lines[len(lines)/2:]
	case len(lines) > 1:
		return lines[len(lines)-1:]
	default:
		return nil
	}
}

// ReapOrphanedTempFiles scans .zqk for abandoned .tmp.* and .pending.* files older than threshold,
// safely removing them.
func ReapOrphanedTempFiles(projectRoot string, threshold time.Duration, dryRun bool) (int, int64, []string, error) {
	target := initReaperTarget(projectRoot, threshold, DefaultTempOrphanAge)
	if !target.valid {
		return 0, 0, nil, nil
	}

	var stats reaperStats

	err := walkZQKHygieneFiles(target.zqkDir, func(path string, d fs.DirEntry) error {
		if !IsTempFileName(d.Name()) {
			return nil
		}
		info, ok := statDirEntryBestEffort(d)
		if !ok || !info.ModTime().Before(target.cutoff) {
			return nil
		}
		stats.reclaimedBytes += info.Size()
		stats.count++
		stats.reaped = append(stats.reaped, relativeReapPath(projectRoot, path))
		if !dryRun {
			removeFileBestEffort(path)
		}
		return nil
	})

	return stats.count, stats.reclaimedBytes, stats.reaped, err
}

// ReapStaleLocks scans .zqk for .lock files older than threshold and reaps them
// only if no active process holds an exclusive flock.
func ReapStaleLocks(projectRoot string, threshold time.Duration, dryRun bool) (int, []string, error) {
	target := initReaperTarget(projectRoot, threshold, DefaultLockStaleAge)
	if !target.valid {
		return 0, nil, nil
	}

	var count int
	var reaped []string

	err := filepath.WalkDir(target.zqkDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			logging.LogSwallowedError(err)
			return nil
		}
		if reapedPath, ok := inspectAndReapStaleLockEntry(projectRoot, target.cutoff, path, d, dryRun); ok {
			count++
			reaped = append(reaped, reapedPath)
		}
		return nil
	})

	return count, reaped, err
}

func inspectAndReapStaleLockEntry(projectRoot string, defaultCutoff time.Time, path string, d fs.DirEntry, dryRun bool) (string, bool) {
	if !IsLockFileName(d.Name()) {
		return "", false
	}
	if strings.Contains(filepath.ToSlash(path), "/state/daemon_locks/") {
		// Local daemon locks must never be reaped by age; however, a foreign daemon lock
		// copied from another project (#1455) is always invalid for this project and safe to reap.
		if isForeign, _, errForeign := singleton.IsForeignLockFile(path, projectRoot); errForeign == nil && isForeign {
			if !dryRun {
				removeFileBestEffort(path)
			}
			return relativeReapPath(projectRoot, path), true
		}
		return "", false
	}
	info, ok := statDirEntryBestEffort(d)
	if !ok {
		return "", false
	}
	cutoff := defaultCutoff
	if d.Name() == ".cas_sweep.lock" {
		casSweepCutoff := time.Now().Add(-15 * time.Second)
		if casSweepCutoff.Before(cutoff) {
			cutoff = casSweepCutoff
		}
	}

	meta, readErr := file.ReadLockMetadata(path)
	isDeadProcess := readErr == nil && meta != nil && meta.PID > 0 && !isProcessAliveHook(meta.PID)

	lockTime := info.ModTime()
	if meta != nil && !meta.CreatedAt.IsZero() {
		lockTime = meta.CreatedAt
	}
	if !isDeadProcess && !lockTime.Before(cutoff) {
		return "", false
	}

	// Try non-blocking exclusive lock to guarantee no live holder.
	fileHandle, errOpen := fileutil.OpenFile(path, fileutil.O_RDWR, paths.FilePerm600)
	if errOpen != nil {
		// If file cannot be opened (e.g. permission/disappeared), skip.
		logging.LogSwallowedError(errOpen)
		return "", false
	}

	flockErr := syscallutil.FileFlock(fileHandle, syscallutil.LockEx|syscallutil.LockNB)
	if flockErr != nil && !isDeadProcess {
		// Held by a live process: do not touch.
		closeCloserBestEffort(fileHandle)
		return "", false
	}

	// Lock acquired or process dead: safe to reap.
	if unlockErr := syscallutil.FileFlock(fileHandle, syscallutil.LockUn); unlockErr != nil {
		logging.LogSwallowedError(unlockErr)
	}
	closeCloserBestEffort(fileHandle)

	if !dryRun {
		removeFileBestEffort(path)
	}
	return relativeReapPath(projectRoot, path), true
}

// isLogFile reports whether path/name is a candidate log file for retention enforcement.
func isLogFile(path, name string) bool {
	if name == "issues.json" || strings.HasSuffix(name, "-summary.json") || strings.HasSuffix(name, ".pid") || strings.HasSuffix(name, ".keepalive") {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".log", ".jsonl", ".stdout", ".stderr", ".stdio", ".out", ".err":
		return true
	case ".json", ".txt":
		return strings.Contains(path, "logs") || strings.Contains(path, "diagnostics") || strings.Contains(path, "events") || strings.Contains(path, "reports")
	default:
		return strings.HasSuffix(name, ".stdout") ||
			strings.HasSuffix(name, ".stderr") ||
			strings.HasSuffix(name, ".stdio")
	}
}

// EnforceLogRetention prunes or truncates oversized/aged logs under .zqk/logs, .zqk/mcp/logs, and .zqk/scheduler.
func EnforceLogRetention(projectRoot string, maxAge time.Duration, maxSizeBytes int64, dryRun bool) (int, int64, []string, error) {
	target := initReaperTarget(projectRoot, maxAge, 48*time.Hour)
	if !target.valid {
		return 0, 0, nil, nil
	}
	if maxSizeBytes <= 0 {
		maxSizeBytes = 10 * 1024 * 1024 // 10MB
	}

	logDirs := []string{
		filepath.Join(target.zqkDir, paths.LogsDir),
		filepath.Join(target.zqkDir, paths.MCPDir, paths.MCPLogsDir),
		filepath.Join(target.zqkDir, paths.SchedulerDir),
	}

	var stats reaperStats

	for _, dir := range logDirs {
		if _, err := fileutil.Stat(dir); err != nil {
			continue
		}
		if walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			return enforceLogRetentionEntry(projectRoot, target.cutoff, maxSizeBytes, dryRun, &stats, path, d, err)
		}); walkErr != nil {
			logging.LogSwallowedError(walkErr)
		}
	}

	return stats.count, stats.reclaimedBytes, stats.reaped, nil
}

func enforceLogRetentionEntry(
	projectRoot string,
	cutoff time.Time,
	maxSizeBytes int64,
	dryRun bool,
	stats *reaperStats,
	path string,
	d fs.DirEntry,
	err error,
) error {
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	if d.IsDir() {
		name := d.Name()
		if name == "state" || name == "locks" || name == "triggers" || name == "hourglass" {
			return filepath.SkipDir
		}
		return nil
	}
	name := d.Name()
	if !isLogFile(path, name) {
		return nil
	}

	info, ok := statDirEntryBestEffort(d)
	if !ok {
		return nil
	}

	// Condition 1: Older than maxAge -> Delete (applies to aged .json diagnostic snapshots too).
	if info.ModTime().Before(cutoff) {
		stats.count++
		stats.reclaimedBytes += info.Size()
		stats.reaped = append(stats.reaped, relativeReapPath(projectRoot, path)+" (deleted: age)")
		if !dryRun {
			removeFileBestEffort(path)
		}
		return nil
	}

	// Condition 2: Larger than maxSizeBytes -> Truncate line-oriented logs only.
	// Structured documents (such as .json snapshots) must never be tail-sliced in half.
	if info.Size() > maxSizeBytes && isTailTruncatableLogFile(name) {
		truncateLogForRetention(projectRoot, path, info.Size(), maxSizeBytes, dryRun, stats)
	}

	return nil
}

func truncateLogForRetention(
	projectRoot string,
	path string,
	origSize int64,
	maxSizeBytes int64,
	dryRun bool,
	stats *reaperStats,
) {
	data, errRead := fileutil.ReadFile(path)
	if errRead != nil || int64(len(data)) <= maxSizeBytes {
		return
	}
	kept := selectRetainedLogLines(strings.Split(string(data), "\n"))
	if len(kept) == 0 {
		return
	}
	newContent := []byte(strings.Join(kept, "\n"))
	freed := origSize - int64(len(newContent))
	if freed <= 0 {
		return
	}
	if !dryRun {
		if writeErr := fileutil.WriteFile(path, newContent, paths.FilePerm600); writeErr != nil {
			logging.LogSwallowedError(writeErr)
			return
		}
	}
	stats.count++
	stats.reclaimedBytes += freed
	stats.reaped = append(stats.reaped, relativeReapPath(projectRoot, path)+" (truncated: size)")
}

// ExecuteHygiene performs full resource hygiene according to opts.
func ExecuteHygiene(projectRoot string, opts HygieneOptions) (*HygieneExecutionReport, error) {
	now := time.Now().UTC()
	report := &HygieneExecutionReport{
		Timestamp:   now.Format(time.RFC3339),
		DryRun:      opts.DryRun,
		ReapedPaths: []string{},
		Errors:      []string{},
	}

	if opts.ReapTemp {
		cnt, bytes, paths, err := ReapOrphanedTempFiles(projectRoot, opts.TempThreshold, opts.DryRun)
		report.TempReaped += cnt
		report.BytesReclaimed += bytes
		report.ReapedPaths = append(report.ReapedPaths, paths...)
		if err != nil {
			report.Errors = append(report.Errors, err.Error())
		}
	}

	if opts.ReapLocks {
		cnt, paths, err := ReapStaleLocks(projectRoot, opts.LockThreshold, opts.DryRun)
		report.LocksReaped += cnt
		report.ReapedPaths = append(report.ReapedPaths, paths...)
		if err != nil {
			report.Errors = append(report.Errors, err.Error())
		}
	}

	if opts.EnforceRetention {
		cnt, bytes, paths, err := EnforceLogRetention(projectRoot, opts.LogMaxAge, opts.LogMaxSize, opts.DryRun)
		report.LogsPruned += cnt
		report.BytesReclaimed += bytes
		report.ReapedPaths = append(report.ReapedPaths, paths...)
		if err != nil {
			report.Errors = append(report.Errors, err.Error())
		}
	}

	if opts.ReapScorecards {
		cnt, bytes, paths, err := ReapOrphanedScorecards(projectRoot, opts.DryRun)
		report.ScorecardsReaped += cnt
		report.BytesReclaimed += bytes
		report.ReapedPaths = append(report.ReapedPaths, paths...)
		if err != nil {
			report.Errors = append(report.Errors, err.Error())
		}
	}

	if opts.ReapMetrics {
		cnt, bytes, reapedPaths, err := ReapAgedMetrics(projectRoot, opts.MetricsMaxAge, opts.DryRun)
		report.MetricsReaped += cnt
		report.BytesReclaimed += bytes
		report.ReapedPaths = append(report.ReapedPaths, reapedPaths...)
		if err != nil {
			report.Errors = append(report.Errors, err.Error())
		}

		streamsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir)
		compactRes, compactErr := CompactMetricStreamsToBudget(streamsDir, defaultDirBudget32MB, defaultMetricStreamMaxFileBytes, opts.DryRun)
		if compactErr != nil {
			report.Errors = append(report.Errors, compactErr.Error())
		} else if compactRes != nil {
			report.MetricsReaped += compactRes.FilesCompacted + compactRes.FilesEvicted
			report.BytesReclaimed += compactRes.BytesReclaimed
			for _, p := range compactRes.CompactedPaths {
				rel, relErr := filepath.Rel(projectRoot, p)
				if relErr != nil {
					rel = p
				}
				report.ReapedPaths = append(report.ReapedPaths, rel+" (compacted: size)")
			}
			for _, p := range compactRes.EvictedPaths {
				rel, relErr := filepath.Rel(projectRoot, p)
				if relErr != nil {
					rel = p
				}
				report.ReapedPaths = append(report.ReapedPaths, rel+" (evicted: size)")
			}
		}
	}

	if opts.ReapProcesses {
		cnt, paths, err := ReapOrphanedProcesses(projectRoot, opts.DryRun)
		report.ProcessesReaped += cnt
		report.ReapedPaths = append(report.ReapedPaths, paths...)
		if err != nil {
			report.Errors = append(report.Errors, err.Error())
		}
	}

	if opts.SweepRootArtifacts {
		applyRootArtifactSweep(projectRoot, opts, report)
	}

	return report, nil
}

func applyRootArtifactSweep(projectRoot string, opts HygieneOptions, report *HygieneExecutionReport) {
	sweep, err := CleanRootBuildArtifacts(projectRoot, RootBuildArtifactOptions{
		DryRun: opts.DryRun,
		MinAge: opts.RootArtifactMinAge,
	})
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return
	}
	if sweep == nil {
		return
	}
	report.RootArtifactsReaped += sweep.MatchedCount
	report.BytesReclaimed += sweep.BytesReclaimed
	if opts.DryRun {
		report.ReapedPaths = append(report.ReapedPaths, sweep.WouldRemove...)
	} else {
		report.ReapedPaths = append(report.ReapedPaths, sweep.Removed...)
	}
}

// ReapOrphanedScorecards scans .zqk/scorecards looking for scorecards whose
// target source file no longer exists in projectRoot, safely removing them.
func ReapOrphanedScorecards(projectRoot string, dryRun bool) (int, int64, []string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return 0, 0, nil, nil
	}
	cleanRoot := filepath.Clean(projectRoot)
	scorecardsDir := filepath.Join(cleanRoot, paths.ProjectDataDir, "scorecards")

	entries, err := fileutil.ReadDir(scorecardsDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return 0, 0, nil, nil
		}
		return 0, 0, nil, err
	}

	var stats reaperStats
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}

		scPath := filepath.Join(scorecardsDir, name)
		info, errStat := fileutil.Stat(scPath)
		if errStat != nil {
			continue
		}

		// Fast path: decode relative path from encoded name
		encoded := strings.TrimSuffix(name, ".json")
		relPath := strings.ReplaceAll(encoded, "__", "/")
		fullSourcePath := filepath.Join(cleanRoot, relPath)

		if _, err := fileutil.Stat(fullSourcePath); err == nil {
			// Source file exists
			continue
		}

		// Verify with sc.FilePath in JSON to avoid false positives on filenames with "__"
		data, errRead := fileutil.ReadFile(scPath)
		if errRead == nil {
			var sc struct {
				FilePath string `json:"file_path"`
			}
			if errJSON := json.Unmarshal(data, &sc); errJSON == nil && sc.FilePath != "" {
				if _, errSrc := fileutil.Stat(filepath.Join(cleanRoot, sc.FilePath)); errSrc == nil {
					// Actual source exists!
					continue
				}
			}
		}

		// Confirmed orphaned scorecard!
		stats.count++
		stats.reclaimedBytes += info.Size()
		rel, relErr := filepath.Rel(cleanRoot, scPath)
		if relErr == nil {
			stats.reaped = append(stats.reaped, rel)
		} else {
			stats.reaped = append(stats.reaped, scPath)
		}

		if !dryRun {
			removeFileBestEffort(scPath)
		}
	}

	return stats.count, stats.reclaimedBytes, stats.reaped, nil
}

// ReapAgedMetrics scans .zqk/metrics subdirectories (command_metrics, object_volume, filesystem_snapshot, stream_volume)
// for chunk and metric files older than maxAge, safely removing them.
func ReapAgedMetrics(projectRoot string, maxAge time.Duration, dryRun bool) (int, int64, []string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return 0, 0, nil, nil
	}
	if maxAge <= 0 {
		maxAge = 14 * 24 * time.Hour
	}
	cleanRoot := filepath.Clean(projectRoot)
	cutoff := time.Now().UTC().Add(-maxAge)

	metricsDir := filepath.Join(cleanRoot, paths.ProjectDataDir, paths.MetricsDir)
	subdirs := []string{
		paths.MetricsCommandMetricsSubdir,
		paths.MetricsObjectVolumeSubdir,
		paths.MetricsFilesystemSnapshotSubdir,
		paths.MetricsStreamVolumeSubdir,
	}

	var stats reaperStats
	for _, sub := range subdirs {
		dir := filepath.Join(metricsDir, sub)
		entries, err := fileutil.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasSuffix(name, ".chunk") && !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".tmp") {
				continue
			}
			filePath := filepath.Join(dir, name)
			info, errStat := fileutil.Stat(filePath)
			if errStat != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				stats.count++
				stats.reclaimedBytes += info.Size()
				rel, relErr := filepath.Rel(cleanRoot, filePath)
				if relErr == nil {
					stats.reaped = append(stats.reaped, rel)
				} else {
					stats.reaped = append(stats.reaped, filePath)
				}
				if !dryRun {
					removeFileBestEffort(filePath)
				}
			}
		}
	}

	return stats.count, stats.reclaimedBytes, stats.reaped, nil
}

func buildAncestorPIDSet(procs []procEntry, selfPID int) map[int]struct{} {
	ppidMap := make(map[int]int, len(procs))
	for _, p := range procs {
		ppidMap[p.pid] = p.ppid
	}
	selfAncestors := make(map[int]struct{}, 16)
	curr := selfPID
	for curr > 1 {
		selfAncestors[curr] = struct{}{}
		parent, ok := ppidMap[curr]
		if !ok || parent <= 0 || parent == curr {
			break
		}
		curr = parent
	}
	return selfAncestors
}

func isProtectedReaperPID(pid, selfPID int, selfAncestors map[int]struct{}, activePIDs map[int]string) bool {
	if pid <= 1 || pid == selfPID {
		return true
	}
	if _, isAncestor := selfAncestors[pid]; isAncestor || process.IsAncestorPID(pid, selfPID) {
		return true
	}
	_, isActiveDaemon := activePIDs[pid]
	return isActiveDaemon
}

func terminateOrphanPID(pid int) {
	signalProcessBestEffort(pid, syscall.SIGTERM)
	time.Sleep(150 * time.Millisecond)
	if isProcessAliveHook(pid) {
		signalProcessBestEffort(pid, syscall.SIGKILL)
	}
}

// ReapOrphanedProcesses detects and terminates orphaned zqk processes whose parent has died (PPID == 1)
// that belong to projectRoot. Active daemons holding singleton locks, the Overseer, and the current
// process/ancestors are explicitly protected.
func ReapOrphanedProcesses(projectRoot string, dryRun bool) (int, []string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return 0, nil, nil
	}
	cleanRoot := filepath.Clean(projectRoot)

	// Fetch all actively held daemon locks under projectRoot so legitimate daemons are never touched
	activeDaemons, err := activeDaemonPIDsHook(cleanRoot)
	if err != nil {
		activeDaemons = make(map[string]int)
	}
	activePIDs := make(map[int]string, len(activeDaemons))
	for name, pid := range activeDaemons {
		activePIDs[pid] = name
	}

	procs, err := listProcessesHook()
	if err != nil {
		return 0, nil, errfmt.Newf("list system processes").Wrap(err)
	}

	selfPID := os.Getpid()
	var count int
	var reaped []string
	alreadyReaped := make(map[int]struct{})
	selfAncestors := buildAncestorPIDSet(procs, selfPID)

	for _, p := range procs {
		pid := p.pid
		if p.ppid != 1 || isProtectedReaperPID(pid, selfPID, selfAncestors, activePIDs) {
			continue
		}

		// Executable name check: must be a branded or product executable
		base := filepath.Base(p.exe)
		if !brand.IsProductExecutable(base) && !strings.Contains(base, brand.ExecutableName()) && !strings.Contains(base, "zqk") {
			continue
		}

		// Verify that this process strictly belongs to this project root via exact command-line matching
		cmdLine, errCmd := getCommandLineHook(pid)
		if errCmd != nil || strings.TrimSpace(cmdLine) == "" || !process.CmdLineBelongsToProjectRoot(cmdLine, "", cleanRoot) {
			continue
		}
		if isProtectedFeedServeProcess(pid, cmdLine) {
			continue
		}

		// Confirmed: orphaned zqk process parented by 1 belonging to this project root!
		label := fmt.Sprintf("PID %d: %s", pid, base)
		if dryRun {
			reaped = append(reaped, label)
			alreadyReaped[pid] = struct{}{}
			count++
			continue
		}

		terminateOrphanPID(pid)
		reaped = append(reaped, label+" (terminated)")
		alreadyReaped[pid] = struct{}{}
		count++
	}

	leasedCount, leasedReaped := reapProjectLeasedWakeProcesses(cleanRoot, selfPID, selfAncestors, activePIDs, alreadyReaped, dryRun)
	count += leasedCount
	reaped = append(reaped, leasedReaped...)

	return count, reaped, nil
}

// reapProjectLeasedWakeProcesses inspects .zqk/agent-runtime/wake_leases/<pid>.json under cleanRoot
// and terminates only expired headless wake PIDs that pass strict project-authority, ancestor,
// singleton-daemon, and OS start-time verification.
func reapProjectLeasedWakeProcesses(
	cleanRoot string,
	selfPID int,
	selfAncestors map[int]struct{},
	activePIDs map[int]string,
	alreadyReaped map[int]struct{},
	dryRun bool,
) (int, []string) {
	leases, err := process.ListWakeLeases(cleanRoot)
	if err != nil || len(leases) == 0 {
		return 0, nil
	}

	now := nowReaperHook()
	var count int
	var reaped []string

	for _, lease := range leases {
		pid := lease.PID
		if isProtectedReaperPID(pid, selfPID, selfAncestors, activePIDs) {
			continue
		}
		if _, done := alreadyReaped[pid]; done {
			continue
		}
		// Strict project-authority check: never signal a PID whose lease belongs to another root.
		if !process.SameCanonicalProjectRoot(lease.ProjectRoot, cleanRoot) {
			continue
		}
		// Dead process: prune stale lease file without counting as a live kill.
		if !isProcessAliveHook(pid) {
			if !dryRun {
				removeWakeLeaseBestEffort(cleanRoot, pid)
			}
			continue
		}
		// Active, unexpired wake leases are still legitimately running.
		if !process.IsLeaseExpired(lease, now) {
			continue
		}
		// Start-time verification (fail-closed against PID reuse).
		liveStart := getProcessStartTimeHook(pid)
		if !process.SameProcessStartTime(lease.StartTime, liveStart) {
			if !dryRun {
				removeWakeLeaseBestEffort(cleanRoot, pid)
			}
			continue
		}

		cmdLabel := strings.TrimSpace(lease.Command)
		if cmdLabel == "" {
			cmdLabel = "wake"
		}
		label := fmt.Sprintf("PID %d: wake-lease %s", pid, cmdLabel)
		if conv := strings.TrimSpace(lease.ConversationID); conv != "" {
			label = fmt.Sprintf("%s (conv=%s)", label, conv)
		}
		if dryRun {
			reaped = append(reaped, label)
			count++
			continue
		}

		terminateOrphanPID(pid)
		removeWakeLeaseBestEffort(cleanRoot, pid)
		reaped = append(reaped, label+" (terminated)")
		alreadyReaped[pid] = struct{}{}
		count++
	}

	return count, reaped
}

func removeWakeLeaseBestEffort(projectRoot string, pid int) {
	if rmErr := process.RemoveWakeLease(projectRoot, pid); rmErr != nil {
		return
	}
}

func signalProcessBestEffort(pid int, sig syscall.Signal) {
	if sigErr := killProcessHook(pid, sig); sigErr != nil {
		return
	}
}
