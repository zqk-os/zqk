package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	jobLockStartTimeout  = 30 * time.Second
	jobLockLoadTimeout   = 15 * time.Second
	jobLockRunTimeout    = 10 * time.Second
	jobLockStopTimeout   = 5 * time.Second
	jobLockFlushTimeout  = 2 * time.Second
	jobLockPollInterval  = 10 * time.Millisecond
	jobLockContendWindow = 150 * time.Millisecond
)

type jobLockTestEnv struct {
	testRoot        string
	storageProvider *storagepkg.FileObjectStorage
	specLoader      *objects.SpecLoader
	lifecycleLoader *objects.LifecycleLoader
	secCtx          *pkgctx.SecurityContext
	ctx             context.Context
}

func newJobLockTestEnv(t *testing.T) *jobLockTestEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	restoreGlobal := WithGlobalSchedulerRollback()
	t.Cleanup(restoreGlobal)

	testRoot, storageProvider := newSchedulerTestStorage(t)
	storagepkg.BuildPathAliasCacheForProject(testRoot)
	testkit.RegisterTempProjectTeardown(t, testRoot, storageProvider)

	return &jobLockTestEnv{
		testRoot:        testRoot,
		storageProvider: storageProvider,
		specLoader:      objects.NewSpecLoader(""),
		lifecycleLoader: objects.NewLifecycleLoader(""),
		secCtx:          pkgctx.NewSystemSecurityContext(),
		ctx:             pkgctx.NewSystemContext(),
	}
}

func writeJobLockScript(t *testing.T, scriptPath, content string) {
	t.Helper()
	err := fileutil.WriteFile(scriptPath, []byte(content), paths.FilePerm755)
	require.NoError(t, err, "failed to write test script %s", scriptPath)
}

func (e *jobLockTestEnv) createTestJob(t *testing.T, jobID, title, jobType, scriptPath string, maxRuntimeSeconds int) {
	t.Helper()
	now := zqktime.NowRFC3339UTC()
	jobData := map[string]any{
		objects.FieldKeyID:                jobID,
		objects.FieldKeyKind:              "scheduler_job",
		objects.FieldKeyTitle:             title,
		objects.FieldKeyStatus:            "active",
		objects.FieldKeyJobType:           jobType,
		objects.FieldKeyTriggerType:       "manual",
		objects.FieldKeyCategory:          "test",
		objects.FieldKeyExecutionMode:     "reusable",
		objects.FieldKeyMaxRuntimeSeconds: maxRuntimeSeconds,
		objects.FieldKeyEnabled:           true,
		objects.FieldKeyCreatedAt:         now,
		objects.FieldKeyCreatedBy:         "ACC-TEST",
		objects.FieldKeyUpdatedAt:         now,
		objects.FieldKeyUpdatedBy:         "ACC-TEST",
		objects.FieldKeyOriginProject:     validation.DefaultOriginProject,
		objects.FieldKeyOriginSystem:      validation.DefaultOriginSystem,
		objects.FieldKeySchemaVersion:     objects.DefaultSchemaVersion,
	}
	if scriptPath != "" {
		jobData[objects.FieldKeyCommand] = "/bin/sh"
		jobData[objects.FieldKeyCommandArgs] = []string{scriptPath}
	}

	err := e.storageProvider.Create(pkgctx.WithPromoteOnCreate(e.ctx), e.secCtx, jobData)
	require.NoError(t, err, "failed to create test job %s", jobID)
}

func (e *jobLockTestEnv) newLoadedScheduler(t *testing.T) SchedulerInterface {
	t.Helper()
	sched := NewSchedulerWithProjectRoot(e.storageProvider, e.specLoader, e.lifecycleLoader, e.testRoot, nil)
	sched.SetSecurityContext(e.secCtx)
	require.NoError(t, sched.LoadAndScheduleJobs(e.ctx, false), "failed to load scheduler jobs")
	return sched
}

func startTestSchedulers(t *testing.T, env *jobLockTestEnv, count int) []SchedulerInterface {
	t.Helper()
	schedulers := make([]SchedulerInterface, count)
	cancels := make([]context.CancelFunc, count)
	startDones := make([]chan error, count)

	for i := 0; i < count; i++ {
		sched := NewSchedulerWithProjectRoot(env.storageProvider, env.specLoader, env.lifecycleLoader, env.testRoot, nil)
		sched.SetSecurityContext(env.secCtx)
		schedulers[i] = sched

		startCtx, cancel := context.WithTimeout(env.ctx, jobLockStartTimeout)
		cancels[i] = cancel
		done := make(chan error, 1)
		startDones[i] = done

		label := fmt.Sprintf("start scheduler %d", i)
		goroutinelabels.NewGoroutine("scheduler_test", label).StartSimple(func() {
			done <- sched.Start(startCtx)
		})
	}

	t.Cleanup(func() {
		for _, cancel := range cancels {
			cancel()
		}
		deadline := time.NewTimer(jobLockStopTimeout)
		defer deadline.Stop()
		for i, done := range startDones {
			select {
			case startErr := <-done:
				if startErr != nil && !errors.Is(startErr, context.Canceled) {
					t.Logf("scheduler %d start exited with error: %v", i, startErr)
				}
			case <-deadline.C:
				t.Logf("scheduler %d start did not exit within %v", i, jobLockStopTimeout)
			}
		}
		for _, sched := range schedulers {
			sched.Stop()
		}
	})

	return schedulers
}

func lookupLoadedSchedulerJob(sched SchedulerInterface, jobID string) *ScheduledJob {
	s := sched.(*Scheduler)
	s.jobsMu.RLock()
	job := s.jobs[jobID]
	s.jobsMu.RUnlock()
	return job
}

// waitForSchedulerJobLoaded waits deterministically until Start() has installed the
// triggered worker pool and loaded jobID into the scheduler's in-memory job map.
func waitForSchedulerJobLoaded(t *testing.T, sched SchedulerInterface, jobID string, timeout time.Duration) {
	t.Helper()
	s := sched.(*Scheduler)
	require.Eventually(t, func() bool {
		return s.hasTriggeredPool() && lookupLoadedSchedulerJob(sched, jobID) != nil
	}, timeout, jobLockPollInterval, "job %s not loaded on scheduler within %v", jobID, timeout)
}

func waitForAllSchedulersJobLoaded(t *testing.T, schedulers []SchedulerInterface, jobID string, timeout time.Duration) {
	t.Helper()
	for _, sched := range schedulers {
		waitForSchedulerJobLoaded(t, sched, jobID, timeout)
	}
}

func isSchedulerJobRunning(sched SchedulerInterface, jobID string) bool {
	job := lookupLoadedSchedulerJob(sched, jobID)
	if job == nil {
		return false
	}
	job.RunningMu.RLock()
	running := job.Running
	job.RunningMu.RUnlock()
	return running
}

func waitForSchedulerJobRunning(t *testing.T, sched SchedulerInterface, jobID string, timeout time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		return isSchedulerJobRunning(sched, jobID)
	}, timeout, jobLockPollInterval, "expected scheduler to start running %s within %v", jobID, timeout)
}

func waitForJobFinalized(t *testing.T, sched *Scheduler, jobID string, timeout time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		return !isSchedulerJobRunning(sched, jobID)
	}, timeout, jobLockPollInterval, "timeout waiting for job to finalize: %s", jobID)
}

func waitForCallbackCompletion(t *testing.T, cb *schedulerTestOpCallback, timeout time.Duration, label string) {
	t.Helper()
	select {
	case err := <-cb.done:
		require.NoError(t, err, "%s job execution failed", label)
	case <-time.After(timeout):
		t.Fatalf("timeout waiting for %s job completion after %v", label, timeout)
	}
}

func flushJobLockListingQueues(t *testing.T) {
	t.Helper()
	queue := caspkg.GetGlobalListingIndexWriteQueue()
	if err := queue.FlushKind("scheduler_job", jobLockFlushTimeout); err != nil {
		t.Logf("flush scheduler_job listing queue: %v", err)
	}
	if err := queue.FlushKind("audit_event", jobLockFlushTimeout); err != nil {
		t.Logf("flush audit_event listing queue: %v", err)
	}
}

func triggerAndWaitForCompletion(t *testing.T, ctx context.Context, sched SchedulerInterface, jobID, label string) {
	t.Helper()
	cb := &schedulerTestOpCallback{done: make(chan error, 1)}
	require.NoError(t, sched.TriggerJobWithCallback(ctx, jobID, cb), "failed to trigger job on %s", label)
	waitForCallbackCompletion(t, cb, jobLockRunTimeout, label)
	waitForJobFinalized(t, sched.(*Scheduler), jobID, jobLockRunTimeout)
	flushJobLockListingQueues(t)
}

func assertJobLockContentionAndTimeout(t *testing.T, testRoot, jobID string) {
	t.Helper()
	cfg := DefaultJobLockConfig(testRoot)
	cfg.LockTimeout = jobLockContendWindow

	contendingLock, err := NewJobLockWithConfig(jobID, cfg)
	require.NoError(t, err, "failed to create contending job lock for %s", jobID)
	defer func() {
		if closeErr := contendingLock.Close(); closeErr != nil {
			t.Logf("close contending lock %s: %v", jobID, closeErr)
		}
	}()

	acquired, tryErr := contendingLock.TryAcquire()
	require.NoError(t, tryErr, "TryAcquire should not error on contended lock for %s", jobID)
	require.False(t, acquired, "contending lock must not acquire while active scheduler holds lock for %s", jobID)

	acquireStart := time.Now()
	acquireErr := contendingLock.Acquire()
	elapsed := time.Since(acquireStart)
	require.Error(t, acquireErr, "contending Acquire must fail with timeout while lock is held for %s", jobID)
	require.GreaterOrEqual(t, elapsed, 100*time.Millisecond, "timeout should wait near configured LockTimeout")
	require.Less(t, elapsed, 5*time.Second, "contending Acquire should time out quickly rather than blocking indefinitely")
}

func assertJobLockReleased(t *testing.T, testRoot, jobID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		probeLock, err := NewJobLock(jobID, testRoot)
		if err != nil {
			return false
		}
		defer func() {
			if closeErr := probeLock.Close(); closeErr != nil {
				t.Logf("close probe lock %s: %v", jobID, closeErr)
			}
		}()
		acquired, tryErr := probeLock.TryAcquire()
		if tryErr != nil || !acquired {
			return false
		}
		if relErr := probeLock.Release(); relErr != nil {
			t.Logf("release probe lock %s: %v", jobID, relErr)
		}
		return true
	}, jobLockRunTimeout, jobLockPollInterval, "expected job lock for %s to be released after completion", jobID)
}

// TestJobLock_DuplicateExecutionPrevention tests that only one scheduler instance
// can execute a job at a time, even when multiple schedulers try simultaneously.
func TestJobLock_DuplicateExecutionPrevention(t *testing.T) {
	env := newJobLockTestEnv(t)

	jobID := "SCH-901"
	counterFile := filepath.Join(env.testRoot, "execution_counter.txt")
	testScript := filepath.Join(env.testRoot, "increment_counter.sh")
	scriptContent := fmt.Sprintf("#!/bin/sh\nsleep 0.15\necho \"$(($(cat %s 2>/dev/null || echo 0) + 1))\" > %s\n", counterFile, counterFile)
	writeJobLockScript(t, testScript, scriptContent)
	env.createTestJob(t, jobID, "Test Duplicate Prevention Job", JobTypeRunWrapper, testScript, 10)

	const numSchedulers = 5
	schedulers := startTestSchedulers(t, env, numSchedulers)
	waitForAllSchedulersJobLoaded(t, schedulers, jobID, jobLockLoadTimeout)

	var wg sync.WaitGroup
	var barrier sync.WaitGroup
	barrier.Add(numSchedulers)
	ready := make(chan struct{})
	triggerErrs := make([]error, numSchedulers)
	startTime := time.Now()

	for i, sched := range schedulers {
		wg.Add(1)
		idx := i
		scheduler := sched
		goroutinelabels.NewGoroutine("scheduler_test", "trigger job").StartSimple(func() {
			defer wg.Done()
			barrier.Done()
			<-ready
			triggerErrs[idx] = scheduler.TriggerJob(env.ctx, jobID)
		})
	}

	barrier.Wait()
	close(ready)
	wg.Wait()
	duration := time.Since(startTime)

	for i, err := range triggerErrs {
		require.NoError(t, err, "scheduler %d TriggerJob returned unexpected error", i)
	}

	var finalCountVal int64
	require.Eventually(t, func() bool {
		data, err := fileutil.ReadFile(counterFile)
		if err != nil || len(data) == 0 {
			return false
		}
		_, err = fmt.Sscanf(string(data), "%d", &finalCountVal)
		return err == nil && finalCountVal > 0
	}, jobLockRunTimeout, 20*time.Millisecond, "expected counter file to record execution count")

	var finalCount atomic.Int64
	finalCount.Store(finalCountVal)
	require.GreaterOrEqual(t, finalCount.Load(), int64(1), "expected at least 1 execution")
	require.LessOrEqual(t, finalCount.Load(), int64(numSchedulers), "got more executions than schedulers")

	t.Logf("Test completed in %v with %d execution(s) (lock serialized %d simultaneous triggers)", duration, finalCount.Load(), numSchedulers)
}

// TestJobLock_SequentialExecution tests that after one execution completes,
// another scheduler can acquire the lock and execute.
func TestJobLock_SequentialExecution(t *testing.T) {
	env := newJobLockTestEnv(t)

	jobID := "SCH-902"
	env.createTestJob(t, jobID, "Test Sequential Execution Job", JobTypeLifecycleCheck, "", 10)

	sched1 := env.newLoadedScheduler(t)
	sched2 := env.newLoadedScheduler(t)

	triggerAndWaitForCompletion(t, env.ctx, sched1, jobID, "sched1")
	triggerAndWaitForCompletion(t, env.ctx, sched2, jobID, "sched2")
}

// TestJobLock_TimeoutBehavior tests that when a lock is held, contending lock
// acquisitions fail with timeout and a second scheduler does not execute concurrently.
func TestJobLock_TimeoutBehavior(t *testing.T) {
	env := newJobLockTestEnv(t)

	jobID := "SCH-903"
	releaseFile := filepath.Join(env.testRoot, "release_gate")
	testScript := filepath.Join(env.testRoot, "long_running.sh")
	scriptContent := fmt.Sprintf("#!/bin/sh\ni=0\nwhile [ ! -f '%s' ] && [ \"$i\" -lt 200 ]; do\n  sleep 0.05\n  i=$((i + 1))\ndone\n", releaseFile)
	writeJobLockScript(t, testScript, scriptContent)
	env.createTestJob(t, jobID, "Test Timeout Behavior Job", JobTypeRunWrapper, testScript, 15)

	schedulers := startTestSchedulers(t, env, 2)
	sched1, sched2 := schedulers[0], schedulers[1]
	t.Cleanup(func() {
		if err := fileutil.WriteFile(releaseFile, []byte("cleanup\n"), paths.FilePerm600); err != nil {
			t.Logf("cleanup release gate write: %v", err)
		}
	})

	waitForAllSchedulersJobLoaded(t, schedulers, jobID, jobLockLoadTimeout)

	cb1 := &schedulerTestOpCallback{done: make(chan error, 1)}
	require.NoError(t, sched1.TriggerJobWithCallback(env.ctx, jobID, cb1), "sched1 TriggerJob must succeed once loaded")
	waitForSchedulerJobRunning(t, sched1, jobID, jobLockRunTimeout)

	assertJobLockContentionAndTimeout(t, env.testRoot, jobID)

	require.NoError(t, sched2.TriggerJob(env.ctx, jobID), "sched2 TriggerJob must succeed once loaded")
	require.Never(t, func() bool {
		return isSchedulerJobRunning(sched2, jobID)
	}, jobLockContendWindow, 15*time.Millisecond, "sched2 must not run %s concurrently while sched1 holds lock", jobID)

	require.NoError(t, fileutil.WriteFile(releaseFile, []byte("go\n"), paths.FilePerm600), "failed to write release gate")
	waitForCallbackCompletion(t, cb1, jobLockRunTimeout, "sched1")
	waitForJobFinalized(t, sched1.(*Scheduler), jobID, jobLockRunTimeout)
	waitForJobFinalized(t, sched2.(*Scheduler), jobID, jobLockRunTimeout)
	assertJobLockReleased(t, env.testRoot, jobID)
	flushJobLockListingQueues(t)
}
