package cli

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGenerateCommandBuilderFromYAMLBlocksTraversalAndBlankOutput(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "evil.yaml")
	if err := fileutil.WriteStandardFile(specPath, []byte("name: \"../../escaped\"\nshort: evil\n")); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	if err := GenerateCommandBuilderFromYAML(specPath, "   "); err == nil {
		t.Fatalf("expected error for blank outputDir")
	}

	outDir := filepath.Join(dir, "out")
	if err := GenerateCommandBuilderFromYAML(specPath, outDir); err == nil {
		t.Fatalf("expected error blocking path traversal commandName")
	}
}

func TestCodegenFlagInjectionArgsNilAndUTF8CamelCase(t *testing.T) {
	if got := generateArgsCode(nil); got != "cobra.NoArgs" {
		t.Fatalf("expected cobra.NoArgs for nil ArgsSpec, got %q", got)
	}

	// Malicious string defaults for typed flags must not inject Go code.
	boolCode := generateFlagCode(FlagSpec{Name: "force", Type: "bool", Default: "func() bool { panic(1) }()"})
	if strings.Contains(boolCode, "panic") || !strings.Contains(boolCode, "false") {
		t.Fatalf("expected safe false fallback for non-bool default, got %q", boolCode)
	}

	intCode := generateFlagCode(FlagSpec{Name: "count", Type: "int", Default: "os.Exit(1)"})
	if strings.Contains(intCode, "Exit") || !strings.Contains(intCode, ", 0, ") {
		t.Fatalf("expected safe 0 fallback for non-int default, got %q", intCode)
	}

	floatCode := generateFlagCode(FlagSpec{Name: "ratio", Type: "float64", Default: math.NaN()})
	if strings.Contains(floatCode, "NaN") || !strings.Contains(floatCode, ", 0, ") {
		t.Fatalf("expected safe 0 fallback for NaN float default, got %q", floatCode)
	}

	if got := toCamelCase("über_flag-name"); got != "ÜberFlagName" {
		t.Fatalf("expected UTF-8 safe camel case 'ÜberFlagName', got %q", got)
	}
}
