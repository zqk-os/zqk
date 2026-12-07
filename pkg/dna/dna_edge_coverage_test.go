package dna

import (
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDNAEdge_URNAndProvenanceBranches(t *testing.T) {
	// ZQK_URN_BRAND env override.
	t.Setenv("ZQK_URN_BRAND", "custombrand")
	if got := GetDefaultBrand(); got != "custombrand" {
		t.Fatalf("expected custombrand from ZQK_URN_BRAND, got %q", got)
	}

	// Empty brand falls back to GetDefaultBrand in String, FormatBrandURN, FormatSchemaRef, NewBrandURN.
	u := URN{Cell: "core", Kind: "goal", ID: "G1"}
	if got := u.String(); got != "urn:custombrand:core:goal:G1" {
		t.Errorf("unexpected URN.String(): %q", got)
	}
	if got := FormatBrandURN("", "core", "goal", "G1"); got != "urn:custombrand:core:goal:G1" {
		t.Errorf("unexpected FormatBrandURN: %q", got)
	}
	if got := FormatSchemaRef("", "core", "goal"); got != "urn:custombrand:spec:core:goal" {
		t.Errorf("unexpected FormatSchemaRef: %q", got)
	}
	if parsed, err := NewBrandURN("", "core", "goal", "G1"); err != nil || parsed.Brand != "custombrand" {
		t.Errorf("unexpected NewBrandURN: %+v err=%v", parsed, err)
	}

	// UnmarshalJSON / UnmarshalYAML error and empty-string reset paths.
	var target URN
	if err := json.Unmarshal([]byte(`123`), &target); err == nil {
		t.Error("expected UnmarshalJSON error for non-string JSON")
	}
	if err := json.Unmarshal([]byte(`""`), &target); err != nil || !target.IsZero() {
		t.Errorf("expected empty JSON string to zero URN, got %+v err=%v", target, err)
	}
	if err := yaml.Unmarshal([]byte(`{a: b}`), &target); err == nil {
		t.Error("expected UnmarshalYAML error for mapping")
	}
	if err := yaml.Unmarshal([]byte(`""`), &target); err != nil || !target.IsZero() {
		t.Errorf("expected empty YAML string to zero URN, got %+v err=%v", target, err)
	}

	// Provenance.Attest with *URN (non-nil and nil) and plain string.
	validURN, err := ParseURN("urn:zqk:core:agent:worker1")
	if err != nil {
		t.Fatalf("ParseURN: %v", err)
	}
	var p1 Provenance
	p1.Attest(&validURN, []byte("payload1"))
	if p1.AgentID != "worker1" || p1.AgentURN.IsZero() {
		t.Errorf("expected *URN attestation to populate AgentURN and AgentID, got %+v", p1)
	}
	var nilURN *URN
	var p2 Provenance
	p2.Attest(nilURN, []byte("payload2"))
	if p2.Hash == "" {
		t.Error("expected hash populated even for nil *URN")
	}
	var p3 Provenance
	p3.Attest("plain-actor", []byte("payload3"))
	if p3.AgentID != "plain-actor" {
		t.Errorf("expected plain-actor AgentID, got %q", p3.AgentID)
	}
}

func TestDNAEdge_MembraneVetObjectAndTransitions(t *testing.T) {
	t.Parallel()

	// isEmptyValue across slice, map, pointer, and scalar.
	var nilPtr *int
	if !isEmptyValue(reflect.ValueOf([]string{})) {
		t.Error("expected empty slice to be empty")
	}
	if !isEmptyValue(reflect.ValueOf(nilPtr)) {
		t.Error("expected nil pointer to be empty")
	}
	if isEmptyValue(reflect.ValueOf(42)) {
		t.Error("expected non-empty int to return false")
	}

	ms := &MetaSchema{
		TargetKind: "test_kind",
		Fields: map[string]FieldMetaSpec{
			"title": {
				Type:      TypeString,
				Required:  true,
				MinLength: 2,
				MaxLength: 10,
				Pattern:   `^[a-z]+$`,
				Enum:      []string{"alpha", "beta"},
			},
			"ref":  {Type: TypeURN},
			"tags": {Type: TypeList},
			"meta": {Type: TypeMap},
			"obj":  {Type: TypeObject},
			"num":  {Type: TypeInt},
			"flag": {Type: TypeBool},
		},
	}

	// Valid object passes.
	type sampleObj struct{ Name string }
	valid := map[string]any{
		"title": "alpha",
		"ref":   "urn:zqk:core:goal:G1",
		"tags":  []string{"a"},
		"meta":  map[string]string{"k": "v"},
		"obj":   sampleObj{Name: "ok"},
		"num":   10,
		"flag":  true,
	}
	if err := ms.VetObject(valid); err != nil {
		t.Fatalf("expected valid object to pass VetObject, got %v", err)
	}

	// Negative boundary cases across every FieldType branch.
	invalidCases := []struct {
		name string
		data map[string]any
	}{
		{"slice_in_non_list", map[string]any{"title": []string{"alpha"}}},
		{"non_string_title", map[string]any{"title": 123}},
		{"max_length_exceeded", map[string]any{"title": "abcdefghijk"}},
		{"pattern_mismatch", map[string]any{"title": "ALPHA1"}},
		{"enum_mismatch", map[string]any{"title": "gamma"}},
		{"urn_non_string", map[string]any{"title": "alpha", "ref": 123}},
		{"urn_invalid_format", map[string]any{"title": "alpha", "ref": "not-a-urn"}},
		{"list_wrong_type", map[string]any{"title": "alpha", "tags": "not-a-list"}},
		{"map_wrong_type", map[string]any{"title": "alpha", "meta": "not-a-map"}},
		{"object_wrong_type", map[string]any{"title": "alpha", "obj": 42}},
		{"int_wrong_type", map[string]any{"title": "alpha", "num": "not-an-int"}},
		{"bool_wrong_type", map[string]any{"title": "alpha", "flag": "not-a-bool"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ms.VetObject(tc.data); err == nil {
				t.Errorf("expected VetObject error for %s", tc.name)
			}
		})
	}

	// VetTransition across all planes.
	plainSchema := &MetaSchema{TargetKind: "plain_kind"}
	for _, plane := range []Plane{PlaneDraft, PlaneStaged, PlanePromoted, PlaneApoptotic} {
		if err := plainSchema.VetTransition(struct{}{}, plane); err != nil {
			t.Errorf("unexpected VetTransition error for plane %s: %v", plane, err)
		}
	}
}
