package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/clihooks"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/outboundguard"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const reasonSearchIntercepted = "Intercepted search: redirected to token-budgeted zqk grep trigram engine"

func TestRunPreCommandHook_Rewrites(t *testing.T) {
	tests := []struct {
		name                string
		inputJSON           string
		expectedRewritten   bool
		expectedCommandLine string
	}{
		{
			name: "top level command_line with grep",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "grep -rn 'foo' .",
				"cwd": "/path/to/project"
			}`,
			expectedRewritten:   true,
			expectedCommandLine: `zqk grep "foo"`,
		},
		{
			name: "top level CommandLine with grep",
			inputJSON: `{
				"tool_name": "run_command",
				"CommandLine": "grep -rn 'foo' .",
				"cwd": "/path/to/project"
			}`,
			expectedRewritten:   true,
			expectedCommandLine: `zqk grep "foo"`,
		},
		{
			name: "nested tool_args command",
			inputJSON: `{
				"tool_name": "run_command",
				"tool_args": {
					"command": "grep -rnwi 'bar' pkg/"
				},
				"cwd": "/path/to/project"
			}`,
			expectedRewritten:   true,
			expectedCommandLine: `zqk grep -i -w "bar" pkg`,
		},
		{
			name: "nested toolCall args CommandLine",
			inputJSON: `{
				"toolCall": {
					"name": "run_command",
					"args": {
						"CommandLine": "grep -rn 'handler' ."
					}
				},
				"workspacePaths": ["/path/to/project"]
			}`,
			expectedRewritten:   true,
			expectedCommandLine: `zqk grep "handler"`,
		},
		{
			name: "ripgrep command",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "rg -i 'timeout' cmd/",
				"cwd": "/path/to/project"
			}`,
			expectedRewritten:   true,
			expectedCommandLine: `zqk grep -i "timeout" cmd`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := strings.NewReader(tt.inputJSON)
			var out bytes.Buffer

			sec := pkgctx.NewSystemSecurityContext()
			err := runPreCommandHookWithDeps(context.Background(), sec, nil, "/path/to/project", "antigravity", in, &out)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			var hookOut preCommandHookOutput
			if err := json.Unmarshal(out.Bytes(), &hookOut); err != nil {
				t.Fatalf("failed to decode output JSON: %v, raw: %s", err, out.String())
			}

			if hookOut.Decision != "allow" {
				t.Errorf("expected decision 'allow', got %q", hookOut.Decision)
			}

			if tt.expectedRewritten {
				if hookOut.Overwrite == nil {
					t.Fatalf("expected overwrite map, got nil")
				}
				cmdLine, ok := hookOut.Overwrite["CommandLine"].(string)
				if !ok {
					t.Fatalf("expected CommandLine in overwrite, got %v", hookOut.Overwrite)
				}
				if cmdLine != tt.expectedCommandLine {
					t.Errorf("expected CommandLine %q, got %q", tt.expectedCommandLine, cmdLine)
				}
				if hookOut.Reason != reasonSearchIntercepted {
					t.Errorf("expected reason %q, got %q", reasonSearchIntercepted, hookOut.Reason)
				}
			} else {
				if hookOut.Overwrite != nil {
					t.Errorf("expected no overwrite, got %v", hookOut.Overwrite)
				}
			}
		})
	}
}

func TestRunPreCommandHook_NegativeAndBoundaryCases(t *testing.T) {
	tests := []struct {
		name      string
		inputJSON string
	}{
		{
			name:      "empty input",
			inputJSON: "",
		},
		{
			name:      "whitespace only input",
			inputJSON: "   \n\t",
		},
		{
			name:      "malformed JSON input",
			inputJSON: "{invalid-json",
		},
		{
			name: "non-command tool",
			inputJSON: `{
				"tool_name": "read_file",
				"command_line": "grep -rn 'foo' .",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "non-search command",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "git status",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "stream filter pipe",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "cat log.txt | grep error",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "external path",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "grep root /etc/passwd",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "empty command string",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "   ",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "missing command fields",
			inputJSON: `{
				"tool_name": "run_command",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "find command passthrough",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "find . -name '*.go'",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "unsupported invert match flag",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "grep -v 'error' .",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "unsupported files with matches flag",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "grep -l 'foo' .",
				"cwd": "/path/to/project"
			}`,
		},
		{
			name: "non-indexed git config path",
			inputJSON: `{
				"tool_name": "run_command",
				"command_line": "grep 'bare' .git/config",
				"cwd": "/path/to/project"
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := strings.NewReader(tt.inputJSON)
			var out bytes.Buffer

			sec := pkgctx.NewSystemSecurityContext()
			err := runPreCommandHookWithDeps(context.Background(), sec, nil, "/path/to/project", "antigravity", in, &out)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			var hookOut preCommandHookOutput
			if err := json.Unmarshal(out.Bytes(), &hookOut); err != nil {
				t.Fatalf("failed to decode output JSON: %v, raw: %s", err, out.String())
			}

			if hookOut.Decision != "allow" {
				t.Errorf("expected decision 'allow', got %q", hookOut.Decision)
			}

			if hookOut.Overwrite != nil {
				t.Errorf("expected no overwrite for negative case, got %v", hookOut.Overwrite)
			}
		})
	}
}

func TestNewPreCommandHookCmd_Structure(t *testing.T) {
	cmd := NewPreCommandHookCmd()
	if cmd.Use != "pre-command" {
		t.Errorf("expected Use 'pre-command', got %q", cmd.Use)
	}

	hasInterceptAlias := false
	for _, alias := range cmd.Aliases {
		if alias == "intercept" {
			hasInterceptAlias = true
			break
		}
	}
	if !hasInterceptAlias {
		t.Errorf("expected 'intercept' alias on command, got %v", cmd.Aliases)
	}

	if cmd.Flags().Lookup("vendor") == nil {
		t.Errorf("expected --vendor flag on command")
	}
}

func TestNewPreCommandHookCmd_Execution(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_test",
	})
	cmd := NewPreCommandHookCmd()
	inBuf := strings.NewReader(`{
		"tool_name": "run_command",
		"command_line": "grep -rn 'foo' .",
		"cwd": "` + proj.Root + `"
	}`)
	var outBuf bytes.Buffer
	cmd.SetIn(inBuf)
	cmd.SetOut(&outBuf)
	cmd.SetArgs([]string{"--vendor", "antigravity", "--project-root", proj.Root})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("command execution failed: %v", err)
	}

	var hookOut preCommandHookOutput
	if err := json.Unmarshal(outBuf.Bytes(), &hookOut); err != nil {
		t.Fatalf("failed to decode output JSON: %v, raw: %s", err, outBuf.String())
	}

	if hookOut.Decision != "allow" {
		t.Errorf("expected decision 'allow', got %q", hookOut.Decision)
	}
	if hookOut.Overwrite == nil {
		t.Fatalf("expected overwrite in output")
	}
	if hookOut.Overwrite["CommandLine"] != `zqk grep "foo"` {
		t.Errorf("expected rewritten CommandLine `zqk grep \"foo\"`, got %v", hookOut.Overwrite["CommandLine"])
	}
}

func TestRunPreCommandHook_TokenBudgetingAndFormat(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_token_test",
	})

	t.Run("via CLI flags", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		inBuf := strings.NewReader(`{
			"tool_name": "run_command",
			"command_line": "grep -rn 'foo' .",
			"cwd": "` + proj.Root + `"
		}`)
		var outBuf bytes.Buffer
		cmd.SetIn(inBuf)
		cmd.SetOut(&outBuf)
		cmd.SetArgs([]string{"--vendor", "antigravity", "--project-root", proj.Root, "--max-tokens", "2000", "--format", "json"})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("command execution failed: %v", err)
		}

		var hookOut preCommandHookOutput
		if err := json.Unmarshal(outBuf.Bytes(), &hookOut); err != nil {
			t.Fatalf("failed to decode output JSON: %v, raw: %s", err, outBuf.String())
		}

		if hookOut.Overwrite == nil {
			t.Fatalf("expected overwrite in output")
		}
		expectedCmd := `zqk grep --max-tokens 2000 -f json "foo"`
		if hookOut.Overwrite["CommandLine"] != expectedCmd {
			t.Errorf("expected rewritten CommandLine %q, got %v", expectedCmd, hookOut.Overwrite["CommandLine"])
		}
	})

	t.Run("via payload max_tokens and format", func(t *testing.T) {
		in := strings.NewReader(`{
			"tool_name": "run_command",
			"command_line": "grep -rn 'handler' .",
			"cwd": "` + proj.Root + `",
			"max_tokens": 1500,
			"format": "json"
		}`)
		var out bytes.Buffer

		sec := pkgctx.NewSystemSecurityContext()
		err := runPreCommandHookWithDeps(context.Background(), sec, nil, proj.Root, "antigravity", in, &out)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var hookOut preCommandHookOutput
		if err := json.Unmarshal(out.Bytes(), &hookOut); err != nil {
			t.Fatalf("failed to decode output JSON: %v, raw: %s", err, out.String())
		}

		if hookOut.Overwrite == nil {
			t.Fatalf("expected overwrite in output")
		}
		expectedCmd := `zqk grep --max-tokens 1500 -f json "handler"`
		if hookOut.Overwrite["CommandLine"] != expectedCmd {
			t.Errorf("expected rewritten CommandLine %q, got %v", expectedCmd, hookOut.Overwrite["CommandLine"])
		}
	})

	t.Run("via nested tool_args max_tokens", func(t *testing.T) {
		in := strings.NewReader(`{
			"tool_name": "run_command",
			"tool_args": {
				"command": "grep -rn 'query' .",
				"max_tokens": 1200
			},
			"cwd": "` + proj.Root + `"
		}`)
		var out bytes.Buffer

		sec := pkgctx.NewSystemSecurityContext()
		err := runPreCommandHookWithDeps(context.Background(), sec, nil, proj.Root, "antigravity", in, &out)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var hookOut preCommandHookOutput
		if err := json.Unmarshal(out.Bytes(), &hookOut); err != nil {
			t.Fatalf("failed to decode output JSON: %v, raw: %s", err, out.String())
		}

		if hookOut.Overwrite == nil {
			t.Fatalf("expected overwrite in output")
		}
		expectedCmd := `zqk grep --max-tokens 1200 "query"`
		if hookOut.Overwrite["CommandLine"] != expectedCmd {
			t.Errorf("expected rewritten CommandLine %q, got %v", expectedCmd, hookOut.Overwrite["CommandLine"])
		}
	})
}

func TestRunPreCommandHook_CliHooksDisablement(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_disable_test",
	})

	prof := clihooks.NewProfile(proj.Root)
	if err := prof.Load(); err != nil {
		t.Fatalf("failed to load hook profile: %v", err)
	}

	// Disable agent search interceptor
	if err := prof.SetEnabled(clihooks.HookAgentSearchInterceptor, false); err != nil {
		t.Fatalf("failed to disable hook: %v", err)
	}
	if err := prof.Save(); err != nil {
		t.Fatalf("failed to save hook profile: %v", err)
	}

	in := strings.NewReader(`{
		"tool_name": "run_command",
		"command_line": "grep -rn 'foo' .",
		"cwd": "` + proj.Root + `"
	}`)
	var out bytes.Buffer

	sec := pkgctx.NewSystemSecurityContext()
	err := runPreCommandHookWithDeps(context.Background(), sec, nil, proj.Root, "antigravity", in, &out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hookOut preCommandHookOutput
	if err := json.Unmarshal(out.Bytes(), &hookOut); err != nil {
		t.Fatalf("failed to decode output JSON: %v, raw: %s", err, out.String())
	}

	if hookOut.Decision != "allow" {
		t.Errorf("expected decision 'allow', got %q", hookOut.Decision)
	}
	if hookOut.Overwrite != nil {
		t.Errorf("expected no overwrite when hook is disabled in clihooks profile, got %v", hookOut.Overwrite)
	}

	// Re-enable hook and verify interception works
	if err := prof.SetEnabled(clihooks.HookAgentSearchInterceptor, true); err != nil {
		t.Fatalf("failed to re-enable hook: %v", err)
	}
	if err := prof.Save(); err != nil {
		t.Fatalf("failed to save hook profile: %v", err)
	}

	in2 := strings.NewReader(`{
		"tool_name": "run_command",
		"command_line": "grep -rn 'foo' .",
		"cwd": "` + proj.Root + `"
	}`)
	var out2 bytes.Buffer
	if err := runPreCommandHookWithDeps(context.Background(), sec, nil, proj.Root, "antigravity", in2, &out2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var hookOut2 preCommandHookOutput
	if err := json.Unmarshal(out2.Bytes(), &hookOut2); err != nil {
		t.Fatalf("failed to decode output JSON: %v, raw: %s", err, out2.String())
	}
	if hookOut2.Overwrite == nil || hookOut2.Overwrite["CommandLine"] != `zqk grep "foo"` {
		t.Errorf("expected rewritten command when re-enabled, got %v", hookOut2.Overwrite)
	}
}

func TestRunPreCommandHook_ClaudeCodePreToolUse_Issue2731(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_pre_cmd_2731",
	})

	t.Run("intercepts grep in tool_input.command with exit code 2 and suggestion on stderr", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"Bash","tool_input":{"command":"grep -rn foo docs/"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		err := cmd.Execute()
		if err == nil {
			t.Fatalf("expected exit code 2 deny error, got nil")
		}
		var exitCoder interface{ ExitCode() int }
		if !errors.As(err, &exitCoder) || exitCoder.ExitCode() != 2 {
			t.Fatalf("expected ExitCode() == 2, got err=%v", err)
		}
		if !strings.Contains(errBuf.String(), `zqk grep`) || !strings.Contains(errBuf.String(), `"foo"`) {
			t.Fatalf("expected suggested zqk grep command on stderr, got: %q", errBuf.String())
		}
		if outBuf.Len() != 0 {
			t.Errorf("expected empty stdout on exit-2 deny, got: %q", outBuf.String())
		}

		// Verify command-word-only decision was logged for router stats.
		rawLog, readErr := fileutil.ReadFile(router.DecisionLogPath(proj.Root))
		if readErr != nil {
			t.Fatalf("expected decision log to be written: %v", readErr)
		}
		if strings.Contains(string(rawLog), "docs/") || strings.Contains(string(rawLog), "foo") {
			t.Fatalf("decision log must never record command arguments, got:\n%s", string(rawLog))
		}
		if !strings.Contains(string(rawLog), `"command_word":"grep"`) {
			t.Fatalf("expected command_word grep in decision log, got:\n%s", string(rawLog))
		}
	})

	t.Run("passthrough non-search command exits 0", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("expected nil error for passthrough command, got: %v", err)
		}
		if errBuf.Len() != 0 {
			t.Errorf("expected empty stderr on passthrough, got: %q", errBuf.String())
		}
	})

	t.Run("fails open with stderr diagnostic when router errors", func(t *testing.T) {
		payload := `{"tool_name":"Bash","tool_input":{"command":"grep -rn foo docs/"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var errBuf bytes.Buffer
		err := runClaudeCodePreCommandHook(
			context.Background(),
			proj.Root,
			0,
			strings.NewReader(payload),
			&errBuf,
			func(context.Context, *router.RouteRequest) (*router.RouteDecision, error) {
				return nil, errors.New("router offline")
			},
		)
		if err != nil {
			t.Fatalf("expected fail-open nil error when router errors, got: %v", err)
		}
		if !strings.Contains(errBuf.String(), "failing open") || !strings.Contains(errBuf.String(), "router offline") {
			t.Fatalf("expected fail-open diagnostic on stderr, got: %q", errBuf.String())
		}
	})

	t.Run("generic vendor also extracts tool_input.command from PreToolUse payload", func(t *testing.T) {
		payload := `{"tool_name":"Bash","tool_input":{"command":"grep -rn foo docs/"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var outBuf bytes.Buffer
		sec := pkgctx.NewSystemSecurityContext()
		if err := runPreCommandHookWithDeps(context.Background(), sec, nil, proj.Root, "generic", strings.NewReader(payload), &outBuf); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var hookOut preCommandHookOutput
		if err := json.Unmarshal(outBuf.Bytes(), &hookOut); err != nil {
			t.Fatalf("failed to decode output: %v", err)
		}
		if hookOut.Overwrite == nil || !strings.Contains(hookOut.Overwrite["CommandLine"].(string), `zqk grep`) {
			t.Fatalf("expected generic vendor to rewrite PreToolUse tool_input.command, got: %+v", hookOut)
		}
	})
}

func TestRunPreCommandHook_OutboundGuard_Issue2720(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_outbound_guard_2720",
	})

	denylistPath := outboundguard.DenylistPath(proj.Root)
	if err := fileutil.EnsureDir(filepath.Dir(denylistPath)); err != nil {
		t.Fatalf("ensure denylist dir: %v", err)
	}
	validYAML := `
policy_id: POL-SEC-OUTBOUND-GUARD
private_destinations:
  - internal-org/
rules:
  - label: secret-codename
    pattern: NebulaEngine
    scope: publish
  - label: tracker-key
    pattern: '\bNEB-[0-9]+\b'
    is_regex: true
    scope: any
`
	if err := fileutil.WriteFile(denylistPath, []byte(validYAML), 0o644); err != nil {
		t.Fatalf("write denylist: %v", err)
	}

	t.Run("claude_code Bash hook denies public gh issue create with exit code 2 and safe label-only stderr", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"Bash","tool_input":{"command":"gh issue create -R public/repo --title bug --body \"Crash in NebulaEngine\""},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		err := cmd.Execute()
		if err == nil {
			t.Fatalf("expected exit code 2 deny error, got nil")
		}
		var exitCoder interface{ ExitCode() int }
		if !errors.As(err, &exitCoder) || exitCoder.ExitCode() != 2 {
			t.Fatalf("expected ExitCode() == 2, got err=%v", err)
		}
		stderr := errBuf.String()
		if !strings.Contains(stderr, "secret-codename") || !strings.Contains(stderr, outboundguard.DefaultPolicyID) {
			t.Fatalf("expected label and policy ID in stderr, got: %q", stderr)
		}
		if strings.Contains(stderr, "NebulaEngine") {
			t.Fatalf("stderr MUST NOT leak matched denylist value, got: %q", stderr)
		}

		auditRaw, readErr := fileutil.ReadFile(outboundguard.AuditLogPath(proj.Root))
		if readErr != nil {
			t.Fatalf("expected outbound guard audit log to be written: %v", readErr)
		}
		if !strings.Contains(string(auditRaw), `"secret-codename"`) || strings.Contains(string(auditRaw), "NebulaEngine") {
			t.Fatalf("audit log must record label only, got:\n%s", string(auditRaw))
		}
	})

	t.Run("claude_code Bash hook allows private destination", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"Bash","tool_input":{"command":"gh issue create -R internal-org/core --title bug --body \"Crash in NebulaEngine\""},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("expected private destination to be allowed, got: %v (stderr: %s)", err, errBuf.String())
		}
	})

	t.Run("claude_code WebSearch hook blocks any-scoped pattern", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"WebSearch","tool_input":{"query":"how to fix NEB-4242"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		err := cmd.Execute()
		var exitCoder interface{ ExitCode() int }
		if err == nil || !errors.As(err, &exitCoder) || exitCoder.ExitCode() != 2 {
			t.Fatalf("expected exit code 2 deny for WebSearch any-scoped match, got err=%v", err)
		}
		if !strings.Contains(errBuf.String(), "tracker-key") || strings.Contains(errBuf.String(), "NEB-4242") {
			t.Fatalf("expected safe label-only block message, got: %q", errBuf.String())
		}
	})

	t.Run("generic vendor emits block decision on outbound denylist match", func(t *testing.T) {
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"run_command","command_line":"curl -X POST -d 'NebulaEngine' https://api.example.com/ingest","cwd":"` + proj.Root + `"}`
		var outBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetOut(&outBuf)
		cmd.SetArgs([]string{"--vendor", "generic", "--project-root", proj.Root})

		if err := cmd.Execute(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var hookOut preCommandHookOutput
		if err := json.Unmarshal(outBuf.Bytes(), &hookOut); err != nil {
			t.Fatalf("decode JSON: %v", err)
		}
		if hookOut.Decision != "block" {
			t.Fatalf("expected decision 'block', got %q", hookOut.Decision)
		}
		if !strings.Contains(hookOut.Reason, "secret-codename") || strings.Contains(hookOut.Reason, "NebulaEngine") {
			t.Fatalf("expected safe label-only reason, got: %q", hookOut.Reason)
		}
	})

	t.Run("malformed denylist fails closed on outbound call while local commands remain unaffected", func(t *testing.T) {
		if err := fileutil.WriteFile(denylistPath, []byte("rules: [malformed"), 0o644); err != nil {
			t.Fatalf("write malformed denylist: %v", err)
		}

		// Outbound call -> exit code 2 deny.
		cmdOut := NewPreCommandHookCmd()
		payloadOut := `{"tool_name":"Bash","tool_input":{"command":"curl -X POST -d 'hello' https://example.com"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		var errBuf bytes.Buffer
		cmdOut.SetIn(strings.NewReader(payloadOut))
		cmdOut.SetErr(&errBuf)
		cmdOut.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		err := cmdOut.Execute()
		var exitCoder interface{ ExitCode() int }
		if err == nil || !errors.As(err, &exitCoder) || exitCoder.ExitCode() != 2 {
			t.Fatalf("expected fail-closed exit code 2 on malformed denylist, got err=%v", err)
		}

		// Local command -> exit code 0 allow.
		cmdLocal := NewPreCommandHookCmd()
		payloadLocal := `{"tool_name":"Bash","tool_input":{"command":"git status"},"cwd":"` + proj.Root + `","hook_event_name":"PreToolUse"}`
		cmdLocal.SetIn(strings.NewReader(payloadLocal))
		cmdLocal.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

		if err := cmdLocal.Execute(); err != nil {
			t.Fatalf("expected local command to remain unaffected by malformed denylist, got: %v", err)
		}
	})

	t.Run("enforce-outbound-guard flag fails closed when denylist is absent", func(t *testing.T) {
		emptyProj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind: "hook_outbound_guard_missing_2720",
		})
		cmd := NewPreCommandHookCmd()
		payload := `{"tool_name":"Bash","tool_input":{"command":"npm publish"},"cwd":"` + emptyProj.Root + `","hook_event_name":"PreToolUse"}`
		var errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(payload))
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", emptyProj.Root, "--enforce-outbound-guard"})

		err := cmd.Execute()
		var exitCoder interface{ ExitCode() int }
		if err == nil || !errors.As(err, &exitCoder) || exitCoder.ExitCode() != 2 {
			t.Fatalf("expected fail-closed exit code 2 when --enforce-outbound-guard is set without denylist, got err=%v", err)
		}
	})
}

func TestPreCommandHook_ClaudeCode_DeniesProtectedPathShellWrites_GH2815(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_pre_command_protected_paths_2815",
	})
	settingsPath := filepath.Join(proj.Root, ".claude", "settings.json")
	if err := fileutil.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(settingsPath, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		command     string
		wantContain string
	}{
		{"append_claude_settings", "echo x >> .claude/settings.json", "Protected-path write denied"},
		{"sed_inplace_claude_settings", "sed -i '' s/a/b/ .claude/settings.json", "Protected-path write denied"},
		{"rm_process_dir", "rm -rf .zqk/process", "Direct edits under"},
		{"truncate_approvers", "cp /dev/null .zqk/config/approvers.yaml", "Protected-path write denied"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewPreCommandHookCmd()
			payloadBytes, marshalErr := json.Marshal(map[string]any{
				"session_id":      "s1",
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": tc.command},
				"cwd":             proj.Root,
			})
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			var errBuf bytes.Buffer
			cmd.SetIn(bytes.NewReader(payloadBytes))
			cmd.SetErr(&errBuf)
			cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})

			err := cmd.Execute()
			var exitCoder interface{ ExitCode() int }
			if err == nil || !errors.As(err, &exitCoder) || exitCoder.ExitCode() != 2 {
				t.Fatalf("command %q: expected exit code 2 deny, got err=%v stderr=%q", tc.command, err, errBuf.String())
			}
			if !strings.Contains(errBuf.String(), tc.wantContain) {
				t.Fatalf("command %q: expected stderr containing %q, got %q", tc.command, tc.wantContain, errBuf.String())
			}
		})
	}
}

func TestRunPreCommandHook_ReadOnlyProtectedPathAllowed_F009(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "hook_readonly_f009",
	})

	readOnlyNoWriteTargets := []string{
		`python3 -c "print(open('.zqk/process/foo.yaml').read())"`,
		`python3 -c "import json; print(json.load(open('.claude/settings.json')))"`,
		`rg '\.agents|\.zqk/hooks' docs/`,
		`grep -rn "foo>.zqk/hooks" pkg/`,
		`cp .claude/settings.json /tmp/settings-copy.json`,
	}
	for _, cmdLine := range readOnlyNoWriteTargets {
		if targets := extractShellWriteTargets(cmdLine); len(targets) > 0 {
			for _, target := range targets {
				if strings.Contains(target, ".zqk") || strings.Contains(target, ".claude") || strings.Contains(target, ".agents") {
					t.Fatalf("read-only command %q extracted protected write target %q (targets=%v)", cmdLine, target, targets)
				}
			}
		}
	}

	allowedHookCommands := []string{
		`python3 -c "print(open('.zqk/process/foo.yaml').read())"`,
		`python3 -c "import json; print(json.load(open('.claude/settings.json')))"`,
		`zqk grep '\.agents|\.zqk/hooks' docs/`,
		`cp .claude/settings.json /tmp/settings-copy.json`,
	}
	for _, cmdLine := range allowedHookCommands {
		cmd := NewPreCommandHookCmd()
		payloadBytes, err := json.Marshal(map[string]any{
			"session_id":      "s1",
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmdLine},
			"cwd":             proj.Root,
		})
		if err != nil {
			t.Fatal(err)
		}
		var errBuf bytes.Buffer
		cmd.SetIn(bytes.NewReader(payloadBytes))
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--vendor", "claude_code", "--project-root", proj.Root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("read-only command %q unexpectedly denied: err=%v stderr=%q", cmdLine, err, errBuf.String())
		}
	}

	// Negative boundary: mutating python3 -c MUST still be denied.
	mutatingCmd := `python3 -c "open('.zqk/process/evil.yaml', 'w').write('x')"`
	targets := extractShellWriteTargets(mutatingCmd)
	if len(targets) == 0 {
		t.Fatalf("mutating python3 command %q returned no write targets", mutatingCmd)
	}
}
