package nodesovereignty

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubPinAdapter struct {
	isGlobal bool
	pin      string
}

func (s stubPinAdapter) Vendor() string                  { return "stub" }
func (s stubPinAdapter) IsGlobalConfig(_, _ string) bool { return s.isGlobal }
func (s stubPinAdapter) ReadPin(_ string) string         { return s.pin }
func (s stubPinAdapter) GlobalConfigPath() string        { return "" }

func TestNormalizeHost_Variants(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"  ", ""},
		{"auto", ""},
		{"AUTO", ""},
		{"claude", HostClaudeCode},
		{"claude-code", HostClaudeCode},
		{"claude_code", HostClaudeCode},
		{"claudecode", HostClaudeCode},
		{"cursor", HostCursor},
		{"CURSOR", HostCursor},
		{"antigravity", HostAntigravity},
		{"agy", HostAntigravity},
		{"gemini", HostAntigravity},
		{"gemini-cli", HostAntigravity},
		{"  CustomHost  ", "customhost"},
	}
	for _, tc := range cases {
		if got := NormalizeHost(tc.in); got != tc.want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLooksLikeZqkRoot(t *testing.T) {
	if looksLikeZqkRoot("") || looksLikeZqkRoot("   ") {
		t.Fatal("empty path should not look like a zqk root")
	}
	dir := t.TempDir()
	if looksLikeZqkRoot(dir) {
		t.Fatal("directory without .zqk should not look like a zqk root")
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if !looksLikeZqkRoot(dir) {
		t.Fatal("directory containing .zqk should look like a zqk root")
	}
}

func TestSetFeedNotifier_AndRecordHopDefaults(t *testing.T) {
	prev := FeedNotifier
	t.Cleanup(func() { SetFeedNotifier(prev) })

	var gotRoot, gotActor, gotMsg string
	SetFeedNotifier(func(projectRoot, actor, message string) {
		gotRoot = projectRoot
		gotActor = actor
		gotMsg = message
	})

	fromDir := t.TempDir()
	toDir := t.TempDir()
	if err := RecordHop(fromDir, toDir, "", ""); err != nil {
		t.Fatalf("RecordHop failed: %v", err)
	}
	if gotRoot != filepath.Clean(toDir) {
		t.Errorf("FeedNotifier root = %q, want %q", gotRoot, filepath.Clean(toDir))
	}
	if gotActor != "cli" {
		t.Errorf("FeedNotifier default actor = %q, want %q", gotActor, "cli")
	}
	if !strings.Contains(gotMsg, "explicit_use") {
		t.Errorf("FeedNotifier message %q missing default reason explicit_use", gotMsg)
	}
}

func TestReadGlobalMCPPin_EdgeCasesAndAdapter(t *testing.T) {
	// Custom adapter fast-path
	if got := ReadGlobalMCPPin("/ignored", stubPinAdapter{pin: "/adapter/root"}); got != "/adapter/root" {
		t.Fatalf("adapter ReadGlobalMCPPin = %q, want /adapter/root", got)
	}

	dir := t.TempDir()
	// Missing file
	if got := ReadGlobalMCPPin(filepath.Join(dir, "missing.json")); got != "" {
		t.Fatalf("expected empty pin for missing file, got %q", got)
	}

	// Invalid JSON
	badJSON := filepath.Join(dir, "bad.json")
	if err := fileutil.WriteFile(badJSON, []byte("{not-json"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile bad.json: %v", err)
	}
	if got := ReadGlobalMCPPin(badJSON); got != "" {
		t.Fatalf("expected empty pin for invalid json, got %q", got)
	}

	// Valid JSON without mcpServers
	noServers := filepath.Join(dir, "noservers.json")
	if err := fileutil.WriteFile(noServers, []byte(`{"other":{}}`), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile noservers.json: %v", err)
	}
	if got := ReadGlobalMCPPin(noServers); got != "" {
		t.Fatalf("expected empty pin when mcpServers absent, got %q", got)
	}

	// Valid JSON using cwd pointing at a ZQK root (exercises looksLikeZqkRoot)
	zqkRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(zqkRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll .zqk: %v", err)
	}
	cwdCfg := filepath.Join(dir, "cwd_mcp.json")
	payload := `{"mcpServers":{"bad":123,"zqk":{"cwd":"` + filepath.ToSlash(zqkRoot) + `"}}}`
	if err := fileutil.WriteFile(cwdCfg, []byte(payload), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile cwd_mcp.json: %v", err)
	}
	if got := ReadGlobalMCPPin(cwdCfg); got != filepath.ToSlash(zqkRoot) {
		t.Fatalf("ReadGlobalMCPPin(cwd) = %q, want %q", got, filepath.ToSlash(zqkRoot))
	}
}

func TestRefuseGlobalMCPPinRewrite_AdapterBypassAndEmptyRoot(t *testing.T) {
	// Non-global adapter returns nil immediately
	if err := RefuseGlobalMCPPinRewrite("/proj", "/any/mcp.json", stubPinAdapter{isGlobal: false, pin: "/other"}); err != nil {
		t.Fatalf("expected nil for non-global adapter, got %v", err)
	}

	// Global adapter with empty existing pin returns nil
	if err := RefuseGlobalMCPPinRewrite("/proj", "/any/mcp.json", stubPinAdapter{isGlobal: true, pin: ""}); err != nil {
		t.Fatalf("expected nil when existing pin is empty, got %v", err)
	}

	// Global adapter with empty projectRoot refuses fail-closed
	t.Setenv("ZQK_ALLOW_GLOBAL_MCP_PIN_REWRITE", "")
	if err := RefuseGlobalMCPPinRewrite("", "/any/mcp.json", stubPinAdapter{isGlobal: true, pin: "/existing/root"}); err == nil {
		t.Fatal("expected error for empty projectRoot against pinned global mcp.json")
	}

	// Explicit env opt-in bypasses refusal
	t.Setenv("ZQK_ALLOW_GLOBAL_MCP_PIN_REWRITE", "1")
	if err := RefuseGlobalMCPPinRewrite("/new/root", "/any/mcp.json", stubPinAdapter{isGlobal: true, pin: "/existing/root"}); err != nil {
		t.Fatalf("expected nil with ZQK_ALLOW_GLOBAL_MCP_PIN_REWRITE=1, got %v", err)
	}
}
