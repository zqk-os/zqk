package nodesovereignty_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/zqk-os/zqk/pkg/adapters/cursor"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestAssess_okWhenAligned(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	rep := nodesovereignty.Assess(root)
	if rep.Severity != nodesovereignty.SeverityOK {
		t.Fatalf("%+v", rep)
	}
	if rep.RootID == "" || rep.SeatedRoot == "" {
		t.Fatal("missing ids")
	}
}

func writeTestMCPJSON(t *testing.T, path, pinnedRoot string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"mcpServers": map[string]any{
			"zqk": map[string]any{
				"type": "stdio",
				"env":  map[string]any{zqkenv.ProjectRoot().Name(): pinnedRoot},
			},
		},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
}

func setupIsolatedSovereigntyEnv(t *testing.T, prefix string, chdirSeated bool) (home, seated, other string) {
	t.Helper()
	base := filepath.Join(fileutil.TempDir(), fmt.Sprintf("%s-%d", prefix, os.Getpid()))
	if err := fileutil.RemoveAll(base); err != nil {
		t.Fatalf("clean stale base dir: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.RemoveAll(base); err != nil {
			t.Errorf("cleanup %s: %v", base, err)
		}
	})
	home = filepath.Join(base, "home")
	seated = filepath.Join(base, "seated")
	other = filepath.Join(base, "other")
	for _, d := range []string{home, seated, other} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(seated); err == nil {
		seated = resolved
	}
	if resolved, err := filepath.EvalSymlinks(other); err == nil {
		other = resolved
	}
	t.Setenv("HOME", home)
	for _, k := range []string{
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT",
		"CURSOR_TRACE_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_SESSION_ID", "GEMINI_CLI",
	} {
		t.Setenv(k, "")
	}
	if chdirSeated {
		origWd, err := fileutil.Getwd()
		if err != nil {
			t.Fatalf("getwd: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chdir(origWd); err != nil {
				t.Errorf("restore cwd: %v", err)
			}
		})
		if err := fileutil.Chdir(seated); err != nil {
			t.Fatalf("chdir seated: %v", err)
		}
	}
	return home, seated, other
}

func assertCursorGlobalPinHijacked(t *testing.T, prefix string, chdirSeated bool, hostEnvKey, wantHost string) {
	t.Helper()
	home, seated, other := setupIsolatedSovereigntyEnv(t, prefix, chdirSeated)
	if hostEnvKey != "" {
		t.Setenv(hostEnvKey, "1")
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), seated)
	writeTestMCPJSON(t, filepath.Join(home, ".cursor", "mcp.json"), other)
	rep := nodesovereignty.Assess(seated)
	if wantHost != "" && rep.ActiveHost != wantHost {
		t.Fatalf("want active_host=%s got %q", wantHost, rep.ActiveHost)
	}
	if rep.Severity != nodesovereignty.SeverityHijacked || rep.ATTN == "" {
		t.Fatalf("want hijacked with ATTN, got %+v", rep)
	}
}

func TestAssess_mcpPinHijack(t *testing.T) {
	assertCursorGlobalPinHijacked(t, "zqk-nodesov-mcp-hijack", false, "", "")
}

func TestRecordHopAndRefuse(t *testing.T) {
	from := t.TempDir()
	to := t.TempDir()
	// Feed append needs chat channel; skip feed failure by ensuring dirs exist
	if err := fileutil.MkdirAll(filepath.Join(to, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), from)
	if err := nodesovereignty.RefuseCrossRootMutate(to); err == nil {
		t.Fatal("expected refuse without hop")
	}
	if err := nodesovereignty.RecordHop(from, to, "test", "unit"); err != nil {
		// AppendEvent may fail without lite feed — hop state should still land
		t.Logf("RecordHop: %v", err)
	}
	// Force-write hop state if feed blocked RecordHop early — RecordHop writes state before feed
	if !nodesovereignty.HasRecentHop(to, time.Hour) {
		if err := fileutil.MkdirAll(filepath.Join(to, paths.ProjectDataDir, paths.StateDir, "node_sovereignty"), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}
	if err := nodesovereignty.RecordHop(from, to, "test", "unit"); err != nil {
		t.Log(err)
	}
	if !nodesovereignty.HasRecentHop(to, time.Hour) {
		t.Fatal("expected hop record")
	}
	if err := nodesovereignty.RefuseCrossRootMutate(to); err != nil {
		t.Fatalf("hop should allow: %v", err)
	}
}

func assertHostIgnoresUnrelatedCursorPin(t *testing.T, suffix, envKey, wantHost string, checkInfoConflict bool) {
	t.Helper()
	home, seated, other := setupIsolatedSovereigntyEnv(t, "zqk-nodesov-1336-"+suffix, true)
	t.Setenv(envKey, "1")
	t.Setenv(zqkenv.ProjectRoot().Name(), seated)

	writeTestMCPJSON(t, filepath.Join(seated, ".mcp.json"), seated)
	writeTestMCPJSON(t, filepath.Join(home, ".cursor", "mcp.json"), other)

	rep := nodesovereignty.Assess(seated)
	if rep.ActiveHost != wantHost {
		t.Fatalf("want active_host=%s got %q", wantHost, rep.ActiveHost)
	}
	if rep.Severity != nodesovereignty.SeverityOK {
		t.Fatalf("%s session with valid .mcp.json must NOT be hijacked by ~/.cursor/mcp.json: %+v", wantHost, rep)
	}
	if rep.ATTN != "" {
		t.Fatalf("expected empty ATTN, got %q", rep.ATTN)
	}
	if !checkInfoConflict {
		return
	}
	for _, c := range rep.Conflicts {
		if c.Code == "other_host_global_mcp_pin" && c.Severity == nodesovereignty.SeverityInfo {
			return
		}
	}
	t.Fatalf("expected advisory info conflict for unrelated cursor global pin, got %+v", rep.Conflicts)
}

func TestAssess_HostScopedSovereignty_1336(t *testing.T) {
	t.Run("claude_code_ignores_unrelated_cursor_global_pin", func(t *testing.T) {
		assertHostIgnoresUnrelatedCursorPin(t, "claude-ok", "CLAUDECODE", nodesovereignty.HostClaudeCode, true)
	})

	t.Run("antigravity_ignores_unrelated_cursor_global_pin", func(t *testing.T) {
		assertHostIgnoresUnrelatedCursorPin(t, "antigravity-ok", "ANTIGRAVITY_AGENT", nodesovereignty.HostAntigravity, false)
	})

	t.Run("claude_code_own_mcp_json_mismatch_is_hijacked", func(t *testing.T) {
		_, seated, other := setupIsolatedSovereigntyEnv(t, "zqk-nodesov-1336-claude-own-hijack", true)
		t.Setenv("CLAUDECODE", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), seated)
		writeTestMCPJSON(t, filepath.Join(seated, ".mcp.json"), other)

		rep := nodesovereignty.Assess(seated)
		if rep.Severity != nodesovereignty.SeverityHijacked || rep.ATTN == "" {
			t.Fatalf("want hijacked with ATTN when own .mcp.json pins another root, got %+v", rep)
		}
	})

	t.Run("claude_code_env_mismatch_is_hijacked", func(t *testing.T) {
		_, seated, other := setupIsolatedSovereigntyEnv(t, "zqk-nodesov-1336-claude-env-hijack", true)
		t.Setenv("CLAUDECODE", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), other)
		writeTestMCPJSON(t, filepath.Join(seated, ".mcp.json"), seated)

		rep := nodesovereignty.Assess(seated)
		if rep.Severity != nodesovereignty.SeverityHijacked {
			t.Fatalf("want hijacked when ZQK_PROJECT_ROOT pins another root, got %+v", rep)
		}
	})

	t.Run("cursor_session_global_pin_mismatch_is_hijacked", func(t *testing.T) {
		assertCursorGlobalPinHijacked(t, "zqk-nodesov-1336-cursor-hijack", true, "CURSOR_AGENT", nodesovereignty.HostCursor)
	})

	t.Run("cursor_workspace_mcp_json_mismatch_is_hijacked", func(t *testing.T) {
		_, seated, other := setupIsolatedSovereigntyEnv(t, "zqk-nodesov-1336-cursor-ws-hijack", true)
		t.Setenv("CURSOR_AGENT", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), seated)
		writeTestMCPJSON(t, filepath.Join(seated, ".cursor", "mcp.json"), other)

		rep := nodesovereignty.Assess(seated)
		if rep.Severity != nodesovereignty.SeverityHijacked {
			t.Fatalf("want hijacked on workspace .cursor/mcp.json mismatch, got %+v", rep)
		}
	})
}
