package cli

import (
	"testing"
	"time"
)

// Issue #3575: without a config rule, agent boot, its `go` alias, and prepare-context fell
// back to the 10s idle watchdog and were cancelled mid skill-seal verification under load.
func TestTimeoutHookCalculation_AgentBootBuiltinIdleWindow_GH3575(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	const watchdogDefault = 10 * time.Second
	cases := []struct {
		cmd      string
		minIdle  time.Duration
		childCap bool
	}{
		{cmd: "zqk agent boot --format json", minIdle: agentBootDefaultIdleShutdown, childCap: true},
		{cmd: "zqk go", minIdle: agentBootDefaultIdleShutdown, childCap: true},
		{cmd: "zqk --format json go", minIdle: agentBootDefaultIdleShutdown, childCap: true},
		{cmd: "zqk agent prepare-context BLI-1 --persona-ref PER-X", minIdle: agentPrepareContextDefaultIdleShutdown},
	}
	h := &TimeoutHook{maxTimeout: 30 * time.Minute}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			if got := h.getIdleShutdownDuration(tc.cmd, watchdogDefault); got < tc.minIdle {
				t.Fatalf("idle shutdown = %v, want >= %v", got, tc.minIdle)
			}
			if got := h.getTimeoutForCommand(tc.cmd, nil); got < tc.minIdle {
				t.Fatalf("timeout = %v, want >= %v", got, tc.minIdle)
			}
			if got := h.isChildMaxTimeoutExempt(tc.cmd, false); got != tc.childCap {
				t.Fatalf("childMaxTimeoutExempt = %v, want %v", got, tc.childCap)
			}
		})
	}

	for _, cmd := range []string{"zqk object list", "zqk agent status", "zqk gopher"} {
		if _, ok := builtinDefaultIdleShutdown(cmd); ok {
			t.Errorf("%q must not match the agent boot or go built-in rules", cmd)
		}
	}
}
