package agentonboard

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
)

// claudeProjectFixture uses a four-space indent, non-alphabetical keys, an env block
// and a literal credential assignment so edits can prove they keep all of it.
const claudeProjectFixture = `{
    "permissions": {
        "allow": ["Bash(ls)"]
    },
    "env": {
        "API_TOKEN": "s3cr3t-env-value"
    },
    "hooks": {
        "PreToolUse": [
            {
                "matcher": "Bash",
                "hooks": [
                    {
                        "type": "command",
                        "command": "SERVICE_TOKEN=s3cr3t-inline ./scripts/audit.sh",
                        "timeout": 5
                    }
                ]
            }
        ]
    }
}
`

func planHostHook(t *testing.T, p HostHookPaths, req HostHookEditRequest) *HostHookEditPlan {
	t.Helper()
	plan, err := PlanHostHookEdit(p, req)
	require.NoError(t, err)
	return plan
}

func applyHostHook(t *testing.T, p HostHookPaths, req HostHookEditRequest) *HostHookEditPlan {
	t.Helper()
	plan := planHostHook(t, p, req)
	require.NoError(t, ApplyHostHookEdit(plan))
	return plan
}

func claudeReq(action, scope, name string) HostHookEditRequest {
	return HostHookEditRequest{Action: action, Vendor: HostHookVendorClaudeCode, Scope: scope, Name: name}
}

// claudeFixtureProject seeds the project Claude Code settings with claudeProjectFixture.
func claudeFixtureProject(t *testing.T) (p HostHookPaths, settings string) {
	t.Helper()
	p = newHostHookPaths(t)
	settings = filepath.Join(p.ProjectRoot, ".claude", "settings.json")
	writeHostHookFixture(t, settings, claudeProjectFixture)
	return p, settings
}

func TestHostHookAddIsIdempotentAndRemoveRestoresBytes(t *testing.T) {
	p, settings := claudeFixtureProject(t)

	added := applyHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeProject, "pre-command"))
	assert.True(t, added.Changed)
	assert.Equal(t, "agent hook pre-command --vendor claude_code", added.Summary)
	got := readHostHookFixture(t, settings)
	assert.True(t, strings.HasPrefix(got, claudeProjectFixture[:strings.Index(claudeProjectFixture, `"hooks": {`)]))
	assert.Contains(t, got, "s3cr3t-env-value")
	assert.Contains(t, got, "SERVICE_TOKEN=s3cr3t-inline ./scripts/audit.sh")
	assert.Equal(t, 1, strings.Count(got, `"matcher": "Bash"`), "handler joins the existing Bash group")
	assert.Contains(t, got, "\n                    {\n                        \"command\": ")

	again := planHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeProject, "pre-command"))
	assert.False(t, again.Changed)
	assert.Equal(t, 1, again.Matched)
	assert.Contains(t, again.Note, "already present")
	assert.Empty(t, again.Changes)

	removed := applyHostHook(t, p, claudeReq(HostHookActionRemove, HostHookScopeProject, "pre-command"))
	assert.True(t, removed.Changed)
	assert.Equal(t, claudeProjectFixture, readHostHookFixture(t, settings))

	gone := planHostHook(t, p, claudeReq(HostHookActionRemove, HostHookScopeProject, "pre-command"))
	assert.False(t, gone.Changed)
	assert.Equal(t, "not present", gone.Note)
}

func TestHostHookDryRunPlanWritesNothingAndRedactsDiff(t *testing.T) {
	p, settings := claudeFixtureProject(t)

	plan := planHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeProject, "pre-command"))
	require.Len(t, plan.Changes, 1)
	assert.Equal(t, claudeProjectFixture, readHostHookFixture(t, settings))
	diff := plan.Changes[0].Diff
	assert.Contains(t, diff, "--- a/.claude/settings.json")
	assert.Contains(t, diff, "+                        \"command\": ")
	assert.Contains(t, diff, "SERVICE_TOKEN="+secretpatterns.RedactedValue)
	assert.Contains(t, diff, `BIN=\"$_MAIN/bin/zqk\"`, "variable expansions stay readable")
	assert.NotContains(t, diff, "s3cr3t")

	envPlan := planHostHook(t, p, HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorClaudeCode,
		Scope: HostHookScopeProject, Event: "SessionEnd", Command: "./scripts/bye.sh"})
	require.Len(t, envPlan.Changes, 1)
	assert.NotContains(t, envPlan.Changes[0].Diff, "s3cr3t")
}

func TestHostHookDisableEnableRoundTrip(t *testing.T) {
	p := newHostHookPaths(t)
	settings := filepath.Join(p.ProjectRoot, ".claude", "settings.local.json")
	applyHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeLocal, "session-start"))
	enabled := readHostHookFixture(t, settings)

	disabled := applyHostHook(t, p, claudeReq(HostHookActionDisable, HostHookScopeLocal, "session-start"))
	require.Len(t, disabled.Changes, 2)
	assert.Equal(t, "{}\n", readHostHookFixture(t, settings))
	stash := readHostHookFixture(t, filepath.Join(p.ProjectRoot, filepath.FromSlash(hostHookStashRel)))
	assert.Contains(t, stash, `"scope": "local"`)
	assert.Contains(t, stash, "agent hook session-start")

	sources, err := LoadHostHooks(p, []string{HostHookVendorClaudeCode})
	require.NoError(t, err)
	local := findHostHookSource(t, sources, HostHookScopeLocal, ".claude/settings.local.json")
	require.Len(t, local.Handlers, 1)
	assert.True(t, local.Handlers[0].Disabled)
	assert.Equal(t, "session-start", local.Handlers[0].Name)

	again := planHostHook(t, p, claudeReq(HostHookActionDisable, HostHookScopeLocal, "session-start"))
	assert.False(t, again.Changed)
	assert.Equal(t, "already disabled", again.Note)
	addWhileDisabled := planHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeLocal, "session-start"))
	assert.False(t, addWhileDisabled.Changed)
	assert.Contains(t, addWhileDisabled.Note, "disabled")

	applyHostHook(t, p, claudeReq(HostHookActionEnable, HostHookScopeLocal, "session-start"))
	assert.Equal(t, enabled, readHostHookFixture(t, settings))
	noop := planHostHook(t, p, claudeReq(HostHookActionEnable, HostHookScopeLocal, "session-start"))
	assert.Equal(t, "already enabled", noop.Note)
	assert.False(t, noop.Changed)
}

func TestHostHookEnableDisableRequireAMatch(t *testing.T) {
	p := newHostHookPaths(t)
	_, err := PlanHostHookEdit(p, claudeReq(HostHookActionDisable, HostHookScopeProject, "pre-edit"))
	assert.ErrorContains(t, err, "nothing to disable")
	_, err = PlanHostHookEdit(p, claudeReq(HostHookActionEnable, HostHookScopeProject, "pre-edit"))
	assert.ErrorContains(t, err, "agent hook add")
}

func findHostHookSource(t *testing.T, sources []HostHookSource, scope, file string) HostHookSource {
	t.Helper()
	for _, s := range sources {
		if s.Scope == scope && s.File == file {
			return s
		}
	}
	require.Failf(t, "source not found", "%s %s", scope, file)
	return HostHookSource{}
}

func TestHostHookCursorFlatEntries(t *testing.T) {
	p := newHostHookPaths(t)
	req := HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorCursor, Scope: HostHookScopeProject, Name: "pre-edit"}
	applyHostHook(t, p, req)
	got := readHostHookFixture(t, filepath.Join(p.ProjectRoot, ".cursor", "hooks.json"))
	assert.True(t, strings.HasPrefix(got, "{\n  \"version\": 1,\n  \"hooks\": {\n    \"preToolUse\": [\n      {\n        \"command\": "), got)
	assert.Contains(t, got, `"matcher": "Write|Edit|MultiEdit|StrReplace|NotebookEdit"`)

	custom := HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorCursor, Scope: HostHookScopeProject,
		Event: "beforeShellExecution", Matcher: "git", Command: "./scripts/guard.sh", Timeout: 7}
	applyHostHook(t, p, custom)
	got = readHostHookFixture(t, filepath.Join(p.ProjectRoot, ".cursor", "hooks.json"))
	assert.Contains(t, got, "\"beforeShellExecution\": [\n      {\n        \"command\": \"./scripts/guard.sh\",\n        \"matcher\": \"git\",\n        \"timeout\": 7\n      }")

	custom.Action = HostHookActionRemove
	custom.Timeout = 0
	applyHostHook(t, p, custom)
	assert.NotContains(t, readHostHookFixture(t, filepath.Join(p.ProjectRoot, ".cursor", "hooks.json")), "beforeShellExecution")

	_, err := PlanHostHookEdit(p, HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorCursor, Scope: HostHookScopeLocal, Name: "pre-edit"})
	assert.ErrorContains(t, err, `no "local" hook scope`)
}

func TestHostHookGrokWritesZQKFileAndEditsExistingOnes(t *testing.T) {
	p := newHostHookPaths(t)
	other := filepath.Join(p.ProjectRoot, ".grok", "hooks", "cap-stop.json")
	writeHostHookFixture(t, other, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"\"$GROK_WORKSPACE_ROOT/bin/zqk\" agent hook continuation --vendor grok_build","timeout":45}]}]}}`)
	req := HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorGrokBuild, Scope: HostHookScopeProject, Name: "continuation"}

	present := planHostHook(t, p, req)
	assert.False(t, present.Changed)
	assert.Contains(t, present.Note, ".grok/hooks/cap-stop.json")

	req.Name = "subagent-start"
	added := applyHostHook(t, p, req)
	require.Len(t, added.Changes, 1)
	assert.Equal(t, ".grok/hooks/zqk.json", added.Changes[0].File)
	got := readHostHookFixture(t, filepath.Join(p.ProjectRoot, ".grok", "hooks", "zqk.json"))
	assert.Contains(t, got, `${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-`)
	assert.Contains(t, got, "agent hook pre-subagent --vendor claude_code")

	req.Action, req.Name = HostHookActionRemove, "continuation"
	applyHostHook(t, p, req)
	assert.Equal(t, "{}", readHostHookFixture(t, other))
}

func TestHostHookUserScopeAvoidsProjectPaths(t *testing.T) {
	p := newHostHookPaths(t)
	applyHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeUser, "continuation"))
	got := readHostHookFixture(t, filepath.Join(p.HomeDir, ".claude", "settings.json"))
	assert.NotContains(t, got, p.ProjectRoot)
	assert.Contains(t, got, "agent hook continuation --vendor claude_code --require-gate")

	disabled := applyHostHook(t, p, claudeReq(HostHookActionDisable, HostHookScopeUser, "continuation"))
	require.Len(t, disabled.Changes, 2)
	assert.Equal(t, "~/"+hostHookStashRel, disabled.Changes[1].File)
	assert.FileExists(t, filepath.Join(p.HomeDir, filepath.FromSlash(hostHookStashRel)))
}

func TestHostHookCommandTargetNewGroupKeepsModes(t *testing.T) {
	p := newHostHookPaths(t)
	settings := filepath.Join(p.ProjectRoot, ".claude", "settings.json")
	writeHostHookFixture(t, settings, `{"hooks":{}}`)
	req := HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorClaudeCode, Scope: HostHookScopeProject,
		Event: "PreToolUse", Matcher: "Write", Command: "./scripts/lint.sh"}
	applyHostHook(t, p, req)
	assert.Equal(t, `{"hooks":{"PreToolUse":[{"hooks":[{"command":"./scripts/lint.sh","timeout":30,"type":"command"}],"matcher":"Write"}]}}`,
		readHostHookFixture(t, settings))

	req.Matcher = "Edit"
	assert.True(t, planHostHook(t, p, req).Changed, "matcher is part of a command target")
	req.Matcher = "Write"
	req.Action = HostHookActionRemove
	applyHostHook(t, p, req)
	assert.Equal(t, `{}`, readHostHookFixture(t, settings))
}

func TestHostHookEditRejectsBadRequests(t *testing.T) {
	p := newHostHookPaths(t)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".claude", "settings.json"), `{"hooks": [`)
	cases := map[string]HostHookEditRequest{
		"invalid json":   claudeReq(HostHookActionAdd, HostHookScopeProject, "pre-edit"),
		"no scope":       claudeReq(HostHookActionAdd, "", "pre-edit"),
		"unknown name":   claudeReq(HostHookActionAdd, HostHookScopeLocal, "nope"),
		"unknown action": claudeReq("toggle", HostHookScopeLocal, "pre-edit"),
		"name and cmd":   {Action: HostHookActionAdd, Vendor: HostHookVendorClaudeCode, Scope: HostHookScopeLocal, Name: "pre-edit", Command: "x"},
		"no command":     {Action: HostHookActionAdd, Vendor: HostHookVendorClaudeCode, Scope: HostHookScopeLocal, Event: "Stop"},
		"unknown vendor": {Action: HostHookActionAdd, Vendor: "vim", Scope: HostHookScopeLocal, Event: "Stop", Command: "x"},
	}
	for name, req := range cases {
		_, err := PlanHostHookEdit(p, req)
		assert.Error(t, err, name)
	}
}
