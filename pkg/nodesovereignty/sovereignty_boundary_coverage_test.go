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

func clearHostEnvVars(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT",
		"CURSOR_TRACE_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_SESSION_ID", "GEMINI_CLI",
	} {
		t.Setenv(k, "")
	}
}

func chdirForTest(t *testing.T, target string) {
	t.Helper()
	origWd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chdir(origWd); err != nil {
			t.Errorf("restore cwd %s: %v", origWd, err)
		}
	})
	if err := fileutil.Chdir(target); err != nil {
		t.Fatalf("Chdir(%s): %v", target, err)
	}
}

func writeBoundaryMCPPin(t *testing.T, cfgPath, root string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll %s: %v", filepath.Dir(cfgPath), err)
	}
	body := `{"mcpServers":{"zqk":{"env":{"ZQK_PROJECT_ROOT":"` + filepath.ToSlash(root) + `"}}}}`
	if err := fileutil.WriteFile(cfgPath, []byte(body), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile %s: %v", cfgPath, err)
	}
}

func TestBoundary_DetectActiveHost_AllEnvAndFallbackBranches(t *testing.T) {
	root := t.TempDir()

	clearHostEnvVars(t)
	if got := DetectActiveHost(""); got != HostUnknown {
		t.Fatalf("DetectActiveHost(\"\") = %q, want %q", got, HostUnknown)
	}

	// Both .mcp.json and .cursor/mcp.json present -> ambiguous, returns HostUnknown.
	if err := fileutil.WriteFile(filepath.Join(root, ".mcp.json"), []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, ".cursor"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .cursor: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, ".cursor", "mcp.json"), []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write .cursor/mcp.json: %v", err)
	}
	if got := DetectActiveHost(root); got != HostUnknown {
		t.Fatalf("DetectActiveHost(both configs) = %q, want %q", got, HostUnknown)
	}

	envCases := []struct {
		envKey string
		want   string
	}{
		{"CLAUDE_CODE_ENTRYPOINT", HostClaudeCode},
		{"CURSOR_TRACE_ID", HostCursor},
		{"CURSOR_SESSION_ID", HostCursor},
		{"ANTIGRAVITY_SESSION_ID", HostAntigravity},
		{"GEMINI_CLI", HostAntigravity},
	}
	for _, tc := range envCases {
		clearHostEnvVars(t)
		t.Setenv(tc.envKey, "active")
		if got := DetectActiveHost(root); got != tc.want {
			t.Errorf("DetectActiveHost with %s=active: got %q, want %q", tc.envKey, got, tc.want)
		}
	}
}

func TestBoundary_DetectAllGlobalMCPPins_HomeIDEAndDeduplication(t *testing.T) {
	home := makeNonTestTempDir(t, "ns-ide-home-*")
	pinned := makeNonTestTempDir(t, "ns-ide-pin-*")
	t.Setenv("HOME", home)

	idePath := filepath.Join(home, ".ide", "mcp.json")
	writeBoundaryMCPPin(t, idePath, pinned)

	// Adapter with regular file returning empty pin should be skipped, while ~/.ide/mcp.json is discovered.
	emptyCfg := filepath.Join(home, "empty-mcp.json")
	if err := fileutil.WriteFile(emptyCfg, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write emptyCfg: %v", err)
	}
	withStubIDEPinAdapters(t,
		&stubIDEPinAdapter{vendor: "empty-pin", cfgPath: emptyCfg, isGlobal: true, pin: ""},
	)

	pins := detectAllGlobalMCPPins()
	if len(pins) != 1 || pins[0].vendor != "ide" || pins[0].pin != filepath.Clean(pinned) {
		t.Fatalf("expected single ~/.ide/mcp.json pin, got %#v", pins)
	}

	// If an adapter already covers ~/.ide/mcp.json, the fallback must deduplicate it.
	withStubIDEPinAdapters(t,
		&stubIDEPinAdapter{vendor: "custom-ide", cfgPath: idePath, isGlobal: true, pin: pinned},
	)
	dedupPins := detectAllGlobalMCPPins()
	if len(dedupPins) != 1 || dedupPins[0].vendor != "custom-ide" {
		t.Fatalf("expected deduplicated pin from custom-ide, got %#v", dedupPins)
	}
}

func TestBoundary_AssessForHost_ProjectPinEmpty_SubdirCWD_CursorAndDefault(t *testing.T) {
	seated := makeNonTestTempDir(t, "ns-seated-*")
	if resolved, err := filepath.EvalSymlinks(seated); err == nil {
		seated = resolved
	}
	subdir := filepath.Join(seated, "nested", "work")
	if err := fileutil.MkdirAll(subdir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	foreign := makeNonTestTempDir(t, "ns-foreign-*")
	if resolved, err := filepath.EvalSymlinks(foreign); err == nil {
		foreign = resolved
	}
	fakeHome := makeNonTestTempDir(t, "ns-home-*")
	t.Setenv("HOME", fakeHome)
	clearHostEnvVars(t)
	chdirForTest(t, subdir)

	// Empty .mcp.json (no pin) exercises assessProjectMCPPin early return when pin == "".
	if err := fileutil.WriteFile(filepath.Join(seated, ".mcp.json"), []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write empty .mcp.json: %v", err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), seated)

	// No global pins, CWD is a subdirectory of seated -> SeverityOK and no cwd_outside_seated_root.
	withStubIDEPinAdapters(t)
	repDefaultEmpty := AssessForHost(seated, HostUnknown)
	if repDefaultEmpty.Severity != SeverityOK {
		t.Fatalf("expected SeverityOK for subdir CWD with no pins, got %+v", repDefaultEmpty)
	}

	// Claude host with matching global pin -> SeverityOK (no advisory conflict when gp.pin == abs).
	cursorCfg := filepath.Join(fakeHome, "cursor-match.json")
	otherCfg := filepath.Join(fakeHome, "other-match.json")
	if err := fileutil.WriteFile(cursorCfg, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write cursorCfg: %v", err)
	}
	if err := fileutil.WriteFile(otherCfg, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write otherCfg: %v", err)
	}
	withStubIDEPinAdapters(t,
		&stubIDEPinAdapter{vendor: HostCursor, cfgPath: cursorCfg, isGlobal: true, pin: seated},
		&stubIDEPinAdapter{vendor: "other-ide", cfgPath: otherCfg, isGlobal: true, pin: seated},
	)
	repClaudeMatch := AssessForHost(seated, HostClaudeCode)
	if repClaudeMatch.Severity != SeverityOK || len(repClaudeMatch.Conflicts) != 0 {
		t.Fatalf("expected SeverityOK with matching global pins, got %+v", repClaudeMatch)
	}

	// Cursor host with matching cursor pin and matching other pin -> SeverityOK.
	repCursorMatch := AssessForHost(seated, HostCursor)
	if repCursorMatch.Severity != SeverityOK || repCursorMatch.MCPPin != seated {
		t.Fatalf("expected Cursor SeverityOK with matching pin, got %+v", repCursorMatch)
	}

	// Default host with matching global pin -> SeverityOK.
	repDefaultMatch := AssessForHost(seated, HostUnknown)
	if repDefaultMatch.Severity != SeverityOK || repDefaultMatch.MCPPin != seated {
		t.Fatalf("expected default host SeverityOK with matching pin, got %+v", repDefaultMatch)
	}

	// Combine EnvRoot mismatch + MCPPin mismatch + outside CWD -> ATTN includes both mcp_pin and env_root.
	chdirForTest(t, foreign)
	t.Setenv(zqkenv.ProjectRoot().Name(), foreign)
	withStubIDEPinAdapters(t,
		&stubIDEPinAdapter{vendor: HostCursor, cfgPath: cursorCfg, isGlobal: true, pin: foreign},
	)
	repBoth := AssessForHost(seated, HostCursor)
	if repBoth.Severity != SeverityHijacked {
		t.Fatalf("expected SeverityHijacked, got %+v", repBoth)
	}
	if !strings.Contains(repBoth.ATTN, "mcp_pin=") || !strings.Contains(repBoth.ATTN, "env_root=") {
		t.Fatalf("expected ATTN to include both mcp_pin and env_root, got %q", repBoth.ATTN)
	}
}

func TestBoundary_RecordHop_ErrorsAndEmptyFromRoot(t *testing.T) {
	// Empty fromRoot succeeds and records blank FromRoot.
	toOK := t.TempDir()
	origNotifier := FeedNotifier
	t.Cleanup(func() { SetFeedNotifier(origNotifier) })
	SetFeedNotifier(nil)
	if err := RecordHop("", toOK, "boundary", "tester"); err != nil {
		t.Fatalf("RecordHop with empty fromRoot failed: %v", err)
	}
	if !HasRecentHop(toOK, time.Hour) {
		t.Fatal("expected HasRecentHop=true after RecordHop")
	}

	// MkdirAll error: place a regular file where .zqk directory would be created.
	blockedMkdirRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(blockedMkdirRoot, paths.ProjectDataDir), []byte("file-blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write file blocker: %v", err)
	}
	if err := RecordHop(toOK, blockedMkdirRoot, "mkdir_fail", "tester"); err == nil || !strings.Contains(err.Error(), "node hop state dir") {
		t.Fatalf("expected node hop state dir error, got %v", err)
	}

	// WriteFile error: create a directory at the exact last_hop.json path.
	blockedWriteRoot := t.TempDir()
	if err := fileutil.MkdirAll(hopStatePath(blockedWriteRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir last_hop.json blocker: %v", err)
	}
	if err := RecordHop(toOK, blockedWriteRoot, "write_fail", "tester"); err == nil || !strings.Contains(err.Error(), "write node hop state") {
		t.Fatalf("expected write node hop state error, got %v", err)
	}
}

func TestBoundary_RefuseCrossRootMutate_EnvSideHopAllows(t *testing.T) {
	sessRoot := t.TempDir()
	envRoot := t.TempDir()

	t.Setenv(zqkenv.ProjectRoot().Name(), envRoot)
	// Record hop on envRoot (NOT sessRoot) to cover the second branch of HasRecentHop(sess) || HasRecentHop(envAbs).
	if err := RecordHop(sessRoot, envRoot, "env_hop", "tester"); err != nil {
		t.Fatalf("RecordHop(envRoot): %v", err)
	}
	if err := RefuseCrossRootMutate(sessRoot); err != nil {
		t.Fatalf("expected nil when envRoot has recent hop, got %v", err)
	}
}

func TestBoundary_MCPPin_RegisteredAdapterAndFallbackPaths(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()

	// IsGlobalMCPConfig via registered adapter without explicit adapter argument.
	regAdapter := &stubIDEPinAdapter{vendor: "reg-global", isGlobal: true, pin: rootA}
	withStubIDEPinAdapters(t, regAdapter)
	if !IsGlobalMCPConfig(rootA, filepath.Join(rootB, "custom.json")) {
		t.Fatal("expected IsGlobalMCPConfig=true when registered adapter matches")
	}

	// IsGlobalMCPConfig fallback with no registered adapters and empty projectRoot.
	withStubIDEPinAdapters(t)
	if !IsGlobalMCPConfig("", filepath.Join(rootA, "mcp.json")) {
		t.Fatal("expected mcp.json with empty projectRoot to be treated as global")
	}
	if IsGlobalMCPConfig("", filepath.Join(rootA, "settings.json")) {
		t.Fatal("expected non-mcp.json with empty projectRoot not to be treated as global")
	}

	// ReadGlobalMCPPin with empty env value, non-zqk cwd, and case-insensitive key fallback.
	cfgDir := t.TempDir()
	noPinCfg := filepath.Join(cfgDir, "nopin.json")
	noPinBody := `{"mcpServers":{"a":{"env":{"OTHER":"x","ZQK_PROJECT_ROOT":"   "},"cwd":"` + filepath.ToSlash(cfgDir) + `"}}}`
	if err := fileutil.WriteFile(noPinCfg, []byte(noPinBody), paths.FilePerm644); err != nil {
		t.Fatalf("write noPinCfg: %v", err)
	}
	if got := ReadGlobalMCPPin(noPinCfg); got != "" {
		t.Fatalf("expected empty pin for blank env and non-zqk cwd, got %q", got)
	}

	lowerEnvCfg := filepath.Join(cfgDir, "lower.json")
	lowerBody := `{"mcpServers":{"zqk":{"env":{"zqk_project_root":"` + filepath.ToSlash(rootA) + `"}}}}`
	if err := fileutil.WriteFile(lowerEnvCfg, []byte(lowerBody), paths.FilePerm644); err != nil {
		t.Fatalf("write lowerEnvCfg: %v", err)
	}
	if got := ReadGlobalMCPPin(lowerEnvCfg); got != filepath.ToSlash(rootA) {
		t.Fatalf("ReadGlobalMCPPin(lowercase env) = %q, want %q", got, filepath.ToSlash(rootA))
	}

	// RefuseGlobalMCPPinRewrite with no matching adapters:
	// 1. Non-global path -> returns nil immediately.
	t.Setenv(zqkenv.AllowGlobalMCPPinRewrite().Name(), "")
	localPath := filepath.Join(rootA, ".cursor", "mcp.json")
	if err := RefuseGlobalMCPPinRewrite(rootA, localPath); err != nil {
		t.Fatalf("expected nil for local non-global config without adapters, got %v", err)
	}

	// 2. Fallback global mcp.json pinning rootA -> refuses rewrite toward rootB.
	globalFallback := filepath.Join(t.TempDir(), "mcp.json")
	writeBoundaryMCPPin(t, globalFallback, rootA)
	if err := RefuseGlobalMCPPinRewrite(rootB, globalFallback); err == nil {
		t.Fatal("expected refusal for fallback global mcp.json rewrite without hop")
	}

	// 3. Recent hop on existing pin rootA (second operand of HasRecentHop(wantAbs) || HasRecentHop(existAbs)) allows rewrite.
	if err := RecordHop(rootB, rootA, "exist_hop", "tester"); err != nil {
		t.Fatalf("RecordHop(rootA): %v", err)
	}
	if err := RefuseGlobalMCPPinRewrite(rootB, globalFallback); err != nil {
		t.Fatalf("expected nil when existing pin root has recent hop, got %v", err)
	}
}
