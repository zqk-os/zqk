package resourcehygiene

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/storage/file"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubDirEntry struct {
	name    string
	isDir   bool
	typ     fs.FileMode
	info    fs.FileInfo
	infoErr error
}

func (s stubDirEntry) Name() string               { return s.name }
func (s stubDirEntry) IsDir() bool                { return s.isDir }
func (s stubDirEntry) Type() fs.FileMode          { return s.typ }
func (s stubDirEntry) Info() (fs.FileInfo, error) { return s.info, s.infoErr }

func TestStewardHealthAndFileBudgets_BoundaryPaths(t *testing.T) {
	// PersistStewardHealthSummary MkdirAll error when .zqk is a regular file.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600))
	err := PersistStewardHealthSummary(blockedRoot, &StewardHealthSummary{CapturedAt: "now"})
	require.Error(t, err)

	// PersistStewardHealthSummary WriteFileAtomic error & LoadStewardHealthSummary non-IsNotExist error when target is a dir.
	dirTargetRoot := t.TempDir()
	summaryPath := StewardHealthSummaryPath(dirTargetRoot)
	require.NoError(t, fileutil.MkdirAll(summaryPath, paths.DirPerm755))
	require.Error(t, PersistStewardHealthSummary(dirTargetRoot, &StewardHealthSummary{CapturedAt: "now"}))
	_, loadErr := LoadStewardHealthSummary(dirTargetRoot)
	require.Error(t, loadErr)

	// enforceDirectoryBudget on streamsDir with evict_oldest policy triggers unlinkStreamChainTipSidecar.
	evictRoot := t.TempDir()
	zqkDir := filepath.Join(evictRoot, paths.ProjectDataDir)
	streamsDir := filepath.Join(zqkDir, paths.StreamsDir)
	segDir := filepath.Join(streamsDir, "custom_kind")
	require.NoError(t, fileutil.MkdirAll(segDir, paths.DirPerm755))
	segPath := filepath.Join(segDir, "seg_001.jsonl")
	require.NoError(t, fileutil.WriteFile(segPath, []byte("{\"k\":1}\n{\"k\":2}\n"), paths.FilePerm600))
	tipPath, ok := paths.StreamChainTipPathForSegment(segPath)
	require.True(t, ok)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(tipPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(tipPath, []byte("tip"), paths.FilePerm600))

	pol := FileBudgetPolicy{Directory: paths.StreamsDir, MaxBytes: 1, Policy: "evict_oldest"}
	reclaimed, _, _, enforceErr := enforceDirectoryBudget(zqkDir, streamsDir, paths.StreamsDir, pol, time.Now().UTC(), time.Now().UTC(), false)
	require.NoError(t, enforceErr)
	assert.Equal(t, 1, reclaimed)
	assert.False(t, fileutil.Exists(tipPath))
}

func TestLogsBudgetFallback_BoundaryAndErrorPaths(t *testing.T) {
	logsDir := t.TempDir()

	// tailTruncateLogFile: non-IsNotExist Lstat error (parent is regular file).
	blocker := filepath.Join(logsDir, "notadir")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600))
	_, _, err := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "notadir/a.log", size: 100}, 10, false)
	require.Error(t, err)

	// tailTruncateLogFile: newSize >= cand.size returns mutated=false, and perm == 0 defaults to 0600.
	logPath := filepath.Join(logsDir, "app.log")
	content := "line-1-aaaa\nline-2-bbbb\nline-3-cccc\n"
	require.NoError(t, fileutil.WriteFile(logPath, []byte(content), paths.FilePerm600))
	newSize, mutated, err := tailTruncateLogFile(logsDir, logFallbackCandidate{
		path: logPath, relSlash: "app.log", size: 1, perm: 0,
	}, 20, true)
	require.NoError(t, err)
	assert.False(t, mutated)
	assert.Equal(t, int64(1), newSize)

	newSize, mutated, err = tailTruncateLogFile(logsDir, logFallbackCandidate{
		path: logPath, relSlash: "app.log", size: int64(len(content)), perm: 0,
	}, 15, false)
	require.NoError(t, err)
	assert.True(t, mutated)
	assert.Less(t, newSize, int64(len(content)))

	// enforceLogsTotalBudgetFallback: early break in pass 1 and pass 2 + mutated=false via sizeOverrides.
	fbDir := t.TempDir()
	aPath := filepath.Join(fbDir, "a.log")
	bPath := filepath.Join(fbDir, "b.log")
	cPath := filepath.Join(fbDir, "c.log")
	require.NoError(t, fileutil.WriteFile(aPath, []byte("short\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(bPath, []byte("1111111111\n2222222222\n3333333333\n4444444444\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(cPath, []byte("aaaaaaaaaa\nbbbbbbbbbb\n"), paths.FilePerm600))
	overrides := map[string]int64{aPath: 200}
	files, bytesFreed, err := enforceLogsTotalBudgetFallback(fbDir, 100, true, nil, overrides)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, files, 1)
	assert.Greater(t, bytesFreed, int64(0))
}

func TestLogsBudgetFallback_SecondPassBreak(t *testing.T) {
	fbDir := t.TempDir()
	// One huge non-log file forces nonEligibleBytes >= effectiveTarget, triggering second pass over multiple logs.
	require.NoError(t, fileutil.WriteFile(filepath.Join(fbDir, "keep.bin"), make([]byte, 90), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fbDir, "a.log"), []byte("1111111111\n2222222222\n3333333333\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fbDir, "b.log"), []byte("aaaaaaaaaa\nbbbbbbbbbb\n"), paths.FilePerm600))
	files, freed, err := enforceLogsTotalBudgetFallback(fbDir, 115, true, nil, nil)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, files, 1)
	assert.Greater(t, freed, int64(0))
}

func TestReaperAndTelemetry_DirEntryAndMetadataBoundaries(t *testing.T) {
	root := t.TempDir()
	errDE := stubDirEntry{name: "bad.lock", infoErr: errors.New("stat failed")}

	// Stub DirEntry error branches across reaper and telemetry.
	_, ok := inspectAndReapStaleLockEntry(root, time.Now(), filepath.Join(root, "bad.lock"), errDE, true)
	assert.False(t, ok)

	var stats reaperStats
	require.NoError(t, enforceLogRetentionEntry(root, time.Now(), 10, true, &stats, filepath.Join(root, "a.log"), stubDirEntry{
		name: "a.log", infoErr: errors.New("stat failed"),
	}, nil))

	report := &IOResourceTelemetry{}
	inspectLockFileAnomaly(root, filepath.Join(root, "bad.lock"), errDE, time.Now(), time.Now().Add(-time.Hour), report)
	inspectTempFileAnomaly(root, filepath.Join(root, "bad.tmp"), stubDirEntry{name: "bad.tmp", infoErr: errors.New("stat")}, time.Now(), report)
	assert.Empty(t, report.StaleLockPaths)
	assert.Empty(t, report.OrphanedTempPaths)

	// Fresh (non-stale, non-dead) lock file hits early return in inspectLockFileAnomaly.
	freshLock := filepath.Join(root, "fresh.lock")
	require.NoError(t, fileutil.WriteFile(freshLock, []byte(""), paths.FilePerm600))
	entries, err := fileutil.ReadDir(root)
	require.NoError(t, err)
	for _, de := range entries {
		if de.Name() == "fresh.lock" {
			inspectLockFileAnomaly(root, freshLock, de, time.Now(), time.Now().Add(-time.Hour), report)
		}
	}
	assert.Empty(t, report.StaleLockPaths)

	// Lock metadata with non-zero CreatedAt hits meta.CreatedAt branch in inspectAndReapStaleLockEntry.
	metaLock := filepath.Join(root, "meta.lock")
	require.NoError(t, file.WriteLockMetadata(metaLock, &file.LockMetadata{
		PID:       99999999,
		CreatedAt: time.Now().UTC().Add(-2 * time.Hour),
	}))
	entries, err = fileutil.ReadDir(root)
	require.NoError(t, err)
	for _, de := range entries {
		if de.Name() == "meta.lock" {
			reapedPath, reaped := inspectAndReapStaleLockEntry(root, time.Now().UTC().Add(-time.Minute), metaLock, de, true)
			assert.True(t, reaped)
			assert.Equal(t, "meta.lock", reapedPath)
		}
	}
}

func TestReaper_TruncateScorecardsMetricsAndWakeLeases(t *testing.T) {
	root := t.TempDir()

	// truncateLogForRetention missing file and freed <= 0 branches.
	var stats reaperStats
	truncateLogForRetention(root, filepath.Join(root, "missing.log"), 100, 10, true, &stats)
	smallLog := filepath.Join(root, "small.log")
	require.NoError(t, fileutil.WriteFile(smallLog, []byte("line1\nline2\nline3\nline4"), paths.FilePerm600))
	truncateLogForRetention(root, smallLog, 1, 5, true, &stats)
	assert.Equal(t, 0, stats.count)

	// ReapOrphanedScorecards & ReapAgedMetrics dangling symlink Stat-error skip paths.
	scDir := filepath.Join(root, paths.ProjectDataDir, "scorecards")
	require.NoError(t, fileutil.MkdirAll(scDir, paths.DirPerm755))
	require.NoError(t, fileutil.Symlink(filepath.Join(root, "nonexistent_target"), filepath.Join(scDir, "dangling.json")))
	cnt, _, _, err := ReapOrphanedScorecards(root, true)
	require.NoError(t, err)
	assert.Equal(t, 0, cnt)

	mDir := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, paths.MetricsCommandMetricsSubdir)
	require.NoError(t, fileutil.MkdirAll(mDir, paths.DirPerm755))
	require.NoError(t, fileutil.Symlink(filepath.Join(root, "nonexistent_metric"), filepath.Join(mDir, "dangling.json")))
	cnt, _, _, err = ReapAgedMetrics(root, time.Hour, true)
	require.NoError(t, err)
	assert.Equal(t, 0, cnt)

	// ExecuteHygiene when .zqk is a file records compactErr in report.Errors.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600))
	execRep, err := ExecuteHygiene(blockedRoot, HygieneOptions{ReapMetrics: true, DryRun: true})
	require.NoError(t, err)
	assert.NotEmpty(t, execRep.Errors)

	// Exercise default hook bodies and wake lease edge branches.
	assert.Empty(t, getProcessStartTimeHook(0))
	assert.False(t, nowReaperHook().IsZero())
}

func TestReapProjectLeasedWakeProcesses_AlreadyReapedAndEmptyCommand(t *testing.T) {
	root := t.TempDir()
	leaseDir := filepath.Join(root, paths.ProjectDataDir, "agent-runtime", "wake_leases")
	require.NoError(t, fileutil.MkdirAll(leaseDir, paths.DirPerm755))

	expiredAt := time.Now().UTC().Add(-time.Hour)
	_, err := process.WriteWakeLease(root, process.WakeLease{
		PID:         424242,
		ProjectRoot: root,
		StartTime:   "start-42",
		Command:     "",
		StartedAt:   expiredAt.Add(-time.Hour).Format(time.RFC3339),
		ExpiresAt:   expiredAt.Format(time.RFC3339),
	})
	require.NoError(t, err)
	_, err = process.WriteWakeLease(root, process.WakeLease{
		PID:         424243,
		ProjectRoot: root,
		StartTime:   "start-43",
		Command:     "cmd",
		StartedAt:   expiredAt.Add(-time.Hour).Format(time.RFC3339),
		ExpiresAt:   expiredAt.Format(time.RFC3339),
	})
	require.NoError(t, err)

	origAlive := isProcessAliveHook
	origStart := getProcessStartTimeHook
	origNow := nowReaperHook
	t.Cleanup(func() {
		isProcessAliveHook = origAlive
		getProcessStartTimeHook = origStart
		nowReaperHook = origNow
	})
	isProcessAliveHook = func(int) bool { return true }
	getProcessStartTimeHook = func(int) string { return "start-42" }
	nowReaperHook = func() time.Time { return time.Now().UTC() }

	already := map[int]struct{}{424243: {}}
	cnt, reaped := reapProjectLeasedWakeProcesses(root, 1, nil, nil, already, true)
	assert.Equal(t, 1, cnt)
	require.Len(t, reaped, 1)
	assert.Contains(t, reaped[0], "wake-lease wake")

	// removeWakeLeaseBestEffort error path when lease target is a non-empty directory.
	dirLease := filepath.Join(leaseDir, "777777.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirLease, "child"), paths.DirPerm755))
	removeWakeLeaseBestEffort(root, 777777)
}

func TestRootArtifacts_AndStreamChainTipsBoundaries(t *testing.T) {
	tmp := t.TempDir()
	blockerFile := filepath.Join(tmp, "not_a_dir")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm600))

	// loadTrackedRootFilesIfGitRepo returns error when cleanRoot is a file (ENOTDIR).
	_, err := loadTrackedRootFilesIfGitRepo(blockerFile)
	require.Error(t, err)

	// processRootArtifactEntry: ENOTDIR Lstat error, symlink-on-lstat, and dir-on-lstat.
	rep := &RootBuildArtifactReport{}
	regStub := stubDirEntry{name: "zqk-test-bin", isDir: false, typ: 0}
	require.Error(t, processRootArtifactEntry(blockerFile, "zqk-test-bin", regStub, nil, RootBuildArtifactOptions{}, time.Now(), rep))

	symDir := t.TempDir()
	require.NoError(t, fileutil.Symlink(blockerFile, filepath.Join(symDir, "sym-art")))
	require.NoError(t, processRootArtifactEntry(symDir, "sym-art", regStub, nil, RootBuildArtifactOptions{}, time.Now(), rep))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(symDir, "dir-art"), paths.DirPerm755))
	require.NoError(t, processRootArtifactEntry(symDir, "dir-art", regStub, nil, RootBuildArtifactOptions{}, time.Now(), rep))
	require.Len(t, rep.Skipped, 2)
	assert.Equal(t, RootArtifactSkipSymlink, rep.Skipped[0].Reason)
	assert.Equal(t, RootArtifactSkipNotRegular, rep.Skipped[1].Reason)

	// stream_chain_tips_gc boundaries: Rel error (relative vs absolute), symlink tipsRoot, ENOTDIR unlink.
	assert.False(t, isUnderStreamChainTipsDir("relative/zqk", "/abs/path"))
	assert.False(t, isOrphanedStreamChainTip("relative/zqk", "/abs/path"))

	symZqk := t.TempDir()
	realTips := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(symZqk, paths.StateDir), paths.DirPerm755))
	require.NoError(t, fileutil.Symlink(realTips, filepath.Join(symZqk, paths.StateDir, paths.StreamChainTipsSubdir)))
	assert.False(t, isOrphanedStreamChainTip(symZqk, filepath.Join(symZqk, paths.StateDir, paths.StreamChainTipsSubdir, "base_metric", "seg.tip")))

	fileStateRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(fileStateRoot, paths.ProjectDataDir, paths.StreamsDir, "base_metric"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fileStateRoot, paths.ProjectDataDir, paths.StateDir), []byte("file"), paths.FilePerm600))
	unlinkStreamChainTipSidecar(filepath.Join(fileStateRoot, paths.ProjectDataDir, paths.StreamsDir, "base_metric", "seg_001.jsonl"))
}

func TestStreamCompaction_ErrorAndResidualBranches(t *testing.T) {
	// collectMetricStreamCandidates skips protected path inside compactable kind (/locks/).
	streamsDir := t.TempDir()
	lockedDir := filepath.Join(streamsDir, "base_metric", "locks")
	require.NoError(t, fileutil.MkdirAll(lockedDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(lockedDir, "seg_001.jsonl"), []byte("{\"a\":1}\n"), paths.FilePerm600))
	cands, _, err := collectMetricStreamCandidates(streamsDir, nil)
	require.NoError(t, err)
	assert.Empty(t, cands)

	// compactMetricStreams non-IsNotExist stat error (parent is file).
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600))
	_, err = compactMetricStreams(filepath.Join(blocker, "streams"), 100, 50, false, nil)
	require.Error(t, err)

	// compactJSONLFileToTailBudget: ReadFile error on directory & origSize <= targetBytes.
	dirTarget := t.TempDir()
	_, _, err = compactJSONLFileToTailBudget(dirTarget, 10, paths.FilePerm600, false, false)
	require.Error(t, err)

	smallFile := filepath.Join(t.TempDir(), "s.jsonl")
	require.NoError(t, fileutil.WriteFile(smallFile, []byte("{\"a\":1}\n"), paths.FilePerm600))
	freed, removed, err := compactJSONLFileToTailBudget(smallFile, 100, paths.FilePerm600, false, false)
	require.NoError(t, err)
	assert.Equal(t, int64(0), freed)
	assert.False(t, removed)

	// Direct calls to compactRemainingProportionally, compactResidualLargestFirst, and enforceDirectoryBudget error paths.
	nonEmptyDir := filepath.Join(t.TempDir(), "nonempty")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(nonEmptyDir, "child"), paths.DirPerm755))
	st := &metricStreamCompactionState{res: &StreamCompactionResult{}, totalBytes: 100, compactedSet: map[string]bool{}}
	require.Error(t, st.compactRemainingProportionally([]metricStreamCandidate{{path: dirTarget, size: 100}}, 100, 50))
	require.Error(t, st.compactResidualLargestFirst([]metricStreamCandidate{{path: smallFile, size: 0}, {path: dirTarget, size: 100}}, 10))
	// enforceDirectoryBudget: availableForMetrics <= 0 with evict error, and proportional error.
	stEvict := &metricStreamCompactionState{res: &StreamCompactionResult{}, totalBytes: 200, compactedSet: map[string]bool{}}
	require.Error(t, stEvict.enforceDirectoryBudget([]metricStreamCandidate{{path: nonEmptyDir, kind: "base_metric", size: 50}}, 100))
	stProp := &metricStreamCompactionState{res: &StreamCompactionResult{}, totalBytes: 100, compactedSet: map[string]bool{}}
	require.Error(t, stProp.enforceDirectoryBudget([]metricStreamCandidate{{path: dirTarget, kind: "base_metric", size: 100}}, 50))
}
