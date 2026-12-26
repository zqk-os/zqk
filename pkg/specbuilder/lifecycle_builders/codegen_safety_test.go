package lifecycle_builders

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateBuilderFromYAMLBlocksTraversalAndBlankOutputDir(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "evil.yaml")
	if err := fileutil.WriteStandardFile(yamlPath, []byte("object_type: \"../../escaped\"\n")); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	if err := GenerateBuilderFromYAML(yamlPath, "   "); err == nil {
		t.Fatalf("expected error for blank outputDir")
	}

	outDir := filepath.Join(dir, "lifecycle_builders")
	if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
		t.Fatalf("expected safepath containment error for traversal object_type")
	}
}

func TestGenerateBuilderCode_ChunksOversizedLifecycleData(t *testing.T) {
	lc := &objects.Lifecycle{ObjectType: "large_item"}
	for i := 0; i < 20; i++ {
		lc.Statuses = append(lc.Statuses, objects.Status{
			Value:       fmt.Sprintf("state_%02d", i),
			Display:     fmt.Sprintf("State %02d", i),
			Description: "synthetic status for chunking verification",
		})
	}
	code, err := generateBuilderCode(lc, "large_item", defaultVersion, defaultVersionPackage, map[string]string{}, "github.com/zqk-os/zqk", "lifecycle_builders")
	if err != nil {
		t.Fatalf("generateBuilderCode failed: %v", err)
	}
	if !strings.Contains(code, "b.addLargeItemLifecycleDataPart1()") || !strings.Contains(code, "b.addLargeItemLifecycleDataPart2()") {
		t.Fatalf("expected chunked lifecycle data helpers in generated code")
	}
}
