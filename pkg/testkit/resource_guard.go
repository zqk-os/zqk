package testkit

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/execwrap"
)

const (
	// EnvTestMaxProcs overrides the default host-friendly GOMAXPROCS cap for test binaries.
	EnvTestMaxProcs = "ZQK_TEST_MAX_PROCS"
	// DefaultHostFriendlyMaxProcsCap bounds test CPU consumption on high-core developer hosts
	// so tests never starve daemons, IDE sessions, or critical host workloads.
	DefaultHostFriendlyMaxProcsCap = 4
)

var hostFriendlyBudgetOnce sync.Once

func init() {
	ApplyHostFriendlyTestBudget()
}

// ComputeHostFriendlyProcs returns the default GOMAXPROCS cap for a host with numCPU logical CPUs:
// half of available cores, clamped to [1, DefaultHostFriendlyMaxProcsCap].
func ComputeHostFriendlyProcs(numCPU int) int {
	if numCPU <= 1 {
		return 1
	}
	half := numCPU / 2
	if half < 1 {
		return 1
	}
	if half > DefaultHostFriendlyMaxProcsCap {
		return DefaultHostFriendlyMaxProcsCap
	}
	return half
}

// ApplyHostFriendlyTestBudget bounds GOMAXPROCS inside Go *.test binaries on local developer hosts
// so routine test runs cannot dominate the machine and starve critical work.
//
// Bypassed automatically when:
//   - Not running inside a compiled Go *.test binary
//   - ZQK_TEST_UNBOUNDED_RESOURCES=1 (opt-in performance/stress test mode)
//   - CI=true / GITHUB_ACTIONS=true (dedicated CI runner)
//   - GOMAXPROCS is explicitly set by the caller
//
// Callers may also tune the cap explicitly with ZQK_TEST_MAX_PROCS=<N>.
func ApplyHostFriendlyTestBudget() int {
	applied := runtime.GOMAXPROCS(0)
	hostFriendlyBudgetOnce.Do(func() {
		if len(os.Args) == 0 || !execwrap.IsGoTestBinary(os.Args[0]) {
			return
		}
		if execwrap.IsTestUnboundedResourcesEnabled() {
			return
		}
		if isDedicatedCIRunner() {
			return
		}
		if strings.TrimSpace(os.Getenv("GOMAXPROCS")) != "" {
			return
		}
		target := ComputeHostFriendlyProcs(runtime.NumCPU())
		if rawOverride := strings.TrimSpace(os.Getenv(EnvTestMaxProcs)); rawOverride != "" {
			if n, err := strconv.Atoi(rawOverride); err == nil && n > 0 {
				target = n
			}
		}
		runtime.GOMAXPROCS(target)
		applied = target
	})
	return applied
}

func isDedicatedCIRunner() bool {
	ci := strings.ToLower(strings.TrimSpace(os.Getenv("CI")))
	gha := strings.ToLower(strings.TrimSpace(os.Getenv("GITHUB_ACTIONS")))
	return ci == "true" || ci == "1" || gha == "true" || gha == "1"
}
