package bundle

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseAndLoadManifest_ErrorBranches(t *testing.T) {
	if _, err := ParseManifestBytes(nil); err == nil {
		t.Fatal("expected error for empty manifest bytes")
	}
	if _, err := ParseManifestBytes([]byte("{{{not-valid-yaml-or-json")); err == nil {
		t.Fatal("expected parse error for malformed manifest")
	}
	// Valid JSON syntax but fails Validate (missing required version/language)
	if _, err := ParseManifestBytes([]byte(`{"name":"incomplete-pack"}`)); err == nil {
		t.Fatal("expected validation error for incomplete JSON manifest")
	}
	// Missing file
	if _, err := LoadManifestFile(filepath.Join(t.TempDir(), "does-not-exist.yaml")); err == nil {
		t.Fatal("expected error when loading nonexistent manifest file")
	}
}

func TestRegistry_EdgeCasesAndSecurityGuards(t *testing.T) {
	// Empty root defaults to "."
	defaultReg := NewRegistry("")
	if defaultReg.workspaceRoot != "." {
		t.Fatalf("expected default workspaceRoot '.', got %q", defaultReg.workspaceRoot)
	}

	root := t.TempDir()
	reg := NewRegistry(root)

	// Path traversal rejection on Get and Remove
	for _, bad := range []string{"../escape", "a/b", `a\b`} {
		if _, err := reg.Get(bad); err == nil {
			t.Fatalf("Get(%q): expected traversal error", bad)
		}
		if err := reg.Remove(bad); err == nil {
			t.Fatalf("Remove(%q): expected traversal error", bad)
		}
	}

	// Not found / not installed errors
	if _, err := reg.Get("missing-pack"); err == nil {
		t.Fatal("expected not-found error for missing-pack")
	}
	if err := reg.Remove("missing-pack"); err == nil {
		t.Fatal("expected not-installed error for missing-pack")
	}

	// Install invalid manifest fails closed
	if err := reg.Install(&LanguageBundleManifest{}); err == nil {
		t.Fatal("expected error installing empty manifest")
	}

	// Install two valid manifests (including agent directive) and test sorted ListInstalled + skips
	seedBundleDirNoise(t, root)

	packB := &LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "zeta-lang",
		Version:       "1.0.0",
		Language:      "zeta",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "craftsman", Path: ".zqk/directives/zeta.md", Directive: "Prefer idiomatic Zeta."},
		},
	}
	packA := &LanguageBundleManifest{
		SchemaVersion: "1.0",
		Name:          "alpha-lang",
		Version:       "1.0.0",
		Language:      "alpha",
	}
	if err := reg.Install(packB); err != nil {
		t.Fatalf("Install packB: %v", err)
	}
	if err := reg.Install(packA); err != nil {
		t.Fatalf("Install packA: %v", err)
	}

	// Directive file seeded cleanly
	dirContent, err := fileutil.ReadFile(filepath.Join(root, ".zqk", "directives", "zeta.md"))
	if err != nil || !strings.Contains(string(dirContent), "Prefer idiomatic Zeta.") {
		t.Fatalf("expected seeded directive file, got %q (err=%v)", string(dirContent), err)
	}

	// ListInstalled returns sorted valid bundles and skips noise
	list, err := reg.ListInstalled()
	if err != nil {
		t.Fatalf("ListInstalled: %v", err)
	}
	if len(list) != 2 || list[0].Name != "alpha-lang" || list[1].Name != "zeta-lang" {
		t.Fatalf("expected sorted [alpha-lang, zeta-lang], got %+v", list)
	}

	// Case-insensitive Get
	got, err := reg.Get("ALPHA-LANG")
	if err != nil || got.Name != "alpha-lang" {
		t.Fatalf("Get(ALPHA-LANG): got %+v, err=%v", got, err)
	}

	// Remove succeeds
	if err := reg.Remove("alpha-lang"); err != nil {
		t.Fatalf("Remove(alpha-lang): %v", err)
	}
	if _, err := reg.Get("alpha-lang"); err == nil {
		t.Fatal("expected alpha-lang to be removed")
	}
}

func seedBundleDirNoise(t *testing.T, root string) {
	t.Helper()
	bundlesDir := filepath.Join(root, paths.ProjectDataDir, "bundles")
	if err := fileutil.MkdirAll(bundlesDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// Non-directory file inside .zqk/bundles should be skipped
	if err := fileutil.WriteFile(filepath.Join(bundlesDir, "README.txt"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile README.txt: %v", err)
	}
	// Directory without bundle.yaml or bundle.json should be skipped
	if err := fileutil.MkdirAll(filepath.Join(bundlesDir, "empty-dir"), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll empty-dir: %v", err)
	}
	// Corrupted bundle.yaml should be skipped
	if err := fileutil.MkdirAll(filepath.Join(bundlesDir, "corrupt-dir"), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll corrupt-dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(bundlesDir, "corrupt-dir", "bundle.yaml"), []byte("{{{corrupt"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile corrupt bundle.yaml: %v", err)
	}
}
