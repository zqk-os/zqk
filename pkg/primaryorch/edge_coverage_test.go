package primaryorch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrimaryOrchBindingAndHelpersEdgePaths(t *testing.T) {
	// LoadBinding defaults empty fields from JSON.
	root := t.TempDir()
	cfgPath := ConfigPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte(`{}`), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	b, err := LoadBinding(root)
	if err != nil {
		t.Fatalf("LoadBinding empty json: %v", err)
	}
	if b.SchemaVersion != SchemaVersion || b.AgentID == "" || b.Adapter == "" {
		t.Fatalf("LoadBinding did not populate defaults: %+v", b)
	}

	// LoadBinding invalid JSON error.
	if err := fileutil.WriteFile(cfgPath, []byte(`{not-json`), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadBinding(root); err == nil {
		t.Fatalf("expected LoadBinding parse error on invalid JSON")
	}

	// LoadBinding read error when ConfigPath is a directory.
	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(ConfigPath(dirRoot), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if _, err := LoadBinding(dirRoot); err == nil {
		t.Fatalf("expected LoadBinding read error when config path is a directory")
	}

	// WakePrimary propagates LoadBinding error and ResolveAdapter error.
	if _, err := WakePrimary(context.Background(), dirRoot, WakeRequest{}); err == nil {
		t.Fatalf("expected WakePrimary error on unreadable binding")
	}
	badAdapterRoot := t.TempDir()
	if err := WriteBinding(badAdapterRoot, Binding{Adapter: "nonexistent_adapter", AgentID: "peer-1"}); err != nil {
		t.Fatalf("WriteBinding: %v", err)
	}
	if _, err := WakePrimary(context.Background(), badAdapterRoot, WakeRequest{}); err == nil {
		t.Fatalf("expected WakePrimary error on unknown adapter")
	}

	// WriteBinding fails when .zqk is a regular file.
	fileRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(fileRoot, paths.ProjectDataDir), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := WriteBinding(fileRoot, Binding{Adapter: AdapterNoop}); err == nil {
		t.Fatalf("expected WriteBinding error when .zqk is a file")
	}

	// defaultWakeMessage with TaskID and Persona.
	msg := defaultWakeMessage(WakeRequest{TaskID: "TSK-1", Persona: "tpm"})
	if !strings.Contains(msg, "task=TSK-1") || !strings.Contains(msg, "persona=tpm") {
		t.Fatalf("defaultWakeMessage = %q", msg)
	}
}

func TestPrimaryOrchAntigravityAndAdapterEdgePaths(t *testing.T) {
	// loadPeerSeatsConfig edge cases: empty root, missing file, invalid JSON.
	if got := loadPeerSeatsConfig(""); got != nil {
		t.Fatalf("loadPeerSeatsConfig('') = %v, want nil", got)
	}
	if got := loadPeerSeatsConfig(t.TempDir()); got != nil {
		t.Fatalf("loadPeerSeatsConfig(missing) = %v, want nil", got)
	}
	badSeatsRoot := t.TempDir()
	seatsPath := paths.PeerSeatsPath(badSeatsRoot)
	if err := fileutil.MkdirAll(filepath.Dir(seatsPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(seatsPath, []byte(`{invalid`), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := loadPeerSeatsConfig(badSeatsRoot); got != nil {
		t.Fatalf("loadPeerSeatsConfig(invalid json) = %v, want nil", got)
	}

	// antigravityWakeArgs branches.
	if args := antigravityWakeArgs("/usr/local/bin/agy", "", "hi"); len(args) != 2 || args[0] != "--print" {
		t.Fatalf("antigravityWakeArgs(agy, empty) = %v", args)
	}
	if args := antigravityWakeArgs("/usr/local/bin/agy", "conv-1", "hi"); len(args) != 4 || args[0] != "--conversation" {
		t.Fatalf("antigravityWakeArgs(agy, conv) = %v", args)
	}
	if args := antigravityWakeArgs("/usr/local/bin/agentapi", "conv-1", "hi"); len(args) != 3 || args[0] != "send-message" {
		t.Fatalf("antigravityWakeArgs(agentapi) = %v", args)
	}

	// findExecutable and resolveAgentAPIBin branches.
	if got := findExecutable("   "); got != "" {
		t.Fatalf("findExecutable(blank) = %q", got)
	}
	if got := findExecutable("definitely-nonexistent-binary-xyz-99999"); got != "" {
		t.Fatalf("findExecutable(missing) = %q", got)
	}
	if got := findExecutable("sh"); got == "" {
		t.Fatalf("expected findExecutable(sh) to locate sh on PATH")
	}
	fakeBin := filepath.Join(t.TempDir(), "fake-agentapi")
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\n"), paths.FilePerm700); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("AGENTAPI", fakeBin)
	if got, err := resolveAgentAPIBin(); err != nil || got != fakeBin {
		t.Fatalf("resolveAgentAPIBin(AGENTAPI) = (%q, %v), want %q", got, err, fakeBin)
	}
	t.Setenv("AGENTAPI", "")
	t.Setenv("ANTIGRAVITY_AGENTAPI_EXE", fakeBin)
	if got, err := resolveAgentAPIBin(); err != nil || got != fakeBin {
		t.Fatalf("resolveAgentAPIBin(ANTIGRAVITY_AGENTAPI_EXE) = (%q, %v), want %q", got, err, fakeBin)
	}

	// AgentChatAdapter.Wake error paths: mkdir failure when .zqk is a file, and open failure when events.jsonl is a directory.
	fileRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(fileRoot, paths.ProjectDataDir), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := (AgentChatAdapter{}).Wake(context.Background(), fileRoot, Binding{AgentID: "peer-1"}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatalf("expected AgentChatAdapter.Wake mkdir error when .zqk is a file")
	}
	dirEventRoot := t.TempDir()
	if err := fileutil.MkdirAll(datacell.AgentChatChannelEventsJSONLPath(dirEventRoot), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll events.jsonl dir: %v", err)
	}
	if _, err := (AgentChatAdapter{}).Wake(context.Background(), dirEventRoot, Binding{AgentID: "peer-1"}, WakeRequest{Message: "hi"}); err == nil {
		t.Fatalf("expected AgentChatAdapter.Wake open error when events.jsonl is a directory")
	}

	// ScriptAdapter.Wake with relative script path that succeeds.
	scriptRoot := t.TempDir()
	relScript := "wake.sh"
	if err := fileutil.WriteFile(filepath.Join(scriptRoot, relScript), []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm700); err != nil {
		t.Fatalf("WriteFile script: %v", err)
	}
	res, err := (ScriptAdapter{}).Wake(context.Background(), scriptRoot, Binding{AgentID: "peer-1", Script: relScript}, WakeRequest{Message: "ping"})
	if err != nil {
		t.Fatalf("ScriptAdapter.Wake relative script: %v", err)
	}
	if !strings.HasPrefix(res.DeliveredTo, "script:") {
		t.Fatalf("unexpected DeliveredTo: %q", res.DeliveredTo)
	}
}
