package cli

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfileLoaderTraversalAndNilGuards(t *testing.T) {
	var nilLoader *ProfileLoader
	nilLoader.ClearCache()
	if _, err := nilLoader.LoadProfile("human"); err == nil {
		t.Fatalf("nilLoader.LoadProfile should fail")
	}

	root := t.TempDir()
	profilesDir := filepath.Join(root, "profiles")
	if err := fileutil.MkdirAll(profilesDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir profiles: %v", err)
	}
	// Place a secret YAML outside profilesDir and ensure traversal via name or extends is blocked.
	if err := fileutil.WriteFileAtomic(filepath.Join(root, "escape.yaml"), []byte("name: escape\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write escape.yaml: %v", err)
	}
	if err := fileutil.WriteFileAtomic(filepath.Join(profilesDir, "evil.yaml"), []byte("name: evil\nextends: ../escape\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write evil.yaml: %v", err)
	}

	loader := NewProfileLoader(profilesDir)
	for _, bad := range []string{"", "   ", "../escape", "sub/profile", `sub\profile`, "a\x00b"} {
		if _, err := loader.LoadProfile(bad); err == nil {
			t.Fatalf("LoadProfile(%q) = nil error, want traversal/blank error", bad)
		}
	}
	if _, err := loader.LoadProfile("evil"); err == nil {
		t.Fatalf("LoadProfile(evil with extends: ../escape) = nil error, want traversal error")
	}
}
