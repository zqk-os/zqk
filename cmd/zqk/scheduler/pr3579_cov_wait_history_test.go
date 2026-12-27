package scheduler

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const pr3579WaitJobID = "SCH-PR3579-WAIT"

func TestJobTriggerPending_MatchesOnlyQueuedJob(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, schedulerpkg.NewJobTriggerQueue(root).EnqueueTriggerRequestWithOrigin(pr3579WaitJobID, schedulerpkg.TriggerOriginCLISubmit))

	pending, err := jobTriggerPending(root, pr3579WaitJobID)
	require.NoError(t, err)
	assert.True(t, pending)

	pending, err = jobTriggerPending(root, "SCH-PR3579-OTHER")
	require.NoError(t, err)
	assert.False(t, pending)

	assert.True(t, newWaitHistoryProbe(root, pr3579WaitJobID, time.Now()).pendingAtStart,
		"a wait that starts behind a queued trigger must ignore runs that finished before it")
}

func TestJobTriggerPending_CorruptQueueIsAnError(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	queueDir := filepath.Join(root, paths.ProjectDataDir, schedulerpkg.TriggerQueueDir)
	require.NoError(t, fileutil.MkdirAll(queueDir, paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(queueDir, schedulerpkg.TriggerQueueFile), []byte("{not json"), paths.FilePerm600))

	pending, err := jobTriggerPending(root, pr3579WaitJobID)
	require.Error(t, err)
	assert.False(t, pending)
	assert.False(t, newWaitHistoryProbe(root, pr3579WaitJobID, time.Now()).pendingAtStart,
		"an unreadable queue must not pin the wait to its start time")
}

func TestWaitHistoryProbe_CorruptHistoryKeepsWaiting(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cacheDir := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir)
	require.NoError(t, fileutil.MkdirAll(cacheDir, paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cacheDir, "scheduler_activity_cache.json"), []byte("{truncated"), paths.FilePerm600))

	probe := &waitHistoryProbe{projectRoot: root, jobID: pr3579WaitJobID, waitStart: time.Now()}
	ev, done := probe.probe()
	assert.False(t, done)
	assert.Nil(t, ev)
}
