package cli

import (
	"testing"
	"time"
)

func TestTimeoutHook_AgentLaunchBuiltinDefaultsWithoutConfigFile(t *testing.T) {
	t.Chdir(t.TempDir())

	launchArgs := [][]string{
		{"agent", "launch"},
		{"agent", "launch", "--provider", "ollama", "--start-server"},
	}
	for _, args := range launchArgs {
		hook := NewTimeoutHook()
		hook.SetEnabled(true)
		hook.SetMaxTimeout(4 * time.Hour)
		normalized := hook.normalizeCommand("zqk", args)

		if got := hook.getTimeoutForCommand(normalized, nil); got != agentLaunchDefaultTimeout {
			t.Errorf("%v: getTimeoutForCommand = %v, want %v", args, got, agentLaunchDefaultTimeout)
		}
		if !hook.isChildMaxTimeoutExempt(normalized, false) {
			t.Errorf("%v: expected agent launch to be exempt from the 2m childMaxTimeout without command_timeouts.yaml", args)
		}
		if got := hook.getIdleShutdownDuration(normalized, 10*time.Second); got != agentLaunchDefaultIdleShutdown {
			t.Errorf("%v: getIdleShutdownDuration = %v, want %v (local models think for minutes between tool calls)", args, got, agentLaunchDefaultIdleShutdown)
		}
	}
}
