package registry

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSaveAndLoadRegistry_NilAndBlankGuards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.json")

	if err := SaveRegistry("", &FieldRegistry{}); err == nil {
		t.Fatalf("expected error for blank path in SaveRegistry")
	}
	if err := SaveRegistry("   ", &FieldRegistry{}); err == nil {
		t.Fatalf("expected error for whitespace path in SaveRegistry")
	}
	if err := SaveRegistry(path, nil); err == nil {
		t.Fatalf("expected error for nil registry in SaveRegistry")
	}
	if _, err := LoadRegistry(""); err == nil {
		t.Fatalf("expected error for blank path in LoadRegistry")
	}

	// Loading an empty JSON object must initialize a non-nil Fields map.
	if err := fileutil.WriteFile(path, []byte(`{}`), paths.FilePerm600); err != nil {
		t.Fatalf("write empty json: %v", err)
	}
	loaded, err := LoadRegistry(path)
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	if loaded.Fields == nil {
		t.Fatalf("expected non-nil Fields map on empty registry load")
	}
}
