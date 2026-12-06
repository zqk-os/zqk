package macro

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/dna"
)

func TestSchemaMacroExpander_DeterministicOrderUTF8AndNilReceiver(t *testing.T) {
	var nilExp *SchemaMacroExpander
	if _, err := nilExp.ExpandMetaSchema("demo", &dna.MetaSchema{TargetKind: "item"}); err == nil {
		t.Fatal("expected error for nil SchemaMacroExpander")
	}

	exp := NewSchemaMacroExpander()
	schema := &dna.MetaSchema{
		TargetKind: "épée_item",
		Fields: map[string]dna.FieldMetaSpec{
			"zebra":  {Type: dna.TypeString},
			"alpha":  {Type: dna.TypeInt},
			"middle": {Type: dna.TypeBool},
		},
	}

	spec, err := exp.ExpandMetaSchema("demo", schema)
	if err != nil {
		t.Fatalf("ExpandMetaSchema: %v", err)
	}
	if spec.EntityName != "ÉpéeItem" {
		t.Fatalf("got EntityName %q, want %q", spec.EntityName, "ÉpéeItem")
	}
	wantOrder := []string{"Alpha", "Middle", "Zebra"}
	if len(spec.Fields) != len(wantOrder) {
		t.Fatalf("got %d fields, want %d", len(spec.Fields), len(wantOrder))
	}
	for i, want := range wantOrder {
		if spec.Fields[i].Name != want {
			t.Fatalf("field[%d] = %q, want %q", i, spec.Fields[i].Name, want)
		}
	}
}
