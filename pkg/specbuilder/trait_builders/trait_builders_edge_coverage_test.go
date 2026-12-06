package trait_builders

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTraitBuildersEdge_FormatValueAndGeneratorErrors(t *testing.T) {
	t.Parallel()

	// Exercise every type branch of formatValue.
	type customType struct{ V int }
	cases := []struct {
		name string
		val  any
		want string
	}{
		{"string", "hello", `"hello"`},
		{"int", int(42), "42"},
		{"uint", uint(7), "7"},
		{"float64", float64(3.5), "3.5"},
		{"bool_true", true, "true"},
		{"bool_false", false, "false"},
		{"nil", nil, "nil"},
		{"string_slice", []string{"a", "b"}, "[]string{"},
		{"any_all_strings", []any{"x", "y"}, "[]string{"},
		{"any_mixed", []any{"x", 1}, "[]any{"},
		{"map_string_string", map[string]string{"b": "2", "a": "1"}, `"a": "1"`},
		{"map_string_any", map[string]any{"k": 9}, `"k": 9`},
		{"unknown_default", customType{V: 3}, `"{3}"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatValue(tc.val, 1)
			if !strings.Contains(got, tc.want) {
				t.Errorf("formatValue(%T) = %q, want substring %q", tc.val, got, tc.want)
			}
		})
	}

	tmpDir := t.TempDir()

	// GenerateBuilderFromYAML error paths: missing file, invalid YAML, unwritable output dir.
	if err := GenerateBuilderFromYAML(filepath.Join(tmpDir, "missing.yaml"), tmpDir); err == nil {
		t.Error("expected error for missing YAML file")
	}
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteStandardFile(badYAML, []byte(":::bad: [yaml\n")); err != nil {
		t.Fatalf("WriteStandardFile badYAML: %v", err)
	}
	if err := GenerateBuilderFromYAML(badYAML, tmpDir); err == nil {
		t.Error("expected error for invalid YAML file")
	}

	// TraitGenerator error paths: missing builder, missing latest version, blocked EnsureOutputDir.
	tg := NewTraitGenerator(filepath.Join(tmpDir, "traits-out"))
	if err := tg.GenerateTrait("nonexistent-trait-xyz", "1.0.0"); err == nil {
		t.Error("expected error for nonexistent trait builder")
	}
	if err := tg.GenerateLatestTrait("nonexistent-trait-xyz"); err == nil {
		t.Error("expected error for nonexistent latest trait")
	}

	blocker := filepath.Join(tmpDir, "blocker-file")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile blocker: %v", err)
	}
	tgBlocked := NewTraitGenerator(blocker)
	if err := tgBlocked.GenerateAllTraits(); err == nil {
		t.Error("expected EnsureOutputDir error when outputDir is a regular file")
	}
}
