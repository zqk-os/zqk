package cli

import (
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestDisplayFieldsNilObjAndUTF8RuneLength(t *testing.T) {
	spec := &objects.Spec{
		ResolvedFields: map[string]any{
			"title": map[string]any{
				"display_length": 5,
			},
		},
	}

	// Nil obj must not panic.
	AddDisplayFieldsForTable(nil, spec, nil)

	// 4 multibyte UTF-8 runes (8 bytes) fits within display_length=5 and must not be truncated.
	obj := map[string]any{"title": "αβγδ"}
	AddDisplayFieldsForTable(obj, spec, nil)
	if _, exists := obj["d_title"]; exists {
		t.Fatalf("expected 4-rune UTF-8 string not to be truncated for display_length=5, got d_title=%q", obj["d_title"])
	}
}

func TestGetCommandTraitRequirementsDeterministicOrder(t *testing.T) {
	spec := &CommandSpec{
		RequiredTraits: []string{"z_trait", "a_trait", "m_trait"},
		ConditionalTraits: []ConditionalTrait{
			{Flag: "filter", Traits: []string{"b_trait", "a_trait"}},
		},
	}
	want := []string{"a_trait", "b_trait", "m_trait", "z_trait"}
	for i := 0; i < 20; i++ {
		got := GetCommandTraitRequirements(spec)
		if !slices.Equal(got, want) {
			t.Fatalf("iteration %d: GetCommandTraitRequirements = %v, want %v", i, got, want)
		}
	}
}
