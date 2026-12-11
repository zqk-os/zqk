package agentonboard

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/storage/wal"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWriteVendorConfigs_ClaudeSettingsJSONMerge(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	settingsPath := filepath.Join(root, ".claude", "settings.json")
	if err := fileutil.EnsureDir(filepath.Dir(settingsPath)); err != nil {
		t.Fatal(err)
	}

	// Simulate an upgraded project's existing .claude/settings.json with operator
	// permissions and a custom PreToolUse hook, but no pre-subagent hook yet.
	initial := `{
  "permissions": {
    "allow": ["Bash(go test:*)"],
    "ask": ["Bash(git push:*)"]
  },
  "env": {
    "MY_CUSTOM_FLAG": "1"
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "echo custom-bash-hook"
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo custom-stop-hook"
          }
        ]
      }
    ]
  }
}
`
	if err := fileutil.WriteSecureFile(settingsPath, []byte(initial)); err != nil {
		t.Fatal(err)
	}

	vendors := []Vendor{{
		ID:             VendorClaudeCode,
		DisplayName:    "Claude Code",
		ConfigRelPaths: []string{"CLAUDE.md"},
	}}

	// 1. Without --force: must merge pre-subagent hook AND preserve operator keys/hooks.
	wr1, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(force=false) failed: %v", err)
	}
	if !containsStr(wr1.Written, ".claude/settings.json") {
		t.Fatalf("expected .claude/settings.json in Written on upgrade without --force, got written=%v skipped=%v", wr1.Written, wr1.Skipped)
	}

	verifyMerged := func(label string) {
		t.Helper()
		raw, err := fileutil.ReadFile(settingsPath)
		if err != nil {
			t.Fatalf("%s: read settings: %v", label, err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("%s: invalid json: %v\n%s", label, err, string(raw))
		}
		perms, ok := parsed["permissions"].(map[string]any)
		if !ok {
			t.Fatalf("%s: permissions missing after merge: %s", label, string(raw))
		}
		allowList, _ := perms["allow"].([]any)
		askList, _ := perms["ask"].([]any)
		if len(allowList) != 1 || allowList[0] != "Bash(go test:*)" {
			t.Fatalf("%s: permissions.allow clobbered: %v", label, allowList)
		}
		if len(askList) != 1 || askList[0] != "Bash(git push:*)" {
			t.Fatalf("%s: permissions.ask clobbered: %v", label, askList)
		}
		envMap, _ := parsed["env"].(map[string]any)
		if envMap["MY_CUSTOM_FLAG"] != "1" {
			t.Fatalf("%s: env clobbered: %v", label, envMap)
		}
		hooksMap, _ := parsed["hooks"].(map[string]any)
		sessionList, _ := hooksMap["SessionStart"].([]any)
		if len(sessionList) != 1 {
			t.Fatalf("%s: expected exactly 1 SessionStart entry, got %d: %s", label, len(sessionList), string(raw))
		}
		if !strings.Contains(string(raw), "agent hook session-start --vendor claude_code") {
			t.Fatalf("%s: managed session-start hook missing", label)
		}
		preList, _ := hooksMap["PreToolUse"].([]any)
		if len(preList) != 4 {
			t.Fatalf("%s: expected exactly 4 PreToolUse entries (custom + pre-subagent + pre-edit + pre-command), got %d: %s", label, len(preList), string(raw))
		}
		if !strings.Contains(string(raw), "echo custom-bash-hook") {
			t.Fatalf("%s: custom PreToolUse hook lost", label)
		}
		if !strings.Contains(string(raw), "agent hook pre-subagent --vendor claude_code") {
			t.Fatalf("%s: managed pre-subagent hook missing", label)
		}
		if !strings.Contains(string(raw), "agent hook pre-edit --vendor claude_code") {
			t.Fatalf("%s: managed pre-edit hook missing", label)
		}
		if !strings.Contains(string(raw), "agent hook pre-command --vendor claude_code") {
			t.Fatalf("%s: managed pre-command hook missing", label)
		}
		if !strings.Contains(string(raw), `"Edit|Write|MultiEdit|NotebookEdit"`) {
			t.Fatalf("%s: pre-edit matcher missing", label)
		}
		stopList, _ := hooksMap["Stop"].([]any)
		if len(stopList) != 2 {
			t.Fatalf("%s: expected exactly 2 Stop entries (custom + gated continuation), got %d: %s", label, len(stopList), string(raw))
		}
		if !strings.Contains(string(raw), "echo custom-stop-hook") {
			t.Fatalf("%s: custom Stop hook lost", label)
		}
		if !strings.Contains(string(raw), "agent hook continuation --vendor claude_code --require-gate") {
			t.Fatalf("%s: managed gated Stop hook missing: %s", label, string(raw))
		}
	}

	verifyMerged("after non-force merge")

	// 2. Second run without --force: must be idempotent (no duplicate entries, reported as Skipped).
	wr2, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("second WriteVendorConfigs failed: %v", err)
	}
	if !containsStr(wr2.Skipped, ".claude/settings.json") {
		t.Fatalf("expected .claude/settings.json in Skipped on idempotent re-run, got written=%v skipped=%v", wr2.Written, wr2.Skipped)
	}
	verifyMerged("after idempotent re-run")

	// 3. With --force: must STILL preserve operator permissions/env/custom hooks!
	_, err = WriteVendorConfigs(root, vendors, false, true)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(force=true) failed: %v", err)
	}
	verifyMerged("after --force")
}

func TestDefaultClaudeCodeSettingsJSON_FreshInitHooksAndGatedStop(t *testing.T) {
	t.Parallel()
	raw := DefaultClaudeCodeSettingsJSON()

	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("DefaultClaudeCodeSettingsJSON invalid json: %v\n%s", err, raw)
	}
	hooksMap, ok := parsed["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("expected hooks map in DefaultClaudeCodeSettingsJSON: %s", raw)
	}
	stopHooks, _ := hooksMap["Stop"].([]any)
	if len(stopHooks) != 1 {
		t.Fatalf("expected 1 Stop entry (gated continuation hook), got %d: %s", len(stopHooks), raw)
	}
	sessionStart, _ := hooksMap["SessionStart"].([]any)
	if len(sessionStart) != 1 {
		t.Fatalf("expected 1 SessionStart entry, got %d: %s", len(sessionStart), raw)
	}
	preToolUse, _ := hooksMap["PreToolUse"].([]any)
	if len(preToolUse) != 3 {
		t.Fatalf("expected 3 PreToolUse entries (Agent + Edit|Write|MultiEdit|NotebookEdit + Bash), got %d: %s", len(preToolUse), raw)
	}
	for _, needle := range []string{
		"agent hook session-start --vendor claude_code",
		"agent hook pre-subagent --vendor claude_code",
		"agent hook pre-edit --vendor claude_code",
		"agent hook pre-command --vendor claude_code",
		"agent hook continuation --vendor claude_code --require-gate",
		`"matcher": "Agent"`,
		`"matcher": "Edit|Write|MultiEdit|NotebookEdit"`,
		`"matcher": "Bash"`,
	} {
		if !strings.Contains(raw, needle) {
			t.Fatalf("expected %q in DefaultClaudeCodeSettingsJSON:\n%s", needle, raw)
		}
	}
}

func TestWriteVendorConfigs_AgentHooksJSONMergePreservesCustomKeys(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hooksPath := filepath.Join(root, ".agents", "hooks.json")
	if err := fileutil.EnsureDir(filepath.Dir(hooksPath)); err != nil {
		t.Fatal(err)
	}
	initial := `{"operator-custom-hook":{"PreToolUse":[{"matcher":"Edit"}]}}`
	if err := fileutil.WriteSecureFile(hooksPath, []byte(initial)); err != nil {
		t.Fatal(err)
	}

	vendors := []Vendor{{
		ID:             VendorAgentsMD,
		ConfigRelPaths: []string{".agents/AGENTS.md"},
	}}

	wr, err := WriteVendorConfigs(root, vendors, false, true)
	if err != nil {
		t.Fatalf("WriteVendorConfigs failed: %v", err)
	}
	if !containsStr(wr.Written, ".agents/hooks.json") {
		t.Fatalf("expected .agents/hooks.json in Written, got %+v", wr)
	}
	raw, err := fileutil.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if _, ok := parsed["operator-custom-hook"]; !ok {
		t.Fatalf("operator-custom-hook was clobbered during merge: %s", string(raw))
	}
	if _, ok := parsed["subagent-context-enforcer"]; !ok {
		t.Fatalf("subagent-context-enforcer missing after merge: %s", string(raw))
	}
	if _, ok := parsed["cap-loop-anti-idle"]; !ok {
		t.Fatalf("cap-loop-anti-idle missing after merge: %s", string(raw))
	}
}

func TestWriteVendorConfigs_DirectiveFreshnessMarkers(t *testing.T) {
	t.Parallel()

	vendors := []Vendor{{
		ID:             VendorClaudeCode,
		DisplayName:    "Claude Code",
		ConfigRelPaths: []string{"CLAUDE.md"},
	}}

	t.Run("unmodified generated file is auto-refreshed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		claudePath := filepath.Join(root, "CLAUDE.md")
		oldGenerated := StampGeneratedDirective("# Old Generated Claude Guide\nOld body content.\n")
		if err := fileutil.WriteSecureFile(claudePath, []byte(oldGenerated)); err != nil {
			t.Fatal(err)
		}

		wr, err := WriteVendorConfigs(root, vendors, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if !containsStr(wr.Written, "CLAUDE.md") {
			t.Fatalf("expected unmodified generated CLAUDE.md to be auto-refreshed, got written=%v skipped=%v warnings=%v", wr.Written, wr.Skipped, wr.Warnings)
		}
		if len(wr.Warnings) != 0 {
			t.Fatalf("unexpected warnings on clean auto-refresh: %v", wr.Warnings)
		}
		got, err := fileutil.ReadFile(claudePath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "Operator Control & Permissions") {
			t.Fatalf("expected refreshed canonical ClaudeCodeBootPayload, got:\n%s", string(got))
		}
		if !strings.Contains(string(got), "-generated: sha256=") {
			t.Fatalf("expected freshness marker in refreshed file, got:\n%s", string(got))
		}
	})

	t.Run("hand-edited generated file is preserved with warning", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		claudePath := filepath.Join(root, "CLAUDE.md")
		stamped := StampGeneratedDirective("# Original Generated Guide\n")
		edited := strings.Replace(stamped, "Original", "Operator Hand-Edited", 1)
		if err := fileutil.WriteSecureFile(claudePath, []byte(edited)); err != nil {
			t.Fatal(err)
		}

		wr, err := WriteVendorConfigs(root, vendors, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if !containsStr(wr.Skipped, "CLAUDE.md") {
			t.Fatalf("expected hand-edited CLAUDE.md to be skipped, got written=%v skipped=%v", wr.Written, wr.Skipped)
		}
		if len(wr.Warnings) == 0 || !strings.Contains(wr.Warnings[0], "--force") {
			t.Fatalf("expected warning mentioning --force for hand-edited file, got: %v", wr.Warnings)
		}
		got, err := fileutil.ReadFile(claudePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != edited {
			t.Fatalf("hand-edited CLAUDE.md must be preserved untouched")
		}
	})

	t.Run("legacy unmarked v0.7.0 file is preserved with warning", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		claudePath := filepath.Join(root, "CLAUDE.md")
		legacy := "# Agent Boot Protocol\n## Continuous Autonomous Loop Discipline\nNEVER yield control or go idle.\n"
		if err := fileutil.WriteSecureFile(claudePath, []byte(legacy)); err != nil {
			t.Fatal(err)
		}

		res, err := Run(Options{
			ProjectRoot:  root,
			SkipSeat:     true,
			SessionOK:    true,
			VendorFilter: NormalizeVendorFilter("claude_code"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "older version") {
			t.Fatalf("expected legacy out-of-date warning in Result.Warnings, got: %v", res.Warnings)
		}
		got, err := fileutil.ReadFile(claudePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != legacy {
			t.Fatalf("legacy CLAUDE.md must be preserved when --force is false")
		}
	})
}

func TestRun_ClaudeCodeEnvScopedHostDetection(t *testing.T) {
	t.Setenv("ZQK_TEST_ALLOW_HOST_ENV", "1")
	t.Setenv("CLAUDECODE", "1")

	root := t.TempDir()
	detectedBefore := DetectVendors(root)
	if len(detectedBefore) != 1 || detectedBefore[0].ID != VendorClaudeCode {
		t.Fatalf("expected only claude_code detected via CLAUDECODE=1, got %+v", detectedBefore)
	}

	res, err := Run(Options{
		ProjectRoot: root,
		SkipSeat:    true,
		SessionOK:   true,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected success, got %s", res.Status)
	}

	// Expected Claude Code + universal files exist
	for _, mustExist := range []string{"CLAUDE.md", ".claude/settings.json", ".agents/AGENTS.md"} {
		if !fileutil.Exists(filepath.Join(root, filepath.FromSlash(mustExist))) {
			t.Fatalf("expected %s to exist", mustExist)
		}
	}

	// Unrelated vendor markers must NOT be planted (#1307)
	for _, mustNotExist := range []string{
		".zed", ".rules", ".continue", ".continuerules",
		".aider.conf.yml", "CONVENTIONS.md", ".roo", ".roorules",
		".cline", ".clinerules", ".windsurf", ".windsurfrules",
		".ide", ".iderules", ".cursor", "GEMINI.md", "ANTIGRAVITY.md",
	} {
		if fileutil.Exists(filepath.Join(root, filepath.FromSlash(mustNotExist))) {
			t.Fatalf("unexpected vendor artifact %s planted in Claude Code-only repo", mustNotExist)
		}
	}

	// Re-detecting after onboard must report only agents_md + claude_code (not 11 hosts)
	detectedAfter := DetectVendors(root)
	if len(detectedAfter) > 2 {
		t.Fatalf("expected at most 2 detected hosts (agents_md + claude_code), got %d: %+v", len(detectedAfter), detectedAfter)
	}
	if refs := wal.ObjectWALRefCountForTest(root); refs != 0 {
		t.Fatalf("expected WAL ref count 0 after Run returns (prevents TempDir RemoveAll flake), got %d", refs)
	}
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}
