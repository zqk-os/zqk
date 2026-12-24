package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

type blockingFallbackTriggerHandler struct {
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
}

func (h *blockingFallbackTriggerHandler) Execute(ctx context.Context, _ *ScheduledJob) error {
	h.startedOnce.Do(func() { close(h.started) })
	select {
	case <-h.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type stubFallbackTriggerHandlerFactory struct {
	HandlerFactoryInterface
	handler JobHandler
}

func (f *stubFallbackTriggerHandlerFactory) CreateHandler(_ *ScheduledJob) JobHandler {
	return f.handler
}

func setupEnvelopeTickDispatchTestScheduler(t *testing.T, jobID string) (*Scheduler, func()) {
	t.Helper()
	env := setupSchedulerCompleteTestEnvironment(t, nil)
	rollbackGlobal := WithGlobalSchedulerRollback()

	storagepkg.BuildPathAliasCacheForProject(env.TestRoot)

	storage := env.Storage.(storagepkg.ObjectStorageProvider)
	sched := NewSchedulerWithProjectRoot(storage, env.SpecLoader, env.LifecycleLoader, env.TestRoot, nil).(*Scheduler)

	createTestJob(t, storage, jobID, JobTypeLifecycleCheck, TriggerTypeManual, "")
	if err := sched.ReloadJobs(context.Background()); err != nil {
		sched.Stop()
		rollbackGlobal()
		env.Cleanup()
		t.Fatalf("reload jobs: %v", err)
	}

	cleanup := func() {
		rollbackGlobal()
		env.Cleanup()
	}
	return sched, cleanup
}

// TestDispatchEnvelopeTickResolvedJobs_onModeTriggersRegisteredJob verifies ENVELOPE_TICK_DISPATCH_MODE=on
// reaches TriggerJob for a resolved allowlisted job_type backed by an enabled scheduler_job (execution depth).
// Uses setupSchedulerCompleteTestEnvironment — do not call t.Parallel (ZQK_TEST_ROOT).
func TestDispatchEnvelopeTickResolvedJobs_onModeTriggersRegisteredJob(t *testing.T) {
	sched, cleanupEnv := setupEnvelopeTickDispatchTestScheduler(t, "SCH-envelope-dispatch-on-test")
	defer cleanupEnv()
	defer sched.Stop()

	envJob := &ScheduledJob{
		ID: "SCH-dce-tick",
		EnvironmentVariables: map[string]string{
			EnvKeyEnvelopeTickDispatchMode: envelopeTickDispatchModeOn,
		},
	}
	out := sched.DispatchEnvelopeTickResolvedJobs(context.Background(), envJob, []string{JobTypeLifecycleCheck})
	if out.Mode != envelopeTickDispatchModeOn {
		t.Fatalf("mode: %#v", out)
	}
	if out.TriggeredOK != 1 || out.TriggerFailed != 0 {
		t.Fatalf("want TriggeredOK=1 TriggerFailed=0; got %#v", out)
	}
}

// TestSchedulerStop_DrainsFallbackTriggerJobBeforeReturn proves that when TriggerJob runs
// via its non-started fallback goroutine, Scheduler.Stop() deterministically blocks until
// the in-flight fallback job exits before returning to teardown.
// Uses setupSchedulerCompleteTestEnvironment — do not call t.Parallel (ZQK_TEST_ROOT).
func TestSchedulerStop_DrainsFallbackTriggerJobBeforeReturn(t *testing.T) {
	const jobID = "SCH-fallback-stop-drain-test"
	sched, cleanupEnv := setupEnvelopeTickDispatchTestScheduler(t, jobID)
	defer cleanupEnv()
	defer sched.Stop()

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseJob := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseJob()

	sched.handlerFactory = &stubFallbackTriggerHandlerFactory{
		HandlerFactoryInterface: sched.handlerFactory,
		handler: &blockingFallbackTriggerHandler{
			started: started,
			release: release,
		},
	}

	if err := sched.TriggerJob(context.Background(), jobID); err != nil {
		t.Fatalf("TriggerJob fallback failed: %v", err)
	}

	startTimeout := time.NewTimer(5 * time.Second)
	defer startTimeout.Stop()
	select {
	case <-started:
	case <-startTimeout.C:
		t.Fatal("timed out waiting for fallback TriggerJob handler to begin executing")
	}

	stopDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test_scheduler_stop_drain", "verify Scheduler.Stop drains fallback TriggerJob").
		WithPreCleanup(func() { close(stopDone) }).
		StartWithContext(t.Context(), func(context.Context) error {
			sched.Stop()
			return nil
		})

	holdTimer := time.NewTimer(50 * time.Millisecond)
	defer holdTimer.Stop()
	select {
	case <-stopDone:
		t.Fatal("Scheduler.Stop() returned while fallback TriggerJob goroutine was still in flight")
	case <-holdTimer.C:
	}

	releaseJob()

	drainTimeout := time.NewTimer(5 * time.Second)
	defer drainTimeout.Stop()
	select {
	case <-stopDone:
	case <-drainTimeout.C:
		t.Fatal("timed out waiting for Scheduler.Stop() to return after releasing fallback TriggerJob")
	}
}
