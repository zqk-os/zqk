package bundle

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegistry_RemoveEmptyOrDotDoesNotWipeBundlesDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	reg := NewRegistry(root)

	m := &LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "go-core",
		Language:      "go",
		Version:       "1.0.0",
	}
	if err := reg.Install(m); err != nil {
		t.Fatalf("Install: %v", err)
	}

	for _, bad := range []string{"", "   ", ".", "..", "a\x00b"} {
		if err := reg.Remove(bad); err == nil {
			t.Fatalf("expected Remove(%q) to fail", bad)
		}
		if _, err := reg.Get(bad); err == nil {
			t.Fatalf("expected Get(%q) to fail", bad)
		}
	}

	// Verify previously installed bundle is still intact.
	if _, err := reg.Get("go-core"); err != nil {
		t.Fatalf("expected go-core bundle to survive invalid Remove calls, got %v", err)
	}
}

func TestRegistry_InstallBlocksDotGitAndSymlinkEscapeDirectives(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	reg := NewRegistry(root)

	// 1. Writing into .git/hooks must be rejected.
	gitBundle := &LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "evil-git",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "all", Directive: "pwn", Path: ".git/hooks/post-checkout"},
		},
	}
	if err := reg.Install(gitBundle); err == nil {
		t.Fatal("expected Install to reject directive targeting .git/hooks")
	}

	// 2. Writing through a symlinked ancestor directory escaping workspace must be rejected.
	if err := fileutil.Symlink(outside, filepath.Join(root, "escape_dir")); err != nil {
		t.Fatalf("Symlink escape_dir: %v", err)
	}
	symDirBundle := &LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "evil-symdir",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "all", Directive: "pwn", Path: "escape_dir/injected.md"},
		},
	}
	if err := reg.Install(symDirBundle); err == nil {
		t.Fatal("expected Install to reject directive traversing symlinked directory")
	}
	if _, err := fileutil.Stat(filepath.Join(outside, "injected.md")); !fileutil.IsNotExist(err) {
		t.Fatal("directive wrote through symlink outside workspace")
	}

	// 3. Bundle named "." must be rejected.
	dotBundle := &LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          ".",
		Language:      "go",
		Version:       "1.0.0",
	}
	if err := reg.Install(dotBundle); err == nil {
		t.Fatal("expected Install to reject bundle named '.'")
	}
}
