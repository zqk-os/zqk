package clusterstatus

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBus_Emit_MarshalErrorOnOutOfRangeTimestamp(t *testing.T) {
	t.Parallel()

	bus := NewBus(t.TempDir(), time.Minute)
	badEvt := Event{
		NodeID:    "node-bad-time",
		RootID:    "root-bad-time",
		JobID:     "job-bad-time",
		TaskID:    "task-bad-time",
		Phase:     PhaseRunning,
		Progress:  0.5,
		UpdatedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	err := bus.Emit(badEvt)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal cluster status event")

	_, phase, latestErr := bus.Latest(Watch{
		RootID: badEvt.RootID,
		JobID:  badEvt.JobID,
		TaskID: badEvt.TaskID,
	})
	require.NoError(t, latestErr)
	assert.Equal(t, PhaseStale, phase)
}

func TestBus_Emit_InitializesNilLatestMap(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "nested", "events.jsonl")
	bus := &Bus{
		path: logPath,
		ttl:  time.Minute,
	}

	err := bus.Emit(Event{
		NodeID:   "node-init",
		RootID:   "root-init",
		JobID:    "job-init",
		TaskID:   "task-init",
		Phase:    PhaseSucceeded,
		Progress: 1.0,
	})
	require.NoError(t, err)

	evt, phase, latestErr := bus.Latest(Watch{
		RootID: "root-init",
		JobID:  "job-init",
		TaskID: "task-init",
	})
	require.NoError(t, latestErr)
	assert.Equal(t, PhaseSucceeded, phase)
	assert.Equal(t, "node-init", evt.NodeID)

	dec := bus.Decide(Watch{RootID: "root-init", JobID: "job-init", TaskID: "task-init"})
	assert.True(t, dec.AllowForward)
	assert.Equal(t, PhaseSucceeded, dec.Phase)

	raw, readErr := fileutil.ReadFile(logPath)
	require.NoError(t, readErr)
	assert.Contains(t, string(raw), "node-init")
}

func TestBus_Emit_WriteErrorOnFailingSink(t *testing.T) {
	t.Parallel()

	var targetPath string
	if runtime.GOOS == "linux" {
		targetPath = "/dev/full"
	} else {
		r, w, err := os.Pipe()
		require.NoError(t, err)
		require.NoError(t, r.Close())
		t.Cleanup(func() {
			assert.NoError(t, w.Close())
		})
		targetPath = filepath.Join("/dev/fd", strconv.FormatUint(uint64(w.Fd()), 10))
	}

	_, statErr := fileutil.Stat(targetPath)
	require.NoError(t, statErr)

	bus := &Bus{
		path: targetPath,
		ttl:  time.Minute,
	}

	emitErr := bus.Emit(Event{
		NodeID: "node-pipe",
		RootID: "root-pipe",
		JobID:  "job-pipe",
		Phase:  PhaseRunning,
	})
	require.Error(t, emitErr)
	assert.Contains(t, emitErr.Error(), "write cluster status log")
}

func TestBus_LatestAndDecide_TTLFallbackAndTaskIsolation(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "events.jsonl")
	bus := &Bus{
		latest: make(map[watchKey]Event),
		path:   logPath,
		ttl:    0,
	}

	now := time.Now().UTC()
	require.NoError(t, bus.Emit(Event{
		NodeID:    "n1",
		RootID:    "r1",
		JobID:     "j1",
		TaskID:    "t-fresh",
		Phase:     PhaseSucceeded,
		UpdatedAt: now.Add(-10 * time.Second),
	}))
	require.NoError(t, bus.Emit(Event{
		NodeID:    "n1",
		RootID:    "r1",
		JobID:     "j1",
		TaskID:    "t-old",
		Phase:     PhaseSucceeded,
		UpdatedAt: now.Add(-DefaultTTL - time.Second),
	}))

	// Both watch TTL and bus TTL <= 0 fall back to DefaultTTL.
	decFresh := bus.Decide(Watch{RootID: "r1", JobID: "j1", TaskID: "t-fresh"})
	assert.True(t, decFresh.AllowForward)
	assert.Equal(t, PhaseSucceeded, decFresh.Phase)

	decOld := bus.Decide(Watch{RootID: "r1", JobID: "j1", TaskID: "t-old"})
	assert.False(t, decOld.AllowForward)
	assert.Equal(t, PhaseStale, decOld.Phase)

	// Watch TTL overrides DefaultTTL to enforce stricter freshness.
	decStrict := bus.Decide(Watch{RootID: "r1", JobID: "j1", TaskID: "t-fresh", TTL: time.Second})
	assert.False(t, decStrict.AllowForward)
	assert.Equal(t, PhaseStale, decStrict.Phase)
}
