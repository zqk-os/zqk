package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingPlan371Writer struct{}

func (failingPlan371Writer) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestPlan371Group12_StewardEnqueueCoordinator_ProfilesAndEdges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	op := datacell.MaintenanceOp{Name: datacell.MaintenanceOpRefreshSummary, Detail: "p371"}

	var nilCoord *StewardEnqueueCoordinator
	require.NoError(t, nilCoord.Enqueue(ctx, op))

	root := t.TempDir()
	light, err := NewLightFileStewardEnqueueCoordinator(root, log)
	require.NoError(t, err)
	require.Equal(t, datacell.ProfileLightFile, light.(*StewardEnqueueCoordinator).Profile)
	require.NoError(t, light.Enqueue(ctx, op))

	data, err := fileutil.ReadFile(datacell.StewardEnqueueJSONLPath(root))
	require.NoError(t, err)
	assert.Contains(t, string(data), "light_file")

	fileAsRoot := filepath.Join(t.TempDir(), "not_a_dir")
	require.NoError(t, fileutil.WriteFile(fileAsRoot, []byte("x"), paths.FilePerm600))
	badCoord, err := NewStreamStewardEnqueueCoordinator(fileAsRoot, log)
	require.NoError(t, err)
	require.Error(t, badCoord.Enqueue(ctx, op))
}

func TestPlan371Group12_StreamingOutputWriter_EdgesAndErrors(t *testing.T) {
	t.Parallel()

	var nilWriter *streamingOutputWriter
	n, err := nilWriter.Write([]byte("abc"))
	assert.NoError(t, err)
	assert.Equal(t, 0, n)
	assert.Equal(t, "", nilWriter.Preview())
	assert.Equal(t, 0, nilWriter.Len())

	zeroTarget := &streamingOutputWriter{}
	n, err = zeroTarget.Write([]byte("abc"))
	assert.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, 0, zeroTarget.Len())
	assert.Equal(t, "", zeroTarget.Preview())

	defaultSized := newStreamingOutputWriter(failingPlan371Writer{}, 0)
	assert.Equal(t, DefaultPreviewBytes, defaultSized.targetSize)
	assert.Equal(t, "", defaultSized.Preview())
	n, err = defaultSized.Write(nil)
	assert.NoError(t, err)
	assert.Equal(t, 0, n)

	n, err = defaultSized.Write([]byte("ring-still-updated"))
	assert.NoError(t, err)
	assert.Equal(t, len("ring-still-updated"), n)
	assert.Equal(t, "ring-still-updated", defaultSized.Preview())
}

func TestPlan371Group12_ReadLastBytesFromFile_Edges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	emptyPath := filepath.Join(dir, "empty.txt")
	require.NoError(t, fileutil.WriteFile(emptyPath, nil, paths.FilePerm600))
	got, err := readLastBytesFromFile(emptyPath, 64)
	require.NoError(t, err)
	assert.Nil(t, got)

	exactPath := filepath.Join(dir, "exact.txt")
	require.NoError(t, fileutil.WriteFile(exactPath, []byte("abcdef"), paths.FilePerm600))
	got, err = readLastBytesFromFile(exactPath, 6)
	require.NoError(t, err)
	assert.Equal(t, []byte("abcdef"), got)

	_, err = readLastBytesFromFile(dir, 10)
	require.Error(t, err)
}

func TestPlan371Group12_ActivityEntryOpenStartedAge_Table(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Hour)

	cases := []struct {
		name    string
		entry   *ActivityCacheEntry
		wantOK  bool
		wantAge time.Duration
	}{
		{"zero_started", &ActivityCacheEntry{}, false, 0},
		{"now_before_started", &ActivityCacheEntry{LastStarted: now.Add(time.Minute)}, false, 0},
		{"failed_at_started", &ActivityCacheEntry{LastStarted: started, LastFailed: started}, false, 0},
		{"failed_after_completed", &ActivityCacheEntry{LastStarted: started, LastCompleted: started.Add(-time.Minute), LastFailed: now}, false, 0},
		{"open_started", &ActivityCacheEntry{LastStarted: started, LastCompleted: started.Add(-time.Minute)}, true, time.Hour},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			age, ok := activityEntryOpenStartedAge(tc.entry, now)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantAge, age)
		})
	}
}

func TestPlan371Group12_StuckDrainThresholdForJob_Table(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		job        *ScheduledJob
		occupied   bool
		staleAfter time.Duration
		want       time.Duration
	}{
		{"non_positive_stale_unoccupied", nil, false, 0, DefaultStuckJobDrainAfter},
		{"occupied_nil_job_default_runtime", nil, true, time.Minute, time.Duration(DefaultMaxRuntimeSeconds) * time.Second},
		{"occupied_short_runtime_uses_stale", &ScheduledJob{MaxRuntimeSeconds: 5}, true, 30 * time.Minute, 30 * time.Minute},
		{"occupied_long_runtime_wins", &ScheduledJob{MaxRuntimeSeconds: 7200}, true, 30 * time.Minute, 2 * time.Hour},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stuckDrainThresholdForJob(tc.job, tc.occupied, tc.staleAfter))
		})
	}
}

func TestPlan371Group12_DrainStuckStartedJobs_ZombieAndStateRegistry(t *testing.T) {
	root, store := prepareHandlersIsolatedTempProject(t)
	s := &Scheduler{
		projectRoot:   root,
		storage:       store,
		jobs:          make(map[string]*ScheduledJob),
		conflictMgr:   &ConflictManager{projectRoot: root, runningJobs: make(map[string]*ScheduledJob)},
		stateRegistry: NewJobStateRegistry(root).(*JobStateRegistry),
	}
	s.forceClearStuckRunning(nil)

	zombieID := "SCH-P371-ZOMBIE-001"
	freshID := "SCH-P371-FRESH-002"
	zombie := &ScheduledJob{ID: zombieID, Running: true}
	s.jobs[zombieID] = zombie
	s.conflictMgr.RegisterRunning(zombie)
	_, err := s.stateRegistry.RegisterExecutionWithLease(zombieID, "exec-zombie-1", os.Getpid(), 300)
	require.NoError(t, err)

	cache := GetGlobalActivityCache().(*ActivityCache)
	require.NoError(t, cache.LoadCache(root))
	now := time.Now().UTC()
	cache.mu.Lock()
	cache.entries[zombieID] = &ActivityCacheEntry{JobID: zombieID, LastStarted: now.Add(-2 * time.Hour)}
	cache.entries[freshID] = &ActivityCacheEntry{JobID: freshID, LastStarted: now.Add(-time.Second)}
	cache.entries[""] = &ActivityCacheEntry{LastStarted: now.Add(-2 * time.Hour)}
	cache.mu.Unlock()
	t.Cleanup(func() {
		cache.mu.Lock()
		delete(cache.entries, zombieID)
		delete(cache.entries, freshID)
		delete(cache.entries, "")
		cache.mu.Unlock()
	})

	drained := s.DrainStuckStartedJobs(nil, 0) //nolint:staticcheck // intentionally testing nil context fallback
	assert.Equal(t, 1, drained)
	assert.False(t, zombie.Running)
	assert.False(t, s.conflictMgr.HasRunningJob(zombieID))

	st, err := s.stateRegistry.GetExecutionState(zombieID)
	require.NoError(t, err)
	assert.Nil(t, st)
	lease, err := s.stateRegistry.GetActiveLease(zombieID)
	require.NoError(t, err)
	assert.Nil(t, lease)
}

func TestPlan371Group12_DrainStuckJobAudit_StorageErrorReturnsFalse(t *testing.T) {
	s := &Scheduler{storage: nil}
	ok := s.drainStuckJobAudit(context.Background(), "SCH-P371-NOSTORE", nil, time.Hour)
	assert.False(t, ok)
}
