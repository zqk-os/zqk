package profile_builders

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateBuilderFromYAMLBlocksTraversalAndBlankOutputDir(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "evil.yaml")
	if err := fileutil.WriteStandardFile(yamlPath, []byte("metadata:\n  name: \"../../escaped\"\n")); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	if err := GenerateBuilderFromYAML(yamlPath, "   "); err == nil {
		t.Fatalf("expected error for blank outputDir")
	}

	outDir := filepath.Join(dir, "profile_builders")
	if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
		t.Fatalf("expected safepath containment error for traversal profile name")
	}
}
