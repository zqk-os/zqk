package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type hostHookCmdEnv struct {
	root string
	home string
}

func newHostHookCmdEnv(t *testing.T) hostHookCmdEnv {
	t.Helper()
	env := hostHookCmdEnv{root: t.TempDir(), home: t.TempDir()}
	t.Setenv("HOME", env.home)
	return env
}

func (e hostHookCmdEnv) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewAgentHookCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(e.root))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	cmd.SilenceUsage = true
	err := cmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	return out.String(), err
}

func (e hostHookCmdEnv) write(t *testing.T, rel, content string) {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(rel))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), 0o644))
}

func TestAgentHookManagementCommandsRegistered(t *testing.T) {
	cmd := NewAgentHookCmd()
	assert.Contains(t, cmd.Aliases, "hooks")
	for _, name := range []string{"list", "show", "add", "remove", "enable", "disable", "doctor"} {
		sub, _, err := cmd.Find([]string{name})
		require.NoError(t, err, name)
		require.Equal(t, name, sub.Name())
		assert.Equal(t, "false", sub.Annotations[cli.AnnRequiresStorage], name)
		assert.Equal(t, "false", sub.Annotations[cli.AnnRequiresSession], name)
	}
	rm, _, err := cmd.Find([]string{"rm"})
	require.NoError(t, err)
	assert.Equal(t, "remove", rm.Name())
}

func TestAgentHookListCatalogue(t *testing.T) {
	env := newHostHookCmdEnv(t)
	out, err := env.run(t, "list", "--vendor", "grok", "-f", "json")
	require.NoError(t, err)
	var parsed HostHookListOutput
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	require.Len(t, parsed.Hooks, 2)
	assert.Equal(t, agentonboard.HostHookVendorGrokBuild, parsed.Hooks[0].Vendor)
	assert.Contains(t, parsed.Events[agentonboard.HostHookVendorGrokBuild], "SubagentStart")

	text, err := env.run(t, "list")
	require.NoError(t, err)
	assert.Contains(t, text, "claude_code  pre-edit")
	assert.Contains(t, text, "cursor events: ")

	_, err = env.run(t, "list", "--vendor", "vim")
	assert.ErrorContains(t, err, "not a managed agent host")
}

func TestAgentHookAddDryRunThenApplyIsIdempotent(t *testing.T) {
	env := newHostHookCmdEnv(t)
	target := filepath.Join(env.root, ".grok", "hooks", "zqk.json")
	args := []string{"add", "subagent-start", "--vendor", "grok_build", "--scope", "project"}

	out, err := env.run(t, append(args, "--dry-run")...)
	require.NoError(t, err)
	assert.Contains(t, out, "dry run: add subagent-start (grok_build project) would change 1 file(s); nothing written")
	assert.Contains(t, out, "+++ b/.grok/hooks/zqk.json")
	assert.False(t, fileutil.Exists(target))

	out, err = env.run(t, args...)
	require.NoError(t, err)
	assert.Contains(t, out, "updated .grok/hooks/zqk.json")
	assert.True(t, fileutil.Exists(target))

	out, err = env.run(t, append(args, "-f", "json")...)
	require.NoError(t, err)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	assert.Equal(t, false, parsed["changed"])
	assert.Equal(t, false, parsed["applied"])
	assert.Contains(t, parsed["note"], "already present")
}

func TestAgentHookEditFlagValidation(t *testing.T) {
	env := newHostHookCmdEnv(t)
	_, err := env.run(t, "add", "pre-edit", "--scope", "project")
	assert.ErrorContains(t, err, "--vendor is required")
	_, err = env.run(t, "add", "pre-edit", "--vendor", "cursor")
	assert.ErrorContains(t, err, "--scope is required")
	_, err = env.run(t, "disable", "pre-edit", "--vendor", "cursor", "--scope", "user")
	assert.ErrorContains(t, err, "nothing to disable")
}

func TestAgentHookShowRedactsAndFiltersScope(t *testing.T) {
	env := newHostHookCmdEnv(t)
	env.write(t, ".claude/settings.local.json",
		`{"env":{"ANTHROPIC_API_KEY":"sk-ant-local-secret"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"PAGER_TOKEN=pt-secret ./notify.sh","timeout":5}]}]}}`)
	out, err := env.run(t, "show", "--vendor", "claude_code", "--scope", "local", "-f", "json")
	require.NoError(t, err)
	assert.NotContains(t, out, "sk-ant-local-secret")
	assert.NotContains(t, out, "pt-secret")
	var parsed HostHookShowOutput
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	require.Len(t, parsed.Sources, 1)
	assert.Equal(t, []string{"ANTHROPIC_API_KEY"}, parsed.Sources[0].EnvKeys)

	text, err := env.run(t, "show", "--vendor", "claude_code", "--scope", "local", "-v")
	require.NoError(t, err)
	assert.Contains(t, text, "env keys (values hidden): ANTHROPIC_API_KEY")
	assert.Contains(t, text, "Stop  -  enabled  timeout 5s  PAGER_TOKEN=[REDACTED] ./notify.sh")
	assert.NotContains(t, text, "secret")
}

func TestAgentHookDoctorExitCode(t *testing.T) {
	env := newHostHookCmdEnv(t)
	out, err := env.run(t, "doctor")
	require.NoError(t, err)
	assert.Contains(t, out, "no problems found")

	env.write(t, ".grok/hooks/team.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"./missing-script.sh"}]}]}}`)
	out, err = env.run(t, "doctor", "--vendor", "grok_build")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "agent hook doctor: 2 finding(s)")
	assert.Contains(t, out, "no_timeout")
	assert.Contains(t, out, "missing_executable")
}

func TestAgentHookAgentProcessNeedsGrantForProtectedPaths(t *testing.T) {
	env := newHostHookCmdEnv(t)
	t.Setenv(zqkenv.AgentID().Key, "engineer-gh3571-test")
	args := []string{"add", "pre-edit", "--vendor", "claude_code", "--scope", "project"}

	out, err := env.run(t, append(args, "--dry-run")...)
	require.NoError(t, err, "dry runs never write and need no grant")
	assert.Contains(t, out, "nothing written")

	_, err = env.run(t, args...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Protected-path write denied")
	assert.False(t, fileutil.Exists(filepath.Join(env.root, ".claude", "settings.json")))

	_, err = env.run(t, "add", "pre-edit", "--vendor", "claude_code", "--scope", "user")
	require.NoError(t, err, "user scope is outside the project's protected paths")
}

func TestHostHookCommandRenderers(t *testing.T) {
	timeout := 2.5
	h := agentonboard.HostHookHandler{Event: "PreToolUse", Matcher: "Bash", Command: string(bytes.Repeat([]byte("x"), 120)), Timeout: &timeout}
	assert.Equal(t, "PreToolUse [Bash]", hostHookEventLabel(h))
	assert.Equal(t, "timeout 2.5s", hostHookTimeoutLabel(h))
	assert.Len(t, hostHookCommandLabel(h, false), hostHookCommandPreview+3)
	assert.Len(t, hostHookCommandLabel(h, true), 120)
	assert.Equal(t, "no timeout", hostHookTimeoutLabel(agentonboard.HostHookHandler{}))

	text := renderHostHookEdit(HostHookEditOutput{HostHookEditPlan: &agentonboard.HostHookEditPlan{
		Action: "remove", Vendor: "cursor", Scope: "project", Event: "stop", Note: "not present",
	}})
	assert.Equal(t, "remove stop (cursor project): no change, not present\n", text)
}

// Zero-QA-AST guard for the agent-host hook files (#3571).
func TestHostHookFilesPassASTAudit(t *testing.T) {
	files := []string{"host_hooks.go", "host_hooks_test.go", "hook_updated_input_3571_test.go"}
	for _, name := range []string{"json", "diff", "model", "catalog", "stash", "edit", "doctor"} {
		files = append(files,
			filepath.Join("..", "..", "..", "pkg", "agentonboard", "hosthooks_"+name+".go"))
	}
	for _, name := range []string{"json", "model", "edit", "doctor"} {
		files = append(files,
			filepath.Join("..", "..", "..", "pkg", "agentonboard", "hosthooks_"+name+"_test.go"))
	}
	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err, f)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("AST violation in %s [%s] %s: %s", f, v.Severity, v.Pos, v.Message)
			}
		}
	}
}
