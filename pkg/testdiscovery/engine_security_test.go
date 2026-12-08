package testdiscovery

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEngine_Discover_BlocksSiblingPrefixSymlinkEscape(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	projRoot := filepath.Join(parent, "proj")
	evilSibling := filepath.Join(parent, "proj-evil")

	if err := fileutil.MkdirAll(projRoot, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir projRoot: %v", err)
	}
	if err := fileutil.MkdirAll(evilSibling, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir evilSibling: %v", err)
	}

	// Legitimate test inside projRoot
	legitFile := filepath.Join(projRoot, "legit_test.go")
	if err := fileutil.WriteFile(legitFile, []byte("package p\nimport \"testing\"\nfunc TestLegit(t *testing.T) {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write legit_test.go: %v", err)
	}

	// Sibling-prefix file outside projRoot whose path starts with projRoot string (".../proj-evil/...")
	evilFile := filepath.Join(evilSibling, "secret_test.go")
	if err := fileutil.WriteFile(evilFile, []byte("package p\nimport \"testing\"\nfunc TestSecretEscape(t *testing.T) {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write secret_test.go: %v", err)
	}

	// Symlink inside projRoot pointing to evilSibling/secret_test.go
	escapeLink := filepath.Join(projRoot, "escape_test.go")
	if err := fileutil.Symlink(evilFile, escapeLink); err != nil {
		t.Fatalf("symlink escape_test.go: %v", err)
	}

	eng := NewEngine()
	targets, err := eng.Discover(context.Background(), DiscoveryOptions{
		ProjectRoot: projRoot,
		Languages:   []string{"go"},
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	var foundLegit, foundEscape bool
	for _, tgt := range targets {
		if tgt.Function == "TestLegit" {
			foundLegit = true
		}
		if tgt.Function == "TestSecretEscape" {
			foundEscape = true
		}
	}
	if !foundLegit {
		t.Fatalf("expected TestLegit to be discovered, got %+v", targets)
	}
	if foundEscape {
		t.Fatalf("sibling-prefix symlink escape was NOT blocked: discovered %+v", targets)
	}
}

func TestDiscoveryCache_SaveClearsDirtyFlag(t *testing.T) {
	t.Parallel()

	cachePath := filepath.Join(t.TempDir(), "cache.json")
	c := LoadCache(cachePath)
	c.Set("a_test.go", time.Now(), []byte("data"), []DiscoveredTarget{{Function: "TestA"}})
	if !c.dirty {
		t.Fatal("expected dirty=true after Set")
	}
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if c.dirty {
		t.Fatal("expected dirty=false after successful Save")
	}
}
