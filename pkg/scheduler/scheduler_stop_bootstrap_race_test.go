package scheduler

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestStopMetricsAndPools_ConcurrentBootstrapAndSetPools_NoRace(t *testing.T) {
	for i := 0; i < 20; i++ {
		budget := goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 64})
		ctx, cancel := context.WithCancel(context.Background())

		general := budget.NewPool("test_general", "race test general pool", 2, 16)
		priority := budget.NewPool("test_priority", "race test priority pool", 2, 16)
		general.Start(ctx)
		priority.Start(ctx)

		s := &Scheduler{
			jobs: make(map[string]*ScheduledJob),
		}

		var wg sync.WaitGroup
		wg.Add(3)
		goroutinelabels.NewGoroutine("scheduler_race_test_set", "concurrent setTriggeredPools").StartSimple(func() {
			defer wg.Done()
			if !s.setTriggeredPools(general, priority) {
				priority.Stop()
				general.Stop()
			}
		})
		goroutinelabels.NewGoroutine("scheduler_race_test_bootstrap", "concurrent bootstrapCriticalTimerJobsOnDaemonStart").StartSimple(func() {
			defer wg.Done()
			s.bootstrapCriticalTimerJobsOnDaemonStart(ctx)
		})
		goroutinelabels.NewGoroutine("scheduler_race_test_stop", "concurrent stopMetricsAndPools").StartSimple(func() {
			defer wg.Done()
			s.stopMetricsAndPools()
		})
		wg.Wait()
		cancel()

		if s.hasTriggeredPool() {
			t.Fatalf("iteration %d: triggeredPool remained installed after stopMetricsAndPools", i)
		}
	}
}

func TestSetTriggeredPools_RejectedAfterTakeTriggeredPools(t *testing.T) {
	budget := goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 32})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	general := budget.NewPool("test_general_after_stop", "race test general pool", 1, 4)
	priority := budget.NewPool("test_priority_after_stop", "race test priority pool", 1, 4)
	general.Start(ctx)
	priority.Start(ctx)
	defer general.Stop()
	defer priority.Stop()

	s := &Scheduler{}
	g, p := s.takeTriggeredPools()
	if g != nil || p != nil {
		t.Fatalf("expected nil pools before install, got general=%v priority=%v", g, p)
	}
	if s.setTriggeredPools(general, priority) {
		t.Fatal("expected setTriggeredPools to return false after takeTriggeredPools")
	}
	if s.hasTriggeredPool() {
		t.Fatal("expected hasTriggeredPool to remain false after rejected install")
	}
}
