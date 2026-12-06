package yaml

import (
	"bytes"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSchemaValidator_ConcurrentCacheAndTraversalGuard(t *testing.T) {
	t.Parallel()

	var nilSV *SchemaValidator
	if err := nilSV.ValidateYAML("a.yaml", "s.json"); err == nil {
		t.Fatal("expected error on nil SchemaValidator")
	}

	root := t.TempDir()
	schemasDir := filepath.Join(root, "schemas")
	if err := fileutil.MkdirAll(schemasDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	schemaContent := `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","required":["name"],"properties":{"name":{"type":"string"}}}`
	if err := fileutil.WriteFile(filepath.Join(schemasDir, "ok.json"), []byte(schemaContent), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile schema: %v", err)
	}
	outsideSchema := filepath.Join(root, "outside.json")
	if err := fileutil.WriteFile(outsideSchema, []byte(schemaContent), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile outside schema: %v", err)
	}
	yamlPath := filepath.Join(root, "item.yaml")
	if err := fileutil.WriteFile(yamlPath, []byte("name: ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile yaml: %v", err)
	}

	sv := NewSchemaValidator(schemasDir)
	// Relative traversal out of schemasDir must fail closed.
	if err := sv.ValidateYAML(yamlPath, "../outside.json"); err == nil {
		t.Fatal("expected path traversal error for ../outside.json")
	}

	// Concurrent validations must not race on schemaCache.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", "concurrent schema validator").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if err := sv.ValidateYAML(yamlPath, "ok.json"); err != nil {
					t.Errorf("ValidateYAML failed: %v", err)
				}
			}
		})
	}
	wg.Wait()
}

func TestYAMLWriter_SafetyGuards(t *testing.T) {
	t.Parallel()

	var nilWriter *YAMLWriter[extraSpec]
	nilWriter.SetIndent(2)
	if err := nilWriter.Write(extraSpec{Name: "a"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected error on nil YAMLWriter.Write")
	}
	if err := nilWriter.WriteToFile(extraSpec{Name: "a"}, "a.yaml"); err == nil {
		t.Fatal("expected error on nil YAMLWriter.WriteToFile")
	}

	w := NewYAMLWriter[extraSpec]()
	w.SetIndent(0) // must not panic yaml.v3 encoder
	w.SetIndent(-3)
	if err := w.Write(extraSpec{Name: "a"}, nil); err == nil {
		t.Fatal("expected error on nil io.Writer")
	}
	if err := w.WriteToFile(extraSpec{Name: "a"}, "   "); err == nil {
		t.Fatal("expected error on blank filePath")
	}
	out := filepath.Join(t.TempDir(), "atomic.yaml")
	if err := w.WriteToFile(extraSpec{Name: "atomic"}, out); err != nil {
		t.Fatalf("WriteToFile failed: %v", err)
	}
}
