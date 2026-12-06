package dna

import (
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestURN_BrandEnvAndUnmarshalEdges(t *testing.T) {
	t.Setenv("ZQK_URN_BRAND", "acme")
	if got := GetDefaultBrand(); got != "acme" {
		t.Fatalf("GetDefaultBrand() = %q, want acme", got)
	}

	u := URN{Cell: "core", Kind: "goal", ID: "G1"}
	if got := u.String(); got != "urn:acme:core:goal:G1" {
		t.Fatalf("URN.String() = %q, want urn:acme:core:goal:G1", got)
	}
	if got := FormatBrandURN("", "core", "goal", "G1"); got != "urn:acme:core:goal:G1" {
		t.Fatalf("FormatBrandURN() = %q", got)
	}
	if got := FormatSchemaRef("", "core", "goal"); got != "urn:acme:spec:core:goal" {
		t.Fatalf("FormatSchemaRef() = %q", got)
	}
	if _, err := NewBrandURN("", "core", "goal", "G1"); err != nil {
		t.Fatalf("NewBrandURN with empty brand: %v", err)
	}

	// UnmarshalJSON error on non-string and empty string reset.
	var jURN URN
	if err := json.Unmarshal([]byte(`123`), &jURN); err == nil {
		t.Fatal("expected UnmarshalJSON error for number")
	}
	if err := json.Unmarshal([]byte(`""`), &jURN); err != nil || !jURN.IsZero() {
		t.Fatalf("UnmarshalJSON empty = (%v, zero=%v)", err, jURN.IsZero())
	}

	// UnmarshalYAML error on non-string and empty string reset.
	var yURN URN
	if err := yaml.Unmarshal([]byte("a: b\n"), &yURN); err == nil {
		t.Fatal("expected UnmarshalYAML error for mapping")
	}
	if err := yaml.Unmarshal([]byte(`""`), &yURN); err != nil || !yURN.IsZero() {
		t.Fatalf("UnmarshalYAML empty = (%v, zero=%v)", err, yURN.IsZero())
	}
}

func TestMetaSchema_VetObjectAndIsEmptyEdges(t *testing.T) {
	schema := &MetaSchema{
		TargetKind: "widget",
		Fields: map[string]FieldMetaSpec{
			"name": {Type: TypeString, Required: true, MinLength: 3, MaxLength: 5, Pattern: "^[a-z]+$"},
			"mode": {Type: TypeEnum, Enum: []string{"fast", "safe"}},
			"ref":  {Type: TypeURN},
			"tags": {Type: TypeList},
			"meta": {Type: TypeMap},
			"obj":  {Type: TypeObject},
			"cnt":  {Type: TypeInt},
			"flag": {Type: TypeBool},
		},
	}

	// Valid object passes.
	type sampleObj struct{ X int }
	if err := schema.VetObject(map[string]any{
		"name": "abc",
		"mode": "fast",
		"ref":  "urn:zqk:core:goal:G1",
		"tags": []string{"t1"},
		"meta": map[string]string{"k": "v"},
		"obj":  sampleObj{X: 1},
		"cnt":  42,
		"flag": true,
	}); err != nil {
		t.Fatalf("valid VetObject failed: %v", err)
	}

	cases := []struct {
		name string
		data map[string]any
	}{
		{"slice on non-list", map[string]any{"name": []string{"a"}}},
		{"non-string", map[string]any{"name": 123}},
		{"minlen", map[string]any{"name": "ab"}},
		{"maxlen", map[string]any{"name": "abcdef"}},
		{"pattern", map[string]any{"name": "AB1"}},
		{"enum", map[string]any{"name": "abc", "mode": "bad"}},
		{"urn non-string", map[string]any{"name": "abc", "ref": 123}},
		{"urn invalid", map[string]any{"name": "abc", "ref": "not-a-urn"}},
		{"list invalid", map[string]any{"name": "abc", "tags": "nope"}},
		{"map invalid", map[string]any{"name": "abc", "meta": "nope"}},
		{"obj invalid", map[string]any{"name": "abc", "obj": 99}},
		{"int invalid", map[string]any{"name": "abc", "cnt": "nope"}},
		{"bool invalid", map[string]any{"name": "abc", "flag": "nope"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := schema.VetObject(tc.data); err == nil {
				t.Fatalf("expected VetObject error for %s", tc.name)
			}
		})
	}

	// isEmptyValue coverage across kinds.
	var nilPtr *int
	if !isEmptyValue(reflect.ValueOf([]string{})) {
		t.Fatal("expected empty slice to be empty")
	}
	if !isEmptyValue(reflect.ValueOf(nilPtr)) {
		t.Fatal("expected nil ptr to be empty")
	}
	if isEmptyValue(reflect.ValueOf(42)) {
		t.Fatal("expected int to not be empty")
	}

	// VetTransition across all planes.
	for _, pl := range []Plane{PlaneDraft, PlaneStaged, PlanePromoted, PlaneApoptotic} {
		_ = schema.VetTransition(map[string]any{"name": "abc"}, pl)
	}
}
