package agentonboard

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func extractClaudeHookCommands(t *testing.T, settingsJSON []byte) map[string]string {
	t.Helper()
	var parsed map[string]any
	if err := json.Unmarshal(settingsJSON, &parsed); err != nil {
		t.Fatalf("invalid .claude/settings.json: %v\n%s", err, string(settingsJSON))
	}
	hooksMap, ok := parsed["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("missing hooks object in .claude/settings.json:\n%s", string(settingsJSON))
	}

	out := map[string]string{}
	collect := func(eventName string) {
		entries, _ := hooksMap[eventName].([]any)
		for _, entry := range entries {
			entryMap, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			hooksList, _ := entryMap["hooks"].([]any)
			for _, h := range hooksList {
				hMap, ok := h.(map[string]any)
				if !ok {
					continue
				}
				cmd, _ := hMap["command"].(string)
				switch {
				case strings.Contains(cmd, "agent hook session-start"):
					out["session-start"] = cmd
				case strings.Contains(cmd, "agent hook pre-subagent"):
					out["pre-subagent"] = cmd
				case strings.Contains(cmd, "agent hook pre-edit"):
					out["pre-edit"] = cmd
				case strings.Contains(cmd, "agent hook pre-command"):
					out["pre-command"] = cmd
				case strings.Contains(cmd, "agent hook continuation"):
					out["continuation"] = cmd
				}
			}
		}
	}
	collect("SessionStart")
	collect("PreToolUse")
	collect("Stop")
	return out
}

func TestClaudeHooks_PinnedToProjectDirAndNoPathFallback(t *testing.T) {
	t.Parallel()
	exe := brand.ExecutableName()

	cases := []struct {
		name    string
		dirName string
	}{
		{name: "standard_path", dirName: "repo"},
		{name: "path_with_spaces", dirName: "my project dir"},
		{name: "path_with_metachars", dirName: "my'proj$dir"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := filepath.Join(t.TempDir(), tc.dirName)
			if err := fileutil.EnsureDir(root); err != nil {
				t.Fatal(err)
			}

			res, err := Run(Options{
				ProjectRoot:  root,
				SkipSeat:     true,
				SessionOK:    true,
				VendorFilter: NormalizeVendorFilter("claude_code"),
			})
			if err != nil {
				t.Fatalf("Run failed: %v", err)
			}
			if res.Status != ResultSuccess {
				t.Fatalf("expected success, got %s", res.Status)
			}

			raw, err := fileutil.ReadFile(filepath.Join(root, ".claude", "settings.json"))
			if err != nil {
				t.Fatalf("read .claude/settings.json: %v", err)
			}
			rawStr := string(raw)

			if strings.Contains(rawStr, "./bin/"+exe) {
				t.Fatalf("generated .claude/settings.json must NEVER contain cwd-relative ./bin/%s:\n%s", exe, rawStr)
			}
			if strings.Contains(rawStr, "exec "+exe+" ") {
				t.Fatalf("generated .claude/settings.json must NEVER contain bare PATH fallback 'exec %s':\n%s", exe, rawStr)
			}

			cmds := extractClaudeHookCommands(t, raw)
			for _, sub := range []string{"session-start", "pre-subagent", "pre-edit", "pre-command", "continuation"} {
				cmd, ok := cmds[sub]
				if !ok {
					t.Fatalf("missing managed hook command for %s in:\n%s", sub, rawStr)
				}
				if !strings.Contains(cmd, "CLAUDE_PROJECT_DIR") {
					t.Fatalf("%s hook must reference CLAUDE_PROJECT_DIR, got: %s", sub, cmd)
				}
				if !strings.Contains(cmd, root) && !strings.Contains(cmd, posixSingleQuote(root)) {
					t.Fatalf("%s hook must pin absolute project root %q, got: %s", sub, root, cmd)
				}
				if strings.Contains(cmd, "./bin/"+exe) {
					t.Fatalf("%s hook must not contain ./bin/%s, got: %s", sub, exe, cmd)
				}
				if strings.Contains(cmd, "exec "+exe+" ") {
					t.Fatalf("%s hook must not contain bare exec %s, got: %s", sub, exe, cmd)
				}
			}

			if !strings.Contains(cmds["pre-edit"], "exit 2") {
				t.Fatalf("pre-edit hook must fail closed with exit 2, got: %s", cmds["pre-edit"])
			}
			if !strings.Contains(cmds["pre-command"], "exit 0") {
				t.Fatalf("pre-command hook must fail open with exit 0 when binary missing, got: %s", cmds["pre-command"])
			}
			if !strings.Contains(rawStr, `"matcher": "Bash"`) {
				t.Fatalf("pre-command hook must have Bash matcher in:\n%s", rawStr)
			}
			if !strings.Contains(cmds["continuation"], "--require-gate") {
				t.Fatalf("continuation Stop hook must include --require-gate, got: %s", cmds["continuation"])
			}
			if !strings.Contains(cmds["continuation"], "exit 0") {
				t.Fatalf("continuation Stop hook must fail open with exit 0 when binary missing, got: %s", cmds["continuation"])
			}
		})
	}
}

func TestClaudeHooks_ExecutionFromSubdirWithDecoyOnPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh hook execution test requires Unix shell")
	}

	exe := brand.ExecutableName()
	baseDir := t.TempDir()
	// Include spaces in project root to verify shell quoting end-to-end.
	root := filepath.Join(baseDir, "my project root")
	subDir := filepath.Join(root, "tests")
	decoyDir := filepath.Join(baseDir, "decoy bin")
	for _, dir := range []string{filepath.Join(root, "bin"), subDir, decoyDir} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
	}

	// Create decoy executable placed first on PATH — must NEVER be invoked.
	decoyLog := filepath.Join(baseDir, "decoy.log")
	decoyBin := filepath.Join(decoyDir, exe)
	decoyScript := "#!/bin/sh\necho \"DECOY:$*\" >> " + posixSingleQuote(decoyLog) + "\nexit 99\n"
	if err := fileutil.WriteExecutableFile(decoyBin, []byte(decoyScript)); err != nil {
		t.Fatal(err)
	}

	// Create pinned project binary stub.
	pinnedLog := filepath.Join(baseDir, "pinned.log")
	pinnedBin := filepath.Join(root, "bin", exe)
	pinnedScript := "#!/bin/sh\necho \"PINNED:$*\" >> " + posixSingleQuote(pinnedLog) + "\nexit 0\n"
	if err := fileutil.WriteExecutableFile(pinnedBin, []byte(pinnedScript)); err != nil {
		t.Fatal(err)
	}

	// Generate .claude/settings.json via agent-onboard.
	res, err := Run(Options{
		ProjectRoot:  root,
		SkipSeat:     true,
		SessionOK:    true,
		VendorFilter: NormalizeVendorFilter("claude_code"),
	})
	if err != nil || res.Status != ResultSuccess {
		t.Fatalf("Run failed: status=%v err=%v", res, err)
	}
	raw, err := fileutil.ReadFile(filepath.Join(root, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	cmds := extractClaudeHookCommands(t, raw)

	runHook := func(cmdStr string, setProjectDir bool) (int, string, string) {
		t.Helper()
		c := testkit.ManagedCommand(t, t.Context(), "/bin/sh", "-c", cmdStr)
		c.Dir = subDir
		env := []string{
			"PATH=" + decoyDir + string(os.PathListSeparator) + "/usr/bin:/bin",
			"HOME=" + baseDir,
		}
		if setProjectDir {
			env = append(env, "CLAUDE_PROJECT_DIR="+root)
		}
		c.Env = env
		var stdout, stderr bytes.Buffer
		c.Stdout = &stdout
		c.Stderr = &stderr
		runErr := c.Run()
		if runErr == nil {
			return 0, stdout.String(), stderr.String()
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return exitErr.ExitCode(), stdout.String(), stderr.String()
		}
		t.Fatalf("unexpected exec error: %v", runErr)
		return -1, "", ""
	}

	// 1. With pinned <root>/bin/<exe> present, execute all 3 hooks from <root>/tests
	//    both with CLAUDE_PROJECT_DIR set and with CLAUDE_PROJECT_DIR unset.
	for _, setEnv := range []bool{true, false} {
		mode := "CLAUDE_PROJECT_DIR_unset"
		if setEnv {
			mode = "CLAUDE_PROJECT_DIR_set"
		}
		for _, sub := range []string{"session-start", "pre-subagent", "pre-edit"} {
			_ = fileutil.Remove(pinnedLog)
			_ = fileutil.Remove(decoyLog)

			code, _, stderr := runHook(cmds[sub], setEnv)
			if code != 0 {
				t.Fatalf("%s/%s: expected exit 0 with pinned binary, got %d (stderr=%q)", mode, sub, code, stderr)
			}
			if fileutil.Exists(decoyLog) {
				t.Fatalf("%s/%s: decoy %s on PATH was invoked!", mode, sub, exe)
			}
			gotPinned, err := fileutil.ReadFile(pinnedLog)
			if err != nil {
				t.Fatalf("%s/%s: pinned binary was not invoked: %v", mode, sub, err)
			}
			wantArg := "PINNED:agent hook " + sub + " --vendor claude_code"
			if strings.TrimSpace(string(gotPinned)) != wantArg {
				t.Fatalf("%s/%s: expected %q, got %q", mode, sub, wantArg, strings.TrimSpace(string(gotPinned)))
			}
		}
	}

	// 2. Remove <root>/bin/<exe> so project binary is missing/non-executable.
	if err := fileutil.Remove(pinnedBin); err != nil {
		t.Fatal(err)
	}

	for _, setEnv := range []bool{true, false} {
		mode := "missing_bin_CLAUDE_PROJECT_DIR_unset"
		if setEnv {
			mode = "missing_bin_CLAUDE_PROJECT_DIR_set"
		}

		// pre-edit MUST fail closed with exit code 2 and clear stderr message.
		_ = fileutil.Remove(decoyLog)
		code, _, stderr := runHook(cmds["pre-edit"], setEnv)
		if code != 2 {
			t.Fatalf("%s/pre-edit: expected fail-closed exit code 2, got %d (stderr=%q)", mode, code, stderr)
		}
		if !strings.Contains(stderr, "pre-edit guard blocked: project binary not executable at") {
			t.Fatalf("%s/pre-edit: expected clear stderr block diagnostic, got %q", mode, stderr)
		}
		if fileutil.Exists(decoyLog) {
			t.Fatalf("%s/pre-edit: decoy %s on PATH must NEVER be invoked when project binary is missing", mode, exe)
		}

		// session-start and pre-subagent MUST fail open (exit 0) with stderr diagnostic and NO decoy invocation.
		for _, sub := range []string{"session-start", "pre-subagent"} {
			_ = fileutil.Remove(decoyLog)
			code, _, stderr := runHook(cmds[sub], setEnv)
			if code != 0 {
				t.Fatalf("%s/%s: expected advisory exit code 0, got %d (stderr=%q)", mode, sub, code, stderr)
			}
			if !strings.Contains(stderr, "project binary not executable at") {
				t.Fatalf("%s/%s: expected stderr diagnostic when project binary is missing, got %q", mode, sub, stderr)
			}
			if fileutil.Exists(decoyLog) {
				t.Fatalf("%s/%s: decoy %s on PATH must NEVER be invoked when project binary is missing", mode, sub, exe)
			}
		}
	}
}

func TestWriteVendorConfigs_UpgradesLegacyClaudeHooksPreservingOperatorConfig(t *testing.T) {
	t.Parallel()
	exe := brand.ExecutableName()
	root := t.TempDir()
	settingsPath := filepath.Join(root, ".claude", "settings.json")
	if err := fileutil.EnsureDir(filepath.Dir(settingsPath)); err != nil {
		t.Fatal(err)
	}

	// Legacy .claude/settings.json with old ./bin/zqk ... else exec zqk hooks plus operator customizations.
	legacy := `{
  "permissions": {
    "allow": ["Bash(go test:*)"]
  },
  "env": {
    "CUSTOM_ENV": "keep-me"
  },
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "if [ -x ./bin/` + exe + ` ]; then exec ./bin/` + exe + ` agent hook session-start --vendor claude_code; else exec ` + exe + ` agent hook session-start --vendor claude_code; fi",
            "timeout": 10
          }
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "echo operator-custom-hook"
          }
        ]
      },
      {
        "matcher": "Agent",
        "hooks": [
          {
            "type": "command",
            "command": "if [ -x ./bin/` + exe + ` ]; then exec ./bin/` + exe + ` agent hook pre-subagent --vendor claude_code; else exec ` + exe + ` agent hook pre-subagent --vendor claude_code; fi",
            "timeout": 30
          }
        ]
      },
      {
        "matcher": "Edit|Write|MultiEdit|NotebookEdit",
        "hooks": [
          {
            "type": "command",
            "command": "if [ -x ./bin/` + exe + ` ]; then exec ./bin/` + exe + ` agent hook pre-edit --vendor claude_code; else exec ` + exe + ` agent hook pre-edit --vendor claude_code; fi",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
`
	if err := fileutil.WriteSecureFile(settingsPath, []byte(legacy)); err != nil {
		t.Fatal(err)
	}

	vendors := []Vendor{{
		ID:             VendorClaudeCode,
		DisplayName:    "Claude Code",
		ConfigRelPaths: []string{"CLAUDE.md"},
	}}

	wr, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("WriteVendorConfigs failed: %v", err)
	}
	if !containsStr(wr.Written, ".claude/settings.json") {
		t.Fatalf("expected .claude/settings.json to be refreshed on legacy hook upgrade, got written=%v skipped=%v", wr.Written, wr.Skipped)
	}

	raw, err := fileutil.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	rawStr := string(raw)

	if strings.Contains(rawStr, "./bin/"+exe) || strings.Contains(rawStr, "exec "+exe+" ") {
		t.Fatalf("legacy hook commands were not replaced:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, "echo operator-custom-hook") {
		t.Fatalf("operator custom hook was lost:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, `"CUSTOM_ENV": "keep-me"`) {
		t.Fatalf("operator env was lost:\n%s", rawStr)
	}
	if !strings.Contains(rawStr, `"Bash(go test:*)"`) {
		t.Fatalf("operator permissions were lost:\n%s", rawStr)
	}

	cmds := extractClaudeHookCommands(t, raw)
	if len(cmds) != 5 {
		t.Fatalf("expected 5 managed hooks after upgrade, got %d: %+v", len(cmds), cmds)
	}
	if !strings.Contains(cmds["pre-edit"], "exit 2") {
		t.Fatalf("upgraded pre-edit hook must fail closed with exit 2, got: %s", cmds["pre-edit"])
	}
	if !strings.Contains(cmds["continuation"], "--require-gate") {
		t.Fatalf("upgraded continuation hook must include --require-gate, got: %s", cmds["continuation"])
	}

	// Second run must be idempotent.
	wr2, err := WriteVendorConfigs(root, vendors, false, false)
	if err != nil {
		t.Fatalf("second WriteVendorConfigs failed: %v", err)
	}
	if !containsStr(wr2.Skipped, ".claude/settings.json") {
		t.Fatalf("expected .claude/settings.json to be skipped on idempotent re-run, got written=%v skipped=%v", wr2.Written, wr2.Skipped)
	}
}
