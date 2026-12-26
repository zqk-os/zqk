package concurrency

import (
	"sync"
	"testing"
)

func TestInitDefaultConfig_CPUClampingBoundaries(t *testing.T) {
	origNumCPU := numCPUFunc
	t.Cleanup(func() {
		numCPUFunc = origNumCPU
	})

	cases := []struct {
		name           string
		cpus           int
		wantValidator  int
		wantRouter     int
		wantSchedJobs  int
		wantJobParalle int
	}{
		{
			name:           "single_core_clamps_to_minimums",
			cpus:           1,
			wantValidator:  4,
			wantRouter:     2,
			wantSchedJobs:  1,
			wantJobParalle: defaultSchedulerTestJobParallelism,
		},
		{
			name:           "mid_range_unclamped",
			cpus:           6,
			wantValidator:  12,
			wantRouter:     6,
			wantSchedJobs:  2,
			wantJobParalle: defaultSchedulerTestJobParallelism,
		},
		{
			name:           "high_core_clamps_to_maximums",
			cpus:           64,
			wantValidator:  16,
			wantRouter:     16,
			wantSchedJobs:  8,
			wantJobParalle: defaultSchedulerTestJobParallelism,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			numCPUFunc = func() int { return tc.cpus }
			cfg := initDefaultConfig()
			if cfg.ValidatorMaxWorkers != tc.wantValidator ||
				cfg.AsyncRouterMaxWorkers != tc.wantRouter ||
				cfg.SchedulerMaxConcurrentTestJobs != tc.wantSchedJobs ||
				cfg.SchedulerTestJobParallelism != tc.wantJobParalle {
				t.Fatalf("initDefaultConfig(cpus=%d) = %+v", tc.cpus, cfg)
			}
		})
	}
}

func TestSetGlobalConcurrencyConfig_ColdInitialization(t *testing.T) {
	prev := GetGlobalConcurrencyConfig()
	t.Cleanup(func() {
		SetGlobalConcurrencyConfig(prev)
	})

	globalConfigOnce = sync.Once{}
	SetGlobalConcurrencyConfig(&ConcurrencyConfig{
		ValidatorMaxWorkers:   9,
		AsyncRouterMaxWorkers: 7,
	})

	got := GetGlobalConcurrencyConfig()
	if got.ValidatorMaxWorkers != 9 || got.AsyncRouterMaxWorkers != 7 {
		t.Fatalf("cold SetGlobalConcurrencyConfig = %+v, want validator=9 router=7", got)
	}
}
