package clihooks

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfile_LoadUninitializedMapAndMalformedEntries(t *testing.T) {
	t.Parallel()

	pNilMap := &Profile{filePath: filepath.Join(t.TempDir(), "cli_hook_profile.json")}
	if err := pNilMap.Load(); err != nil {
		t.Fatalf("Load with nil hooks map: %v", err)
	}
	if !pNilMap.Has(HookPostCommitScanTests) {
		t.Fatal("expected builtin hook after Load with nil hooks map")
	}

	root := t.TempDir()
	p := NewProfile(root)
	if err := fileutil.MkdirAll(filepath.Dir(p.filePath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	raw := `{
		"version": 1,
		"hooks": [
			null,
			{"id": "", "enabled": false},
			{"id": "unknown_hook_id", "enabled": true},
			{"id": "` + HookPostCommitScanTests + `", "description": "custom hook desc", "enabled": false, "tray_entry": "custom-tray"}
		]
	}`
	if err := fileutil.WriteFile(p.filePath, []byte(raw), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := p.Load(); err != nil {
		t.Fatalf("Load with mixed entries: %v", err)
	}
	if p.Has("unknown_hook_id") {
		t.Fatal("expected unknown hook ID to be ignored")
	}
	h := p.Get(HookPostCommitScanTests)
	if h == nil || h.Enabled || h.Description != "custom hook desc" || h.TrayEntry != "custom-tray" {
		t.Fatalf("unexpected merged hook state: %+v", h)
	}
}

func TestProfile_IOAndNilHookEntryBoundaries(t *testing.T) {
	t.Parallel()

	dirBlockedRoot := t.TempDir()
	pDir := NewProfile(dirBlockedRoot)
	if err := fileutil.MkdirAll(pDir.filePath, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll profile path as dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pDir.filePath, "keep"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile keep: %v", err)
	}
	if err := pDir.Load(); err == nil {
		t.Fatal("expected Load to fail when profile path is a directory")
	}
	if err := pDir.Save(); err == nil {
		t.Fatal("expected Save to fail when profile path is a non-empty directory")
	}

	p := NewProfile(t.TempDir())
	if err := p.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	p.hooks["nil-entry"] = nil

	listed := p.List()
	if len(listed) != len(builtinHooks()) {
		t.Fatalf("expected %d hooks from List skipping nil entry, got %d", len(builtinHooks()), len(listed))
	}
	if err := p.Save(); err != nil {
		t.Fatalf("Save with nil entry: %v", err)
	}
	data, err := fileutil.ReadFile(p.filePath)
	if err != nil {
		t.Fatalf("ReadFile saved profile: %v", err)
	}
	var doc hookProfileFile
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("Unmarshal saved profile: %v", err)
	}
	if len(doc.Hooks) != len(builtinHooks()) {
		t.Fatalf("expected %d hooks written skipping nil entry, got %d", len(builtinHooks()), len(doc.Hooks))
	}
}
