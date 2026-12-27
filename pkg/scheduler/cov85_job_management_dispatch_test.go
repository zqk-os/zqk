package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// cov85RecordingHandler counts executions so tests can prove a dispatch never reached the handler.
type cov85RecordingHandler struct {
	runs atomic.Int32
}

func (h *cov85RecordingHandler) Execute(context.Context, *ScheduledJob) error {
	h.runs.Add(1)
	return nil
}

// cov85HandlerFactory hands out one shared recording handler and logs which job IDs asked for it.
type cov85HandlerFactory struct {
	mu      sync.Mutex
	created []string
	handler *cov85RecordingHandler
}

func (f *cov85HandlerFactory) CreateHandler(job *ScheduledJob) JobHandler {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, job.ID)
	return f.handler
}

func (f *cov85HandlerFactory) BindScheduler(SchedulerInterface) {}

func (f *cov85HandlerFactory) SetValidationScanner(ValidationScanner) {}

func (f *cov85HandlerFactory) createdIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.created...)
}

// cov85ScheduleMetrics records only the schedule-attempt calls tryScheduleJob makes; other
// collector methods hit the nil embedded interface and panic, flagging unexpected calls.
type cov85ScheduleMetrics struct {
	SchedulerMetricsCollector
	attempts  []bool
	errs      []string
	scheduled []string
}

func (m *cov85ScheduleMetrics) RecordScheduleAttempt(_, _ string, success bool) {
	m.attempts = append(m.attempts, success)
}

func (m *cov85ScheduleMetrics) RecordScheduleError(_, _ string, err error) {
	m.errs = append(m.errs, err.Error())
}

func (m *cov85ScheduleMetrics) RecordJobScheduled(jobID, _, _ string) {
	m.scheduled = append(m.scheduled, jobID)
}

// cov85InertStorage satisfies the storage interface for handler wiring; any call panics.
type cov85InertStorage struct {
	storagepkg.ObjectStorageProvider
}

func newCov85DispatchScheduler() (*Scheduler, *cov85HandlerFactory) {
	f := &cov85HandlerFactory{handler: &cov85RecordingHandler{}}
	s := &Scheduler{
		logger:         logging.GetLoggerFromProfile("test"),
		jobs:           make(map[string]*ScheduledJob),
		handlerFactory: f,
		cron:           cron.New(cron.WithSeconds(), cron.WithLocation(time.UTC)),
	}
	return s, f
}

// installCov85StoppedPool wires a triggered pool that was stopped before start, so every Submit fails.
func installCov85StoppedPool(s *Scheduler) {
	budget := goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 8})
	pool := budget.NewPool("cov85_stopped_triggered", "stopped pool rejects submissions", 1, 1)
	pool.Stop()
	s.triggeredPool = pool
}

func TestCov85ScheduleTimerJob_CronFireDropsDispatchWithoutLivePool(t *testing.T) {
	t.Parallel()
	for name, stoppedPool := range map[string]bool{"no pool": false, "stopped pool": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, f := newCov85DispatchScheduler()
			if stoppedPool {
				installCov85StoppedPool(s)
			}
			job := &ScheduledJob{
				ID:           "SCH-cov85-timer",
				JobType:      JobTypeLifecycleCheck,
				TriggerType:  TriggerTypeTimer,
				ScheduleExpr: "0 0 1 1 *",
				Category:     CategoryMaintenance,
				Enabled:      true,
			}
			before := time.Now()
			if err := s.scheduleTimerJob(job); err != nil {
				t.Fatalf("scheduleTimerJob: %v", err)
			}
			entry := s.cron.Entry(job.CronEntryID)
			if !entry.Valid() || job.NextRunAt == nil || !job.NextRunAt.After(before) {
				t.Fatalf("timer not armed: entry=%d next=%v", job.CronEntryID, job.NextRunAt)
			}

			entry.Job.Run()
			entry.Job.Run()

			if runs := f.handler.runs.Load(); runs != 0 {
				t.Fatalf("handler ran %d times although no pool accepted the dispatch", runs)
			}
			if got := f.createdIDs(); len(got) != 1 || got[0] != job.ID {
				t.Fatalf("handler must be built once at schedule time and reused per fire, got %v", got)
			}
		})
	}
}

func TestCov85BootstrapCriticalTimerJobs_OnlyEnabledCachedTimersAreDispatched(t *testing.T) {
	t.Parallel()
	s, f := newCov85DispatchScheduler()
	installCov85StoppedPool(s)
	s.jobs[DefaultCachePrewarmJobID] = &ScheduledJob{
		ID: DefaultCachePrewarmJobID, JobType: JobTypeCachePrewarm, TriggerType: TriggerTypeTimer, Enabled: true,
	}
	s.jobs[SyncExternalAgentsJobID] = &ScheduledJob{ID: SyncExternalAgentsJobID, TriggerType: TriggerTypeTimer}
	s.jobs[CapOrchestratorJobID] = &ScheduledJob{ID: CapOrchestratorJobID, TriggerType: TriggerTypeManual, Enabled: true}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	s.bootstrapCriticalTimerJobsOnDaemonStart(cancelled)
	if got := f.createdIDs(); len(got) != 0 {
		t.Fatalf("a cancelled daemon start must not bootstrap any job, built handlers for %v", got)
	}

	s.bootstrapCriticalTimerJobsOnDaemonStart(context.Background())
	if got := f.createdIDs(); len(got) != 1 || got[0] != DefaultCachePrewarmJobID {
		t.Fatalf("only the enabled cached timer should be bootstrapped, got %v", got)
	}
	if runs := f.handler.runs.Load(); runs != 0 {
		t.Fatalf("rejected bootstrap submit must not run the handler, ran %d times", runs)
	}
}

func TestCov85CreateHandlerWithStorage_WiresInjectedStorage(t *testing.T) {
	t.Parallel()
	s := &Scheduler{logger: logging.GetLoggerFromProfile("test"), projectRoot: t.TempDir()}
	store := &cov85InertStorage{}
	h := s.createHandlerWithStorage(&ScheduledJob{ID: "SCH-cov85-lc", JobType: JobTypeLifecycleCheck}, store)
	lc, ok := h.(*LifecycleCheckHandler)
	if !ok {
		t.Fatalf("lifecycle_check handler type = %T", h)
	}
	if lc.storage != store {
		t.Fatal("handler must use the injected (transactional) storage, not the scheduler's")
	}
	if _, ok := s.createHandlerWithStorage(&ScheduledJob{ID: "SCH-cov85-x", JobType: "cov85_unregistered"}, store).(*NoOpHandler); !ok {
		t.Fatal("unregistered job types must fall back to the no-op handler")
	}
}

func TestCov85EstimateCronScheduleInterval_BlankAndNeverFiringSchedules(t *testing.T) {
	t.Parallel()
	for _, expr := range []string{"", "   ", "0 0 30 2 *"} {
		if d, ok := EstimateCronScheduleInterval(expr); ok || d != 0 {
			t.Errorf("EstimateCronScheduleInterval(%q) = (%v, %v), want (0, false)", expr, d, ok)
		}
	}
	if d, ok := EstimateCronScheduleInterval("*/30 * * * * *"); !ok || d != 30*time.Second {
		t.Fatalf("six-field schedule interval = (%v, %v), want (30s, true)", d, ok)
	}
}

func TestCov85BuildImmediateTriggeredWork_SkipsAndDefers(t *testing.T) {
	t.Parallel()
	s, f := newCov85DispatchScheduler()
	_, skip, err := s.buildImmediateTriggeredWork(&ScheduledJob{ID: "SCH-cov85-t", TriggerType: TriggerTypeTimer, Enabled: true})
	if !skip || err == nil || !strings.Contains(err.Error(), "non-immediate job: timer") {
		t.Fatalf("timer job: skip=%v err=%v, want skip with non-immediate error", skip, err)
	}

	ranAt := time.Now().Add(-time.Hour)
	ran := &ScheduledJob{ID: "SCH-cov85-ran", TriggerType: TriggerTypeImmediate, ExecutionMode: ExecutionModeOneTime, Enabled: true, LastRunAt: &ranAt}
	if _, skip, err = s.buildImmediateTriggeredWork(ran); !skip || err != nil || ran.NextRunAt != nil {
		t.Fatalf("already-run one_time job: skip=%v err=%v next=%v, want silent skip", skip, err, ran.NextRunAt)
	}

	var pending []triggeredJobWork
	recurring := &ScheduledJob{ID: "SCH-cov85-recurring", TriggerType: TriggerTypeImmediate, ExecutionMode: "reusable", Enabled: true}
	if err := s.scheduleImmediateJobDeferred(recurring, &pending); err != nil {
		t.Fatalf("scheduleImmediateJobDeferred: %v", err)
	}
	if len(pending) != 1 || pending[0].job != recurring || pending[0].handler != f.handler || recurring.NextRunAt == nil {
		t.Fatalf("deferred work = %+v, want one entry for the recurring job with NextRunAt stamped", pending)
	}
	pending[0].cancel()
	if got := f.createdIDs(); len(got) != 1 || got[0] != recurring.ID || f.handler.runs.Load() != 0 {
		t.Fatalf("only the deferred job builds a handler and nothing runs before flush: created=%v runs=%d", got, f.handler.runs.Load())
	}
}

func TestCov85ScheduleOneTimeImmediateJob_ReloadFallsBackToRegistration(t *testing.T) {
	t.Parallel()
	s, f := newCov85DispatchScheduler()
	job := &ScheduledJob{
		ID: "SCH-cov85-once", TriggerType: TriggerTypeImmediate, ExecutionMode: ExecutionModeOneTime,
		Enabled: true, Category: CategoryManual,
	}
	calls := 0
	saturated := func(*ScheduledJob) error {
		calls++
		return errors.New("pool saturated")
	}

	s.markOneTimeImmediatePending(job)
	if err := s.scheduleOneTimeImmediateJob(job, true, saturated); err != nil || calls != 0 {
		t.Fatalf("pending dispatch on reload: err=%v calls=%d, want register-only", err, calls)
	}

	s.clearImmediateDispatchPending(job.ID)
	if err := s.scheduleOneTimeImmediateJob(job, true, saturated); err != nil || calls != 1 {
		t.Fatalf("failed reload start: err=%v calls=%d, want one attempt then registration", err, calls)
	}
	if got := f.createdIDs(); len(got) != 0 {
		t.Fatalf("registration fallback must not build handlers, got %v", got)
	}
}

func TestCov85ScheduleJobEntry_UnknownTriggerTypeIsRecordedAndNotCached(t *testing.T) {
	t.Parallel()
	s, f := newCov85DispatchScheduler()
	m := &cov85ScheduleMetrics{}
	s.metrics = m

	bogus := &ScheduledJob{ID: "SCH-cov85-bogus", Enabled: true, TriggerType: "bogus"}
	s.scheduleJobEntry(map[string]any{"id": bogus.ID}, hydratedJob{job: bogus}, false, nil, nil)
	manual := &ScheduledJob{ID: "SCH-cov85-manual", Enabled: true, TriggerType: TriggerTypeManual}
	s.scheduleJobEntry(map[string]any{"id": manual.ID}, hydratedJob{job: manual}, false, nil, nil)

	if _, cached := s.jobs[bogus.ID]; cached {
		t.Fatal("a job with an unknown trigger_type must not enter the schedule cache")
	}
	if s.jobs[manual.ID] != manual {
		t.Fatal("a manual job must be registered in the schedule cache")
	}
	if len(m.attempts) != 2 || m.attempts[0] || !m.attempts[1] {
		t.Fatalf("schedule attempts = %v, want [false true]", m.attempts)
	}
	if len(m.errs) != 1 || !strings.Contains(m.errs[0], "unknown trigger_type: bogus") {
		t.Fatalf("schedule errors = %v", m.errs)
	}
	if len(m.scheduled) != 1 || m.scheduled[0] != manual.ID {
		t.Fatalf("scheduled = %v, want only %s", m.scheduled, manual.ID)
	}
	if got := f.createdIDs(); len(got) != 0 {
		t.Fatalf("manual registration builds handlers lazily at trigger time, got %v", got)
	}
}
