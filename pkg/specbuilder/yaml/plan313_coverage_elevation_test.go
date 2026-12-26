package yaml

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failAfterNWriter struct {
	limit int
	calls int
}

func (w *failAfterNWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls > w.limit {
		return 0, errors.New("write limit exceeded")
	}
	return len(p), nil
}

func TestYAMLWriter_ZeroValueIndentAndWriteToFileMarshalFailure(t *testing.T) {
	t.Parallel()

	var zeroWriter YAMLWriter[map[string]string]
	var buf bytes.Buffer
	if err := zeroWriter.Write(map[string]string{"k": "v"}, &buf); err != nil {
		t.Fatalf("zero-value YAMLWriter.Write failed: %v", err)
	}
	if buf.Len() == 0 {
		t.Fatal("expected non-empty output from zero-value YAMLWriter")
	}

	failWriter := NewYAMLWriter[failingYAMLMarshaler]()
	outPath := filepath.Join(t.TempDir(), "should_not_exist.yaml")
	if err := failWriter.WriteToFile(failingYAMLMarshaler{}, outPath); err == nil {
		t.Fatal("expected WriteToFile to fail when WriteToBytes fails")
	}

	w := NewYAMLWriter[map[string]string]()
	if err := w.Write(map[string]string{"a": "b"}, &failAfterNWriter{limit: 0}); err == nil {
		t.Fatal("expected Write failure on immediate write error")
	}
}

func TestYAMLSpecLoader_ParseValidationAndGlobBoundaryErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	loader := NewYAMLSpecLoader[stubSpec](dir).WithSchemaValidation(false)

	badList := filepath.Join(dir, "bad_list.yaml")
	if err := fileutil.WriteFile(badList, []byte("not_a_list: true\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad_list: %v", err)
	}
	if _, err := loader.LoadSpecs(badList); err == nil {
		t.Fatal("expected LoadSpecs YAML parse error for non-sequence input")
	}

	invalidWrapped := filepath.Join(dir, "invalid_wrapped.yaml")
	if err := fileutil.WriteFile(invalidWrapped, []byte("specs:\n  - name: ok\n  - name: bad\n    invalid: true\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write invalid_wrapped: %v", err)
	}
	if _, err := loader.LoadSpecList(invalidWrapped, "specs"); err == nil {
		t.Fatal("expected LoadSpecList validation error for invalid spec item")
	}

	if err := fileutil.WriteFile(filepath.Join(dir, "sample.yaml"), []byte("name: ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	if _, err := FindSpecFiles(dir, "["); err == nil {
		t.Fatal("expected FindSpecFiles error on malformed glob pattern")
	}
}

func TestSchemaValidator_ZeroCacheMarshalAndCompileErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	schemaPath := filepath.Join(dir, "valid.schema.json")
	if err := fileutil.WriteFile(schemaPath, []byte(`{"type":"object","properties":{"name":{"type":"string"}}}`), paths.FilePerm644); err != nil {
		t.Fatalf("write schema: %v", err)
	}
	badSchemaPath := filepath.Join(dir, "broken.schema.json")
	if err := fileutil.WriteFile(badSchemaPath, []byte(`{"type":`), paths.FilePerm644); err != nil {
		t.Fatalf("write broken schema: %v", err)
	}
	validYAML := filepath.Join(dir, "valid.yaml")
	if err := fileutil.WriteFile(validYAML, []byte("name: ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write valid yaml: %v", err)
	}
	nanYAML := filepath.Join(dir, "nan.yaml")
	if err := fileutil.WriteFile(nanYAML, []byte("val: .nan\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write nan yaml: %v", err)
	}

	// Zero-value SchemaValidator exercises lazy schemaCache initialization.
	zeroSV := &SchemaValidator{schemasDir: dir}
	if err := zeroSV.ValidateYAML(validYAML, "valid.schema.json"); err != nil {
		t.Fatalf("zero-value SchemaValidator.ValidateYAML failed: %v", err)
	}

	// Broken schema fails in ValidateYAML -> loadSchema error branch.
	if err := zeroSV.ValidateYAML(validYAML, "broken.schema.json"); err == nil {
		t.Fatal("expected ValidateYAML error for broken JSON schema")
	}

	// YAML NaN cannot be marshaled to JSON -> triggers json.Marshal error branch.
	if err := zeroSV.ValidateYAML(nanYAML, "valid.schema.json"); err == nil {
		t.Fatal("expected ValidateYAML error when YAML contains non-JSON NaN value")
	}
}

func TestSchemaValidator_RelativeResolutionAndCustomSchemeRefs(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	relDir := filepath.Join(workDir, "relschemas")
	schemasDir := filepath.Join(workDir, "schemas")
	if err := fileutil.MkdirAll(relDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir relschemas: %v", err)
	}
	if err := fileutil.MkdirAll(schemasDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir schemas: %v", err)
	}

	subSchema := []byte(`{"type":"string","minLength":1}`)
	for _, p := range []string{
		filepath.Join(relDir, "local:same.json"),
		filepath.Join(schemasDir, "local:from_dir.json"),
		filepath.Join(workDir, "local:from_cwd.json"),
	} {
		if err := fileutil.WriteFile(p, subSchema, paths.FilePerm644); err != nil {
			t.Fatalf("write subschema %s: %v", p, err)
		}
	}

	relSchemaPath := filepath.Join(relDir, "main.schema.json")
	mainContent := `{
		"type": "object",
		"required": ["a", "b", "c"],
		"properties": {
			"a": {"$ref": "local:same.json"},
			"b": {"$ref": "local:from_dir.json"},
			"c": {"$ref": "local:from_cwd.json"}
		}
	}`
	if err := fileutil.WriteFile(relSchemaPath, []byte(mainContent), paths.FilePerm644); err != nil {
		t.Fatalf("write main schema: %v", err)
	}

	// Empty schemasDir forces resolveSchemaPath's relative-to-CWD branch.
	svNoDir := NewSchemaValidator("")
	resolved, err := svNoDir.resolveSchemaPath(filepath.Join("relschemas", "main.schema.json"))
	if err != nil {
		t.Fatalf("resolveSchemaPath relative fallback failed: %v", err)
	}
	if !filepath.IsAbs(resolved) {
		t.Fatalf("expected absolute resolved path, got %q", resolved)
	}

	// Non-absolute loadSchema exercises filepath.Abs branch and all 3 custom-scheme LoadURL fallbacks.
	svWithDir := NewSchemaValidator(schemasDir)
	schema, err := svWithDir.loadSchema(filepath.Join("relschemas", "main.schema.json"))
	if err != nil || schema == nil {
		t.Fatalf("loadSchema relative with custom-scheme refs failed: %v", err)
	}
	if err := schema.Validate(map[string]any{"a": "x", "b": "y", "c": "z"}); err != nil {
		t.Fatalf("compiled schema validation failed: %v", err)
	}
}
