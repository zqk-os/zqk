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

func TestAssess_mcpPinHijack(t *testing.T) {
	base := filepath.Join(fileutil.TempDir(), fmt.Sprintf("zqk-nodesov-mcp-hijack-%d", os.Getpid()))
	_ = fileutil.RemoveAll(base)
	t.Cleanup(func() { _ = fileutil.RemoveAll(base) })
	home := filepath.Join(base, "home")
	seated := filepath.Join(base, "seated")
	other := filepath.Join(base, "other")
	for _, d := range []string{home, seated, other} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	t.Setenv("CURSOR_TRACE_ID", "")
	t.Setenv("CURSOR_AGENT", "")
	t.Setenv("CURSOR_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_AGENT", "")
	t.Setenv("ANTIGRAVITY_SESSION_ID", "")
	t.Setenv("GEMINI_CLI", "")
	t.Setenv(zqkenv.ProjectRoot().Name(), seated)
	cursor := filepath.Join(home, ".cursor")
	if err := fileutil.MkdirAll(cursor, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"mcpServers": map[string]any{
			"zqk": map[string]any{
				"env": map[string]any{"ZQK_PROJECT_ROOT": other},
			},
		},
	}
	b, _ := json.Marshal(doc)
	if err := fileutil.WriteFile(filepath.Join(cursor, "mcp.json"), b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	rep := nodesovereignty.Assess(seated)
	if rep.Severity != nodesovereignty.SeverityHijacked {
		t.Fatalf("want hijacked got %+v", rep)
	}
	if rep.ATTN == "" {
		t.Fatal("expected ATTN")
	}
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
		// Retry after ensuring feed config exists is heavy; write state via second RecordHop
		// with Skip — instead recreate minimal state
		_ = fileutil.MkdirAll(filepath.Join(to, paths.ProjectDataDir, paths.StateDir, "node_sovereignty"), paths.DirPerm755)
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

func TestAssess_HostScopedSovereignty_1336(t *testing.T) {
	writeMCPJSON := func(t *testing.T, path, pinnedRoot string) {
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

	makeEnv := func(t *testing.T, suffix string) (home, seated, other string) {
		t.Helper()
		base := filepath.Join(fileutil.TempDir(), fmt.Sprintf("zqk-nodesov-1336-%s-%d", suffix, os.Getpid()))
		_ = fileutil.RemoveAll(base)
		t.Cleanup(func() { _ = fileutil.RemoveAll(base) })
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
		t.Setenv("CLAUDECODE", "")
		t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
		t.Setenv("CURSOR_TRACE_ID", "")
		t.Setenv("CURSOR_AGENT", "")
		t.Setenv("CURSOR_SESSION_ID", "")
		t.Setenv("ANTIGRAVITY_AGENT", "")
		t.Setenv("ANTIGRAVITY_SESSION_ID", "")
		t.Setenv("GEMINI_CLI", "")
		origWd, err := fileutil.Getwd()
		if err == nil {
			t.Cleanup(func() { _ = fileutil.Chdir(origWd) })
			_ = fileutil.Chdir(seated)
		}
		return home, seated, other
	}

	t.Run("claude_code_ignores_unrelated_cursor_global_pin", func(t *testing.T) {
		home, seated, other := makeEnv(t, "claude-ok")
		t.Setenv("CLAUDECODE", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), seated)

		// Valid project .mcp.json for seated root
		writeMCPJSON(t, filepath.Join(seated, ".mcp.json"), seated)
		// Unrelated host ~/.cursor/mcp.json pins another project
		writeMCPJSON(t, filepath.Join(home, ".cursor", "mcp.json"), other)

		rep := nodesovereignty.Assess(seated)
		if rep.ActiveHost != nodesovereignty.HostClaudeCode {
			t.Fatalf("want active_host=%s got %q", nodesovereignty.HostClaudeCode, rep.ActiveHost)
		}
		if rep.Severity != nodesovereignty.SeverityOK {
			t.Fatalf("claude code session with valid .mcp.json must NOT be hijacked by ~/.cursor/mcp.json: %+v", rep)
		}
		if rep.ATTN != "" {
			t.Fatalf("expected empty ATTN, got %q", rep.ATTN)
		}
		foundInfo := false
		for _, c := range rep.Conflicts {
			if c.Code == "other_host_global_mcp_pin" && c.Severity == nodesovereignty.SeverityInfo {
				foundInfo = true
			}
		}
		if !foundInfo {
			t.Fatalf("expected advisory info conflict for unrelated cursor global pin, got %+v", rep.Conflicts)
		}
	})

	t.Run("antigravity_ignores_unrelated_cursor_global_pin", func(t *testing.T) {
		home, seated, other := makeEnv(t, "antigravity-ok")
		t.Setenv("ANTIGRAVITY_AGENT", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), seated)

		// Valid project-local .mcp.json for seated root
		writeMCPJSON(t, filepath.Join(seated, ".mcp.json"), seated)
		// Unrelated host ~/.cursor/mcp.json pins another project
		writeMCPJSON(t, filepath.Join(home, ".cursor", "mcp.json"), other)

		rep := nodesovereignty.Assess(seated)
		if rep.ActiveHost != nodesovereignty.HostAntigravity {
			t.Fatalf("want active_host=%s got %q", nodesovereignty.HostAntigravity, rep.ActiveHost)
		}
		if rep.Severity != nodesovereignty.SeverityOK {
			t.Fatalf("antigravity session with project-local .mcp.json must NOT be hijacked by ~/.cursor/mcp.json: %+v", rep)
		}
		if rep.ATTN != "" {
			t.Fatalf("expected empty ATTN, got %q", rep.ATTN)
		}
	})

	t.Run("claude_code_own_mcp_json_mismatch_is_hijacked", func(t *testing.T) {
		_, seated, other := makeEnv(t, "claude-own-hijack")
		t.Setenv("CLAUDECODE", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), seated)

		// Project .mcp.json pins another project
		writeMCPJSON(t, filepath.Join(seated, ".mcp.json"), other)

		rep := nodesovereignty.Assess(seated)
		if rep.Severity != nodesovereignty.SeverityHijacked {
			t.Fatalf("want hijacked when own .mcp.json pins another root, got %+v", rep)
		}
		if rep.ATTN == "" {
			t.Fatal("expected ATTN on hijack")
		}
	})

	t.Run("claude_code_env_mismatch_is_hijacked", func(t *testing.T) {
		_, seated, other := makeEnv(t, "claude-env-hijack")
		t.Setenv("CLAUDECODE", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), other)

		writeMCPJSON(t, filepath.Join(seated, ".mcp.json"), seated)

		rep := nodesovereignty.Assess(seated)
		if rep.Severity != nodesovereignty.SeverityHijacked {
			t.Fatalf("want hijacked when ZQK_PROJECT_ROOT pins another root, got %+v", rep)
		}
	})

	t.Run("cursor_session_global_pin_mismatch_is_hijacked", func(t *testing.T) {
		home, seated, other := makeEnv(t, "cursor-hijack")
		t.Setenv("CURSOR_AGENT", "1")
		t.Setenv(zqkenv.ProjectRoot().Name(), seated)

		writeMCPJSON(t, filepath.Join(home, ".cursor", "mcp.json"), other)

		rep := nodesovereignty.Assess(seated)
		if rep.ActiveHost != nodesovereignty.HostCursor {
			t.Fatalf("want active_host=%s got %q", nodesovereignty.HostCursor, rep.ActiveHost)
		}
		if rep.Severity != nodesovereignty.SeverityHijacked {
			t.Fatalf("want hijacked in cursor session when ~/.cursor/mcp.json pins another root, got %+v", rep)
		}
		if rep.ATTN == "" {
			t.Fatal("expected ATTN on cursor hijack")
		}
	})
}
