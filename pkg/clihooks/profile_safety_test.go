package clihooks

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfile_NilReceiverGuards(t *testing.T) {
	t.Parallel()

	var p *Profile
	if err := p.Load(); err == nil {
		t.Fatal("expected error from nil Profile.Load()")
	}
	if err := p.Save(); err == nil {
		t.Fatal("expected error from nil Profile.Save()")
	}
	if p.Has(HookPostCommitScanTests) {
		t.Fatal("expected false from nil Profile.Has()")
	}
	if p.Get(HookPostCommitScanTests) != nil {
		t.Fatal("expected nil from nil Profile.Get()")
	}
	if p.IsEnabled(HookPostCommitScanTests) {
		t.Fatal("expected false from nil Profile.IsEnabled()")
	}
	if p.List() != nil {
		t.Fatal("expected nil from nil Profile.List()")
	}
	if err := p.SetEnabled(HookPostCommitScanTests, false); err == nil {
		t.Fatal("expected error from nil Profile.SetEnabled()")
	}
	if err := p.SetTrayEntry(HookPostCommitScanTests, "tray"); err == nil {
		t.Fatal("expected error from nil Profile.SetTrayEntry()")
	}
}

func TestProfile_UpdateRollbackOnSaveFailure(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	// Place a regular file where the parent directory of cli_hook_profile.json must be
	// so Save fails deterministically without relying on chmod (which root bypasses).
	blocker := filepath.Join(tmp, ".zqk")
	if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}

	p := NewProfile(tmp)
	p.applyDefaultsUnlocked()
	orig := p.Get(HookPostCommitScanTests)
	if orig == nil || !orig.Enabled {
		t.Fatalf("expected default enabled hook, got %+v", orig)
	}

	if err := p.SetEnabled(HookPostCommitScanTests, false); err == nil {
		t.Fatal("expected SetEnabled to fail when parent path is a regular file")
	}
	after := p.Get(HookPostCommitScanTests)
	if after == nil || !after.Enabled {
		t.Fatalf("expected in-memory hook state to roll back to enabled=true, got %+v", after)
	}

	if err := p.SetTrayEntry(HookPostCommitScanTests, "broken-tray"); err == nil {
		t.Fatal("expected SetTrayEntry to fail when parent path is a regular file")
	}
	afterTray := p.Get(HookPostCommitScanTests)
	if afterTray == nil || afterTray.TrayEntry != orig.TrayEntry {
		t.Fatalf("expected tray entry to roll back to %q, got %+v", orig.TrayEntry, afterTray)
	}
}

func TestProfile_SaveDeterministicSortedOutput(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	p := NewProfile(tmp)
	if err := p.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := p.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	data, err := fileutil.ReadFile(p.filePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var doc hookProfileFile
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(doc.Hooks) < 2 {
		t.Fatalf("expected at least 2 hooks, got %d", len(doc.Hooks))
	}
	for i := 1; i < len(doc.Hooks); i++ {
		if doc.Hooks[i-1].ID >= doc.Hooks[i].ID {
			t.Fatalf("expected sorted hooks on disk, got %q before %q", doc.Hooks[i-1].ID, doc.Hooks[i].ID)
		}
	}
}
