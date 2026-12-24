package nodesovereignty

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubIDEPinAdapter struct {
	vendor   string
	cfgPath  string
	isGlobal bool
	pin      string
}

func (s *stubIDEPinAdapter) Vendor() string                  { return s.vendor }
func (s *stubIDEPinAdapter) GlobalConfigPath() string        { return s.cfgPath }
func (s *stubIDEPinAdapter) IsGlobalConfig(_, _ string) bool { return s.isGlobal }
func (s *stubIDEPinAdapter) ReadPin(_ string) string         { return s.pin }

func TestNodeSovereignty_NormalizeAndProbeHelpers(t *testing.T) {
	if got := normalizePinAbs("   "); got != "" {
		t.Fatalf("expected empty normalizePinAbs, got %q", got)
	}
	if got := normalizePinAbs("/tmp/foo/../bar"); got != "/tmp/bar" {
		t.Fatalf("expected /tmp/bar, got %q", got)
	}

	if shouldProbeGlobalMCP(t.TempDir()) {
		t.Fatalf("expected shouldProbeGlobalMCP=false for Go testing.TempDir")
	}
	if !shouldProbeGlobalMCP("/workspace/custom-project-root") {
		t.Fatalf("expected shouldProbeGlobalMCP=true for non-test path")
	}
}

func withStubIDEPinAdapters(t *testing.T, adapters ...IDEPinAdapter) {
	t.Helper()
	idePinAdaptersMu.Lock()
	orig := append([]IDEPinAdapter(nil), idePinAdapters...)
	idePinAdapters = append([]IDEPinAdapter(nil), adapters...)
	idePinAdaptersMu.Unlock()
	t.Cleanup(func() {
		idePinAdaptersMu.Lock()
		idePinAdapters = orig
		idePinAdaptersMu.Unlock()
	})
}

func makeNonTestTempDir(t *testing.T, pattern string) string {
	t.Helper()
	dir, err := fileutil.MkdirTemp("", pattern)
	if err != nil {
		t.Fatalf("MkdirTemp(%s): %v", pattern, err)
	}
	t.Cleanup(func() {
		if err := fileutil.RemoveAll(dir); err != nil {
			t.Errorf("cleanup %s: %v", dir, err)
		}
	})
	return dir
}

func TestNodeSovereignty_DetectGlobalMCPPinsWithAdapter(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "mcp.json")
	if err := fileutil.WriteFile(cfgFile, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write cfg: %v", err)
	}
	pinnedRoot := filepath.Join(tmpDir, "pinned-kernel")

	withStubIDEPinAdapters(t,
		&stubIDEPinAdapter{vendor: "stub-a", cfgPath: cfgFile, isGlobal: true, pin: pinnedRoot},
		// Duplicate path should be deduplicated.
		&stubIDEPinAdapter{vendor: "stub-dup", cfgPath: cfgFile, isGlobal: true, pin: pinnedRoot},
		// Empty path should be skipped.
		&stubIDEPinAdapter{vendor: "stub-empty", cfgPath: "", isGlobal: false, pin: ""},
	)

	t.Setenv("HOME", tmpDir)
	pins := detectAllGlobalMCPPins()
	if len(pins) != 1 || pins[0].vendor != "stub-a" || pins[0].pin != filepath.Clean(pinnedRoot) {
		t.Fatalf("unexpected pins: %#v", pins)
	}
	if got := detectGlobalMCPPin(); got != filepath.Clean(pinnedRoot) {
		t.Fatalf("detectGlobalMCPPin=%q, want %q", got, filepath.Clean(pinnedRoot))
	}

	// Empty adapter list returns empty pin.
	idePinAdaptersMu.Lock()
	idePinAdapters = nil
	idePinAdaptersMu.Unlock()
	if got := detectGlobalMCPPin(); got != "" {
		t.Fatalf("expected empty detectGlobalMCPPin, got %q", got)
	}
}

func TestNodeSovereignty_RecordHopAndHasRecentHop(t *testing.T) {
	fromRoot := filepath.Join(t.TempDir(), "from")
	toRoot := filepath.Join(t.TempDir(), "to")

	// Missing hop file -> false.
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatalf("expected HasRecentHop=false before RecordHop")
	}

	// Corrupt JSON -> false.
	hopPath := hopStatePath(toRoot)
	if err := fileutil.MkdirAll(filepath.Dir(hopPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(hopPath, []byte("{bad json"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatalf("expected HasRecentHop=false on corrupt JSON")
	}

	// Mismatched ToRoot -> false.
	if err := fileutil.WriteFile(hopPath, []byte(`{"to_root":"/other/root","at":"2026-12-06T00:00:00Z"}`), paths.FilePerm644); err != nil {
		t.Fatalf("write mismatch: %v", err)
	}
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatalf("expected HasRecentHop=false on mismatched ToRoot")
	}

	// Invalid timestamp -> false.
	if err := fileutil.WriteFile(hopPath, []byte(`{"to_root":"`+filepath.ToSlash(toRoot)+`","at":"not-a-timestamp"}`), paths.FilePerm644); err != nil {
		t.Fatalf("write bad time: %v", err)
	}
	if HasRecentHop(toRoot, time.Hour) {
		t.Fatalf("expected HasRecentHop=false on invalid timestamp")
	}

	// RecordHop with default reason/actor + FeedNotifier callback.
	origNotifier := FeedNotifier
	var notifiedActor, notifiedMsg string
	FeedNotifier = func(root, actor, msg string) {
		notifiedActor = actor
		notifiedMsg = msg
	}
	t.Cleanup(func() { FeedNotifier = origNotifier })

	if err := RecordHop(fromRoot, toRoot, "", ""); err != nil {
		t.Fatalf("RecordHop failed: %v", err)
	}
	if notifiedActor != "cli" || !strings.Contains(notifiedMsg, "reason=explicit_use") {
		t.Fatalf("unexpected FeedNotifier call: actor=%q msg=%q", notifiedActor, notifiedMsg)
	}
	// maxAge <= 0 defaults to 24h.
	if !HasRecentHop(toRoot, 0) {
		t.Fatalf("expected HasRecentHop=true with default 24h maxAge")
	}
}

func TestNodeSovereignty_RefuseCrossRootMutateAndMCPPinAdapters(t *testing.T) {
	sessRoot := filepath.Join(t.TempDir(), "sess")
	otherRoot := filepath.Join(t.TempDir(), "other")

	// Empty env -> nil.
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil with empty env, got %v", err)
	}

	// Matching env -> nil.
	t.Setenv(zqkenv.ProjectRoot().Name(), sessRoot)
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil with matching env, got %v", err)
	}

	// Mismatch without hop -> error.
	t.Setenv(zqkenv.ProjectRoot().Name(), otherRoot)
	if err := RefuseCrossRootMutate(sessRoot); err == nil {
		t.Fatalf("expected cross-root refusal error")
	}

	// After recording hop -> allowed.
	if err := RecordHop(otherRoot, sessRoot, "switch", "tester"); err != nil {
		t.Fatalf("RecordHop: %v", err)
	}
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil after RecordHop, got %v", err)
	}

	// IsGlobalMCPConfig edge cases.
	if IsGlobalMCPConfig(sessRoot, "") || IsGlobalMCPConfig(sessRoot, ".") {
		t.Fatalf("expected empty/dot paths not to be global MCP configs")
	}
	localCfg := filepath.Join(sessRoot, ".mcp.json")
	if IsGlobalMCPConfig(sessRoot, localCfg) {
		t.Fatalf("expected workspace-local .mcp.json not to be global")
	}
	adapterNonGlobal := &stubIDEPinAdapter{vendor: "v", isGlobal: false, pin: otherRoot}
	if IsGlobalMCPConfig(sessRoot, "/anywhere/mcp.json", adapterNonGlobal) {
		t.Fatalf("expected explicit non-global adapter to return false")
	}
	if err := RefuseGlobalMCPPinRewrite(sessRoot, "/anywhere/mcp.json", adapterNonGlobal); err != nil {
		t.Fatalf("expected nil for non-global explicit adapter, got %v", err)
	}

	// ReadGlobalMCPPin with explicit adapter.
	adapterGlobal := &stubIDEPinAdapter{vendor: "v", isGlobal: true, pin: otherRoot}
	if got := ReadGlobalMCPPin("/anywhere/mcp.json", adapterGlobal); got != otherRoot {
		t.Fatalf("ReadGlobalMCPPin=%q, want %q", got, otherRoot)
	}

	// RefuseGlobalMCPPinRewrite with explicit global adapter + AllowGlobalMCPPinRewrite=1.
	t.Setenv(zqkenv.AllowGlobalMCPPinRewrite().Name(), "1")
	if err := RefuseGlobalMCPPinRewrite(sessRoot, "/anywhere/mcp.json", adapterGlobal); err != nil {
		t.Fatalf("expected nil when AllowGlobalMCPPinRewrite=1, got %v", err)
	}

	// Empty existing pin -> nil.
	t.Setenv(zqkenv.AllowGlobalMCPPinRewrite().Name(), "")
	adapterEmptyPin := &stubIDEPinAdapter{vendor: "v", isGlobal: true, pin: ""}
	if err := RefuseGlobalMCPPinRewrite(sessRoot, "/anywhere/mcp.json", adapterEmptyPin); err != nil {
		t.Fatalf("expected nil when existing pin is empty, got %v", err)
	}
	// Empty project root with existing pin -> fail-closed error.
	if err := RefuseGlobalMCPPinRewrite("   ", "/anywhere/mcp.json", adapterGlobal); err == nil {
		t.Fatalf("expected fail-closed error when projectRoot is empty")
	}
	// Registered adapter auto-detection + refusal when rewriting away from foreign pin without hop.
	unhoppedRoot := filepath.Join(t.TempDir(), "unhopped")
	withStubIDEPinAdapters(t, adapterGlobal)
	if err := RefuseGlobalMCPPinRewrite(unhoppedRoot, "/anywhere/mcp.json"); err == nil {
		t.Fatalf("expected refusal when rewriting global pin to different unhopped root")
	}
	// Matching existing pin -> nil.
	if err := RefuseGlobalMCPPinRewrite(otherRoot, "/anywhere/mcp.json", adapterGlobal); err != nil {
		t.Fatalf("expected nil when pin matches projectRoot, got %v", err)
	}
}

func TestNodeSovereignty_AssessForHostGlobalProbeAndHostDetection(t *testing.T) {
	// Use a temp dir whose path does NOT contain Go's "Test..." segment so shouldProbeGlobalMCP returns true.
	probeRoot := makeNonTestTempDir(t, "ns-probe-*")
	fakeHome := makeNonTestTempDir(t, "ns-home-*")
	t.Setenv("HOME", fakeHome)

	cursorCfg := filepath.Join(fakeHome, "cursor-mcp.json")
	otherCfg := filepath.Join(fakeHome, "other-mcp.json")
	if err := fileutil.WriteFile(cursorCfg, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write cursorCfg: %v", err)
	}
	if err := fileutil.WriteFile(otherCfg, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write otherCfg: %v", err)
	}
	foreignRoot := filepath.Join(fakeHome, "foreign-kernel")

	withStubIDEPinAdapters(t,
		&stubIDEPinAdapter{vendor: HostCursor, cfgPath: cursorCfg, isGlobal: true, pin: foreignRoot},
		&stubIDEPinAdapter{vendor: "other-ide", cfgPath: otherCfg, isGlobal: true, pin: foreignRoot},
	)

	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	// Claude Code host: unrelated global pins are SeverityInfo; cwd outside seated root is SeverityDegraded.
	repClaude := AssessForHost(probeRoot, HostClaudeCode)
	if repClaude.Severity != SeverityDegraded {
		t.Fatalf("claude severity=%q, want %q (conflicts=%#v)", repClaude.Severity, SeverityDegraded, repClaude.Conflicts)
	}

	// Cursor host: matching vendor global pin mismatch escalates to SeverityHijacked; other vendor is SeverityInfo.
	repCursor := AssessForHost(probeRoot, HostCursor)
	if repCursor.Severity != SeverityHijacked || !strings.Contains(repCursor.ATTN, "mcp_pin=") {
		t.Fatalf("cursor severity=%q attn=%q, want hijacked with mcp_pin", repCursor.Severity, repCursor.ATTN)
	}

	// Unknown host default branch: global pin mismatch escalates to SeverityHijacked.
	repUnknown := AssessForHost(probeRoot, HostUnknown)
	if repUnknown.Severity != SeverityHijacked {
		t.Fatalf("unknown host severity=%q, want %q", repUnknown.Severity, SeverityHijacked)
	}

	// DetectActiveHost env var branches & project-local .mcp.json fallback.
	for _, k := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CURSOR_TRACE_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_SESSION_ID", "GEMINI_CLI"} {
		t.Setenv(k, "")
	}
	if got := DetectActiveHost(probeRoot); got != HostUnknown {
		t.Fatalf("expected HostUnknown with no env/config, got %q", got)
	}
	if err := fileutil.WriteFile(filepath.Join(probeRoot, ".mcp.json"), []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
	if got := DetectActiveHost(probeRoot); got != HostClaudeCode {
		t.Fatalf("expected HostClaudeCode from .mcp.json fallback, got %q", got)
	}
	t.Setenv("ANTIGRAVITY_AGENT", "1")
	if got := DetectActiveHost(probeRoot); got != HostAntigravity {
		t.Fatalf("expected HostAntigravity, got %q", got)
	}
	t.Setenv("CURSOR_AGENT", "1")
	if got := DetectActiveHost(probeRoot); got != HostCursor {
		t.Fatalf("expected HostCursor, got %q", got)
	}
	t.Setenv("CLAUDECODE", "1")
	if got := DetectActiveHost(probeRoot); got != HostClaudeCode {
		t.Fatalf("expected HostClaudeCode, got %q", got)
	}
}
