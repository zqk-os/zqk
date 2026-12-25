package congruence

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/operational"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func chmodWithCleanup(t *testing.T, target string, mode, restore os.FileMode) {
	t.Helper()
	require.NoError(t, os.Chmod(target, mode))
	t.Cleanup(func() {
		if restoreErr := os.Chmod(target, restore); restoreErr != nil {
			t.Logf("cleanup chmod %s: %v", target, restoreErr)
		}
	})
}

func setupIsolatedGoalProject(t *testing.T, goalID string) (string, string, storage.ObjectStorageProvider) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: true,
		Kind:                     "congruence_boundary",
	})
	root, err := filepath.EvalSymlinks(proj.Root)
	require.NoError(t, err)
	goalsDir := filepath.Join(datacell.ProcessPrimaryDir(root), "goals")
	require.NoError(t, fileutil.MkdirAll(goalsDir, paths.DirPerm750))
	goalFile := filepath.Join(goalsDir, goalID+".yaml")
	require.NoError(t, fileutil.WriteFile(goalFile, []byte("id: "+goalID+"\nkind: goal\n"), paths.FilePerm600))
	return root, goalFile, proj.FileStorage
}

func TestGatherProcessIntegrity_ErrorAndUnreadableBranches(t *testing.T) {
	// 1. Process path is a regular file: Stat succeeds, ReadDir returns ENOTDIR.
	rootFileProc := t.TempDir()
	processPath := datacell.ProcessPrimaryDir(rootFileProc)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(processPath), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(processPath, []byte("not-a-dir"), paths.FilePerm600))
	integrity := GatherProcessIntegrity(rootFileProc, nil)
	assert.Empty(t, integrity.UnknownDirs)
	assert.Empty(t, integrity.FilesAtRoot)

	// 2. Unreadable subdirectory inside process dir exercises Walk error logging.
	if os.Geteuid() != 0 {
		rootPerm := t.TempDir()
		unreadable := filepath.Join(datacell.ProcessPrimaryDir(rootPerm), "goals", "locked")
		require.NoError(t, fileutil.MkdirAll(unreadable, paths.DirPerm750))
		chmodWithCleanup(t, unreadable, 0o000, paths.DirPerm750)
		permIntegrity := GatherProcessIntegrity(rootPerm, nil)
		assert.Empty(t, permIntegrity.UnmanagedFiles)
	}
}

func TestGatherObjectCountByKindForReport_NilCtxCacheMissAndHVCache(t *testing.T) {
	root, goalFile, sp := setupIsolatedGoalProject(t, "GOAL-HV-1")

	// 1. Nil context with missing object-id cache exercises ctx-nil default and cache-miss return.
	objectidcache.GetGlobalObjectIDCache().ClearInMemoryCache(root)
	assert.Nil(t, GatherObjectCountByKindForReport(nilContext, root, sp, false))

	// 2. Canceled context exercises EnsureHighVolumeEventCacheReady error logging without blocking.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	storage.GetGlobalHighVolumeEventCache().InvalidateForProject(root)
	assert.Nil(t, GatherObjectCountByKindForReport(canceledCtx, root, sp, false))

	// 3. Populated object-id cache AND populated HighVolumeEventCache exercises stream-kind count override.
	seedSingleGoalCache(t, root, "GOAL-HV-1", goalFile)

	hvCache := storage.GetGlobalHighVolumeEventCache()
	hvCache.Set(&storage.HighVolumeEventCacheEntry{
		ID:        "AUD-HV-1",
		Kind:      objects.KindAuditEvent,
		CreatedAt: time.Now().UTC(),
		Exists:    true,
	})
	require.NoError(t, hvCache.SaveCache(root))
	_, err := hvCache.LoadCache(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		hvCache.InvalidateForProject(root)
	})

	got := GatherObjectCountByKindForReport(context.Background(), root, sp, false)
	require.NotNil(t, got)
	assert.Equal(t, 1, got[objects.KindGoal])
	assert.Equal(t, 1, got[objects.KindAuditEvent])
}

func TestMetricsRecording_AppendFailuresNilChildAndPruneErrors(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")

	// Blocking file at .zqk/metrics forces TimeSeriesWriter.Append (EnsureDir) to fail across all 3 recorders.
	rootBlocked := t.TempDir()
	metricsBase := filepath.Join(rootBlocked, paths.ProjectDataDir, paths.MetricsDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(metricsBase), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(metricsBase, []byte("blocker"), paths.FilePerm600))

	report := &operational.CongruenceReport{
		GeneratedAt:       time.Now().UTC(),
		ProjectRoot:       rootBlocked,
		ObjectCountByKind: map[string]int{objects.KindGoal: 3},
	}
	RecordObjectVolumeMetrics(rootBlocked, report, logger, 7)
	RecordStreamVolumeMetrics(rootBlocked, logger, 7)

	snap := &operational.FilesystemProjectSnapshot{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		TotalFiles:  10,
		TotalBytes:  100,
		ZqkByChild: map[string]*operational.FilesystemBucketStats{
			"nil_entry": nil,
			"process":   {Files: 4, Bytes: 40},
		},
	}
	RecordFilesystemSnapshotMetrics(rootBlocked, snap, logger, 7)

	// PruneObjectVolumeChunks: ReadDir error on regular file, AppleDouble skip, and Remove failure on read-only dir.
	PruneObjectVolumeChunks(metricsBase, 7, logger)

	chunkDir := filepath.Join(t.TempDir(), "chunks")
	require.NoError(t, fileutil.MkdirAll(chunkDir, paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(chunkDir, "._sidecar.chunk"), []byte("ad"), paths.FilePerm600))
	oldChunk := filepath.Join(chunkDir, "stale.chunk")
	require.NoError(t, fileutil.WriteFile(oldChunk, []byte("old"), paths.FilePerm600))
	oldTime := time.Now().UTC().AddDate(0, 0, -40)
	require.NoError(t, os.Chtimes(oldChunk, oldTime, oldTime))

	if os.Geteuid() != 0 {
		chmodWithCleanup(t, chunkDir, 0o555, paths.DirPerm750)
		PruneObjectVolumeChunks(chunkDir, 7, logger)
		_, statErr := os.Stat(oldChunk)
		assert.NoError(t, statErr, "stale chunk remains when dir is read-only")
	}
}

func TestReportWriting_ErrorPathsAndTieBreakerSorting(t *testing.T) {
	tmpDir := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")
	report := &operational.CongruenceReport{
		GeneratedAt: time.Now().UTC(),
		ProjectRoot: tmpDir,
		TotalDisk:   1,
		TotalObject: 1,
	}

	err := WriteReportFile(filepath.Join(tmpDir, "missing", "report.txt"), report, CacheStatus{}, ProcessIntegrity{}, nil)
	assert.Error(t, err)

	txtPath := filepath.Join(tmpDir, "ties.txt")
	f, err := fileutil.Create(txtPath)
	require.NoError(t, err)
	writeFilesystemSnapshotSection(f, nil)
	tieSnap := &operational.FilesystemProjectSnapshot{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		ByTopLevel: map[string]*operational.FilesystemBucketStats{
			"b_bucket": {Files: 10, Bytes: 100},
			"a_bucket": {Files: 10, Bytes: 200},
		},
		ZqkByChild: map[string]*operational.FilesystemBucketStats{
			"z_child": {Files: 5, Bytes: 50},
			"a_child": {Files: 5, Bytes: 60},
		},
	}
	writeFilesystemSnapshotSection(f, tieSnap)
	require.NoError(t, f.Close())

	blockingFile := filepath.Join(tmpDir, "not_a_dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm600))
	UpdateReportsIndex(blockingFile, filepath.Join(tmpDir, "r.json"), report, logger)
	WriteDashboardSnapshot(blockingFile, report, logger, nil)
}

func TestPrepareReportPathsAndRetentionConfigBranches(t *testing.T) {
	root := t.TempDir()
	reportDir, textPath, jsonPath, err := prepareReportPaths(root, Options{})
	require.NoError(t, err)
	assert.NotEmpty(t, reportDir)
	assert.Equal(t, ReportExtTXT, filepath.Ext(textPath))
	assert.Equal(t, ReportExtJSON, filepath.Ext(jsonPath))

	_, textOut, jsonOut, err := prepareReportPaths(root, Options{OutputPath: filepath.Join(root, "report.out")})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "report.out"), textOut)
	assert.Equal(t, filepath.Join(root, "report.out.json"), jsonOut)

	blockedRoot := t.TempDir()
	logsPath := filepath.Join(blockedRoot, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(logsPath), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(logsPath, []byte("blocker"), paths.FilePerm600))
	_, _, _, err = prepareReportPaths(blockedRoot, Options{})
	assert.Error(t, err)

	cfg := config.Get()
	orig := cfg.Maintenance.MetricsChunkRetentionDays
	t.Cleanup(func() {
		cfg.Maintenance.MetricsChunkRetentionDays = orig
	})
	overMax := MaxMetricsChunkRetentionDays + 50
	cfg.Maintenance.MetricsChunkRetentionDays = &overMax
	assert.Equal(t, MaxMetricsChunkRetentionDays, ResolveMetricsChunkRetentionDays(0))

	nonPositive := -1
	cfg.Maintenance.MetricsChunkRetentionDays = &nonPositive
	assert.Equal(t, DefaultMetricsChunkRetentionDays, ResolveMetricsChunkRetentionDays(0))
}

func TestRunCongruence_StaleCacheRetryAndAlertEmit(t *testing.T) {
	root, goalFile, sp := setupIsolatedGoalProject(t, "GOAL-1")

	// Two cache entries pointing to the same existing file survive ValidateAndCleanStale,
	// making TotalObject (2) > TotalDisk (1) so executeCongruenceAnalysis runs the no-cache retry branch.
	objCache := objectidcache.GetGlobalObjectIDCache()
	objCache.ClearInMemoryCache(root)
	for _, id := range []string{"GOAL-1", "GOAL-DUP-PHANTOM"} {
		objCache.Set(id, &objectidcache.ObjectIDCacheEntry{
			ID:       id,
			Kind:     objects.KindGoal,
			FilePath: goalFile,
			MTime:    time.Now(),
			Exists:   true,
		})
	}
	require.NoError(t, objCache.SaveCache(root))

	// Stray file triggers alerts so maybeEmitAlertEvent executes its background goroutine;
	// out.json directory forces WriteReportJSON to log a non-fatal debug error.
	require.NoError(t, fileutil.WriteFile(filepath.Join(datacell.ProcessPrimaryDir(root), "stray.txt"), []byte("x"), paths.FilePerm600))
	txtOut := filepath.Join(root, "out.txt")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "out.json"), paths.DirPerm750))

	res, err := RunCongruence(context.Background(), root, sp, nil, Options{
		OutputPath:      txtOut,
		IncludeInternal: true,
		EmitEvents:      true,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.FileExists(t, txtOut)
}

func seedSingleGoalCache(t *testing.T, root, goalID, goalFile string) {
	t.Helper()
	objCache := objectidcache.GetGlobalObjectIDCache()
	objCache.ClearInMemoryCache(root)
	objCache.Set(goalID, &objectidcache.ObjectIDCacheEntry{
		ID:       goalID,
		Kind:     objects.KindGoal,
		FilePath: goalFile,
		MTime:    time.Now(),
		Exists:   true,
	})
	require.NoError(t, objCache.SaveCache(root))
}

func TestRunCongruence_FailurePathsAndAlerts(t *testing.T) {
	// 1. Missing .zqk/process triggers executeCongruenceAnalysis error.
	emptyRoot := t.TempDir()
	_, err := RunCongruence(context.Background(), emptyRoot, nil, nil, Options{})
	assert.Error(t, err)

	// 2. prepareReportPaths failure inside RunCongruence.
	rootLogs, goalFile1, sp1 := setupIsolatedGoalProject(t, "GOAL-LOGS-1")
	seedSingleGoalCache(t, rootLogs, "GOAL-LOGS-1", goalFile1)
	logsBlocker := filepath.Join(rootLogs, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.RemoveAll(logsBlocker))
	require.NoError(t, fileutil.WriteFile(logsBlocker, []byte("blocker"), paths.FilePerm600))
	_, err = RunCongruence(context.Background(), rootLogs, sp1, nil, Options{})
	assert.Error(t, err)

	// 3. WriteReportFile failure inside RunCongruence.
	rootBadOut, goalFile2, sp2 := setupIsolatedGoalProject(t, "GOAL-OUT-1")
	seedSingleGoalCache(t, rootBadOut, "GOAL-OUT-1", goalFile2)
	_, err = RunCongruence(context.Background(), rootBadOut, sp2, nil, Options{
		OutputPath: filepath.Join(rootBadOut, "no-such-dir", "report.txt"),
	})
	assert.Error(t, err)

	// 4. captureFilesystemSnapshot logs warning when RunFilesystemProjectSnapshot returns an error.
	snap := captureFilesystemSnapshot(context.Background(), filepath.Join(emptyRoot, "nonexistent"), Options{
		IncludeFilesystemSnapshot:  true,
		FilesystemSnapshotScopeStr: "full",
	})
	assert.Nil(t, snap)

	// 5. maybeEmitAlertEvent and EmitCongruenceAlertEvent with nil ctx.
	logger := logging.GetLoggerFromProfile("system")
	report := &operational.CongruenceReport{
		GeneratedAt: time.Now().UTC(),
		ProjectRoot: emptyRoot,
		Alerts:      []string{"alert"},
	}
	var wg sync.WaitGroup
	maybeEmitAlertEvent(context.Background(), &wg, emptyRoot, sp2, report, logger, true)
	wg.Wait()
	EmitCongruenceAlertEvent(nilContext, emptyRoot, sp2, report, logger)
}
