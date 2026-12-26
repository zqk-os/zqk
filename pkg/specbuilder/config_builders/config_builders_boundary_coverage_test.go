package config_builders

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestConfigGeneratorNilAndInvalidPathBoundaries(t *testing.T) {
	var nilGen *ConfigGenerator
	if err := nilGen.GenerateConfig("any", "v1_0_0"); err == nil {
		t.Fatal("expected error from nil ConfigGenerator")
	}

	uninitGen := &ConfigGenerator{outputDir: t.TempDir()}
	if err := uninitGen.GenerateConfig("any", "v1_0_0"); err == nil {
		t.Fatal("expected error from ConfigGenerator with nil registry")
	}

	reg := NewVersionedConfigBuilderRegistry()
	reg.Register(NewBaseConfigBuilder("../escape", "v1_0_0"))
	gen := &ConfigGenerator{registry: reg, outputDir: t.TempDir()}
	if err := gen.GenerateConfig("../escape", "v1_0_0"); err == nil {
		t.Fatal("expected safepath error for traversal filename")
	}
}

func TestGenerateBuilderFromYAMLBoundaryPaths(t *testing.T) {
	root := t.TempDir()

	if err := GenerateBuilderFromYAML(filepath.Join(root, "ignored.yaml"), "   "); err == nil {
		t.Fatal("expected error for blank output directory")
	}

	// Filename starting with digits produces unformattable Go type name,
	// exercising the format.Source fallback branch while still writing output.
	unformattableYAML := filepath.Join(root, "123-bad-name.yaml")
	if err := fileutil.WriteFile(unformattableYAML, []byte("name: demo\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write unformattable yaml: %v", err)
	}
	outDir := filepath.Join(root, "config_builders")
	if err := GenerateBuilderFromYAML(unformattableYAML, outDir); err != nil {
		t.Fatalf("GenerateBuilderFromYAML(unformattable) unexpected error: %v", err)
	}
	generatedPath := filepath.Join(root, defaultVersionPackage, "123-bad-name_builder.go")
	generated, err := fileutil.ReadFile(generatedPath)
	if err != nil {
		t.Fatalf("read generated fallback file: %v", err)
	}
	if !strings.Contains(string(generated), "123-bad-nameBuilder") {
		t.Fatalf("expected fallback generated code to contain type name, got:\n%s", string(generated))
	}

	// Pre-create a directory at the target file path so WriteFileAtomic fails cross-platform.
	blockedYAML := filepath.Join(root, "blocked_cfg.yaml")
	if err := fileutil.WriteFile(blockedYAML, []byte("name: blocked\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocked yaml: %v", err)
	}
	targetAsDir := filepath.Join(root, defaultVersionPackage, "blocked_cfg_builder.go")
	if err := fileutil.MkdirAll(targetAsDir, paths.DirPerm750); err != nil {
		t.Fatalf("mkdir target blocker: %v", err)
	}
	if err := GenerateBuilderFromYAML(blockedYAML, outDir); err == nil {
		t.Fatal("expected error when output file path is an existing directory")
	}
}

func TestCodegenFormatAndHelperBoundaries(t *testing.T) {
	if got := formatValue(false, 1, defaultVersionPackage, "sample_config"); got != "false" {
		t.Fatalf("formatValue(false) = %q, want false", got)
	}

	nonDefaultVersion := formatValue(
		map[string]any{"version": "2.0.0"},
		1,
		defaultVersionPackage,
		"sample_config",
	)
	if !strings.Contains(nonDefaultVersion, `"2.0.0"`) || strings.Contains(nonDefaultVersion, "ConfigYAMLVersionV1") {
		t.Fatalf("expected non-default version to stay quoted, got:\n%s", nonDefaultVersion)
	}

	type fallbackStruct struct{ N int }
	if got := formatValue(fallbackStruct{N: 7}, 1, defaultVersionPackage, "sample_config"); got != `"{7}"` {
		t.Fatalf("formatValue(unknown struct) = %q, want %q", got, `"{7}"`)
	}

	if got := toLowerCamelCase(""); got != "" {
		t.Fatalf("toLowerCamelCase(empty) = %q, want empty", got)
	}
	if got := toLowerCamelCase("paths_config"); got != "pathsConfig" {
		t.Fatalf("toLowerCamelCase(paths_config) = %q, want pathsConfig", got)
	}

	code, err := generateBuilderCode(
		map[string]any{
			"owner":   objects.DefaultSystemAccountID,
			"version": defaultConfigYAMLVersion,
		},
		"system_owner_config",
		defaultVersion,
		defaultVersionPackage,
		"spec/system_owner_config.yaml",
	)
	if err != nil {
		t.Fatalf("generateBuilderCode unexpected error: %v", err)
	}
	if !strings.Contains(code, `"github.com/zqk-os/zqk/pkg/objects"`) {
		t.Fatalf("expected objects import when objects constants are emitted, got:\n%s", code)
	}
}
