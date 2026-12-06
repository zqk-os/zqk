package yaml

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSchemaValidatorConcurrentCacheAndNilGuards(t *testing.T) {
	t.Parallel()

	var nilSV *SchemaValidator
	if err := nilSV.ValidateYAML("any.yaml", "any.json"); err == nil {
		t.Fatal("expected error for nil SchemaValidator")
	}

	dir := t.TempDir()
	schemaPath := filepath.Join(dir, "simple.schema.json")
	if err := fileutil.WriteFile(schemaPath, []byte(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile schema failed: %v", err)
	}
	yamlPath := filepath.Join(dir, "doc.yaml")
	if err := fileutil.WriteFile(yamlPath, []byte("name: test\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile yaml failed: %v", err)
	}

	sv := NewSchemaValidator(dir)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		goroutinelabels.NewGoroutine("pkg/specbuilder/yaml", "test-schema-validate").Start(func() error {
			defer wg.Done()
			if err := sv.ValidateYAML(yamlPath, "simple.schema.json"); err != nil {
				t.Errorf("ValidateYAML failed: %v", err)
			}
			return nil
		})
	}
	wg.Wait()

	// Traversal outside schemasDir must not resolve via schemasDir.
	if _, err := sv.resolveSchemaPath("https://zqk.dev/schemas/.."); err == nil {
		t.Fatal("expected error for URL ending in '..'")
	}
}
