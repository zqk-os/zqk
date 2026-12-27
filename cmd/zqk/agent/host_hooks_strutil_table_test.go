package agent

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/agentonboard"
)

func renderHostHookTable(t *testing.T, render func() ([]byte, error)) string {
	t.Helper()
	out, err := render()
	require.NoError(t, err)
	return string(out)
}

func TestHostHookTables_ShowMatchesTabwriter(t *testing.T) {
	timeout := 30.0
	longCommand := strings.Repeat("a", hostHookCommandPreview+4)
	sources := []agentonboard.HostHookSource{
		{Vendor: "claude_code", Scope: "user", File: "settings.json"},
		{Vendor: "cursor", Scope: "project", File: ".cursor/hooks.json", Exists: true, Error: "invalid JSON"},
		{
			Vendor: "claude_code", Scope: "project", File: ".claude/settings.local.json", CompatOf: "local", Exists: true,
			DisableAllHooks: true, EnvKeys: []string{"A", "B"},
			Handlers: []agentonboard.HostHookHandler{
				{Event: "PreToolUse", Matcher: "Bash", Name: "zqk-pre", Command: "zqk agent hook pre-command", Timeout: &timeout},
				{Event: "Stop", Command: longCommand, Disabled: true},
				{Event: "SessionStart", Summary: "zqk session brief", Command: "ignored"},
			},
		},
		{Vendor: "grok", Scope: "project", File: ".grok/hooks.json", Exists: true, Handlers: []agentonboard.HostHookHandler{
			{Event: "PostToolUse", Command: "x\ty"},
		}},
	}
	got := renderHostHookTable(t, tabulate(func(w io.Writer) {
		for _, s := range sources {
			renderHostHookSource(w, s, false)
		}
	}))
	require.Equal(t, agentTabwriterReference(t, "",
		"claude_code user settings.json: not present",
		"cursor project .cursor/hooks.json: ERROR: invalid JSON",
		"claude_code project .claude/settings.local.json (local file, loaded for compatibility): 3 handler(s)",
		"  disableAllHooks: true (the host skips every hook)",
		"  env keys (values hidden): A, B",
		"  PreToolUse [Bash]\tzqk-pre\tenabled\ttimeout 30s\tzqk agent hook pre-command",
		"  Stop\t-\tdisabled\tno timeout\t"+longCommand[:hostHookCommandPreview]+"...",
		"  SessionStart\t-\tenabled\tno timeout\tzqk session brief",
		"grok project .grok/hooks.json: 1 handler(s)",
		"  PostToolUse\t-\tenabled\tno timeout\tx\ty",
	), got)
	require.Empty(t, renderHostHookTable(t, tabulate(func(io.Writer) {})))
}

func TestHostHookTables_DoctorMatchesTabwriter(t *testing.T) {
	clean := &agentonboard.HostHookDoctorReport{Sources: 2, Handlers: 5}
	require.Equal(t, "no problems found in 2 source(s), 5 handler(s)\n",
		renderHostHookTable(t, tabulate(func(w io.Writer) { renderHostHookDoctor(w, clean) })))

	report := &agentonboard.HostHookDoctorReport{Sources: 3, Handlers: 4, Findings: []agentonboard.HostHookFinding{
		{Severity: "error", Vendor: "cursor", Code: "missing-binary", Files: []string{".cursor/hooks.json"}, Event: "preToolUse", Matcher: "Shell", Message: "zqk not on PATH"},
		{Severity: "warning", Vendor: "claude_code", Code: "dup", Files: []string{"a.json", "b.json"}, Message: "duplicate handler"},
	}}
	require.Equal(t, agentTabwriterReference(t, "",
		"SEVERITY\tVENDOR\tCODE\tWHERE\tPROBLEM",
		"error\tcursor\tmissing-binary\t.cursor/hooks.json preToolUse [Shell]\tzqk not on PATH",
		"warning\tclaude_code\tdup\ta.json, b.json\tduplicate handler",
		"",
		"2 finding(s) in 3 source(s), 4 handler(s)",
	), renderHostHookTable(t, tabulate(func(w io.Writer) { renderHostHookDoctor(w, report) })))
}

func TestHostHookCommandLabel_ByteCutIsRuneSafe(t *testing.T) {
	command := strings.Repeat("a", hostHookCommandPreview-1) + "éé"
	require.Equal(t, strings.Repeat("a", hostHookCommandPreview-1)+"...", hostHookCommandLabel(agentonboard.HostHookHandler{Command: command}, false))
	require.Equal(t, command, hostHookCommandLabel(agentonboard.HostHookHandler{Command: command}, true))
	exact := strings.Repeat("b", hostHookCommandPreview)
	require.Equal(t, exact, hostHookCommandLabel(agentonboard.HostHookHandler{Command: exact}, false))
}
