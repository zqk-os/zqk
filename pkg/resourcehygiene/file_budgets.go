package resourcehygiene

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// StewardHealthSummaryFile is the structured disk-hygiene and reclaim telemetry file under .zqk/metrics/.
const StewardHealthSummaryFile = "steward_health_summary.json"

const (
	defaultDirBudget16MB  int64 = 16 * 1024 * 1024
	defaultDirBudget32MB  int64 = 32 * 1024 * 1024
	defaultLogMaxFileSize int64 = 2 * 1024 * 1024
)

// FileBudgetPolicy defines the maintenance steward's size budget and retention policy for a .zqk subdirectory.
type FileBudgetPolicy struct {
	Directory    string        `json:"directory"`
	MaxBytes     int64         `json:"max_bytes"`
	MaxFileBytes int64         `json:"max_file_bytes,omitempty"`
	MaxAge       time.Duration `json:"max_age,omitempty"`
	Policy       string        `json:"policy"`
}

// FileBudgetSweepOptions configures a steward file-budget sweep.
type FileBudgetSweepOptions struct {
	Policies      []FileBudgetPolicy
	TempOrphanAge time.Duration
	DryRun        bool
}

// DirectoryBudgetTelemetry records before/after footprint and reclaim totals for one steward-managed directory.
type DirectoryBudgetTelemetry struct {
	Directory      string `json:"directory"`
	BudgetBytes    int64  `json:"budget_bytes"`
	FilesBefore    int64  `json:"files_before"`
	BytesBefore    int64  `json:"bytes_before"`
	FilesAfter     int64  `json:"files_after"`
	BytesAfter     int64  `json:"bytes_after"`
	FilesReclaimed int    `json:"files_reclaimed"`
	BytesReclaimed int64  `json:"bytes_reclaimed"`
	OverBudget     bool   `json:"over_budget"`
	Policy         string `json:"policy"`
}

// StewardHealthSummary captures disk hygiene, budget compliance, and reclaim telemetry across .zqk.
type StewardHealthSummary struct {
	CapturedAt          string                              `json:"captured_at"`
	TotalZqkFiles       int64                               `json:"total_zqk_files"`
	TotalZqkBytes       int64                               `json:"total_zqk_bytes"`
	TotalFilesReclaimed int                                 `json:"total_files_reclaimed"`
	TotalBytesReclaimed int64                               `json:"total_bytes_reclaimed"`
	LocksReaped         int                                 `json:"locks_reaped"`
	TempFilesReaped     int                                 `json:"temp_files_reaped"`
	OverBudgetDirs      []string                            `json:"over_budget_dirs,omitempty"`
	Directories         map[string]DirectoryBudgetTelemetry `json:"directories"`
}

// DefaultFileBudgets returns the canonical steward file-budget inventory for .zqk subdirectories.
func DefaultFileBudgets() []FileBudgetPolicy {
	return []FileBudgetPolicy{
		{
			Directory:    paths.LogsDir,
			MaxBytes:     defaultDirBudget16MB,
			MaxFileBytes: defaultLogMaxFileSize,
			MaxAge:       48 * time.Hour,
			Policy:       "rotate_and_prune",
		},
		{
			Directory: paths.MetricsDir,
			MaxBytes:  defaultDirBudget16MB,
			MaxAge:    14 * 24 * time.Hour,
			Policy:    "prune_chunks_and_tmp",
		},
		{
			Directory: filepath.ToSlash(filepath.Join(paths.SchedulerDir, paths.StateDir)),
			MaxBytes:  defaultDirBudget16MB,
			MaxAge:    7 * 24 * time.Hour,
			Policy:    "prune_aged",
		},
		{
			Directory:    paths.StreamsDir,
			MaxBytes:     defaultDirBudget32MB,
			MaxFileBytes: defaultMetricStreamMaxFileBytes,
			MaxAge:       14 * 24 * time.Hour,
			Policy:       PolicyCompactMetricStreams,
		},
		{
			Directory: paths.CacheDir,
			MaxBytes:  defaultDirBudget32MB,
			MaxAge:    7 * 24 * time.Hour,
			Policy:    "evict_oldest",
		},
		{
			Directory: paths.StateDir,
			MaxBytes:  defaultDirBudget16MB,
			MaxAge:    14 * 24 * time.Hour,
			Policy:    "prune_tmp_and_aged",
		},
	}
}

// StewardHealthSummaryPath returns the canonical path for persisted steward health metrics.
func StewardHealthSummaryPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.MetricsDir, StewardHealthSummaryFile)
}

// SweepFileBudgets runs a steward file-budget sweep with default orphan temp age.
func SweepFileBudgets(projectRoot string, policies []FileBudgetPolicy, dryRun bool) (*StewardHealthSummary, error) {
	return SweepFileBudgetsWithOptions(projectRoot, FileBudgetSweepOptions{
		Policies:      policies,
		TempOrphanAge: DefaultTempOrphanAge,
		DryRun:        dryRun,
	})
}

// SweepFileBudgetsWithOptions enforces per-directory budgets, reaps orphaned temp files,
// enforces single-file size caps and retention ages, and returns structured reclaim telemetry.
func SweepFileBudgetsWithOptions(projectRoot string, opts FileBudgetSweepOptions) (*StewardHealthSummary, error) {
	now := time.Now().UTC()
	summary := &StewardHealthSummary{
		CapturedAt:  now.Format(time.RFC3339),
		Directories: make(map[string]DirectoryBudgetTelemetry),
	}
	if strings.TrimSpace(projectRoot) == "" {
		return summary, nil
	}

	policies := opts.Policies
	if len(policies) == 0 {
		policies = DefaultFileBudgets()
	}

	zqkDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	tempCutoff := now.Add(-opts.TempOrphanAge)

	for _, pol := range policies {
		dirKey := filepath.ToSlash(filepath.Clean(pol.Directory))
		dirPath := filepath.Join(zqkDir, filepath.FromSlash(dirKey))

		tel := DirectoryBudgetTelemetry{
			Directory:   dirKey,
			BudgetBytes: pol.MaxBytes,
			Policy:      pol.Policy,
		}

		if _, err := fileutil.Stat(dirPath); err != nil {
			summary.Directories[dirKey] = tel
			continue
		}

		filesBefore, bytesBefore := measureDirFootprint(dirPath)
		tel.FilesBefore = filesBefore
		tel.BytesBefore = bytesBefore

		reclaimedFiles, reclaimedBytes, tempReaped, enforceErr := enforceDirectoryBudget(zqkDir, dirPath, dirKey, pol, now, tempCutoff, opts.DryRun)
		if enforceErr != nil {
			return summary, enforceErr
		}
		tel.FilesReclaimed = reclaimedFiles
		tel.BytesReclaimed = reclaimedBytes

		if opts.DryRun {
			tel.FilesAfter = filesBefore - int64(reclaimedFiles)
			if tel.FilesAfter < 0 {
				tel.FilesAfter = 0
			}
			tel.BytesAfter = bytesBefore - reclaimedBytes
			if tel.BytesAfter < 0 {
				tel.BytesAfter = 0
			}
		} else {
			filesAfter, bytesAfter := measureDirFootprint(dirPath)
			tel.FilesAfter = filesAfter
			tel.BytesAfter = bytesAfter
		}

		tel.OverBudget = pol.MaxBytes > 0 && tel.BytesAfter > pol.MaxBytes
		if tel.OverBudget {
			summary.OverBudgetDirs = append(summary.OverBudgetDirs, dirKey)
		}

		summary.Directories[dirKey] = tel
		summary.TotalFilesReclaimed += reclaimedFiles
		summary.TotalBytesReclaimed += reclaimedBytes
		summary.TempFilesReaped += tempReaped
	}

	sort.Strings(summary.OverBudgetDirs)
	totalFiles, totalBytes := measureDirFootprint(zqkDir)
	summary.TotalZqkFiles = totalFiles
	summary.TotalZqkBytes = totalBytes

	return summary, nil
}

// PersistStewardHealthSummary atomically writes the steward health summary to .zqk/metrics/steward_health_summary.json.
func PersistStewardHealthSummary(projectRoot string, summary *StewardHealthSummary) error {
	if strings.TrimSpace(projectRoot) == "" || summary == nil {
		return nil
	}
	targetPath := StewardHealthSummaryPath(projectRoot)
	dir := filepath.Dir(targetPath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create metrics directory for steward health").Wrap(err)
	}

	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return errfmt.Newf("marshal steward health summary").Wrap(err)
	}

	if err := fileutil.WriteFileAtomic(targetPath, data, paths.FilePerm644); err != nil {
		return errfmt.Newf("write steward health summary").Wrap(err)
	}
	return nil
}

// LoadStewardHealthSummary loads the most recently persisted steward health summary, or nil if absent.
func LoadStewardHealthSummary(projectRoot string) (*StewardHealthSummary, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	data, err := fileutil.ReadFile(StewardHealthSummaryPath(projectRoot))
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var summary StewardHealthSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		return nil, err
	}
	return &summary, nil
}

type dirFileCandidate struct {
	path    string
	name    string
	size    int64
	modTime time.Time
}

func isProtectedStewardFile(slashPath, name string) bool {
	if strings.Contains(slashPath, "/daemon_locks/") || strings.Contains(slashPath, "/locks/") {
		return true
	}
	if kind, ok := streamKindFromSlashPath(slashPath); ok && IsProtectedStreamKind(kind) {
		return true
	}
	if IsLockFileName(name) || strings.HasSuffix(name, ".pid") || strings.HasSuffix(name, ".keepalive") {
		return true
	}
	switch name {
	case paths.CommandMetricsFile, StewardHealthSummaryFile, "issues.json", paths.AgentChatChannelEventsFile:
		return true
	}
	return strings.HasSuffix(name, "-summary.json")
}

type dirBudgetWalkState struct {
	zqkDir         string
	dirKey         string
	pol            FileBudgetPolicy
	tempCutoff     time.Time
	ageCutoff      time.Time
	isStreamsDir   bool
	dryRun         bool
	evictable      []dirFileCandidate
	currentBytes   int64
	removedPaths   map[string]bool
	truncatedSizes map[string]int64
	reclaimedFiles int
	reclaimedBytes int64
	tempReaped     int
}

func processBudgetWalkEntry(st *dirBudgetWalkState, path string, d fs.DirEntry, err error) error {
	if err != nil || d.IsDir() {
		logging.LogSwallowedError(err)
		return nil
	}
	info, statErr := d.Info()
	if statErr != nil {
		logging.LogSwallowedError(statErr)
		return nil
	}
	name := d.Name()
	slashPath := filepath.ToSlash(path)
	size := info.Size()

	// 1. Reap orphaned temporary files (e.g., command_metrics.json.tmp)
	if IsTempFileName(name) {
		if !info.ModTime().After(st.tempCutoff) {
			st.reclaimedFiles++
			st.reclaimedBytes += size
			st.tempReaped++
			st.removedPaths[path] = true
			if !st.dryRun {
				removeFileBestEffort(path)
			}
			return nil
		}
		st.currentBytes += size
		return nil
	}

	// 1b. For .zqk/state, handle stream_chain_tips sidecars BEFORE isProtectedStewardFile:
	// reap verified orphaned .tip sidecars past the grace window while failing closed on
	// live tips, fresh orphans, symlinks, non-.tip files, and unexpected paths.
	if st.dirKey == paths.StateDir && isUnderStreamChainTipsDir(st.zqkDir, path) {
		if d.Type().IsRegular() && isOrphanedStreamChainTip(st.zqkDir, path) && !info.ModTime().After(st.tempCutoff) {
			st.reclaimedFiles++
			st.reclaimedBytes += size
			st.removedPaths[path] = true
			if !st.dryRun {
				removeFileBestEffort(path)
			}
			return nil
		}
		st.currentBytes += size
		return nil
	}

	if isProtectedStewardFile(slashPath, name) {
		st.currentBytes += size
		return nil
	}

	// 2. Enforce age retention
	if !st.ageCutoff.IsZero() && info.ModTime().Before(st.ageCutoff) {
		st.reclaimedFiles++
		st.reclaimedBytes += size
		st.removedPaths[path] = true
		if !st.dryRun {
			removeFileBestEffort(path)
			if st.isStreamsDir {
				unlinkStreamChainTipSidecar(path)
			}
		}
		return nil
	}

	// 3. Enforce single-file size cap (e.g., logs/log-events-human.log).
	// Streams use atomic JSONL-aware metric compaction below instead of raw line truncation,
	// and non-tail-truncatable structured documents (such as .json snapshots) must never be tail-sliced.
	if !st.isStreamsDir && st.pol.MaxFileBytes > 0 && size > st.pol.MaxFileBytes && d.Type().IsRegular() && isLogFile(path, name) && isTailTruncatableLogFile(name) {
		freed := truncateFileToTailBudget(path, st.pol.MaxFileBytes, st.dryRun)
		if freed > 0 {
			st.reclaimedFiles++
			st.reclaimedBytes += freed
			size -= freed
			st.truncatedSizes[path] = size
		}
	}

	st.currentBytes += size
	if canEvictForBudget(st.dirKey, st.pol.Policy, name) {
		st.evictable = append(st.evictable, dirFileCandidate{
			path:    path,
			name:    name,
			size:    size,
			modTime: info.ModTime(),
		})
	}
	return nil
}

func enforceDirectoryBudget(
	zqkDir string,
	dirPath string,
	dirKey string,
	pol FileBudgetPolicy,
	now time.Time,
	tempCutoff time.Time,
	dryRun bool,
) (reclaimedFiles int, reclaimedBytes int64, tempReaped int, err error) {
	ageCutoff := time.Time{}
	if pol.MaxAge > 0 {
		ageCutoff = now.Add(-pol.MaxAge)
	}
	st := &dirBudgetWalkState{
		zqkDir:         zqkDir,
		dirKey:         dirKey,
		pol:            pol,
		tempCutoff:     tempCutoff,
		ageCutoff:      ageCutoff,
		isStreamsDir:   dirKey == paths.StreamsDir || pol.Policy == PolicyCompactMetricStreams,
		dryRun:         dryRun,
		removedPaths:   make(map[string]bool),
		truncatedSizes: make(map[string]int64),
	}

	if walkErr := filepath.WalkDir(dirPath, func(path string, d fs.DirEntry, err error) error {
		return processBudgetWalkEntry(st, path, d, err)
	}); walkErr != nil {
		logging.LogSwallowedError(walkErr)
	}

	// 4. For .zqk/streams, apply size-aware rolling eviction and atomic tail compaction
	// to compactable metric streams while strictly preserving audit/journal hash chains.
	if st.isStreamsDir {
		if compactRes, compactErr := compactMetricStreams(dirPath, pol.MaxBytes, pol.MaxFileBytes, dryRun, st.removedPaths); compactErr == nil && compactRes != nil {
			st.reclaimedFiles += compactRes.FilesCompacted + compactRes.FilesEvicted
			st.reclaimedBytes += compactRes.BytesReclaimed
			st.currentBytes -= compactRes.BytesReclaimed
		} else if compactErr != nil {
			logging.LogSwallowedError(compactErr)
		}
	}

	// 5. If directory still exceeds MaxBytes, evict oldest evictable files until within budget.
	if pol.MaxBytes > 0 && st.currentBytes > pol.MaxBytes && len(st.evictable) > 0 {
		sort.Slice(st.evictable, func(i, j int) bool {
			return st.evictable[i].modTime.Before(st.evictable[j].modTime)
		})
		for _, cand := range st.evictable {
			if st.currentBytes <= pol.MaxBytes {
				break
			}
			st.reclaimedFiles++
			st.reclaimedBytes += cand.size
			st.currentBytes -= cand.size
			st.removedPaths[cand.path] = true
			if !dryRun {
				removeFileBestEffort(cand.path)
				if st.isStreamsDir {
					unlinkStreamChainTipSidecar(cand.path)
				}
			}
		}
	}

	// 6. For .zqk/logs, if total directory bytes still exceed MaxBytes after standard
	// passes, apply deterministic newline-safe tail truncation across active regular logs.
	isLogsDir := dirKey == paths.LogsDir || pol.Policy == "rotate_and_prune"
	if isLogsDir && pol.MaxBytes > 0 && st.currentBytes > pol.MaxBytes {
		fbFiles, fbBytes, fbErr := enforceLogsTotalBudgetFallback(dirPath, pol.MaxBytes, dryRun, st.removedPaths, st.truncatedSizes)
		if fbErr != nil {
			return st.reclaimedFiles, st.reclaimedBytes, st.tempReaped, fbErr
		}
		st.reclaimedFiles += fbFiles
		st.reclaimedBytes += fbBytes
		st.currentBytes -= fbBytes
	}

	return st.reclaimedFiles, st.reclaimedBytes, st.tempReaped, nil
}

func canEvictForBudget(dirKey, policy, name string) bool {
	if policy == "evict_oldest" || dirKey == paths.CacheDir {
		return true
	}
	// Rotated log backups (<base>-<timestamp>-<n>.log) are safe to evict when logs exceed budget.
	if dirKey == paths.LogsDir && strings.Count(name, "-") >= 3 && strings.HasSuffix(name, ".log") {
		return true
	}
	return false
}

// truncateFileToTailBudget trims an oversized log file to fit within maxBytes by preserving
// the most recent complete lines up to maxBytes/2 (or maxBytes when small).
func truncateFileToTailBudget(path string, maxBytes int64, dryRun bool) int64 {
	data, err := fileutil.ReadFile(path)
	if err != nil || int64(len(data)) <= maxBytes {
		return 0
	}
	target := maxBytes / 2
	if target <= 0 {
		target = maxBytes
	}
	dataLen := int64(len(data))
	if target >= dataLen {
		return 0
	}
	startIdx := int(dataLen - target)
	// Advance to the next newline boundary so we preserve complete lines.
	if nl := bytes.IndexByte(data[startIdx:], '\n'); nl >= 0 && startIdx+nl+1 < len(data) {
		startIdx += nl + 1
	}
	kept := data[startIdx:]
	freed := int64(len(data) - len(kept))
	if freed <= 0 {
		return 0
	}
	if !dryRun {
		if writeErr := fileutil.WriteFile(path, kept, paths.FilePerm600); writeErr != nil {
			logging.LogSwallowedError(writeErr)
			return 0
		}
	}
	return freed
}

func measureDirFootprint(root string) (files int64, totalBytes int64) {
	if walkErr := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			logging.LogSwallowedError(err)
			return nil
		}
		if info, statErr := d.Info(); statErr == nil {
			files++
			totalBytes += info.Size()
		}
		return nil
	}); walkErr != nil {
		logging.LogSwallowedError(walkErr)
	}
	return files, totalBytes
}
