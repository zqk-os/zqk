package trait_builders

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateBuilderFromYAML_BlocksTraversalAndBlankOutputDir(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "evil.yaml")
	if err := fileutil.WriteFile(yamlPath, []byte("name: ../../escaped_trait\nstatus: active\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write evil.yaml: %v", err)
	}

	if err := GenerateBuilderFromYAML(yamlPath, "   "); err == nil {
		t.Fatal("expected error for blank outputDir")
	}

	outDir := filepath.Join(dir, "trait_builders")
	if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
		t.Fatal("expected error for YAML name path traversal")
	}
}
