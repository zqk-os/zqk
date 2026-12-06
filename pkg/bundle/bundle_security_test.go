package bundle

import (
	"testing"
)

func TestRegistry_RemoveRejectsEmptyAndDotWithoutWipingBundlesDir(t *testing.T) {
	var nilReg *Registry
	if _, err := nilReg.ListInstalled(); err == nil {
		t.Fatal("expected error from nil Registry.ListInstalled")
	}
	if _, err := nilReg.Get("go"); err == nil {
		t.Fatal("expected error from nil Registry.Get")
	}
	if err := nilReg.Install(nil); err == nil {
		t.Fatal("expected error from nil Registry.Install")
	}
	if err := nilReg.Remove("go"); err == nil {
		t.Fatal("expected error from nil Registry.Remove")
	}

	var nilManifest *LanguageBundleManifest
	if err := nilManifest.Validate(); err == nil {
		t.Fatal("expected error from nil LanguageBundleManifest.Validate")
	}

	dotManifest := &LanguageBundleManifest{
		SchemaVersion: "1.0.0",
		Name:          ".",
		Language:      "go",
		Version:       "1.0.0",
	}
	if err := dotManifest.Validate(); err == nil {
		t.Fatal("expected error for bundle name '.'")
	}

	root := t.TempDir()
	reg := NewRegistry(root)
	valid := &LanguageBundleManifest{
		SchemaVersion: "1.0.0",
		Name:          "go-pack",
		Language:      "go",
		Version:       "1.0.0",
	}
	if err := reg.Install(valid); err != nil {
		t.Fatalf("Install failed: %v", err)
	}

	for _, bad := range []string{"", "   ", ".", "..", "../escape"} {
		if err := reg.Remove(bad); err == nil {
			t.Fatalf("expected Remove(%q) to fail", bad)
		}
		if _, err := reg.Get(bad); err == nil {
			t.Fatalf("expected Get(%q) to fail", bad)
		}
	}

	// Installed bundle must still exist intact (not wiped by Remove("") or Remove(".")).
	installed, err := reg.ListInstalled()
	if err != nil {
		t.Fatalf("ListInstalled failed: %v", err)
	}
	if len(installed) != 1 || installed[0].Name != "go-pack" {
		t.Fatalf("expected go-pack to survive invalid Remove calls, got %+v", installed)
	}
}
