package whatsnext

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestKernelAmbience_SymlinkAppleDoubleAndBlankRootGuards(t *testing.T) {
	t.Parallel()

	// Blank projectRoot must be a safe no-op for EnrichMetricsRollup and EnrichStrategicAlignment.
	ambBlank := &KernelAmbience{}
	EnrichMetricsRollup(ambBlank, "")
	EnrichMetricsRollup(ambBlank, "   ")
	assert.Nil(t, ambBlank.MetricsRollup)
	EnrichStrategicAlignment(ambBlank, "")
	EnrichStrategicAlignment(ambBlank, "   ")
	assert.Nil(t, ambBlank.StrategicAlignment)

	tmpDir := t.TempDir()

	// 1. Symlinked system-check.json must be ignored by loadKernelAmbienceAt.
	logsDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.MkdirAll(logsDir, paths.DirPerm755))
	outsideCheck := filepath.Join(tmpDir, "outside_check.json")
	require.NoError(t, fileutil.WriteFile(outsideCheck, []byte(`{"summary":{"total_objects":42}}`), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideCheck, filepath.Join(logsDir, "system-check.json")))
	amb := loadKernelAmbienceAt(tmpDir, time.Now().UTC())
	assert.False(t, amb.Available, "symlinked system-check.json must not be loaded")

	// 2. Symlinked metrics-rollup.json must be ignored by EnrichMetricsRollup.
	ambientDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.StateDir, "ambient")
	require.NoError(t, fileutil.MkdirAll(ambientDir, paths.DirPerm755))
	outsideMetrics := filepath.Join(tmpDir, "outside_metrics.json")
	require.NoError(t, fileutil.WriteFile(outsideMetrics, []byte(`{"command_errors":7}`), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideMetrics, filepath.Join(ambientDir, "metrics-rollup.json")))
	EnrichMetricsRollup(&amb, tmpDir)
	assert.Nil(t, amb.MetricsRollup)

	// 3. Symlinked align-latest.json must be ignored by EnrichStrategicAlignment.
	outsideAlign := filepath.Join(tmpDir, "outside_align.json")
	require.NoError(t, fileutil.WriteFile(outsideAlign, []byte(`{"alignment_score":99}`), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideAlign, filepath.Join(tmpDir, paths.ProjectDataDir, AlignLatestRelativePath)))
	EnrichStrategicAlignment(&amb, tmpDir)
	require.NotNil(t, amb.StrategicAlignment)
	assert.False(t, amb.StrategicAlignment.Available)

	// 4. Symlinked scheduler_job.yaml must be ignored by EnrichStaleSpecs.
	specDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.SpecsSubdir, "objects", "kernel")
	require.NoError(t, fileutil.MkdirAll(specDir, paths.DirPerm755))
	outsideSpec := filepath.Join(tmpDir, "outside_spec.yaml")
	require.NoError(t, fileutil.WriteFile(outsideSpec, []byte("kind: scheduler_job\n"), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideSpec, filepath.Join(specDir, "scheduler_job.yaml")))
	EnrichStaleSpecs(&amb, tmpDir)
	assert.False(t, amb.SyncSpecsNeeded)

	// 5. AppleDouble and symlink lock files must be ignored by enrichStaleDaemonsWithBinModTime.
	locksDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	require.NoError(t, fileutil.MkdirAll(locksDir, paths.DirPerm755))
	appleDoubleLock := filepath.Join(locksDir, "._scheduler.lock")
	require.NoError(t, fileutil.WriteFile(appleDoubleLock, []byte("daemon=scheduler\n"), paths.FilePerm600))
	outsideLock := filepath.Join(tmpDir, "outside.lock")
	require.NoError(t, fileutil.WriteFile(outsideLock, []byte("daemon=steward\n"), paths.FilePerm600))
	require.NoError(t, os.Symlink(outsideLock, filepath.Join(locksDir, "steward.lock")))

	futureBinTime := time.Now().UTC().Add(1 * time.Hour)
	enrichStaleDaemonsWithBinModTime(&amb, tmpDir, futureBinTime)
	assert.Empty(t, amb.StaleDaemons, "AppleDouble and symlink lock files must not be reported as stale daemons")
}
