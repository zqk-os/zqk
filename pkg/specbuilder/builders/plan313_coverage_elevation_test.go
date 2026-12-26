package builders

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	sbyaml "github.com/zqk-os/zqk/pkg/specbuilder/yaml"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingBuilderYAMLMarshaler struct{}

func (failingBuilderYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("builder yaml marshal failure")
}

type customMapBuilder struct {
	data map[string]any
}

func (c customMapBuilder) Build() map[string]any {
	return c.data
}

func TestFieldBuilder_TypedAndInterfaceSubBuilders(t *testing.T) {
	t.Parallel()

	fb := NewFieldBuilder("code", "string").
		WithChecklist(NewChecklistBuilder().Authority("system")).
		WithAccess(NewAccessBuilder().Requires("role:admin")).
		WithValidation(NewValidationBuilder().Required(true))
	built := fb.Build()
	if built[fbSpecKeyChecklist] == nil || built[fbSpecKeyAccess] == nil || built[fbSpecKeyValidation] == nil {
		t.Fatalf("expected typed sub-builders to populate field def: %#v", built)
	}

	fbCustom := NewFieldBuilder("alt", "string").
		WithChecklist(customMapBuilder{data: map[string]any{"authority": "custom"}}).
		WithAccess(customMapBuilder{data: map[string]any{"requires": []any{"custom"}}}).
		WithValidation(customMapBuilder{data: map[string]any{"required": false}})
	builtCustom := fbCustom.Build()
	if builtCustom[fbSpecKeyChecklist] == nil || builtCustom[fbSpecKeyAccess] == nil || builtCustom[fbSpecKeyValidation] == nil {
		t.Fatalf("expected custom interface sub-builders to populate field def: %#v", builtCustom)
	}
}

func TestRegistry_RawVersionFallbackAndMiss(t *testing.T) {
	t.Parallel()

	reg := NewVersionedBuilderRegistry()
	reg.Register(extraSpecBuilder{ont: "raw_kind", ver: "beta-1"})

	got, err := reg.GetBuilder("raw_kind", "beta-1")
	if err != nil || got.GetVersion() != "beta-1" {
		t.Fatalf("raw fallback GetBuilder = (%v, %v)", got, err)
	}
	if _, err := reg.GetBuilder("raw_kind", "missing-ver"); err == nil {
		t.Fatal("expected error for missing version on registered ontology")
	}
}

func TestSpecGenerator_ErrorPaths(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	reg := NewVersionedBuilderRegistry()
	reg.Register(extraSpecBuilder{ont: "ok_kind", ver: "v1_0_0"})
	reg.Register(extraSpecBuilder{
		ont: "unmarshalable_kind",
		ver: "v1_0_0",
		spec: &objects.Spec{
			Ontology: "unmarshalable_kind",
			Fields:   map[string]any{"bad": failingBuilderYAMLMarshaler{}},
		},
	})

	blockedGen := &SpecGenerator{
		registry:  reg,
		outputDir: filepath.Join(blocker, "nested"),
		writer:    sbyaml.NewYAMLWriter[*objects.Spec](),
	}
	if err := blockedGen.GenerateAllSpecs(); err == nil {
		t.Fatal("expected EnsureOutputDir error in GenerateAllSpecs")
	}

	outDir := filepath.Join(tmp, "out")
	if err := fileutil.MkdirAll(filepath.Join(outDir, "ok_kind.yaml"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir ok_kind.yaml dir: %v", err)
	}
	sg := &SpecGenerator{
		registry:  reg,
		outputDir: outDir,
		writer:    sbyaml.NewYAMLWriter[*objects.Spec](),
	}
	if err := sg.GenerateAllSpecs(); err == nil {
		t.Fatal("expected GenerateAllSpecs error when target yaml path is a directory")
	}
	if err := sg.GenerateSpecAtVersion("missing_kind", "v1_0_0", filepath.Join(outDir, "m.yaml")); err == nil {
		t.Fatal("expected GetBuilder error in GenerateSpecAtVersion")
	}
	if err := sg.GenerateSpecAtVersion("ok_kind", "v1_0_0", outDir); err == nil {
		t.Fatal("expected WriteToFile error in GenerateSpecAtVersion")
	}
	if _, err := sg.GenerateSpecsToYAML("unmarshalable_kind", "v1_0_0"); err == nil {
		t.Fatal("expected yaml.Marshal error in GenerateSpecsToYAML")
	}
}

func TestSpecChangeDetector_ErrorsFallbackAndBasicComparison(t *testing.T) {
	t.Parallel()

	specsDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(specsDir, "dir_kind.yaml"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dir_kind.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "bad_yaml.yaml"), []byte("ontology: [broken\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad_yaml.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "empty_ver.yaml"), []byte("ontology: empty_ver\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write empty_ver.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "bad_gen.yaml"), []byte("ontology: bad_gen\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad_gen.yaml: %v", err)
	}

	reg := NewVersionedBuilderRegistry()
	reg.Register(extraSpecBuilder{ont: "dir_kind", ver: "v1_0_0"})
	reg.Register(extraSpecBuilder{ont: "bad_yaml", ver: "v1_0_0"})
	reg.Register(extraSpecBuilder{
		ont: "bad_gen",
		ver: "v1_0_0",
		spec: &objects.Spec{
			Ontology: "bad_gen",
			Fields:   map[string]any{"bad": failingBuilderYAMLMarshaler{}},
		},
	})
	reg.builders["empty_ver"] = map[string]SpecBuilder{}

	d := &SpecChangeDetector{
		registry:  reg,
		specsDir:  specsDir,
		generator: &SpecGenerator{registry: reg, outputDir: "", writer: sbyaml.NewYAMLWriter[*objects.Spec]()},
	}
	changes, err := d.DetectChanges()
	if err != nil || len(changes) != 0 {
		t.Fatalf("DetectChanges = (%v, %v), want empty skipped faults", changes, err)
	}

	// Trigger specsEqual fallback to basicSpecsEqual on YAML marshal error.
	badA := &objects.Spec{Ontology: "x", Description: "d", Visibility: "internal", Extends: "p", Traits: []string{"t1"}, Fields: map[string]any{"k": failingBuilderYAMLMarshaler{}}}
	badB := &objects.Spec{Ontology: "x", Description: "d", Visibility: "internal", Extends: "p", Traits: []string{"t1"}, Fields: map[string]any{"k": failingBuilderYAMLMarshaler{}}}
	if !specsEqual(badA, badB) {
		t.Fatal("expected specsEqual fallback to return true for matching specs")
	}

	base := &objects.Spec{Ontology: "x", Description: "d1", Visibility: "internal", Extends: "p1", Traits: []string{"t1"}, Fields: map[string]any{"a": 1}}
	diffCases := []*objects.Spec{
		{Ontology: "x", Description: "d2", Visibility: "internal", Extends: "p1", Traits: []string{"t1"}, Fields: map[string]any{"a": 1}},
		{Ontology: "x", Description: "d1", Visibility: "public", Extends: "p1", Traits: []string{"t1"}, Fields: map[string]any{"a": 1}},
		{Ontology: "x", Description: "d1", Visibility: "internal", Extends: "p2", Traits: []string{"t1"}, Fields: map[string]any{"a": 1}},
		{Ontology: "x", Description: "d1", Visibility: "internal", Extends: "p1", Traits: []string{"t1", "t2"}, Fields: map[string]any{"a": 1}},
		{Ontology: "x", Description: "d1", Visibility: "internal", Extends: "p1", Traits: []string{"t2"}, Fields: map[string]any{"a": 1}},
		{Ontology: "x", Description: "d1", Visibility: "internal", Extends: "p1", Traits: []string{"t1"}, Fields: map[string]any{"a": 1, "b": 2}},
		{Ontology: "x", Description: "d1", Visibility: "internal", Extends: "p1", Traits: []string{"t1"}, Fields: map[string]any{"b": 1}},
	}
	for i, other := range diffCases {
		if basicSpecsEqual(base, other) {
			t.Errorf("case %d: expected basicSpecsEqual == false", i)
		}
	}

	if got := summarizeDiff(base, base); !strings.Contains(got, "detailed comparison needed") {
		t.Errorf("summarizeDiff identical summary = %q", got)
	}
}

func TestConstantsFactory_ReserveErrorsAndConflictNamespacing(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	cf := NewConstantsFactory("bldr_v2")

	// Missing directory returns nil.
	if err := cf.ReserveConstantsFromDir(filepath.Join(tmp, "does_not_exist"), "target"); err != nil {
		t.Fatalf("missing dir should return nil: %v", err)
	}

	// Regular file instead of directory returns error.
	notDir := filepath.Join(tmp, "not_a_dir")
	if err := fileutil.WriteFile(notDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write not_a_dir: %v", err)
	}
	if err := cf.ReserveConstantsFromDir(notDir, "target"); err == nil {
		t.Fatal("expected error when ReserveConstantsFromDir receives a file")
	}

	// Valid dir with subdir, target file, non-constants file, non-const decl, and colliding constant.
	constDir := filepath.Join(tmp, "consts")
	if err := fileutil.MkdirAll(filepath.Join(constDir, "sub"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	for name, body := range map[string]string{
		"ignore.txt":          "hello",
		"target_constants.go": "package bldr_v2\nconst FieldTitle = \"title\"\n",
		"other_constants.go":  "package bldr_v2\nvar Ignored = 1\nconst FieldTitle = \"title\"\n",
	} {
		if err := fileutil.WriteFile(filepath.Join(constDir, name), []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := cf.ReserveConstantsFromDir(constDir, "target"); err != nil {
		t.Fatalf("ReserveConstantsFromDir failed: %v", err)
	}

	// Conflict with other_constants.go's FieldTitle namespaces constant by ontology.
	// Inherited field "created_at" from auditable is skipped.
	c, err := cf.CreateConstants(&objects.Spec{
		Extends: "auditable",
		Fields: map[string]any{
			"created_at": map[string]any{"type": "timestamp"},
			"title":      map[string]any{"type": "string"},
		},
	}, "target")
	if err != nil {
		t.Fatalf("CreateConstants failed: %v", err)
	}
	sc := c.(*SpecConstants)
	if got := sc.GetFieldName("title"); got != "TargetFieldTitle" {
		t.Errorf("expected namespaced TargetFieldTitle, got %q", got)
	}
	if got := sc.GetFieldName("created_at"); got != "" {
		t.Errorf("expected inherited created_at to be excluded, got %q", got)
	}

	// Corrupt constants file triggers parser.ParseFile error.
	if err := fileutil.WriteFile(filepath.Join(constDir, "broken_constants.go"), []byte("package bldr_v2\nconst (\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write broken_constants.go: %v", err)
	}
	if err := cf.ReserveConstantsFromDir(constDir, "target"); err == nil {
		t.Fatal("expected parse error on corrupt constants file")
	}
}

func TestCodegen_SchemaValidationErrorPathsAndFormatters(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	if err := GenerateBuilderFromYAML(filepath.Join(tmp, "missing.yaml"), tmp, "", nil); err == nil {
		t.Fatal("expected ReadFile error for missing YAML")
	}

	badYAML := filepath.Join(tmp, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte("ontology: [broken\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad.yaml: %v", err)
	}
	if err := GenerateBuilderFromYAML(badYAML, tmp, "", nil); err == nil {
		t.Fatal("expected parse error for bad YAML")
	}

	// Valid YAML with $schema, extends, and no schema_version to exercise optional schema validation and defaultVersion.
	nestedRoot := filepath.Join(tmp, "repo")
	schemasDir := filepath.Join(nestedRoot, paths.ProjectDataDir, "cli", "specs", "schemas")
	specDir := filepath.Join(nestedRoot, "a", "b", "c")
	if err := fileutil.MkdirAll(schemasDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir schemasDir: %v", err)
	}
	if err := fileutil.MkdirAll(specDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specDir: %v", err)
	}
	schemaSpec := filepath.Join(specDir, "schema_kind.yaml")
	specBody := "$schema: nonexistent.schema.json\nextends: base_object\nfields:\n  ver:\n    default: \"1.0.0\"\n  num:\n    type: integer\n    default: 7\n"
	if err := fileutil.WriteFile(schemaSpec, []byte(specBody), paths.FilePerm644); err != nil {
		t.Fatalf("write schema_kind.yaml: %v", err)
	}
	if got := resolveSpecSchemasDir(schemaSpec); got != schemasDir {
		t.Errorf("resolveSpecSchemasDir = %q, want %q", got, schemasDir)
	}
	outToolDir := filepath.Join(tmp, "gen_ok", "builders")
	if err := GenerateBuilderFromYAML(schemaSpec, outToolDir, "", NewConstantsFactory("bldr_v2")); err != nil {
		t.Fatalf("GenerateBuilderFromYAML failed: %v", err)
	}

	// File blocking versionDir triggers MkdirAll error.
	blocker := filepath.Join(tmp, "blk")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := GenerateBuilderFromYAML(schemaSpec, filepath.Join(blocker, "builders"), "v2_0_0", NewConstantsFactory("bldr_v2")); err == nil {
		t.Fatal("expected MkdirAll error")
	}

	// Directory at output *_builder.go and *_constants.go triggers write errors.
	dirOut := filepath.Join(tmp, "dir_out")
	if err := fileutil.MkdirAll(filepath.Join(dirOut, "bldr_v2", "schema_kind_builder.go"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir builder dir: %v", err)
	}
	if err := GenerateBuilderFromYAML(schemaSpec, filepath.Join(dirOut, "builders"), "v2_0_0", NewConstantsFactory("bldr_v2")); err == nil {
		t.Fatal("expected write error for builder file directory")
	}

	dirConst := filepath.Join(tmp, "dir_const")
	if err := fileutil.MkdirAll(filepath.Join(dirConst, "bldr_v2", "schema_kind_constants.go"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir constants dir: %v", err)
	}
	if err := GenerateBuilderFromYAML(schemaSpec, filepath.Join(dirConst, "builders"), "v2_0_0", NewConstantsFactory("bldr_v2")); err == nil {
		t.Fatal("expected write error for constants file directory")
	}

	// Direct helper coverage for unformatted Go fallback, non-map field, InitialFieldVersion, and formatValue types.
	if err := writeFormattedGoIfChanged(filepath.Join(tmp, "unformatted.go"), "package broken {"); err != nil {
		t.Fatalf("writeFormattedGoIfChanged fallback failed: %v", err)
	}
	if got := generateFieldBuilderCode("bad", 123); !strings.Contains(got, "unable to generate code") {
		t.Errorf("non-map field code = %q", got)
	}
	if got := generateChecklistBuilderCode(map[string]any{"default": objects.InitialFieldVersion}); !strings.Contains(got, "objects.InitialFieldVersion") {
		t.Errorf("checklist InitialFieldVersion = %q", got)
	}
	if formatValue(uint(7), 0) != "7" || formatValue(3.5, 0) != "3.5" || formatValue(false, 0) != "false" {
		t.Fatal("formatValue uint/float/false mismatch")
	}
	if got := formatValue(struct{ A int }{1}, 0); got != `"{1}"` {
		t.Errorf("formatValue default fallback = %q", got)
	}
}
