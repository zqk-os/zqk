package configsync

import (
	"testing"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// GH #3566: `zqk agent launch` runs a local model for hours with minutes between
// tool calls, so consumer repos must cover it even without a config rule.
func TestRequiredTimeoutCommands_IncludeAgentLaunchCoveredByBuiltin(t *testing.T) {
	required := DefaultRequiredTimeoutCommands()
	found := false
	for _, cmd := range required {
		found = found || cmd == "agent launch"
	}
	if !found {
		t.Fatalf("DefaultRequiredTimeoutCommands() = %v, want it to include \"agent launch\"", required)
	}
	builtins := clipkg.BuiltinCommandTimeoutPatterns()
	if !isTimeoutCommandCovered("zqk agent launch ", nil, builtins) {
		t.Fatalf("built-in timeout patterns %v do not cover zqk agent launch", builtins)
	}
	if isTimeoutCommandCovered("zqk agent launcher ", nil, []string{"agent launch"}) {
		t.Fatal("the agent launch fragment must match on command-path token boundaries")
	}
}
