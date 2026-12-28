package agentonboard

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
)

func writeLayeredHostHookFixtures(t *testing.T, p HostHookPaths) {
	t.Helper()
	writeHostHookFixture(t, filepath.Join(p.HomeDir, ".claude", "settings.json"),
		`{"env":{"OPENAI_API_KEY":"sk-user-secret-value"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"DEPLOY_KEY=hunter2 notify-send done"}]}]}}`)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".claude", "settings.json"), DefaultClaudeCodeSettingsJSONForRoot(p.ProjectRoot))
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".claude", "settings.local.json"), `{"disableAllHooks": true}`)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".cursor", "hooks.json"), DefaultCursorHooksJSONForRoot(p.ProjectRoot))
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".grok", "hooks", "broken.json"), `{"hooks":`)
}

func TestHostHookLoadReportsProvenanceWithoutEnvValues(t *testing.T) {
	p := newHostHookPaths(t)
	writeLayeredHostHookFixtures(t, p)
	sources, err := LoadHostHooks(p, nil)
	require.NoError(t, err)

	var labels []string
	for _, s := range sources {
		labels = append(labels, s.Vendor+"|"+s.Scope+"|"+s.File+"|"+s.CompatOf)
	}
	assert.Equal(t, []string{
		"claude_code|user|~/.claude/settings.json|",
		"claude_code|project|.claude/settings.json|",
		"claude_code|local|.claude/settings.local.json|",
		"cursor|user|~/.cursor/hooks.json|",
		"cursor|project|.cursor/hooks.json|",
		"grok_build|user|~/.grok/hooks/zqk.json|",
		"grok_build|project|.grok/hooks/broken.json|",
		"grok_build|user|~/.claude/settings.json|claude_code",
		"grok_build|project|.claude/settings.json|claude_code",
		"grok_build|local|.claude/settings.local.json|claude_code",
		"grok_build|user|~/.cursor/hooks.json|cursor",
		"grok_build|project|.cursor/hooks.json|cursor",
	}, labels)

	user := sources[0]
	assert.Equal(t, []string{"OPENAI_API_KEY"}, user.EnvKeys)
	require.Len(t, user.Handlers, 1)
	assert.Equal(t, "DEPLOY_KEY="+secretpatterns.RedactedValue+" notify-send done", user.Handlers[0].Command)
	assert.Nil(t, user.Handlers[0].Timeout)
	assert.True(t, sources[2].DisableAllHooks)
	assert.False(t, sources[3].Exists)
	assert.Contains(t, sources[6].Error, "invalid JSON")

	names := map[string]string{}
	for _, h := range sources[1].Handlers {
		names[h.Event+"/"+h.Matcher] = h.Name
	}
	assert.Equal(t, map[string]string{
		"SessionStart/": "session-start", "PreToolUse/Agent": "pre-subagent", "SubagentStart/": "subagent-start",
		"PreToolUse/Edit|Write|MultiEdit|NotebookEdit": "pre-edit", "PreToolUse/Bash": "pre-command", "Stop/": "continuation",
	}, names)

	out, err := json.Marshal(sources)
	require.NoError(t, err)
	for _, secret := range []string{"sk-user-secret-value", "hunter2"} {
		assert.NotContains(t, string(out), secret)
	}
}

func TestRedactHostHookCommand(t *testing.T) {
	r := secretpatterns.RedactedValue
	cases := map[string]string{
		"FOO=bar ./run.sh":                                                   "FOO=" + r + " ./run.sh",
		`export A='x y'; B="q r" run`:                                        "export A=" + r + "; B=" + r + " run",
		`BIN="${CLAUDE_PROJECT_DIR:-.}/bin/zqk"`:                             `BIN="${CLAUDE_PROJECT_DIR:-.}/bin/zqk"`,
		`_G=$(git rev-parse) && X=$HOME`:                                     `_G=$(git rev-parse) && X=$HOME`,
		"zqk agent hook continuation --max-c=500":                            "zqk agent hook continuation --max-c=500",
		`[ "$A" = "b" ] && curl -H "Authorization: Bearer abcdefghijklmnop"`: `[ "$A" = "b" ] && curl -H "Authorization: ` + r + `"`,
	}
	for in, want := range cases {
		assert.Equal(t, want, RedactHostHookCommand(in), in)
	}
}

func TestRedactHostHookTextMasksEnvBlocks(t *testing.T) {
	in := "{\n  \"env\": {\n    \"GITHUB_TOKEN\": \"ghp_x\",\n    \"MODE\": \"a \\\"b\\\"\"\n  },\n  \"model\": \"opus\"\n}\n"
	got := string(redactHostHookText([]byte(in)))
	assert.NotContains(t, got, "ghp_x")
	assert.NotContains(t, got, `a \"b\"`)
	assert.Contains(t, got, `"model": "opus"`)
}

func TestHostHookCatalogEntriesInstallTheirSubcommand(t *testing.T) {
	root := t.TempDir()
	for _, e := range HostHookCatalog("") {
		h := e.handler(root)
		require.NotNil(t, h, e.Vendor+"/"+e.Name)
		cmd := objects.GetString(h, "command")
		assert.Contains(t, cmd, "agent hook "+e.Subcommand, e.Name)
		assert.NotZero(t, h["timeout"], e.Name)
		assert.True(t, isKnownHostHookEvent(e.Vendor, e.Event), e.Event)
		match, ok := hostHookCatalogMatch(e.Vendor, e.Event, cmd)
		assert.True(t, ok)
		assert.Equal(t, e.Name, match.Name)
		assert.Empty(t, hardcodedAbsolutePath(cmd), e.Name)
		assert.Contains(t, expectedHookVendors(e.Vendor), hostHookVendorArg(cmd), e.Name)
	}
	_, ok := LookupHostHookCatalog(HostHookVendorCursor, "continuation")
	assert.False(t, ok)
	assert.Contains(t, HostHookKnownEvents(HostHookVendorCursor), "preToolUse")
}

// documentedClaudeCodeHookEvents is the event table at https://code.claude.com/docs/en/hooks.
var documentedClaudeCodeHookEvents = []string{
	"SessionStart", "Setup", "UserPromptSubmit", "UserPromptExpansion", "PreSkillShellCommand",
	"PreToolUse", "PermissionRequest", "PermissionDenied", "PostToolUse", "PostToolUseFailure",
	"PostToolBatch", "Notification", "MessageDisplay", "SubagentStart", "SubagentStop",
	"TaskCreated", "TaskCompleted", "Stop", "StopFailure", "Interrupt", "TeammateIdle",
	"InstructionsLoaded", "ConfigChange", "CwdChanged", "DirectoryAdded", "FileChanged",
	"WorktreeCreate", "WorktreeRemove", "PreCompact", "PostCompact", "PreModelSwitch",
	"PostModelSwitch", "Elicitation", "ElicitationResult", "SessionEnd",
}

func TestClaudeCodeKnownEventsMatchDocumentedHostSet(t *testing.T) {
	got := HostHookKnownEvents(HostHookVendorClaudeCode)
	assert.ElementsMatch(t, documentedClaudeCodeHookEvents, got)
	for _, event := range documentedClaudeCodeHookEvents {
		assert.True(t, isKnownHostHookEvent(HostHookVendorClaudeCode, event), event)
	}
	assert.False(t, isKnownHostHookEvent(HostHookVendorClaudeCode, "PreToolUsee"))
	assert.False(t, isKnownHostHookEvent(HostHookVendorClaudeCode, "NotARealClaudeEvent"))
}

func TestGrokHostHookCommandQuotesUnsafeRoots(t *testing.T) {
	cmd := grokHostHookCommand(`/tmp/it's "here"`, "", "pre-subagent", "--vendor claude_code")
	assert.True(t, strings.HasPrefix(cmd, `ROOT='/tmp/it'\''s "here"'; BIN="${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-$ROOT}}/bin/`), cmd)
	cont := grokHostHookContinuationGroup("")
	assert.Contains(t, mustHostHookCommand(t, cont), `SEAT="${ZQK_AGENT_ID:-${ZQK_SEAT_ID:-grok-build}}"; BIN="${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-.}}/bin/`)
	assert.Equal(t, HostHookScopes(HostHookVendorGrokBuild), []string{HostHookScopeUser, HostHookScopeProject})
}

func mustHostHookCommand(t *testing.T, group map[string]any) string {
	t.Helper()
	hooks, ok := group["hooks"].([]any)
	require.True(t, ok)
	h, ok := hooks[0].(map[string]any)
	require.True(t, ok)
	return objects.GetString(h, "command")
}
