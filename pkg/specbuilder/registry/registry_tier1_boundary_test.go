package registry

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubNilSpecBuilder struct {
	ontology string
	version  string
}

func (b *stubNilSpecBuilder) GetOntology() string  { return b.ontology }
func (b *stubNilSpecBuilder) GetVersion() string   { return b.version }
func (b *stubNilSpecBuilder) Build() *objects.Spec { return nil }

type stubSpecBuilder struct {
	ontology string
	version  string
	spec     *objects.Spec
}

func (b *stubSpecBuilder) GetOntology() string  { return b.ontology }
func (b *stubSpecBuilder) GetVersion() string   { return b.version }
func (b *stubSpecBuilder) Build() *objects.Spec { return b.spec }

type stubBuilderRegistrySource struct {
	ontologies  []string
	versionByOn map[string]string
	versionErr  map[string]error
	builderByOn map[string]builders.SpecBuilder
	builderErr  map[string]error
}

func (s *stubBuilderRegistrySource) GetAllOntologies() []string {
	out := make([]string, len(s.ontologies))
	copy(out, s.ontologies)
	return out
}

func (s *stubBuilderRegistrySource) GetLatestVersion(ontology string) (string, error) {
	if err, ok := s.versionErr[ontology]; ok {
		return "", err
	}
	return s.versionByOn[ontology], nil
}

func (s *stubBuilderRegistrySource) GetBuilder(ontology, _ string) (builders.SpecBuilder, error) {
	if err, ok := s.builderErr[ontology]; ok {
		return nil, err
	}
	return s.builderByOn[ontology], nil
}

func TestGenerateRegistryFrom_SkipsErrorAndNilBuilders(t *testing.T) {
	t.Parallel()

	src := &stubBuilderRegistrySource{
		ontologies: []string{
			"z_valid",
			"a_version_err",
			"b_builder_err",
			"c_nil_builder",
			"d_nil_spec",
		},
		versionByOn: map[string]string{
			"b_builder_err": "v1_0_0",
			"c_nil_builder": "v1_0_0",
			"d_nil_spec":    "v1_0_0",
			"z_valid":       "v1_0_0",
		},
		versionErr: map[string]error{
			"a_version_err": errors.New("version lookup failed"),
		},
		builderErr: map[string]error{
			"b_builder_err": errors.New("builder lookup failed"),
		},
		builderByOn: map[string]builders.SpecBuilder{
			"c_nil_builder": nil,
			"d_nil_spec":    &stubNilSpecBuilder{ontology: "d_nil_spec", version: "v1_0_0"},
			"z_valid": &stubSpecBuilder{
				ontology: "z_valid",
				version:  "v1_0_0",
				spec: &objects.Spec{
					Fields: map[string]any{
						"beta": map[string]any{
							objects.FieldKeyType:        "string",
							"field_profile_code":        "P319-BETA",
							objects.FieldKeyDescription: "Beta description",
						},
						"alpha": map[string]any{
							objects.FieldKeyType: "integer",
							"field_profile_code": "P319-ALPHA",
							"checklist": map[string]any{
								objects.FieldKeyPurpose: "Alpha checklist purpose",
							},
						},
					},
				},
			},
		},
	}

	reg, err := generateRegistryFrom(src)
	if err != nil {
		t.Fatalf("generateRegistryFrom returned unexpected error: %v", err)
	}
	if len(reg.Fields) != 2 {
		t.Fatalf("expected 2 fields, got %d", len(reg.Fields))
	}
	alpha, ok := reg.Fields["P319-ALPHA"]
	if !ok || alpha.ID != 1 || alpha.Description != "Alpha checklist purpose" {
		t.Fatalf("unexpected alpha metadata: %+v (ok=%v)", alpha, ok)
	}
	beta, ok := reg.Fields["P319-BETA"]
	if !ok || beta.ID != 2 || beta.Description != "Beta description" {
		t.Fatalf("unexpected beta metadata: %+v (ok=%v)", beta, ok)
	}
}

func TestGenerateRegistry_GlobalNilSpecAndSaveRoundTrip(t *testing.T) {
	builders.GetGlobalRegistry().Register(&stubNilSpecBuilder{
		ontology: "plan319NilSpecOntology",
		version:  "v1_0_0",
	})

	reg, err := GenerateRegistry()
	if err != nil {
		t.Fatalf("GenerateRegistry failed: %v", err)
	}
	if reg == nil || reg.Fields == nil {
		t.Fatal("expected initialized FieldRegistry")
	}

	dir := t.TempDir()
	outPath := filepath.Join(dir, "tier1_registry.json")
	if err := SaveRegistry(outPath, reg); err != nil {
		t.Fatalf("SaveRegistry failed: %v", err)
	}
	loaded, err := LoadRegistry(outPath)
	if err != nil {
		t.Fatalf("LoadRegistry failed: %v", err)
	}
	if len(loaded.Fields) != len(reg.Fields) {
		t.Fatalf("round-trip field count mismatch: got %d want %d", len(loaded.Fields), len(reg.Fields))
	}

	blockedDir := filepath.Join(dir, "existing_dir")
	if err := fileutil.MkdirAll(blockedDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := SaveRegistry(blockedDir, reg); err == nil {
		t.Fatal("expected error saving registry over an existing directory")
	}
}
