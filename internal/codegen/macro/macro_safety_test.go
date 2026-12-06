package macro

import (
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/dna"
)

func TestExpandMetaSchema_DeterministicFieldOrderAndSkipsBlankKeys(t *testing.T) {
	t.Parallel()

	expander := NewSchemaMacroExpander()
	schema := &dna.MetaSchema{
		TargetKind: "  audit_entry  ",
		Fields: map[string]dna.FieldMetaSpec{
			"zebra": {Type: dna.TypeString},
			"alpha": {Type: dna.TypeInt},
			"mid":   {Type: dna.TypeBool},
			"   ":   {Type: dna.TypeString},
		},
	}

	spec, err := expander.ExpandMetaSchema("  auditpkg  ", schema)
	if err != nil {
		t.Fatalf("ExpandMetaSchema failed: %v", err)
	}
	if spec.PackageName != "auditpkg" || spec.Kind != "audit_entry" {
		t.Fatalf("expected trimmed package/kind, got pkg=%q kind=%q", spec.PackageName, spec.Kind)
	}
	var gotOrder []string
	for _, f := range spec.Fields {
		gotOrder = append(gotOrder, f.JSONTag)
	}
	wantOrder := []string{"alpha", "mid", "zebra"}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("fields not sorted deterministically: got=%v want=%v", gotOrder, wantOrder)
	}
}

func TestToPascalCase_UTF8Safe(t *testing.T) {
	t.Parallel()

	got := toPascalCase("über_straße")
	if !utf8.ValidString(got) {
		t.Fatalf("toPascalCase produced invalid UTF-8: %q", got)
	}
	if got != "ÜberStraße" {
		t.Fatalf("toPascalCase(über_straße) = %q, want %q", got, "ÜberStraße")
	}
}
