package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/scheduler/transceiver"
	"github.com/zqk-os/zqk/pkg/scheduler/transceiver/types"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// cov85DeadPID exceeds the maximum PID on Linux (4194304) and Darwin (99999).
const cov85DeadPID = 999999999

// cov85StateRegistry overrides only the registry methods the tests exercise; any other
// call hits the nil embedded interface and panics, flagging unexpected interactions.
type cov85StateRegistry struct {
	JobStateRegistryInterface
	flatN, bucketN     int
	flatErr, bucketErr error
	bucketCalls        int
	inProgress         []*JobExecutionState
	listErr            error
	completed          []string
	staleAge           time.Duration
}

func (r *cov85StateRegistry) MigrateLegacyFlatStateFilesBestEffort() (int, error) {
	return r.flatN, r.flatErr
}

func (r *cov85StateRegistry) MigrateUnbucketedJobStateDirsBestEffort() (int, error) {
	r.bucketCalls++
	return r.bucketN, r.bucketErr
}

func (r *cov85StateRegistry) ListInProgress() ([]*JobExecutionState, error) {
	return r.inProgress, r.listErr
}

func (r *cov85StateRegistry) CompleteExecution(jobID, executionID, result string) error {
	r.completed = append(r.completed, jobID+"/"+executionID+"/"+result)
	return nil
}

func (r *cov85StateRegistry) CleanStaleLocks(staleAge time.Duration) (int, error) {
	r.staleAge = staleAge
	return 2, nil
}

func newCov85Scheduler(reg JobStateRegistryInterface) *Scheduler {
	return &Scheduler{logger: logging.GetLoggerFromProfile("test"), stateRegistry: reg}
}

func TestCov85ScheduledJob_NilReceiverGuards(t *testing.T) {
	t.Parallel()
	var j *ScheduledJob
	if j.IsRunning() {
		t.Error("nil job must not report running")
	}
	if snap := j.SnapshotRunningState(); snap.Running || snap.Ctx != nil || snap.Cancel != nil {
		t.Errorf("nil job snapshot = %+v, want zero value", snap)
	}
	j.BindExecutionContext(context.Background(), func() {})
	j.ClearExecutionContext()
	if j.cloneSnapshot() != nil {
		t.Error("nil job clone must be nil")
	}
	if j.ExecutionCancel() != nil {
		t.Error("nil job must not expose a cancel func")
	}
}

func TestCov85ScheduledJob_CloneSnapshotIsolatesEnvironment(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orig := &ScheduledJob{ID: "SCH-cov85-clone", Running: true, EnvironmentVariables: map[string]string{"A": "1"}}
	orig.BindExecutionContext(ctx, cancel)

	clone := orig.cloneSnapshot()
	clone.EnvironmentVariables["A"] = "2"
	clone.EnvironmentVariables["B"] = "3"
	if orig.EnvironmentVariables["A"] != "1" || len(orig.EnvironmentVariables) != 1 {
		t.Fatalf("clone mutated original env: %v", orig.EnvironmentVariables)
	}
	if clone.ID != orig.ID || !clone.IsRunning() || clone.ExecutionCancel() == nil {
		t.Fatalf("clone lost identity or running state: %+v", clone.SnapshotRunningState())
	}
	if (&ScheduledJob{}).cloneSnapshot().EnvironmentVariables != nil {
		t.Fatal("nil environment must stay nil in the clone")
	}
}

func TestCov85Scheduler_NilAndIdleAccessors(t *testing.T) {
	t.Parallel()
	var nilSched *Scheduler
	nilSched.startCronOnce()
	if got := nilSched.getDispatchDropRetryCount("SCH-x"); got != 0 {
		t.Fatalf("nil scheduler retry count = %d, want 0", got)
	}

	s := newCov85Scheduler(nil)
	if !s.GetLastActivity().IsZero() {
		t.Fatal("fresh scheduler must report zero last activity")
	}
	s.TouchActivity()
	if s.GetLastActivity().IsZero() {
		t.Fatal("TouchActivity must record a timestamp")
	}

	if _, _, err := (&Scheduler{running: true}).acquireStartLock(); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("acquireStartLock on running scheduler: got %v, want already running", err)
	}
}

func TestCov85Scheduler_EmitTriggerQueueEventDropsUnencodable(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	s := newCov85Scheduler(nil)
	s.SetTriggerQueueEventWriter(&buf)

	s.EmitTriggerQueueEvent(nil)
	s.EmitTriggerQueueEvent(map[string]any{"bad": make(chan int)})
	if buf.Len() != 0 {
		t.Fatalf("nil or unencodable events must not be written, got %q", buf.String())
	}

	s.EmitTriggerQueueEvent(map[string]any{"job_id": "SCH-cov85"})
	var got map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &got); err != nil {
		t.Fatalf("emitted line is not JSON: %v", err)
	}
	if got["event_type"] != "trigger_queue" || got["timestamp"] == nil || got["job_id"] != "SCH-cov85" {
		t.Fatalf("emitted event = %#v, want defaults stamped", got)
	}
}

func TestCov85GetPackageConcurrencyMaxWait_EnvOverride(t *testing.T) {
	key := zqkenv.SchedulerPackageConcurrencyMaxWait().Key
	cases := map[string]time.Duration{
		"750ms":   750 * time.Millisecond,
		"0s":      0,
		"-1s":     defaultPackageConcurrencyMaxWait,
		"garbage": defaultPackageConcurrencyMaxWait,
	}
	for raw, want := range cases {
		t.Setenv(key, raw)
		if got := getPackageConcurrencyMaxWait(); got != want {
			t.Errorf("%s=%q: got %v, want %v", key, raw, got, want)
		}
	}
}

func TestCov85Scheduler_CleanStaleLocksDefaultsAndRegistry(t *testing.T) {
	t.Parallel()
	if n, err := newCov85Scheduler(nil).CleanStaleLocks(time.Minute); n != 0 || err != nil {
		t.Fatalf("no project root: got (%d, %v), want (0, nil)", n, err)
	}
	reg := &cov85StateRegistry{}
	s := newCov85Scheduler(reg)
	s.projectRoot = t.TempDir()
	n, err := s.CleanStaleLocks(0)
	if err != nil || n != 2 {
		t.Fatalf("CleanStaleLocks = (%d, %v), want registry count 2", n, err)
	}
	if reg.staleAge != 5*time.Minute {
		t.Fatalf("non-positive threshold must default to 5m, registry saw %v", reg.staleAge)
	}
}

func TestCov85Scheduler_RunLegacyStateMigrationShortCircuits(t *testing.T) {
	t.Parallel()
	flatFail := &cov85StateRegistry{flatErr: errors.New("flat migrate failed")}
	newCov85Scheduler(flatFail).runLegacyStateMigration(flatFail, "/tmp/cov85")
	if flatFail.bucketCalls != 0 {
		t.Fatal("bucket migration must not run after flat migration fails")
	}

	bucketFail := &cov85StateRegistry{flatN: 1, bucketErr: errors.New("bucket migrate failed")}
	newCov85Scheduler(bucketFail).runLegacyStateMigration(bucketFail, "/tmp/cov85")
	both := &cov85StateRegistry{flatN: 3, bucketN: 2}
	newCov85Scheduler(both).runLegacyStateMigration(both, "/tmp/cov85")
	if bucketFail.bucketCalls != 1 || both.bucketCalls != 1 {
		t.Fatalf("bucket migration calls = %d/%d, want 1/1", bucketFail.bucketCalls, both.bucketCalls)
	}
}

func TestCov85Scheduler_ReconcileOrphanedInProgressOnlyDeadOwners(t *testing.T) {
	t.Parallel()
	var nilSched *Scheduler
	if got := nilSched.reconcileOrphanedInProgressStatesOnStart(); got != 0 {
		t.Fatalf("nil scheduler reconciled %d", got)
	}
	reg := &cov85StateRegistry{inProgress: []*JobExecutionState{
		nil,
		{JobID: "SCH-done", ExecutionID: "e0", State: "completed", ProcessID: cov85DeadPID},
		{JobID: "SCH-nopid", ExecutionID: "e1", State: jobExecutionStateInProgress},
		{JobID: "SCH-self", ExecutionID: "e2", State: jobExecutionStateInProgress, ProcessID: os.Getpid()},
		{JobID: "SCH-parent", ExecutionID: "e3", State: jobExecutionStateInProgress, ProcessID: os.Getppid()},
		{JobID: "SCH-dead", ExecutionID: "e4", State: jobExecutionStateInProgress, ProcessID: cov85DeadPID},
	}}
	if got := newCov85Scheduler(reg).reconcileOrphanedInProgressStatesOnStart(); got != 1 {
		t.Fatalf("reconciled %d, want 1", got)
	}
	if len(reg.completed) != 1 || reg.completed[0] != "SCH-dead/e4/failed_stale_orphan" {
		t.Fatalf("completed = %v, want only the dead owner", reg.completed)
	}
	listFail := &cov85StateRegistry{listErr: errors.New("list failed")}
	if got := newCov85Scheduler(listFail).reconcileOrphanedInProgressStatesOnStart(); got != 0 {
		t.Fatalf("list failure reconciled %d, want 0", got)
	}
}

func TestCov85RunWrapperHandler_BindSchedulerAndRouteAsync(t *testing.T) {
	t.Parallel()
	s := newCov85Scheduler(nil)
	h := &RunWrapperHandler{logger: logging.GetLoggerFromProfile("test")}
	h.BindScheduler(s)
	if h.scheduler != s {
		t.Fatal("BindScheduler must wire the owning scheduler")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	router := transceiver.NewRouterWithDefaults(h.logger)
	h.asyncRouter = transceiver.NewAsyncRouter(ctx, router, 1, 4, h.logger)
	h.routeAsync(ctx, types.Message{EventType: "scheduler_job_completed", Metadata: map[string]string{"job_id": "SCH-cov85"}})
	h.routeAsync(ctx, types.Message{EventType: "scheduler_job_started"})
	if q := h.asyncRouter.GetQueueSize(); q != 0 {
		t.Fatalf("unstarted router must not enqueue, queue size %d", q)
	}
}
