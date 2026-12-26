package instance_builders

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingInstanceYAMLMarshaler struct{}

func (failingInstanceYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("instance yaml marshal failure")
}

func TestBaseInstanceBuilder_WriteErrorPaths(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker_file")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	b := NewBaseInstanceBuilder("widget", "1.0.0", []string{"id", "title"}, nil)
	inst := map[string]any{"id": "W-1", "title": "hello"}

	if err := b.WriteToYAML(inst, filepath.Join(blocker, "nested", "out.yaml")); err == nil {
		t.Fatal("expected WriteToYAML MkdirAll error")
	}
	if err := b.WriteToYAML(map[string]any{"bad": failingInstanceYAMLMarshaler{}}, filepath.Join(dir, "bad.yaml")); err == nil {
		t.Fatal("expected WriteToYAML marshal error")
	}
	if err := b.WriteToYAML(inst, dir); err == nil {
		t.Fatal("expected WriteToYAML WriteFileAtomic error when target is a directory")
	}

	if err := b.WriteToSequence(inst, filepath.Join(blocker, "nested", "out.seq")); err == nil {
		t.Fatal("expected WriteToSequence MkdirAll error")
	}
	if err := b.WriteToSequence(inst, dir); err == nil {
		t.Fatal("expected WriteToSequence WriteFileAtomic error when target is a directory")
	}
}

func TestInstanceGenerator_HappyAndErrorPaths(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	uninit := &InstanceGenerator{outputDir: dir}
	if err := uninit.GenerateInstance("goal", "GOAL-1", "1.0.0"); err == nil {
		t.Fatal("expected error for InstanceGenerator with nil writer")
	}

	gen := NewInstanceGenerator(dir)
	if err := gen.GenerateInstance("goal", "", "1.0.0"); err == nil {
		t.Fatal("expected Build error when id is empty")
	}
	if err := gen.GenerateInstance("goal", "GOAL-OK-1", "1.0.0"); err != nil {
		t.Fatalf("GenerateInstance happy path failed: %v", err)
	}
	if !fileutil.Exists(filepath.Join(dir, "GOAL-OK-1.yaml")) {
		t.Fatal("expected GOAL-OK-1.yaml to be written")
	}

	targetDir := filepath.Join(dir, "GOAL-DIR-1.yaml")
	if err := fileutil.MkdirAll(targetDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir targetDir: %v", err)
	}
	if err := gen.GenerateInstance("goal", "GOAL-DIR-1", "1.0.0"); err == nil {
		t.Fatal("expected WriteToFile error when target yaml path is a directory")
	}

	if err := gen.GenerateLatestInstance("nonexistent_kind_plan313", "X-1"); err == nil {
		t.Fatal("expected GenerateLatestInstance error for unknown kind")
	}
	if err := gen.GenerateLatestInstance("goal", "GOAL-LATEST-1"); err != nil {
		t.Fatalf("GenerateLatestInstance happy path failed: %v", err)
	}
	if ver, err := SchemaVersionForKind("goal"); err != nil || ver == "" {
		t.Fatalf("SchemaVersionForKind(goal) = (%q, %v)", ver, err)
	}
}

func TestInterfaces_SemverParsingAndVersionComparisons(t *testing.T) {
	t.Parallel()

	maj, min, pat, ok := parseSemver("v2_3_4")
	if !ok || maj != 2 || min != 3 || pat != 4 {
		t.Fatalf("parseSemver(v2_3_4) = (%d,%d,%d,%v)", maj, min, pat, ok)
	}
	if _, _, _, ok := parseSemver("not-a-semver"); ok {
		t.Fatal("expected parseSemver to reject non-semver string")
	}

	cases := []struct {
		v1, v2 string
		want   int
	}{
		{"1.1.0", "1.2.0", -1},
		{"1.3.0", "1.2.0", 1},
		{"1.2.1", "1.2.2", -1},
		{"1.2.3", "1.2.2", 1},
		{"v1.2.3", "1_2_3", 0},
		{"beta", "alpha", 1},
		{"alpha", "beta", -1},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.v1, tc.v2); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.v1, tc.v2, got, tc.want)
		}
	}
}

func TestRegistry_LazyGlobalInitialization(t *testing.T) {
	globalInstanceBuilderRegistryMu.Lock()
	orig := globalInstanceBuilderRegistry
	globalInstanceBuilderRegistryMu.Unlock()
	t.Cleanup(func() {
		globalInstanceBuilderRegistryMu.Lock()
		globalInstanceBuilderRegistry = orig
		globalInstanceBuilderRegistryMu.Unlock()
	})

	globalInstanceBuilderRegistryMu.Lock()
	globalInstanceBuilderRegistry = nil
	globalInstanceBuilderRegistryMu.Unlock()
	if reg := GetGlobalRegistry(); reg == nil {
		t.Fatal("GetGlobalRegistry must lazily initialize when nil")
	}

	globalInstanceBuilderRegistryMu.Lock()
	globalInstanceBuilderRegistry = nil
	globalInstanceBuilderRegistryMu.Unlock()
	SetSpecRegistry(nil)
	if reg := GetGlobalRegistry(); reg == nil {
		t.Fatal("SetSpecRegistry must lazily initialize when nil")
	}
}

func TestCodegen_FuncBodyBuilderAndFieldHelpers(t *testing.T) {
	t.Parallel()

	file := NewGoFile("sample.go")
	file.WithDefinitions().WithFunction("func sample(ok bool)", func(fn *goFuncBodyBuilder) {
		fn.Lines("x := 1", "y := 2").
			Block("for i := 0; i < 1; i++", func(b *goFuncBodyBuilder) {
				b.Line("_ = i")
			}).
			If("ok", func(b *goFuncBodyBuilder) {
				b.Line("_ = x")
			}).
			IfElse("ok",
				func(b *goFuncBodyBuilder) { b.Line("_ = x") },
				func(b *goFuncBodyBuilder) { b.Line("_ = y") },
			)
	})
	code := file.String()
	for _, want := range []string{"x := 1", "for i := 0; i < 1; i++", "if ok {", "} else {"} {
		if !strings.Contains(code, want) {
			t.Errorf("generated function missing %q:\n%s", want, code)
		}
	}

	if got := fieldKeyExpr("___"); got != `"___"` {
		t.Errorf("fieldKeyExpr fallback = %q", got)
	}
	if inferFieldType("not-a-map") != "any" || inferFieldType(map[string]any{}) != "any" {
		t.Error("inferFieldType fallback failed")
	}
	for yamlType, wantGo := range map[string]string{
		"string": "string", "integer": "int", "bool": "bool",
		"array": "[]string", "object": "map[string]any", "custom": "any",
	} {
		if got := inferFieldType(map[string]any{objects.FieldKeyType: yamlType}); got != wantGo {
			t.Errorf("inferFieldType(%q) = %q, want %q", yamlType, got, wantGo)
		}
	}
	if len(specFieldMap(nil)) != 0 {
		t.Error("specFieldMap(nil) must return empty map")
	}
	if got := toCamelCase("alpha__beta"); got != "AlphaBeta" {
		t.Errorf("toCamelCase = %q", got)
	}
	if isKernelModule([]byte("module example.com/other\n")) {
		t.Error("isKernelModule must return false for non-kernel module")
	}
	if moduleRelativeDir("../outside") || moduleRelativeDir("") {
		t.Error("moduleRelativeDir must reject parent traversal and empty")
	}
	root, ok := kernelModuleRoot()
	if !ok {
		t.Fatal("expected kernelModuleRoot")
	}
	absKernelTool := filepath.Join(root, "pkg", "specbuilder", "instance_builders")
	if got := EnumImportBase(absKernelTool); got != enumModuleBasePath {
		t.Errorf("EnumImportBase(absKernelTool) = %q, want %q", got, enumModuleBasePath)
	}
	if _, ok := moduleRelPath(root); ok {
		t.Error("moduleRelPath(moduleRoot) should return false for rel == '.'")
	}
}

func TestCodegen_GenerateInstanceBuilderFromSpecEdgeCases(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	// Spec without ontology or schema_version and with a "field" key that conflicts with base method.
	ymlSpec := filepath.Join(tmp, "plain_widget.yml")
	content := "fields:\n  field:\n    type: string\n  bad_def: 123\n  custom_flag:\n    type: boolean\n"
	if err := fileutil.WriteFile(ymlSpec, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write ymlSpec: %v", err)
	}
	toolDir := filepath.Join(tmp, "out1", "instance_builders")
	if err := GenerateInstanceBuilderFromSpec(ymlSpec, toolDir, ""); err != nil {
		t.Fatalf("GenerateInstanceBuilderFromSpec default version failed: %v", err)
	}
	genFile := filepath.Join(tmp, "out1", generatedInstancePackage, "plain_widget_instance_builder.go")
	if !fileutil.Exists(genFile) {
		t.Fatalf("expected generated builder at %s", genFile)
	}

	// Spec with schema_version set and empty schemaVersion argument.
	verSpec := filepath.Join(tmp, "ver_widget.yaml")
	if err := fileutil.WriteFile(verSpec, []byte("schema_version: \"2.5.0\"\nfields:\n  note:\n    type: string\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write verSpec: %v", err)
	}
	if err := GenerateInstanceBuilderFromSpec(verSpec, filepath.Join(tmp, "out2", "instance_builders"), ""); err != nil {
		t.Fatalf("GenerateInstanceBuilderFromSpec spec schema_version failed: %v", err)
	}

	// Missing spec fails via generateEnumsForSpec.
	if err := GenerateInstanceBuilderFromSpec(filepath.Join(tmp, "missing.yaml"), toolDir, "1.0.0"); err == nil {
		t.Fatal("expected error for missing spec file")
	}

	// File blocking bldr_instance_v1 lets enum codegen pass while triggering MkdirAll error for versionDir.
	blockerRoot := filepath.Join(tmp, "blk_inst")
	if err := fileutil.MkdirAll(blockerRoot, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir blockerRoot: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(blockerRoot, generatedInstancePackage), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := GenerateInstanceBuilderFromSpec(verSpec, filepath.Join(blockerRoot, "instance_builders"), "1.0.0"); err == nil {
		t.Fatal("expected MkdirAll error in GenerateInstanceBuilderFromSpec")
	}

	// Existing directory at target builder file triggers WriteFileAtomic error.
	dirTargetRoot := filepath.Join(tmp, "out3")
	dirTargetFile := filepath.Join(dirTargetRoot, generatedInstancePackage, "ver_widget_instance_builder.go")
	if err := fileutil.MkdirAll(dirTargetFile, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dirTargetFile: %v", err)
	}
	if err := GenerateInstanceBuilderFromSpec(verSpec, filepath.Join(dirTargetRoot, "instance_builders"), "1.0.0"); err == nil {
		t.Fatal("expected WriteFileAtomic error when output file is a directory")
	}
}

func TestEnumCodegen_ConsolidatedBaseFieldsAndStatusAliases(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"priority_tier", "source_type"} {
		owner, ok := consolidatedBaseObjectFieldOwner(DefaultInstanceBuilderToolDir, "base_object", field)
		if !ok || owner.TypeName == "" {
			t.Fatalf("expected consolidated base_object owner for %s, got %+v ok=%v", field, owner, ok)
		}
	}

	// Exercise collectEnumDefinitions consolidated base_object branch and skip branches.
	baseSpec := &objects.Spec{
		Ontology: "base_object",
		Fields: map[string]any{
			"bad_non_map": 42,
			"empty_enum": map[string]any{
				objects.FieldKeyType: enumCodegenFieldTypeEnum,
				enumCodegenFieldKeyValidation: map[string]any{
					enumCodegenFieldKeyEnum: []any{"", 99},
				},
			},
			"plane": map[string]any{
				objects.FieldKeyType: enumCodegenFieldTypeEnum,
				enumCodegenFieldKeyValidation: map[string]any{
					enumCodegenFieldKeyEnum: []any{"control", "data"},
				},
			},
		},
	}
	defs := collectEnumDefinitions(baseSpec, "base_object", map[string]string{}, nil, DefaultInstanceBuilderToolDir)
	if len(defs) == 0 {
		t.Fatal("expected enum definitions for base_object plane")
	}
	// Default lifecycle produces Status even for ontologies without field enums.
	fallbackDefs := collectEnumDefinitions(&objects.Spec{Ontology: "no_enums_plan313"}, "no_enums_plan313", map[string]string{}, nil, DefaultInstanceBuilderToolDir)
	if len(fallbackDefs) == 0 {
		t.Fatal("expected lifecycle fallback enum definition")
	}

	// Exercise sharedStatus default TypeName/ConstPrefix and findStatusAliasOwner fallback.
	stDef, ok := collectLifecycleStatusEnumSpec(&objects.Spec{Ontology: "goal"}, "goal", &sharedStatusPackage{
		Alias: "shared_goalse", ImportPkg: "example.com/shared", Values: map[string]struct{}{"planned": {}},
	}, DefaultInstanceBuilderToolDir)
	if !ok || stDef.AliasTypeName != enumCodegenTypeNameStatus || stDef.AliasConstPrefix != enumCodegenTypeNameStatus {
		t.Fatalf("unexpected sharedStatus defaults: %+v ok=%v", stDef, ok)
	}
	aliasDef, ok := collectLifecycleStatusEnumSpec(&objects.Spec{Ontology: "backlog_item", Extends: "goal"}, "backlog_item", nil, DefaultInstanceBuilderToolDir)
	if !ok || aliasDef.AliasPackage != "goal" {
		t.Fatalf("expected status alias owner goal, got %+v ok=%v", aliasDef, ok)
	}
	if owner, vals := findStatusAliasOwner(&objects.Spec{Ontology: "child", Extends: "auditable"}, "child"); owner != "auditable" || len(vals) == 0 {
		t.Fatalf("expected auditable status alias owner with statuses, got %q (%v)", owner, vals)
	}
	if vals := enumValuesForField("base_object", "id"); vals != nil {
		t.Fatalf("expected nil enum values for non-enum field id, got %v", vals)
	}

	// Exercise enumAliasImport localDir hit.
	tmp := t.TempDir()
	toolDir := filepath.Join(tmp, "instance_builders")
	if err := fileutil.MkdirAll(filepath.Join(EnumOutput(toolDir), "local_owner"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir local_owner: %v", err)
	}
	if got := enumAliasImport(toolDir, "local_owner"); !strings.HasSuffix(got, "/local_owner") {
		t.Errorf("enumAliasImport localDir = %q", got)
	}
}

func TestEnumCodegen_InheritanceErrorsAndOutputFaults(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	// Empty ontology filename ".yaml" fails ontology check.
	dotYAML := filepath.Join(tmp, ".yaml")
	if err := fileutil.WriteFile(dotYAML, []byte("schema_version: \"1.0.0\"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write .yaml: %v", err)
	}
	if err := generateEnumsForSpec(dotYAML, filepath.Join(tmp, "tool", "instance_builders")); err == nil {
		t.Fatal("expected error for empty ontology")
	}

	// Missing parent spec fails buildEnumOwnerMap.
	orphan := filepath.Join(tmp, "orphan.yaml")
	if err := fileutil.WriteFile(orphan, []byte("extends: nonexistent_parent_plan313\nfields:\n  bad: 1\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write orphan: %v", err)
	}
	if err := generateEnumsForSpec(orphan, filepath.Join(tmp, "tool", "instance_builders")); err == nil {
		t.Fatal("expected error for missing parent spec")
	}

	// Circular inheritance fails loadSpecInheritanceChain.
	cycA := filepath.Join(tmp, "cyc_a.yaml")
	cycB := filepath.Join(tmp, "cyc_b.yaml")
	if err := fileutil.WriteFile(cycA, []byte("extends: cyc_b\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write cyc_a: %v", err)
	}
	if err := fileutil.WriteFile(cycB, []byte("extends: cyc_a\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write cyc_b: %v", err)
	}
	if _, err := loadSpecInheritanceChain(cycA); err == nil || !strings.Contains(err.Error(), "circular") {
		t.Fatalf("expected circular inheritance error, got %v", err)
	}

	// Corrupt parent YAML fails loadSpecInheritanceChain.
	childBad := filepath.Join(tmp, "child_bad.yaml")
	badParent := filepath.Join(tmp, "bad_parent.yaml")
	if err := fileutil.WriteFile(childBad, []byte("ontology: child_bad\nextends: bad_parent\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write child_bad: %v", err)
	}
	if err := fileutil.WriteFile(badParent, []byte("ontology: [broken\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write bad_parent: %v", err)
	}
	if _, err := loadSpecInheritanceChain(childBad); err == nil {
		t.Fatal("expected parse error for corrupt parent spec")
	}

	// Output faults for enum file and shared status package.
	enumSpecPath := filepath.Join(tmp, "enum_out.yaml")
	enumYAML := "ontology: enum_out\nfields:\n  mode:\n    type: enum\n    validation:\n      enum: [fast, safe]\n"
	if err := fileutil.WriteFile(enumSpecPath, []byte(enumYAML), paths.FilePerm600); err != nil {
		t.Fatalf("write enum_out: %v", err)
	}
	blockerRoot := filepath.Join(tmp, "blk")
	if err := fileutil.MkdirAll(blockerRoot, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir blockerRoot: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(blockerRoot, generatedEnumPackage), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write enum root blocker: %v", err)
	}
	if err := generateEnumsForSpec(enumSpecPath, filepath.Join(blockerRoot, "instance_builders")); err == nil {
		t.Fatal("expected MkdirAll error when enum root is blocked by a file")
	}

	dirOutRoot := filepath.Join(tmp, "dirout")
	if err := fileutil.MkdirAll(filepath.Join(dirOutRoot, generatedEnumPackage, "enum_out", "enums_generated.go"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir enums_generated.go dir: %v", err)
	}
	if err := generateEnumsForSpec(enumSpecPath, filepath.Join(dirOutRoot, "instance_builders")); err == nil {
		t.Fatal("expected WriteFileAtomic error when enums_generated.go is a directory")
	}
}

func TestEnumCodegen_CollectDomainStatusesWalkAndNoKernelRoot(t *testing.T) {
	// Ensure global loaders initialize from the repository root before t.Chdir.
	if objects.GetGlobalSpecLoader() == nil {
		t.Fatal("expected non-nil global spec loader")
	}
	if lc, err := objects.GetGlobalLifecycleLoader().LoadLifecycle("goal"); err != nil || lc == nil {
		t.Fatalf("preload goal lifecycle: %v", err)
	}

	tmp := t.TempDir()
	t.Chdir(tmp)

	// Outside any go.mod tree, kernelModuleRoot returns false.
	if _, ok := kernelModuleRoot(); ok {
		t.Fatal("expected kernelModuleRoot() == false outside any go.mod")
	}

	specsDir := filepath.Join(tmp, "isolated_specs")
	if err := fileutil.MkdirAll(filepath.Join(specsDir, ".git"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(specsDir, "unreadable.yaml"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir unreadable.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "notes.txt"), []byte("ignore"), paths.FilePerm600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "corrupt.yaml"), []byte("ontology: [broken\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "goal.yaml"), []byte("schema_version: \"1.0.0\"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write goal.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "unknown_plan313.yaml"), []byte("ontology: unknown_plan313\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write unknown_plan313.yaml: %v", err)
	}

	if _, err := collectDomainStatuses(filepath.Join(specsDir, "goal.yaml"), "goals"); err != nil {
		t.Fatalf("collectDomainStatuses failed: %v", err)
	}
}

func TestEnumCodegen_EnsureSharedStatusPackageFaults(t *testing.T) {
	t.Parallel()

	root, ok := kernelModuleRoot()
	if !ok {
		t.Fatal("expected kernelModuleRoot")
	}
	goalSpec := filepath.Join(root, "packs", "work", "specs", "goal.yaml")
	tmp := t.TempDir()

	// File blocking bldr_enum_v1 triggers MkdirAll error in ensureDomainSharedStatusPackage.
	blkRoot := filepath.Join(tmp, "blk")
	if err := fileutil.MkdirAll(blkRoot, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir blkRoot: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(blkRoot, generatedEnumPackage), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := ensureDomainSharedStatusPackage(goalSpec, filepath.Join(blkRoot, "instance_builders"), "goal"); err == nil {
		t.Fatal("expected MkdirAll error in ensureDomainSharedStatusPackage")
	}
	if err := generateEnumsForSpec(goalSpec, filepath.Join(blkRoot, "instance_builders")); err == nil {
		t.Fatal("expected generateEnumsForSpec to propagate ensureDomainSharedStatusPackage error")
	}

	// Directory at status_enums_generated.go triggers WriteFileAtomic error.
	dirRoot := filepath.Join(tmp, "dir")
	target := filepath.Join(dirRoot, generatedEnumPackage, "shared_goals", "status_enums_generated.go")
	if err := fileutil.MkdirAll(target, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if _, err := ensureDomainSharedStatusPackage(goalSpec, filepath.Join(dirRoot, "instance_builders"), "goal"); err == nil {
		t.Fatal("expected WriteFileAtomic error in ensureDomainSharedStatusPackage")
	}
}
