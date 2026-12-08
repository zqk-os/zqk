package dna

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestURN_DefaultBrandAndFormattingBoundaries(t *testing.T) {
	t.Run("env override", func(t *testing.T) {
		t.Setenv("ZQK_URN_BRAND", "custombrand")
		if got := GetDefaultBrand(); got != "custombrand" {
			t.Fatalf("GetDefaultBrand() = %q, want custombrand", got)
		}
		if got := FormatBrandURN("", "kernel", "goal", "G1"); got != "urn:custombrand:kernel:goal:G1" {
			t.Fatalf("FormatBrandURN() = %q", got)
		}
		if got := FormatSchemaRef("", "kernel", "goal"); got != "urn:custombrand:spec:kernel:goal" {
			t.Fatalf("FormatSchemaRef() = %q", got)
		}
		u, err := NewBrandURN("", "kernel", "goal", "G1")
		if err != nil {
			t.Fatalf("NewBrandURN() unexpected error: %v", err)
		}
		if u.Brand != "custombrand" {
			t.Fatalf("NewBrandURN().Brand = %q, want custombrand", u.Brand)
		}
		// URN with populated fields but empty Brand and raw should fall back to GetDefaultBrand()
		noBrand := URN{Cell: "kernel", Kind: "goal", ID: "G2"}
		if got := noBrand.String(); got != "urn:custombrand:kernel:goal:G2" {
			t.Fatalf("noBrand.String() = %q, want urn:custombrand:kernel:goal:G2", got)
		}
	})

	t.Run("zero and invalid components", func(t *testing.T) {
		var zero URN
		if zero.String() != "" {
			t.Fatalf("zero.String() = %q, want empty", zero.String())
		}
		if _, err := NewBrandURN("zqk", "", "goal", "G1"); err == nil {
			t.Fatal("expected error for empty cellID")
		}
		if _, err := NewBrandURN("zqk", "kernel", "", "G1"); err == nil {
			t.Fatal("expected error for empty kind")
		}
		if _, err := NewBrandURN("zqk", "kernel", "goal", ""); err == nil {
			t.Fatal("expected error for empty id")
		}
	})

	t.Run("json and yaml unmarshal boundaries", func(t *testing.T) {
		var u URN
		if err := json.Unmarshal([]byte(`123`), &u); err == nil {
			t.Fatal("expected JSON unmarshal error for non-string")
		}
		if err := json.Unmarshal([]byte(`""`), &u); err != nil {
			t.Fatalf("expected empty JSON string to clear URN, got %v", err)
		}
		if !u.IsZero() {
			t.Fatalf("expected zero URN after empty string unmarshal, got %+v", u)
		}
		if err := json.Unmarshal([]byte(`"not-a-urn"`), &u); err == nil {
			t.Fatal("expected error for invalid URN string")
		}

		if err := yaml.Unmarshal([]byte("[1, 2]\n"), &u); err == nil {
			t.Fatal("expected YAML unmarshal error for non-string sequence")
		}
		if err := yaml.Unmarshal([]byte("\"\"\n"), &u); err != nil {
			t.Fatalf("expected empty YAML string to clear URN, got %v", err)
		}
		if !u.IsZero() {
			t.Fatalf("expected zero URN after empty YAML unmarshal, got %+v", u)
		}
	})
}

func TestProvenance_AttestAllAgentRefTypes(t *testing.T) {
	t.Parallel()
	u, err := NewBrandURN("zqk", "kernel", "agent", "agent-1")
	if err != nil {
		t.Fatalf("NewBrandURN: %v", err)
	}

	var pVal Provenance
	pVal.Attest(u, []byte("payload-val"))
	if pVal.Actor() != u.String() || pVal.AgentID != "agent-1" || !strings.HasPrefix(pVal.Signature, "attested:") {
		t.Fatalf("unexpected URN value attestation: %+v", pVal)
	}

	var pPtr Provenance
	pPtr.Attest(&u, []byte("payload-ptr"))
	if pPtr.Actor() != u.String() || pPtr.AgentID != "agent-1" {
		t.Fatalf("unexpected *URN attestation: %+v", pPtr)
	}

	var pNilPtr Provenance
	var nilURN *URN
	pNilPtr.Attest(nilURN, []byte("payload-nil"))
	if pNilPtr.AgentID != "" || pNilPtr.Hash == "" {
		t.Fatalf("unexpected nil *URN attestation: %+v", pNilPtr)
	}

	var pURNStr Provenance
	pURNStr.Attest(u.String(), []byte("payload-urn-str"))
	if pURNStr.Actor() != u.String() || pURNStr.AgentID != "agent-1" {
		t.Fatalf("unexpected URN-string attestation: %+v", pURNStr)
	}

	var pPlainStr Provenance
	pPlainStr.Attest("plain-actor", []byte("payload-plain"))
	if pPlainStr.Actor() != "plain-actor" || !pPlainStr.AgentURN.IsZero() {
		t.Fatalf("unexpected plain-string attestation: %+v", pPlainStr)
	}
}

func TestMembrane_IsEmptyValueAndFindStructField(t *testing.T) {
	t.Parallel()
	var nilPtr *string
	s := "ok"
	if !isEmptyValue(reflect.ValueOf("   ")) {
		t.Error("expected whitespace string to be empty")
	}
	if !isEmptyValue(reflect.ValueOf([]string{})) {
		t.Error("expected empty slice to be empty")
	}
	if !isEmptyValue(reflect.ValueOf(map[string]int{})) {
		t.Error("expected empty map to be empty")
	}
	if !isEmptyValue(reflect.ValueOf(nilPtr)) {
		t.Error("expected nil pointer to be empty")
	}
	if isEmptyValue(reflect.ValueOf(&s)) {
		t.Error("expected non-nil pointer to be non-empty")
	}
	if isEmptyValue(reflect.ValueOf(42)) {
		t.Error("expected int to be non-empty")
	}

	type innerStruct struct {
		EmbeddedTag string `yaml:"embedded_tag,omitempty"`
	}
	type outerStruct struct {
		innerStruct
		JSONTagged string `json:"custom_json_name,omitempty"`
	}
	v := reflect.ValueOf(outerStruct{
		innerStruct: innerStruct{EmbeddedTag: "hello"},
		JSONTagged:  "world",
	})
	if got := findStructField(v, "embedded_tag"); !got.IsValid() || got.String() != "hello" {
		t.Fatalf("expected embedded_tag=hello, got valid=%v val=%v", got.IsValid(), got)
	}
	if got := findStructField(v, "custom_json_name"); !got.IsValid() || got.String() != "world" {
		t.Fatalf("expected custom_json_name=world, got valid=%v val=%v", got.IsValid(), got)
	}
	if got := findStructField(v, "nonexistent"); got.IsValid() {
		t.Fatalf("expected invalid reflect.Value for nonexistent field")
	}
}

func TestMetaSchema_VetObjectAllFieldTypesAndBoundaries(t *testing.T) {
	t.Parallel()
	schema := &MetaSchema{
		TargetKind: "test_entity",
		Fields: map[string]FieldMetaSpec{
			"name": {
				Type:      TypeString,
				Required:  true,
				MinLength: 3,
				MaxLength: 8,
				Pattern:   `^[a-z]+$`,
			},
			"status": {
				Type: TypeEnum,
				Enum: []string{"open", "closed"},
			},
			"ref": {
				Type: TypeURN,
			},
			"tags": {
				Type: TypeList,
			},
			"meta": {
				Type: TypeMap,
			},
			"obj": {
				Type: TypeObject,
			},
			"count": {
				Type: TypeInt,
			},
			"active": {
				Type: TypeBool,
			},
		},
	}

	// Valid complete payload
	valid := map[string]any{
		"name":   "alpha",
		"status": "open",
		"ref":    "urn:zqk:kernel:goal:G1",
		"tags":   []string{"a", "b"},
		"meta":   map[string]string{"k": "v"},
		"obj":    struct{ X int }{X: 1},
		"count":  int64(5),
		"active": true,
	}
	if err := schema.VetObject(valid); err != nil {
		t.Fatalf("expected valid payload to pass VetObject, got: %v", err)
	}

	// Negative boundary cases
	cases := []struct {
		name    string
		mutate  func(m map[string]any)
		wantErr string
	}{
		{"missing required", func(m map[string]any) { delete(m, "name") }, "required field"},
		{"slice on non-list", func(m map[string]any) { m["name"] = []string{"a"} }, "not a list"},
		{"non-string for TypeString", func(m map[string]any) { m["name"] = 42 }, "must be string"},
		{"min length violation", func(m map[string]any) { m["name"] = "ab" }, "min length"},
		{"max length violation", func(m map[string]any) { m["name"] = "abcdefghijk" }, "exceeds max length"},
		{"pattern violation", func(m map[string]any) { m["name"] = "1234" }, "does not match required pattern"},
		{"invalid enum", func(m map[string]any) { m["status"] = "pending" }, "invalid enum value"},
		{"non-string URN", func(m map[string]any) { m["ref"] = 99 }, "must be URN string"},
		{"invalid URN format", func(m map[string]any) { m["ref"] = "bad-urn" }, "invalid URN"},
		{"non-list for TypeList", func(m map[string]any) { m["tags"] = "not-a-list" }, "must be list"},
		{"non-map for TypeMap", func(m map[string]any) { m["meta"] = "not-a-map" }, "must be map"},
		{"scalar for TypeObject", func(m map[string]any) { m["obj"] = 123 }, "must be object"},
		{"non-int for TypeInt", func(m map[string]any) { m["count"] = "five" }, "must be integer"},
		{"non-bool for TypeBool", func(m map[string]any) { m["active"] = "yes" }, "must be boolean"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := make(map[string]any, len(valid))
			for k, v := range valid {
				cp[k] = v
			}
			tc.mutate(cp)
			err := schema.VetObject(cp)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("VetObject(%s) err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestMetaSchema_VetTransitionAllPlanes(t *testing.T) {
	t.Parallel()
	schema := &MetaSchema{TargetKind: "test_entity"}

	aud := &Auditable{}
	if err := schema.VetTransition(aud, PlaneDraft); err != nil {
		t.Fatalf("PlaneDraft should pass without provenance: %v", err)
	}
	if err := schema.VetTransition(aud, PlaneApoptotic); err != nil {
		t.Fatalf("PlaneApoptotic should pass without provenance: %v", err)
	}
	if err := schema.VetTransition(aud, PlaneStaged); err == nil || !strings.Contains(err.Error(), "ActorAttestation") {
		t.Fatalf("expected PlaneStaged ActorAttestation error, got %v", err)
	}

	aud.Provenance.Attest("urn:zqk:kernel:agent:a1", []byte("doc"))
	if err := schema.VetTransition(aud, PlaneStaged); err != nil {
		t.Fatalf("PlaneStaged with attestation should pass: %v", err)
	}
	if err := schema.VetTransition(aud, PlanePromoted); err == nil || !strings.Contains(err.Error(), "ParentHash") {
		t.Fatalf("expected PlanePromoted ParentHash error, got %v", err)
	}
	aud.Provenance.ParentHash = "abc123"
	if err := schema.VetTransition(aud, PlanePromoted); err != nil {
		t.Fatalf("PlanePromoted with attestation and ParentHash should pass: %v", err)
	}
}
