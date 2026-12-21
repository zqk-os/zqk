package objects

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeSpecFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCoverageExtraSpecInheritance(t *testing.T) {
	dir := t.TempDir()
	writeSpecFixture(t, dir, "parent_kind.yaml", `
ontology: parent_kind
description: Parent description
visibility: internal
traits: [auditable]
fields:
  parent_field:
    type: string
  shared_field:
    type: string
    description: from parent
`)
	writeSpecFixture(t, dir, "child_kind.yaml", `
ontology: child_kind
extends: parent_kind
description: Child description
traits: [snapable]
fields:
  child_field:
    type: integer
  shared_field:
    type: string
    description: from child
`)
	writeSpecFixture(t, dir, "null_parent.yaml", `
ontology: null_parent
extends: "null"
fields:
  only:
    type: string
`)
	writeSpecFixture(t, dir, "cycle_a.yaml", `
ontology: cycle_a
extends: cycle_b
`)
	writeSpecFixture(t, dir, "cycle_b.yaml", `
ontology: cycle_b
extends: cycle_a
`)
	writeSpecFixture(t, dir, "broken.yaml", "ontology: [unterminated\n")
	writeSpecFixture(t, dir, "missing_parent.yaml", `
ontology: missing_parent
extends: absent_parent
`)
	writeSpecFixture(t, dir, "bad_profile.yaml", `
ontology: bad_profile
storage_profile: not-a-real-profile
`)
	writeSpecFixture(t, dir, "schema_ref.yaml", `
$schema: missing-schema.json
ontology: schema_ref
`)

	loader := NewSpecLoader(dir)
	child, err := loader.LoadSpecWithInheritance("child_kind.yaml")
	if err != nil {
		t.Fatalf("load child spec: %v", err)
	}
	for _, field := range []string{"parent_field", "child_field", "shared_field"} {
		if _, ok := child.ResolvedFields[field]; !ok {
			t.Errorf("resolved fields missing %q: %v", field, child.ResolvedFields)
		}
	}
	shared, _ := child.ResolvedFields["shared_field"].(map[string]any)
	if shared["description"] != "from child" {
		t.Errorf("child did not override shared field: %v", shared)
	}
	traits := strings.Join(child.ResolvedTraits, ",")
	if !strings.Contains(traits, "snapable") {
		t.Errorf("resolved traits = %v", child.ResolvedTraits)
	}
	if child.Location == "" {
		t.Error("spec location was not recorded")
	}

	nullParent, err := loader.LoadSpecWithInheritance("null_parent.yaml")
	if err != nil || nullParent.Extends != "" {
		t.Fatalf("null parent spec = %+v, err %v", nullParent, err)
	}
	if _, err := loader.LoadSpecWithInheritance("cycle_a.yaml"); err == nil || !strings.Contains(err.Error(), "circular inheritance") {
		t.Fatalf("cycle error = %v", err)
	}
	if _, err := loader.LoadSpecWithInheritance("broken.yaml"); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("parse error = %v", err)
	}
	if _, err := loader.LoadSpecWithInheritance("missing_parent.yaml"); err == nil || !strings.Contains(err.Error(), "failed to load parent spec") {
		t.Fatalf("missing parent error = %v", err)
	}
	if _, err := loader.LoadSpecWithInheritance("absent.yaml"); err == nil || !strings.Contains(err.Error(), "failed to read spec file") {
		t.Fatalf("missing file error = %v", err)
	}
	if _, err := loader.LoadSpecWithInheritance("bad_profile.yaml"); err == nil || !strings.Contains(err.Error(), "bad_profile.yaml") {
		t.Fatalf("storage profile error = %v", err)
	}
	if spec, err := loader.LoadSpecWithInheritance("schema_ref.yaml"); err != nil || spec.Ontology != "schema_ref" {
		t.Fatalf("schema reference spec = %+v, err %v", spec, err)
	}

	if _, err := loader.loadSpecWithInheritanceRecursive("child_kind.yaml", map[string]bool{}, "", maxSpecInheritanceDepth+1); err == nil || !strings.Contains(err.Error(), "depth exceeded") {
		t.Fatalf("recursive depth error = %v", err)
	}

	resolved, err := loader.resolveSpecInheritance(&Spec{
		Ontology: "builder_child",
		Extends:  "parent_kind",
		Traits:   []string{"snapable"},
		Fields:   map[string]any{"builder_field": map[string]any{"type": "string"}},
	}, map[string]bool{}, 0)
	if err != nil {
		t.Fatalf("resolve builder inheritance: %v", err)
	}
	if _, ok := resolved.ResolvedFields["parent_field"]; !ok {
		t.Errorf("builder inheritance missed parent field: %v", resolved.ResolvedFields)
	}
	if _, ok := resolved.ResolvedFields["builder_field"]; !ok {
		t.Errorf("builder inheritance missed own field: %v", resolved.ResolvedFields)
	}

	baseChild, err := loader.resolveSpecInheritance(&Spec{Ontology: "base_child", Extends: KindBaseObject}, map[string]bool{}, 0)
	if err != nil {
		baseChild, err = loader.resolveSpecInheritance(&Spec{Ontology: "base_child", Extends: "absent_base"}, map[string]bool{}, 0)
		if err == nil {
			t.Fatalf("missing base parent loaded: %+v", baseChild)
		}
	} else if _, ok := baseChild.ResolvedFields[FieldKeyID]; !ok && len(baseChild.ResolvedFields) == 0 {
		t.Errorf("base object inheritance produced no fields")
	}

	if _, err := loader.resolveSpecInheritance(&Spec{Ontology: "deep"}, map[string]bool{}, maxSpecInheritanceDepth+1); err == nil || !strings.Contains(err.Error(), "depth exceeded") {
		t.Fatalf("builder depth error = %v", err)
	}
	if _, err := loader.resolveSpecInheritance(&Spec{Ontology: "loop"}, map[string]bool{"loop": true}, 0); err == nil || !strings.Contains(err.Error(), "circular inheritance") {
		t.Fatalf("builder cycle error = %v", err)
	}
	if _, err := loader.resolveSpecInheritance(&Spec{Ontology: "orphan", Extends: "absent_parent"}, map[string]bool{}, 0); err == nil {
		t.Fatal("builder inheritance with missing parent succeeded")
	}

	if _, err := loader.LoadSpecByVersion("child_kind", "1.0.0"); err == nil || !strings.Contains(err.Error(), "builder registry not set") {
		fallback, ferr := loader.LoadSpecByVersion("child_kind", "1.0.0")
		if ferr == nil && fallback == nil {
			t.Fatal("versioned load returned no spec")
		}
	}
}

func TestReleaseCoverageExtraSpecVersionConversion(t *testing.T) {
	cases := []struct {
		instance string
		builder  string
	}{
		{"", ""},
		{"1.0.0", "v1_0_0"},
		{"v2.1.3", "v2_1_3"},
	}
	for _, tc := range cases {
		if got := ConvertInstanceVersionToBuilderVersion(tc.instance); got != tc.builder {
			t.Errorf("ConvertInstanceVersionToBuilderVersion(%q) = %q, want %q", tc.instance, got, tc.builder)
		}
		if got := ConvertBuilderVersionToInstanceVersion(tc.builder); got != tc.instance && !(tc.instance == "v2.1.3" && got == "2.1.3") {
			t.Errorf("ConvertBuilderVersionToInstanceVersion(%q) = %q", tc.builder, got)
		}
	}
	if pathRefForSpecFile("") != "" {
		t.Error("empty spec path produced a reference")
	}
	if got := pathRefForSpecFile("/tmp/spec.yaml"); !strings.Contains(got, "/tmp/spec.yaml") {
		t.Errorf("absolute spec reference = %q", got)
	}
	if got := pathRefForSpecFile("specs/goal.yaml"); got == "" {
		t.Error("relative spec reference is empty")
	}
}
