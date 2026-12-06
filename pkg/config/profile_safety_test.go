package config

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProfileLoader_NilReceiverSafe(t *testing.T) {
	var pl *ProfileLoader
	pl.ClearCache()
	if got := pl.resolveProfilePath("default"); got != "" {
		t.Fatalf("nil resolveProfilePath = %q, want empty", got)
	}
	if _, err := pl.LoadProfileWithInheritance("default"); err == nil {
		t.Fatal("nil LoadProfileWithInheritance expected error")
	}
}

func TestProfileLoader_BlocksPathTraversal(t *testing.T) {
	parentDir := t.TempDir()
	profilesDir := filepath.Join(parentDir, "profiles")
	if err := fileutil.MkdirAll(profilesDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	// Secret profile outside profilesDir
	secretYAML := "schema_version: \"1.0\"\nkind: profile\ntype: cli_context\nmetadata:\n  name: secret\nspec:\n  leaked: true\n"
	if err := fileutil.WriteFile(filepath.Join(parentDir, "secret.yaml"), []byte(secretYAML), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile secret: %v", err)
	}

	// Child profile attempting traversal via extends
	childYAML := "schema_version: \"1.0\"\nkind: profile\ntype: cli_context\nmetadata:\n  name: child\n  extends: \"../secret\"\nspec:\n  local: true\n"
	if err := fileutil.WriteFile(filepath.Join(profilesDir, "child.yaml"), []byte(childYAML), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile child: %v", err)
	}

	pl := NewProfileLoader(profilesDir)

	badNames := []string{"", "   ", "../secret", "sub/name", `sub\name`, "bad\x00name", " leading"}
	for _, name := range badNames {
		if _, err := pl.LoadProfileWithInheritance(name); err == nil {
			t.Errorf("LoadProfileWithInheritance(%q) expected error, got nil", name)
		}
	}

	// Traversal via extends must also fail
	if _, err := pl.LoadProfileWithInheritance("child"); err == nil {
		t.Fatal("LoadProfileWithInheritance(child with ../secret extends) expected error, got nil")
	}
}

func TestProfileLoader_RecursiveNestedMapMerge(t *testing.T) {
	profilesDir := t.TempDir()

	baseYAML := `schema_version: "1.0"
kind: profile
type: cli_context
metadata:
  name: base
spec:
  nested:
    deep:
      keep: from_parent
      override: parent_val
`
	childYAML := `schema_version: "1.0"
kind: profile
type: cli_context
metadata:
  name: child
  extends: base
spec:
  nested:
    deep:
      override: child_val
      added: new_val
`
	if err := fileutil.WriteFile(filepath.Join(profilesDir, "base.yaml"), []byte(baseYAML), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile base: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(profilesDir, "child.yaml"), []byte(childYAML), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile child: %v", err)
	}

	pl := NewProfileLoader(profilesDir)
	prof, err := pl.LoadProfileWithInheritance("child")
	if err != nil {
		t.Fatalf("LoadProfileWithInheritance(child): %v", err)
	}

	nested, ok := prof.ResolvedSpec["nested"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested map, got %T", prof.ResolvedSpec["nested"])
	}
	deep, ok := nested["deep"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested.deep map, got %T", nested["deep"])
	}
	if deep["keep"] != "from_parent" {
		t.Errorf("deep[keep] = %v, want from_parent", deep["keep"])
	}
	if deep["override"] != "child_val" {
		t.Errorf("deep[override] = %v, want child_val", deep["override"])
	}
	if deep["added"] != "new_val" {
		t.Errorf("deep[added] = %v, want new_val", deep["added"])
	}
}
