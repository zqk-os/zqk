package instance_builders

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateInstanceBuilderFromSpecBlocksTraversalAndBlankOutputDir(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "evil.yaml")
	if err := fileutil.WriteStandardFile(specPath, []byte("ontology: \"../../escaped\"\nschema_version: \"1.0.0\"\n")); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	if err := GenerateInstanceBuilderFromSpec(specPath, "   ", "1.0.0"); err == nil {
		t.Fatalf("expected error for blank outputDir")
	}

	outDir := filepath.Join(dir, "instance_builders")
	if err := GenerateInstanceBuilderFromSpec(specPath, outDir, "1.0.0"); err == nil {
		t.Fatalf("expected safepath containment error for traversal ontology")
	}
}
