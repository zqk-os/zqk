package agentonboard

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func stubLookPath(onPath ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, p := range onPath {
			if p == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", errors.New("not found")
	}
}

func installProjectBinary(t *testing.T, root string) {
	t.Helper()
	bin := filepath.Join(root, "bin", brand.ExecutableName())
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(bin)))
	require.NoError(t, fileutil.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755))
}

func diagnose(t *testing.T, p HostHookPaths, vendors []string, onPath ...string) *HostHookDoctorReport {
	t.Helper()
	report, err := DiagnoseHostHooks(HostHookDoctorOptions{Paths: p, Vendors: vendors, LookPath: stubLookPath(onPath...)})
	require.NoError(t, err)
	return report
}

func findingCodes(r *HostHookDoctorReport) map[string]int {
	codes := map[string]int{}
	for _, f := range r.Findings {
		codes[f.Vendor+":"+f.Code]++
	}
	return codes
}

func TestHostHookDoctorCleanOnboardDefaults(t *testing.T) {
	p := newHostHookPaths(t)
	installProjectBinary(t, p.ProjectRoot)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".claude", "settings.json"), DefaultClaudeCodeSettingsJSONForRoot(p.ProjectRoot))
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".cursor", "hooks.json"), DefaultCursorHooksJSONForRoot(p.ProjectRoot))
	report := diagnose(t, p, []string{HostHookVendorClaudeCode, HostHookVendorCursor})
	assert.Empty(t, report.Findings)
	assert.Equal(t, 2, report.Sources)
	assert.Equal(t, 9, report.Handlers)

	g := newHostHookPaths(t)
	installProjectBinary(t, g.ProjectRoot)
	for _, name := range []string{"subagent-start", "continuation"} {
		applyHostHook(t, g, HostHookEditRequest{Action: HostHookActionAdd, Vendor: HostHookVendorGrokBuild, Scope: HostHookScopeProject, Name: name})
	}
	assert.Empty(t, diagnose(t, g, nil).Findings)
}

func TestHostHookDoctorReportsEachProblemClass(t *testing.T) {
	p := newHostHookPaths(t)
	installProjectBinary(t, p.ProjectRoot)
	writeHostHookFixture(t, filepath.Join(p.HomeDir, ".claude", "settings.json"),
		`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"zqk agent hook session-start --vendor claude_code","timeout":10}]}]}}`)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".claude", "settings.json"), `{"hooks":{
  "PreToolUsee": [{"hooks": [{"type": "command", "command": "echo typo", "timeout": 1}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "./scripts/missing.sh"}]}],
  "PreToolUse": [
    {"matcher": "Bash", "hooks": [{"type": "command", "command": "echo a", "timeout": 1}, {"type": "command", "command": "echo b", "timeout": 1}]},
    {"matcher": "Write", "hooks": [{"type": "command", "command": "/Users/alice/bin/tool --x", "timeout": 1}]},
    {"matcher": "Agent", "hooks": [{"type": "command", "command": "\"$CLAUDE_PROJECT_DIR/bin/zqk\" agent hook pre-subagent --vendor claude_code", "timeout": 30}]},
    {"matcher": "Read", "hooks": [{"type": "command", "command": "\"$CLAUDE_PROJECT_DIR/bin/zqk\" agent hook pre-command --vendor cursor", "timeout": 5}]}
  ],
  "SessionStart": [{"hooks": [{"type": "command", "command": "\"$CLAUDE_PROJECT_DIR/bin/zqk\" agent hook session-start --vendor claude_code", "timeout": 10}]}]
}}`)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".cursor", "hooks.json"), `{"version":1,"hooks":[]}`)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".grok", "hooks", "zqk.json"),
		`{"hooks":{"PreToolUse":[{"matcher":"Agent","hooks":[{"type":"command","command":"zqk agent hook pre-subagent --vendor claude_code","timeout":30}]}]}}`)

	report := diagnose(t, p, nil, "echo", "zqk")
	codes := findingCodes(report)
	for _, want := range []string{
		"claude_code:" + HostHookFindingUnknownEvent,
		"claude_code:" + HostHookFindingNoTimeout,
		"claude_code:" + HostHookFindingMissingExecutable,
		"claude_code:" + HostHookFindingStacked,
		"claude_code:" + HostHookFindingAbsolutePath,
		"claude_code:" + HostHookFindingDuplicate,
		"cursor:" + HostHookFindingInvalidConfig,
		"grok_build:" + HostHookFindingMisrouted,
	} {
		assert.Positive(t, codes[want], want)
	}
	assert.Equal(t, 2, codes["claude_code:"+HostHookFindingMissingExecutable], "missing script and absolute tool")
	assert.Equal(t, 2, codes["claude_code:"+HostHookFindingMisrouted], "PreToolUse pre-subagent and wrong --vendor")
	for _, f := range report.Findings {
		if f.Code == HostHookFindingDuplicate && f.Vendor == HostHookVendorClaudeCode {
			assert.Equal(t, []string{"project:.claude/settings.json", "user:~/.claude/settings.json"}, f.Files)
			assert.Equal(t, "agent hook session-start", f.Summary)
		}
	}
}

func TestHostHookDoctorResolvesZQKBinary(t *testing.T) {
	p := newHostHookPaths(t)
	applyHostHook(t, p, claudeReq(HostHookActionAdd, HostHookScopeProject, "session-start"))
	vendors := []string{HostHookVendorClaudeCode}
	assert.Equal(t, 1, findingCodes(diagnose(t, p, vendors))["claude_code:"+HostHookFindingMissingExecutable])
	assert.Empty(t, diagnose(t, p, vendors, brand.ExecutableName()).Findings, "binary on PATH")

	main := t.TempDir()
	installProjectBinary(t, main)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".git"), "gitdir: "+filepath.Join(main, ".git", "worktrees", "wt")+"\n")
	assert.Equal(t, main, mainCheckoutRoot(p.ProjectRoot))
	assert.Empty(t, diagnose(t, p, vendors).Findings, "main checkout of a linked worktree")
}

func TestHostHookDoctorAcceptsDocumentedClaudeCodeEvents(t *testing.T) {
	p := newHostHookPaths(t)
	installProjectBinary(t, p.ProjectRoot)
	writeHostHookFixture(t, filepath.Join(p.ProjectRoot, ".claude", "settings.json"), `{"hooks":{
  "PostToolUseFailure": [{"hooks": [{"type": "command", "command": "echo fail", "timeout": 5}]}],
  "PermissionDenied": [{"hooks": [{"type": "command", "command": "echo deny", "timeout": 5}]}],
  "Setup": [{"hooks": [{"type": "command", "command": "echo setup", "timeout": 5}]}],
  "NotARealClaudeEvent": [{"hooks": [{"type": "command", "command": "echo unknown", "timeout": 5}]}]
}}`)
	report := diagnose(t, p, []string{HostHookVendorClaudeCode}, "echo")
	var unknown []string
	for _, f := range report.Findings {
		if f.Code == HostHookFindingUnknownEvent {
			unknown = append(unknown, f.Event)
		}
	}
	assert.Equal(t, []string{"NotARealClaudeEvent"}, unknown)
}

func TestHostHookDoctorStaticHelpers(t *testing.T) {
	assert.Equal(t, "/home/me/x.sh", hardcodedAbsolutePath(`BIN="${A:-${B:-/abs/root}}/bin/zqk"; /home/me/x.sh 2>/dev/null`))
	assert.Empty(t, hardcodedAbsolutePath(`/usr/bin/env bash -c "cat /etc/hosts" >/dev/null`))
	assert.Equal(t, "./run.sh", leadingProgram(`FOO=1 exec "./run.sh" --x`))
	assert.Empty(t, leadingProgram(`"$BIN" agent hook x`))
	assert.Equal(t, "notify", leadingProgram("if notify; then :; fi"))
	assert.Equal(t, "cursor", hostHookVendorArg("zqk agent hook pre-edit --vendor=cursor"))
	assert.Empty(t, hostHookSubcommand("echo agent"))
	assert.Empty(t, mainCheckoutRoot(t.TempDir()))
}
