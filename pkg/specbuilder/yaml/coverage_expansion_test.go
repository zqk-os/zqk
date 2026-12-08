package yaml

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubSpec struct {
	Name    string `yaml:"name"`
	Invalid bool   `yaml:"invalid"`
}

func (s stubSpec) Validate() error {
	if s.Invalid || s.Name == "" {
		return errors.New("invalid stub spec")
	}
	return nil
}

func (s stubSpec) GetKind() string    { return "stub" }
func (s stubSpec) GetName() string    { return s.Name }
func (s stubSpec) GetVersion() string { return "1.0.0" }

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("marshal boom")
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write boom")
}

func TestYAMLWriter_ErrorPaths(t *testing.T) {
	w := NewYAMLWriter[failingYAMLMarshaler]()
	w.SetIndent(4)

	if err := w.Write(failingYAMLMarshaler{}, failingWriter{}); err == nil {
		t.Fatalf("expected Write error")
	}
	if _, err := w.WriteToBytes(failingYAMLMarshaler{}); err == nil {
		t.Fatalf("expected WriteToBytes error")
	}
	if _, err := w.WriteToString(failingYAMLMarshaler{}); err == nil {
		t.Fatalf("expected WriteToString error")
	}

	tmpDir := t.TempDir()
	// File blocking parent directory creation triggers MkdirAll error.
	blocker := filepath.Join(tmpDir, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	sw := NewYAMLWriter[map[string]string]()
	if err := sw.WriteToFile(map[string]string{"a": "b"}, filepath.Join(blocker, "nested", "out.yaml")); err == nil {
		t.Fatalf("expected MkdirAll error in WriteToFile")
	}

	// Passing an existing directory as target file triggers Create error.
	if err := sw.WriteToFile(map[string]string{"a": "b"}, tmpDir); err == nil {
		t.Fatalf("expected Create error when target is a directory")
	}
}

func TestSchemaValidator_RelativeRefAndErrorPaths(t *testing.T) {
	tmpDir := t.TempDir()
	schemasDir := filepath.Join(tmpDir, "schemas")
	if err := fileutil.MkdirAll(schemasDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir schemas: %v", err)
	}

	// Sub-schema referenced via relative $ref.
	subSchema := `{"type": "string", "minLength": 2}`
	if err := fileutil.WriteFile(filepath.Join(schemasDir, "name.schema.json"), []byte(subSchema), paths.FilePerm644); err != nil {
		t.Fatalf("write sub schema: %v", err)
	}
	mainSchema := `{
		"type": "object",
		"required": ["name"],
		"properties": {
			"name": {"$ref": "name.schema.json"}
		}
	}`
	mainSchemaPath := filepath.Join(schemasDir, "main.schema.json")
	if err := fileutil.WriteFile(mainSchemaPath, []byte(mainSchema), paths.FilePerm644); err != nil {
		t.Fatalf("write main schema: %v", err)
	}

	// Broken $ref schema triggers LoadURL failure path.
	brokenRefSchema := `{
		"type": "object",
		"properties": {
			"x": {"$ref": "nonexistent_ref.schema.json"}
		}
	}`
	brokenRefPath := filepath.Join(schemasDir, "broken_ref.schema.json")
	if err := fileutil.WriteFile(brokenRefPath, []byte(brokenRefSchema), paths.FilePerm644); err != nil {
		t.Fatalf("write broken ref schema: %v", err)
	}

	// Valid YAML passing relative $ref schema.
	validYAML := filepath.Join(tmpDir, "valid.yaml")
	if err := fileutil.WriteFile(validYAML, []byte("name: ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write valid yaml: %v", err)
	}

	sv := NewSchemaValidator(schemasDir)
	if err := sv.ValidateYAML(validYAML, "main.schema.json"); err != nil {
		t.Fatalf("ValidateYAML with relative $ref failed: %v", err)
	}
	// Second call hits schemaCache.
	if err := sv.ValidateYAML(validYAML, "main.schema.json"); err != nil {
		t.Fatalf("ValidateYAML cached failed: %v", err)
	}

	// Relative loadSchema path (non-abs) + broken $ref error.
	if _, err := sv.loadSchema(brokenRefPath); err == nil {
		t.Fatalf("expected error loading schema with missing $ref")
	}

	// URL schema not found.
	if err := sv.ValidateYAML(validYAML, "https://example.invalid/missing.schema.json"); err == nil {
		t.Fatalf("expected error for missing URL schema")
	}

	// Non-existent YAML file.
	if err := sv.ValidateYAML(filepath.Join(tmpDir, "does-not-exist.yaml"), mainSchemaPath); err == nil {
		t.Fatalf("expected error for missing YAML file")
	}

	// Invalid YAML syntax with explicit schema.
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":\n\t[unclosed"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if err := sv.ValidateYAML(badYAML, mainSchemaPath); err == nil {
		t.Fatalf("expected parse error for invalid YAML")
	}
}

func TestYAMLSpecLoader_SchemaWalkAndListErrors(t *testing.T) {
	root := t.TempDir()
	schemasDir := filepath.Join(root, paths.ProjectDataDir, "cli", "specs", "schemas")
	nestedDir := filepath.Join(root, "a", "b")
	if err := fileutil.MkdirAll(schemasDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir schemas: %v", err)
	}
	if err := fileutil.MkdirAll(nestedDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	// Strict schema that rejects our YAML so schema-warning branches execute in LoadSpec/LoadSpecs/LoadSpecList.
	strictSchema := `{"type": "object", "required": ["must_exist"]}`
	if err := fileutil.WriteFile(filepath.Join(schemasDir, "strict.schema.json"), []byte(strictSchema), paths.FilePerm644); err != nil {
		t.Fatalf("write strict schema: %v", err)
	}

	loader := NewYAMLSpecLoader[stubSpec](nestedDir).WithSchemaValidation(true)
	sv := loader.getSchemaValidator()
	if sv.schemasDir != schemasDir {
		t.Fatalf("expected schemasDir=%q, got %q", schemasDir, sv.schemasDir)
	}

	// LoadSpec with failing schema logs warning and still loads valid spec.
	specFile := filepath.Join(nestedDir, "one.yaml")
	if err := fileutil.WriteFile(specFile, []byte("$schema: strict.schema.json\nname: alpha\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write specFile: %v", err)
	}
	got, err := loader.LoadSpec(specFile)
	if err != nil || got.Name != "alpha" {
		t.Fatalf("LoadSpec got (%+v, %v), want name=alpha", got, err)
	}

	// LoadSpecs with failing schema + validation error.
	listFile := filepath.Join(nestedDir, "list.yaml")
	if err := fileutil.WriteFile(listFile, []byte("- name: alpha\n- name: \"\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write listFile: %v", err)
	}
	if _, err := loader.LoadSpecs(listFile); err == nil {
		t.Fatalf("expected validation error in LoadSpecs")
	}

	// LoadSpecList with schema warning, missing key, and bad element type.
	wrappedFile := filepath.Join(nestedDir, "wrapped.yaml")
	if err := fileutil.WriteFile(wrappedFile, []byte("$schema: strict.schema.json\nitems:\n  - name: ok\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write wrappedFile: %v", err)
	}
	items, err := loader.LoadSpecList(wrappedFile, "items")
	if err != nil || len(items) != 1 || items[0].Name != "ok" {
		t.Fatalf("LoadSpecList got (%+v, %v)", items, err)
	}
	if _, err := loader.LoadSpecList(wrappedFile, "missing_key"); err == nil {
		t.Fatalf("expected missing key error in LoadSpecList")
	}
	badWrapped := filepath.Join(nestedDir, "bad_wrapped.yaml")
	if err := fileutil.WriteFile(badWrapped, []byte("items: not-a-list\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write badWrapped: %v", err)
	}
	if _, err := loader.LoadSpecList(badWrapped, "items"); err == nil {
		t.Fatalf("expected unmarshal error when list key is not a list")
	}
}
