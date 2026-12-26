package routing_builders

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRoutingRuleGenerator_ErrorBoundaries(t *testing.T) {
	t.Run("NilGeneratorAndNilRegistryFailClosed", func(t *testing.T) {
		var nilGen *RoutingRuleGenerator
		if err := nilGen.GenerateRoutingRules("rules", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil generator")
		}

		uninitGen := &RoutingRuleGenerator{outputDir: t.TempDir()}
		if err := uninitGen.GenerateRoutingRules("rules", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil registry")
		}
	})

	t.Run("MissingBuilderAndLatestVersionFailClosed", func(t *testing.T) {
		gen := &RoutingRuleGenerator{
			registry:  NewVersionedRoutingRuleBuilderRegistry(),
			outputDir: t.TempDir(),
		}
		if err := gen.GenerateRoutingRules("missing", "v1_0_0"); err == nil {
			t.Fatal("expected error for missing builder")
		}
		if err := gen.GenerateLatestRoutingRules("missing"); err == nil {
			t.Fatal("expected error for missing latest version")
		}
	})

	t.Run("BuilderBuildErrorFailsClosed", func(t *testing.T) {
		reg := NewVersionedRoutingRuleBuilderRegistry()
		reg.Register(&dummyRoutingRuleBuilder{
			fileName: "broken_rules",
			version:  "v1_0_0",
			err:      errors.New("injected build failure"),
		})
		gen := &RoutingRuleGenerator{
			registry:  reg,
			outputDir: t.TempDir(),
		}
		if err := gen.GenerateRoutingRules("broken_rules", "v1_0_0"); err == nil {
			t.Fatal("expected error when builder.Build fails")
		}
		if err := gen.GenerateAllRoutingRules(); err == nil {
			t.Fatal("expected GenerateAllRoutingRules error when registered builder fails")
		}
	})

	t.Run("PathTraversalFileNameFailsClosed", func(t *testing.T) {
		reg := NewVersionedRoutingRuleBuilderRegistry()
		reg.Register(&dummyRoutingRuleBuilder{
			fileName: "../escape",
			version:  "v1_0_0",
			data:     []byte("rules: []\n"),
		})
		gen := &RoutingRuleGenerator{
			registry:  reg,
			outputDir: t.TempDir(),
		}
		if err := gen.GenerateRoutingRules("../escape", "v1_0_0"); err == nil {
			t.Fatal("expected error for path-traversal routing rules filename")
		}
	})

	t.Run("WriteFileTargetIsDirectoryFailsClosed", func(t *testing.T) {
		outDir := t.TempDir()
		collideDir := filepath.Join(outDir, "dir_collision.yaml")
		if err := fileutil.MkdirAll(collideDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll collideDir: %v", err)
		}

		reg := NewVersionedRoutingRuleBuilderRegistry()
		reg.Register(&dummyRoutingRuleBuilder{
			fileName: "dir_collision",
			version:  "v1_0_0",
			data:     []byte("rules: []\n"),
		})
		gen := &RoutingRuleGenerator{
			registry:  reg,
			outputDir: outDir,
		}
		if err := gen.GenerateRoutingRules("dir_collision", "v1_0_0"); err == nil {
			t.Fatal("expected write error when output file target is a directory")
		}
	})

	t.Run("EnsureOutputDirBlockedByRegularFileFailsClosed", func(t *testing.T) {
		base := t.TempDir()
		blockerFile := filepath.Join(base, "blocker")
		if err := fileutil.WriteFile(blockerFile, []byte("not-a-dir"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile blocker: %v", err)
		}

		gen := &RoutingRuleGenerator{
			registry:  NewVersionedRoutingRuleBuilderRegistry(),
			outputDir: filepath.Join(blockerFile, "nested"),
		}
		if err := gen.GenerateAllRoutingRules(); err == nil {
			t.Fatal("expected error when EnsureOutputDir fails")
		}
	})
}

func TestGenerateBuilderFromYAML_ErrorAndFallbackBoundaries(t *testing.T) {
	t.Run("BlankOutputDirFailsClosed", func(t *testing.T) {
		if err := GenerateBuilderFromYAML("any.yaml", "   "); err == nil {
			t.Fatal("expected error for blank output directory")
		}
	})

	t.Run("MissingYAMLFileFailsClosed", func(t *testing.T) {
		tempDir := t.TempDir()
		if err := GenerateBuilderFromYAML(filepath.Join(tempDir, "missing.yaml"), tempDir); err == nil {
			t.Fatal("expected error for missing YAML file")
		}
	})

	t.Run("MalformedYAMLFileFailsClosed", func(t *testing.T) {
		tempDir := t.TempDir()
		badYAML := filepath.Join(tempDir, "malformed.yaml")
		if err := fileutil.WriteFile(badYAML, []byte("not_a_list: true\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile malformed.yaml: %v", err)
		}
		if err := GenerateBuilderFromYAML(badYAML, tempDir); err == nil {
			t.Fatal("expected error for non-sequence YAML")
		}
	})

	t.Run("VersionDirBlockedByRegularFileFailsClosed", func(t *testing.T) {
		tempDir := t.TempDir()
		yamlPath := filepath.Join(tempDir, "sample.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("- source: cli\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile sample.yaml: %v", err)
		}
		// Parent of outDir is tempDir, so versionDir is tempDir/bldr_routing_v1.
		// Placing a regular file there makes MkdirAll fail deterministically on all OSes.
		blocker := filepath.Join(tempDir, defaultVersionPackage)
		if err := fileutil.WriteFile(blocker, []byte("file-not-dir"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile blocker: %v", err)
		}
		outDir := filepath.Join(tempDir, "routing_builders")
		if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
			t.Fatal("expected error when version directory creation fails")
		}
	})

	t.Run("MissingModuleRootFailsClosed", func(t *testing.T) {
		tempDir := t.TempDir()
		yamlPath := filepath.Join(tempDir, "sample.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("- source: cli\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile sample.yaml: %v", err)
		}
		outDir := filepath.Join(tempDir, "pkg", "specbuilder", "routing_builders")
		if err := fileutil.MkdirAll(outDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll outDir: %v", err)
		}
		if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
			t.Fatal("expected error when go.mod is absent above outputDir")
		}
	})

	t.Run("InvalidGoModFailsClosed", func(t *testing.T) {
		tempDir := t.TempDir()
		yamlPath := filepath.Join(tempDir, "sample.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("- source: cli\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile sample.yaml: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("// empty go.mod without module line\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile go.mod: %v", err)
		}
		outDir := filepath.Join(tempDir, "pkg", "specbuilder", "routing_builders")
		if err := fileutil.MkdirAll(outDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll outDir: %v", err)
		}
		if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
			t.Fatal("expected error when go.mod lacks module import path")
		}
	})

	t.Run("MissingFieldKeysFailsClosed", func(t *testing.T) {
		tempDir := t.TempDir()
		yamlPath := filepath.Join(tempDir, "sample.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("- source: cli\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile sample.yaml: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("module github.com/zqk-os/zqk\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile go.mod: %v", err)
		}
		outDir := filepath.Join(tempDir, "pkg", "specbuilder", "routing_builders")
		if err := fileutil.MkdirAll(outDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll outDir: %v", err)
		}
		if err := GenerateBuilderFromYAML(yamlPath, outDir); err == nil {
			t.Fatal("expected error when pkg/objects/field_keys.go is missing")
		}
	})

	t.Run("FormatSourceFallbackAndWriteAtomicFailure", func(t *testing.T) {
		tempDir := t.TempDir()
		outDir := filepath.Join(tempDir, "pkg", "specbuilder", "routing_builders")
		if err := fileutil.MkdirAll(outDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll outDir: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("module github.com/zqk-os/zqk\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile go.mod: %v", err)
		}
		objectsDir := filepath.Join(tempDir, "pkg", "objects")
		if err := fileutil.MkdirAll(objectsDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll objectsDir: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(objectsDir, "field_keys.go"), []byte("package objects\n\nconst (\n\tFieldKeyStatus = \"status\"\n)\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile field_keys.go: %v", err)
		}

		// Hyphenated filename produces invalid Go identifier so format.Source falls back to unformatted code.
		invalidIdentYAML := filepath.Join(tempDir, "123-bad.yml")
		if err := fileutil.WriteFile(invalidIdentYAML, []byte("- source: cli\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile 123-bad.yml: %v", err)
		}
		if err := GenerateBuilderFromYAML(invalidIdentYAML, outDir); err != nil {
			t.Fatalf("expected fallback write to succeed when format.Source fails, got: %v", err)
		}
		generatedPath := filepath.Join(tempDir, "pkg", "specbuilder", defaultVersionPackage, "123-bad_builder.go")
		raw, err := fileutil.ReadFile(generatedPath)
		if err != nil {
			t.Fatalf("ReadFile generated fallback: %v", err)
		}
		if !strings.Contains(string(raw), "type 123-badBuilder struct") {
			t.Fatalf("expected unformatted fallback output, got:\n%s", string(raw))
		}

		// Pre-creating a non-empty directory at the target output path forces WriteFileAtomic rename to fail.
		collideYAML := filepath.Join(tempDir, "collide_target.yaml")
		if err := fileutil.WriteFile(collideYAML, []byte("- source: cli\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile collide_target.yaml: %v", err)
		}
		targetDir := filepath.Join(tempDir, "pkg", "specbuilder", defaultVersionPackage, "collide_target_builder.go")
		if err := fileutil.MkdirAll(targetDir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll targetDir: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(targetDir, "keep"), []byte("x"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile keep: %v", err)
		}
		if err := GenerateBuilderFromYAML(collideYAML, outDir); err == nil {
			t.Fatal("expected WriteFileAtomic error when output file target is a non-empty directory")
		}
	})
}

func TestRoutingCodegenHelpers_BoundaryBranches(t *testing.T) {
	wireToConst := map[string]string{
		"status": "FieldKeyStatus",
	}

	t.Run("NestedMapFieldKeyAndNonMatchingSlice", func(t *testing.T) {
		nested := map[string]any{
			"outer": map[string]any{
				"status": "ready",
			},
		}
		if !valueUsesFieldKeyLiterals(nested, wireToConst) {
			t.Fatal("expected true for field key nested inside child map")
		}
		if valueUsesFieldKeyLiterals([]any{"plain", map[string]any{"other": 1}}, wireToConst) {
			t.Fatal("expected false for slice without matching field key")
		}
	})

	t.Run("GenerateBuilderCodeEmptyRules", func(t *testing.T) {
		code, err := generateBuilderCode(nil, "empty_rules", "v1_0_0", "bldr_routing_v1", wireToConst, "github.com/zqk-os/zqk", "routing_builders")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(code, "addEmptyRulesRules") {
			t.Fatalf("expected no rules adder method for empty rules, got:\n%s", code)
		}
		if !strings.Contains(code, "return builder") {
			t.Fatalf("expected return builder in constructor, got:\n%s", code)
		}
	})

	t.Run("FormatValueFalseAndFallbackType", func(t *testing.T) {
		type customStruct struct {
			Value int
		}
		if got := formatValueWithFieldKeys(false, 0, wireToConst); got != "false" {
			t.Fatalf("expected \"false\", got %q", got)
		}
		if got := formatValueWithFieldKeys(customStruct{Value: 42}, 0, wireToConst); got != `"{42}"` {
			t.Fatalf("expected fallback string representation \"{42}\", got %q", got)
		}
	})

	t.Run("RegistryPatchAndMajorSemverOrdering", func(t *testing.T) {
		reg := NewVersionedRoutingRuleBuilderRegistry()
		reg.Register(NewBaseRoutingRuleBuilder("ver_rules", "v1_0_0"))
		reg.Register(NewBaseRoutingRuleBuilder("ver_rules", "v1_0_5"))
		reg.Register(NewBaseRoutingRuleBuilder("ver_rules", "v2_0_0"))
		reg.Register(NewBaseRoutingRuleBuilder("ver_rules", "v1_9_9"))

		latest, err := reg.GetLatestVersion("ver_rules")
		if err != nil {
			t.Fatalf("GetLatestVersion: %v", err)
		}
		if latest != "v2_0_0" {
			t.Fatalf("expected v2_0_0, got %s", latest)
		}
	})
}
