package profile_builders

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/paths"
	sbyaml "github.com/zqk-os/zqk/pkg/specbuilder/yaml"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupCodegenWorkspace(t *testing.T, withGoMod, validGoMod, withFieldKeys bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	outDir := filepath.Join(root, "pkg", "specbuilder", "profile_builders")
	if err := fileutil.MkdirAll(outDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir outDir: %v", err)
	}
	if withGoMod {
		content := "module github.com/zqk-os/zqk\n"
		if !validGoMod {
			content = "// empty go.mod without module directive\n"
		}
		if err := fileutil.WriteFile(filepath.Join(root, "go.mod"), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write go.mod: %v", err)
		}
	}
	if withFieldKeys {
		objectsDir := filepath.Join(root, "pkg", "objects")
		if err := fileutil.MkdirAll(objectsDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir objectsDir: %v", err)
		}
		fieldKeysSrc := "package objects\n\nconst (\n\tFieldKeyEnabled = \"enabled\"\n)\n"
		if err := fileutil.WriteFile(filepath.Join(objectsDir, "field_keys.go"), []byte(fieldKeysSrc), paths.FilePerm644); err != nil {
			t.Fatalf("write field_keys.go: %v", err)
		}
	}
	return root, outDir
}

func TestGenerateBuilderFromYAML_BoundaryAndErrorPaths(t *testing.T) {
	t.Parallel()

	t.Run("missing YAML file returns read error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, true)
		err := GenerateBuilderFromYAML(filepath.Join(root, "missing.yaml"), outDir)
		if err == nil || !strings.Contains(err.Error(), "failed to read YAML file") {
			t.Fatalf("expected read error, got %v", err)
		}
	})

	t.Run("invalid YAML returns parse error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, true)
		yamlPath := filepath.Join(root, "broken.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("metadata:\n  - [\ninvalid"), paths.FilePerm644); err != nil {
			t.Fatalf("write invalid yaml: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "failed to parse YAML") {
			t.Fatalf("expected parse error, got %v", err)
		}
	})

	t.Run("version directory blocked by file returns mkdir error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, true)
		yamlPath := filepath.Join(root, "valid.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\nkind: profile\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		blocker := filepath.Join(filepath.Dir(outDir), defaultVersionPackage)
		if err := fileutil.WriteFile(blocker, []byte("blocker"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "failed to create version directory") {
			t.Fatalf("expected version dir error, got %v", err)
		}
	})

	t.Run("missing go.mod returns module root error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, false, false, false)
		yamlPath := filepath.Join(root, "valid.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "module root for codegen") {
			t.Fatalf("expected module root error, got %v", err)
		}
	})

	t.Run("invalid go.mod returns module import path error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, false, false)
		yamlPath := filepath.Join(root, "valid.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "module import path") {
			t.Fatalf("expected module import path error, got %v", err)
		}
	})

	t.Run("missing field_keys.go returns field keys error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, false)
		yamlPath := filepath.Join(root, "valid.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "field keys for codegen") {
			t.Fatalf("expected field keys error, got %v", err)
		}
	})

	t.Run("traversal profile name returns safepath error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, true)
		yamlPath := filepath.Join(root, "evil.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\nmetadata:\n  name: \"../../escaped\"\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "invalid output file path") {
			t.Fatalf("expected safepath error, got %v", err)
		}
	})

	t.Run("unformattable generated code falls back to raw output and respects filename fallback", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, true)
		yamlPath := filepath.Join(root, "bad-ident!.yml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\nkind: profile\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		if err := GenerateBuilderFromYAML(yamlPath, outDir); err != nil {
			t.Fatalf("expected unformatted fallback write to succeed, got %v", err)
		}
		outFile := filepath.Join(filepath.Dir(outDir), defaultVersionPackage, "bad-ident!_builder.go")
		data, err := fileutil.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read generated fallback file: %v", err)
		}
		if !strings.Contains(string(data), "type Bad-ident!Builder struct") {
			t.Fatalf("expected unformatted type declaration, got:\n%s", string(data))
		}
	})

	t.Run("output target blocked by directory returns write error", func(t *testing.T) {
		t.Parallel()
		root, outDir := setupCodegenWorkspace(t, true, true, true)
		yamlPath := filepath.Join(root, "conflict.yaml")
		if err := fileutil.WriteFile(yamlPath, []byte("schema_version: \"1.0.0\"\nmetadata:\n  name: conflict\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		conflictDir := filepath.Join(filepath.Dir(outDir), defaultVersionPackage, "conflict_builder.go")
		if err := fileutil.MkdirAll(conflictDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir conflict target: %v", err)
		}
		err := GenerateBuilderFromYAML(yamlPath, outDir)
		if err == nil || !strings.Contains(err.Error(), "failed to write output file") {
			t.Fatalf("expected write output file error, got %v", err)
		}
	})
}

func TestCodegenHelpers_BoundaryBranches(t *testing.T) {
	t.Parallel()

	t.Run("specUsesFieldKeyLiterals recurses through nested maps", func(t *testing.T) {
		t.Parallel()
		wireToConst := map[string]string{"enabled": "FieldKeyEnabled"}
		nested := map[string]any{
			"outer": map[string]any{
				"enabled": false,
			},
		}
		if !specUsesFieldKeyLiterals(nested, wireToConst) {
			t.Fatal("expected nested map field key match to return true")
		}
	})

	t.Run("resolveProfileTypeConst covers all known and fallback types", func(t *testing.T) {
		t.Parallel()
		cases := map[config.ProfileType]string{
			config.ProfileTypeCLIContext:        "ProfileTypeCLIContext",
			config.ProfileTypeMetricsSampler:    "ProfileTypeMetricsSampler",
			config.ProfileTypeTransceiverRouter: "ProfileTypeTransceiverRouter",
			config.ProfileType("custom_worker"): "ProfileTypeCustomworker",
		}
		for in, want := range cases {
			if got := resolveProfileTypeConst(in); got != want {
				t.Errorf("resolveProfileTypeConst(%q) = %q, want %q", in, got, want)
			}
		}
	})

	t.Run("formatValueWithFieldKeys covers false bool and unknown fallback type", func(t *testing.T) {
		t.Parallel()
		type customStruct struct{ ID int }
		if got := formatValueWithFieldKeys(false, 0, nil); got != "false" {
			t.Fatalf("expected false, got %q", got)
		}
		if got := formatValueWithFieldKeys(customStruct{ID: 7}, 0, nil); got != `"{7}"` {
			t.Fatalf("expected fallback quoted string, got %q", got)
		}
	})

	t.Run("writeProfileConstructor includes Extends when non-empty and non-null", func(t *testing.T) {
		t.Parallel()
		profile := &config.UnifiedProfile{
			SchemaVersion: DefaultProfileSchemaVersion,
			Kind:          "profile",
			Type:          config.ProfileTypeCLIContext,
			Metadata: config.ProfileMetadata{
				Name:        "child_profile",
				Extends:     "base_profile",
				Description: "line1\n\"quoted\"",
			},
		}
		code, err := generateBuilderCode(profile, "child_profile", defaultVersion, defaultVersionPackage, nil, "github.com/zqk-os/zqk", "profile_builders")
		if err != nil {
			t.Fatalf("generateBuilderCode failed: %v", err)
		}
		if !strings.Contains(code, `Extends: "base_profile"`) {
			t.Fatalf("expected Extends in generated code:\n%s", code)
		}
		if !strings.Contains(code, "SetSchemaVersion(SchemaVersionV1)") {
			t.Fatalf("expected SchemaVersionV1 constant in generated code:\n%s", code)
		}
	})
}

func TestProfileGenerator_BoundaryAndErrorPaths(t *testing.T) {
	t.Parallel()

	t.Run("uninitialized generator returns error", func(t *testing.T) {
		t.Parallel()
		var nilGen *ProfileGenerator
		if err := nilGen.GenerateProfile("x", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil generator")
		}
		zeroGen := &ProfileGenerator{}
		if err := zeroGen.GenerateProfile("x", "v1_0_0"); err == nil {
			t.Fatal("expected error for zero generator")
		}
	})

	t.Run("missing builder and latest version return errors", func(t *testing.T) {
		t.Parallel()
		gen := &ProfileGenerator{
			registry:  NewVersionedProfileBuilderRegistry(),
			outputDir: t.TempDir(),
			writer:    sbyaml.NewYAMLWriter[*config.UnifiedProfile](),
		}
		if err := gen.GenerateProfile("missing", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "failed to get builder") {
			t.Fatalf("expected missing builder error, got %v", err)
		}
		if err := gen.GenerateLatestProfile("missing"); err == nil || !strings.Contains(err.Error(), "failed to get latest version") {
			t.Fatalf("expected missing latest version error, got %v", err)
		}
	})

	t.Run("invalid profile output path and write error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		reg := NewVersionedProfileBuilderRegistry()
		reg.Register(&dummyProfileBuilder{
			name:    "../escape",
			version: "v1_0_0",
			profile: &config.UnifiedProfile{Kind: "profile"},
		})
		reg.Register(&dummyProfileBuilder{
			name:    "dir_conflict",
			version: "v1_0_0",
			profile: &config.UnifiedProfile{Kind: "profile"},
		})
		gen := &ProfileGenerator{
			registry:  reg,
			outputDir: dir,
			writer:    sbyaml.NewYAMLWriter[*config.UnifiedProfile](),
		}
		if err := gen.GenerateProfile("../escape", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "invalid profile output path") {
			t.Fatalf("expected safepath error, got %v", err)
		}
		if err := fileutil.MkdirAll(filepath.Join(dir, "dir_conflict.yaml"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir conflict path: %v", err)
		}
		if err := gen.GenerateProfile("dir_conflict", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "failed to write profile file") {
			t.Fatalf("expected write error, got %v", err)
		}
	})

	t.Run("GenerateAllProfiles propagates EnsureOutputDir and per-profile errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		blockerFile := filepath.Join(dir, "file_blocker")
		if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker: %v", err)
		}

		badDirGen := &ProfileGenerator{
			registry:  NewVersionedProfileBuilderRegistry(),
			outputDir: filepath.Join(blockerFile, "child"),
			writer:    sbyaml.NewYAMLWriter[*config.UnifiedProfile](),
		}
		if err := badDirGen.GenerateAllProfiles(); err == nil || !strings.Contains(err.Error(), "failed to ensure output directory") {
			t.Fatalf("expected EnsureOutputDir error, got %v", err)
		}

		badBuilderReg := NewVersionedProfileBuilderRegistry()
		badBuilderReg.Register(&dummyProfileBuilder{
			name:    "../bad_profile",
			version: "v1_0_0",
			profile: &config.UnifiedProfile{Kind: "profile"},
		})
		badProfileGen := &ProfileGenerator{
			registry:  badBuilderReg,
			outputDir: filepath.Join(dir, "profiles_out"),
			writer:    sbyaml.NewYAMLWriter[*config.UnifiedProfile](),
		}
		if err := badProfileGen.GenerateAllProfiles(); err == nil || !strings.Contains(err.Error(), "failed to generate profile") {
			t.Fatalf("expected GenerateAllProfiles worker error, got %v", err)
		}
	})
}
