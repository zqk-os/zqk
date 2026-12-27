package scheduler

import (
	"sync"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

const cloneSnapshotRaceIterations = 200

func newCloneSnapshotRaceScheduler(t *testing.T, withCron bool) (*Scheduler, *ScheduledJob) {
	t.Helper()
	live := &ScheduledJob{
		ID:           "SCH-clone-snapshot-race",
		JobType:      "clone_snapshot_race_noop",
		TriggerType:  TriggerTypeTimer,
		ScheduleExpr: "*/5 * * * * *",
		Enabled:      true,
	}
	s := &Scheduler{jobs: map[string]*ScheduledJob{live.ID: live}}
	if withCron {
		s.cron = cron.New(cron.WithSeconds(), cron.WithLocation(time.UTC))
		s.handlerFactory = NewHandlerFactory(nil, nil, nil, t.TempDir(), nil, nil, nil, nil, nil)
	}
	return s, live
}

// writeRunTimestampsUnderRunningMu mirrors how executions publish run timestamps onto the live cached job.
func writeRunTimestampsUnderRunningMu(live *ScheduledJob, base time.Time, i int) {
	runInSchedulerLock(&live.RunningMu, LockNameSchedulerJobClearContext, func() error {
		last := base.Add(time.Duration(i) * time.Second)
		next := last.Add(time.Minute)
		live.LastRunAt = &last
		live.NextRunAt = &next
		return nil
	})
}

func runConcurrently(fns ...func()) {
	var wg sync.WaitGroup
	wg.Add(len(fns))
	for _, fn := range fns {
		f := fn
		goroutinelabels.NewGoroutine("scheduler_clone_snapshot_race_test", "concurrent clone snapshot actor").StartSimple(func() {
			defer wg.Done()
			f()
		})
	}
	wg.Wait()
}

func TestCloneSnapshot_ReadsRunTimestampsWrittenUnderRunningMu(t *testing.T) {
	s, live := newCloneSnapshotRaceScheduler(t, false)
	executing := live.cloneSnapshot()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var regressions int
	runConcurrently(
		func() {
			for i := 1; i <= cloneSnapshotRaceIterations; i++ {
				s.syncNextRunTimestamp(executing, live)
				writeRunTimestampsUnderRunningMu(live, base, i)
			}
		},
		func() {
			var prev time.Time
			for i := 0; i < cloneSnapshotRaceIterations; i++ {
				snap, ok := s.lookupJobInCache(live.ID)
				if !ok || snap.LastRunAt == nil {
					continue
				}
				if snap.LastRunAt.Before(prev) {
					regressions++
				}
				prev = *snap.LastRunAt
			}
		},
	)
	if regressions != 0 {
		t.Fatalf("snapshot LastRunAt went backwards %d times", regressions)
	}
	final, ok := s.lookupJobInCache(live.ID)
	if !ok || final.LastRunAt == nil || final.NextRunAt == nil {
		t.Fatalf("final snapshot missing run timestamps: ok=%v snap=%+v", ok, final)
	}
	if want := base.Add(cloneSnapshotRaceIterations * time.Second); !final.LastRunAt.Equal(want) {
		t.Fatalf("final LastRunAt = %v, want %v", *final.LastRunAt, want)
	}
}

func TestCloneSnapshot_RearmWithCronHoldsRunningMuForTimerFields(t *testing.T) {
	s, live := newCloneSnapshotRaceScheduler(t, true)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var rearmErrs int
	runConcurrently(
		func() {
			for i := 0; i < cloneSnapshotRaceIterations; i++ {
				if err := s.rearmStaleTimerJob(live, time.Now(), false); err != nil {
					rearmErrs++
				}
			}
		},
		func() {
			for i := 1; i <= cloneSnapshotRaceIterations; i++ {
				writeRunTimestampsUnderRunningMu(live, base, i)
			}
		},
		func() {
			for i := 0; i < cloneSnapshotRaceIterations; i++ {
				s.lookupJobInCache(live.ID)
			}
		},
	)
	if rearmErrs != 0 {
		t.Fatalf("rearmStaleTimerJob failed %d times", rearmErrs)
	}
	final, ok := s.lookupJobInCache(live.ID)
	if !ok || !s.cron.Entry(final.CronEntryID).Valid() {
		t.Fatalf("final snapshot cron entry %d is not armed", final.CronEntryID)
	}
	if got := len(s.cron.Entries()); got != 1 {
		t.Fatalf("cron entries = %d, want exactly one armed entry after repeated rearm", got)
	}
}

func TestCloneSnapshot_RearmWithoutCronHoldsRunningMuForNextRunAt(t *testing.T) {
	s, live := newCloneSnapshotRaceScheduler(t, false)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var rearmErrs int
	runConcurrently(
		func() {
			for i := 0; i < cloneSnapshotRaceIterations; i++ {
				if err := s.rearmStaleTimerJob(live, base, false); err != nil {
					rearmErrs++
				}
			}
		},
		func() {
			for i := 1; i <= cloneSnapshotRaceIterations; i++ {
				writeRunTimestampsUnderRunningMu(live, base, i)
			}
		},
	)
	if rearmErrs != 0 {
		t.Fatalf("rearmStaleTimerJob failed %d times", rearmErrs)
	}
	final, ok := s.lookupJobInCache(live.ID)
	if !ok || final.NextRunAt == nil || !final.NextRunAt.After(base) {
		t.Fatalf("final NextRunAt not advanced past %v: %+v", base, final)
	}
}
