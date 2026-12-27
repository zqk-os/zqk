package agentonboard

import (
	"encoding/json"
	"strings"
	"testing"
)

func decodeClaudeHooks(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid settings JSON: %v\n%s", err, raw)
	}
	hooks, ok := parsed["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("missing hooks object:\n%s", raw)
	}
	return hooks
}

func managedEntryCount(entries []any, needle string) int {
	n := 0
	for _, e := range entries {
		if isManagedClaudeHookEntry(e, needle) {
			n++
		}
	}
	return n
}

// Issue #3502: agent-onboard must register a SubagentStart hook, because only its
// additionalContext reaches the subagent; Stop stays byte-for-byte unchanged.
func TestClaudeCodeSettings_RegistersSubagentStartHook_GH3502(t *testing.T) {
	root := t.TempDir()
	userSubagentStart := map[string]any{
		"matcher": "Explore",
		"hooks":   []any{map[string]any{"type": "command", "command": "echo user-hook"}},
	}
	userSettings, err := json.Marshal(map[string]any{
		"permissions": map[string]any{"ask": []any{"Bash"}},
		"hooks": map[string]any{
			"SubagentStart": []any{userSubagentStart},
			"Stop":          []any{defaultClaudeCodeStopEntry(root)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		settings    func(t *testing.T) []byte
		wantEntries int
	}{
		{name: "fresh default projection", settings: func(*testing.T) []byte { return []byte(DefaultClaudeCodeSettingsJSONForRoot(root)) }, wantEntries: 1},
		{name: "merge into empty file", settings: func(t *testing.T) []byte { return mergeOrFatal(t, nil, root) }, wantEntries: 1},
		{name: "merge preserves user SubagentStart hook", settings: func(t *testing.T) []byte { return mergeOrFatal(t, userSettings, root) }, wantEntries: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.settings(t)
			hooks := decodeClaudeHooks(t, raw)
			entries, _ := hooks["SubagentStart"].([]any)
			if len(entries) != tc.wantEntries {
				t.Fatalf("expected %d SubagentStart entries, got %d:\n%s", tc.wantEntries, len(entries), raw)
			}
			if got := managedEntryCount(entries, "agent hook pre-subagent"); got != 1 {
				t.Fatalf("expected exactly one managed SubagentStart entry, got %d:\n%s", got, raw)
			}
			managed := entries[len(entries)-1].(map[string]any)
			if _, hasMatcher := managed["matcher"]; hasMatcher {
				t.Fatalf("managed SubagentStart entry must match every agent type:\n%s", raw)
			}
			hook := managed["hooks"].([]any)[0].(map[string]any)
			cmd, _ := hook["command"].(string)
			if !strings.Contains(cmd, "agent hook pre-subagent --vendor claude_code") || !strings.Contains(cmd, "exit 0; fi") {
				t.Fatalf("SubagentStart must run the fail-open pre-subagent hook, got: %s", cmd)
			}
			if hook["timeout"] != float64(30) {
				t.Fatalf("expected 30s timeout, got %v", hook["timeout"])
			}
			assertStopEntryUnchanged(t, hooks, root, raw)
		})
	}
}

func mergeOrFatal(t *testing.T, existing []byte, root string) []byte {
	t.Helper()
	merged, _, err := mergeClaudeCodeSettingsJSON(existing, root)
	if err != nil {
		t.Fatalf("merge failed: %v", err)
	}
	again, changed, err := mergeClaudeCodeSettingsJSON(merged, root)
	if err != nil || changed || string(again) != string(merged) {
		t.Fatalf("second merge must be a no-op (changed=%v err=%v)", changed, err)
	}
	return merged
}

func assertStopEntryUnchanged(t *testing.T, hooks map[string]any, root string, raw []byte) {
	t.Helper()
	stop, _ := hooks["Stop"].([]any)
	if len(stop) != 1 || !jsonDeepEqual(stop[0], defaultClaudeCodeStopEntry(root)) {
		t.Fatalf("Stop hook must stay the gated continuation entry:\n%s", raw)
	}
	stopCmd := stop[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
	if !strings.Contains(stopCmd, "agent hook continuation --vendor claude_code --require-gate") {
		t.Fatalf("Stop command changed: %s", stopCmd)
	}
}
