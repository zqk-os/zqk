package trait_builders

import (
	"strings"
	"testing"
)

func TestFormatValue_AllSupportedTypes(t *testing.T) {
	cases := []struct {
		name string
		val  any
		want string
	}{
		{"string", "hello", `"hello"`},
		{"int", int64(-42), "-42"},
		{"uint", uint64(7), "7"},
		{"float", float64(3.5), "3.5"},
		{"bool_true", true, "true"},
		{"bool_false", false, "false"},
		{"nil", nil, "nil"},
		{"string_slice", []string{"a", "b"}, `[]string{`},
		{"any_all_strings", []any{"x", "y"}, `[]string{`},
		{"any_mixed", []any{"x", 12, false}, `[]any{`},
		{"map_string_string", map[string]string{"b": "2", "a": "1"}, `"a": "1"`},
		{"map_string_any", map[string]any{"k": 9}, `"k": 9`},
		{"default_fallback", struct{ X int }{X: 1}, "{1}"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatValue(tc.val, 1)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("formatValue(%T) = %q, expected to contain %q", tc.val, got, tc.want)
			}
		})
	}
}

func TestTraitGenerator_MissingTraitErrors(t *testing.T) {
	reg := NewVersionedTraitBuilderRegistry()
	gen := &TraitGenerator{
		registry:  reg,
		outputDir: t.TempDir(),
	}

	if err := gen.GenerateTrait("nonexistent_trait", "1.0.0"); err == nil {
		t.Fatal("expected error for missing trait builder")
	}
	if err := gen.GenerateLatestTrait("nonexistent_trait"); err == nil {
		t.Fatal("expected error for missing latest trait version")
	}
}
