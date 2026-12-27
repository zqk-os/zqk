package scheduler

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeWaitActivityCache(t *testing.T, projectRoot string, entries map[string]*schedulerpkg.ActivityCacheEntry) {
	t.Helper()
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("mkdir cache dir: %v", err)
	}
	data, err := json.Marshal(map[string]any{"entries": entries})
	if err != nil {
		t.Fatalf("marshal activity cache: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cacheDir, "scheduler_activity_cache.json"), data, 0o644); err != nil {
		t.Fatalf("write activity cache: %v", err)
	}
}

// GH #3558: a job without callbacks never appends a scheduler_callback WAL event, so `wait`
// on an already-finished run must resolve from the history store instead of timing out.
func TestSchedulerWait_AlreadyCompletedRunReturnsFromHistory(t *testing.T) {
	const jobID = "SCH-WAIT-HISTORY-001"
	h := setupWaitHarness(t, jobID, "--poll-interval", "20ms", "--timeout", "5s")
	finished := time.Now().Add(-time.Minute).UTC()
	writeWaitActivityCache(t, h.tmpDir, map[string]*schedulerpkg.ActivityCacheEntry{
		jobID: {
			JobID:                  jobID,
			LastRequested:          finished.Add(-2 * time.Second),
			LastStarted:            finished.Add(-time.Second),
			LastCompleted:          finished,
			LastDefinitionRevision: "abc123def456",
		},
	})

	if err := h.cmd.ExecuteContext(h.ctx); err != nil {
		t.Fatalf("expected wait to return for a completed run, got: %v", err)
	}
	output := h.out.String()
	for _, want := range []string{jobID, "Status:       completed", "source: scheduler_history", "definition_revision: abc123def456"} {
		if !strings.Contains(output, want) {
			t.Errorf("expected output to contain %q, got: %s", want, output)
		}
	}
}

func TestHistoryCompletionEvent(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		entry      schedulerpkg.ActivityCacheEntry
		since      time.Time
		wantDone   bool
		wantStatus string
	}{
		{name: "never ran", entry: schedulerpkg.ActivityCacheEntry{}},
		{name: "run in flight", entry: schedulerpkg.ActivityCacheEntry{LastStarted: t0.Add(time.Second), LastCompleted: t0}},
		{name: "finished before trigger", entry: schedulerpkg.ActivityCacheEntry{LastStarted: t0, LastCompleted: t0}, since: t0.Add(time.Second)},
		{name: "completed", entry: schedulerpkg.ActivityCacheEntry{LastStarted: t0, LastCompleted: t0.Add(time.Second)}, since: t0, wantDone: true, wantStatus: "completed"},
		{name: "failed latest", entry: schedulerpkg.ActivityCacheEntry{LastStarted: t0, LastCompleted: t0, LastFailed: t0.Add(time.Second)}, wantDone: true, wantStatus: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ev, done := historyCompletionEvent("SCH-X", &tt.entry, tt.since)
			if done != tt.wantDone {
				t.Fatalf("done = %v, want %v (ev=%+v)", done, tt.wantDone, ev)
			}
			if done && (ev.ToStatus != tt.wantStatus || ev.ID != "SCH-X" || ev.Scope[waitScopeSource] != waitSourceSchedulerHistory) {
				t.Errorf("unexpected event: %+v", ev)
			}
		})
	}
}

func TestWaitHistoryProbe_PendingTriggerIgnoresEarlierRun(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const jobID = "SCH-WAIT-HISTORY-PENDING"
	finished := time.Now().Add(-time.Minute)
	writeWaitActivityCache(t, root, map[string]*schedulerpkg.ActivityCacheEntry{
		jobID: {JobID: jobID, LastStarted: finished.Add(-time.Second), LastCompleted: finished},
	})

	pending := &waitHistoryProbe{projectRoot: root, jobID: jobID, waitStart: time.Now(), pendingAtStart: true}
	if ev, done := pending.probe(); done {
		t.Fatalf("queued trigger must not resolve from an earlier run, got %+v", ev)
	}
	idle := &waitHistoryProbe{projectRoot: root, jobID: jobID, waitStart: time.Now()}
	if _, done := idle.probe(); !done {
		t.Fatal("idle job should resolve from its latest finished run")
	}
	missing := &waitHistoryProbe{projectRoot: root, jobID: "SCH-UNKNOWN", waitStart: time.Now()}
	if _, done := missing.probe(); done {
		t.Fatal("job absent from history must keep waiting")
	}
}

func TestWaitHistoryProbeInterval(t *testing.T) {
	t.Parallel()
	if got := waitHistoryProbeInterval(10 * time.Millisecond); got != minWaitHistoryProbeInterval {
		t.Errorf("short poll interval: got %s, want %s", got, minWaitHistoryProbeInterval)
	}
	if got := waitHistoryProbeInterval(2 * time.Second); got != 2*time.Second {
		t.Errorf("long poll interval: got %s, want 2s", got)
	}
}
