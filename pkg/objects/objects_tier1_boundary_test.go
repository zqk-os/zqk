package objects

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type tier1StubSpecBuilder struct {
	ontology string
	version  string
	spec     *Spec
}

func (b *tier1StubSpecBuilder) Build() *Spec        { return b.spec }
func (b *tier1StubSpecBuilder) GetVersion() string  { return b.version }
func (b *tier1StubSpecBuilder) GetOntology() string { return b.ontology }

type tier1StubBuilderRegistry struct {
	builders map[string]map[string]SpecBuilderInterface
}

func (r *tier1StubBuilderRegistry) GetBuilder(ontology, version string) (SpecBuilderInterface, error) {
	vers, ok := r.builders[ontology]
	if !ok {
		return nil, errors.New("ontology not found")
	}
	b, ok := vers[version]
	if !ok {
		return nil, errors.New("version not found")
	}
	return b, nil
}

func (r *tier1StubBuilderRegistry) GetLatestVersion(ontology string) (string, error) {
	vers, ok := r.builders[ontology]
	if !ok || len(vers) == 0 {
		return "", errors.New("no versions")
	}
	for v := range vers {
		return v, nil
	}
	return "", errors.New("no versions")
}

func (r *tier1StubBuilderRegistry) GetVersions(ontology string) []string {
	vers := r.builders[ontology]
	out := make([]string, 0, len(vers))
	for v := range vers {
		out = append(out, v)
	}
	return out
}

func TestObjectsTier1_KernelRefsAndPersonaRefsAndPriority(t *testing.T) {
	t.Parallel()

	// kernel_refs.go boundaries
	assert.False(t, FieldChecklistSecurityIsSensitive("public"))
	_, _, ok := KernelRefFieldPair("not_a_pointer")
	assert.False(t, ok)
	sing, plur, ok := KernelRefFieldPair("goal_ref")
	assert.True(t, ok)
	assert.Equal(t, "goal_ref", sing)
	assert.Equal(t, "goal_refs", plur)
	assert.Nil(t, KernelObjectRefIDs(map[string]any{"id": "1"}, "not_a_pointer"))

	var nilParsed *ParsedObject
	assert.Nil(t, nilParsed.typedRefList(FieldKeyGoalRefs))
	assert.Nil(t, nilParsed.KernelObjectRefIDs(FieldKeyGoalRefs))
	p := &ParsedObject{Raw: map[string]any{}}
	assert.Nil(t, p.typedRefList("unknown_refs"))
	assert.Nil(t, p.KernelObjectRefIDs("not_a_pointer"))
	_, ok = kernelRefFieldValue(nil, "goal_ref")
	assert.False(t, ok)
	v, ok := kernelRefFieldValue([]string{"GOAL-1"}, "goal_ref")
	assert.True(t, ok)
	assert.Equal(t, "GOAL-1", v)
	assert.False(t, refIDsContain([]string{"GOAL-1"}, "   "))

	// persona_skill_refs.go boundaries
	assert.Nil(t, CollectPersonaASKRefs(nil))
	refs := CollectPersonaASKRefs(map[string]any{
		FieldKeyAgentSkillRefs:    " ASK-1 , , OTHER-1 , ASK-1 ",
		FieldKeyRelatedObjectRefs: []any{"ASK-2", 42, "  "},
	})
	assert.Equal(t, []string{"ASK-1", "ASK-2"}, refs)
	assert.Nil(t, stringListField(map[string]any{"k": "   "}, "k"))
	assert.Equal(t, []string{"a"}, stringListField(map[string]any{"k": []string{" a ", ""}}, "k"))
	assert.Nil(t, stringListField(map[string]any{"k": 123}, "k"))

	// priority.go boundaries
	assert.False(t, IsLegitimatePriorityTier("BOGUS"))
	reqFromTier := map[string]any{FieldKeyPriorityTier: "high"}
	CoerceRequirementPriority(reqFromTier)
	assert.Equal(t, "p1", reqFromTier[FieldKeyPriority])

	reqNonString := map[string]any{FieldKeyPriority: 42}
	CoerceRequirementPriority(reqNonString)
	assert.Equal(t, 42, reqNonString[FieldKeyPriority])

	reqBlank := map[string]any{FieldKeyPriority: "   "}
	CoerceRequirementPriority(reqBlank)
	assert.Equal(t, "   ", reqBlank[FieldKeyPriority])

	assert.NoError(t, ValidatePriorityAndTier(nil))
	assert.Error(t, ValidatePriorityAndTier(map[string]any{FieldKeyPriorityTier: "INVALID"}))
}

func TestObjectsTier1_ParsedAndFieldVersioningAndFastInspect(t *testing.T) {
	t.Parallel()

	// parsed.go boundaries: target_kind, target_id, operation, severity + ToMap list fields
	raw := map[string]any{
		FieldKeyID:           "AUD-1",
		FieldKeyKind:         KindAuditEvent,
		FieldKeyTargetKind:   KindBacklogItem,
		FieldKeyTargetID:     "BLI-1",
		FieldKeyOperation:    "create",
		FieldKeySeverity:     "high",
		FieldKeyArtifacts:    []string{"art-1"},
		FieldKeyDependencies: []string{"dep-1"},
		FieldKeyStakeholders: []string{"stk-1"},
		FieldKeyQuestions:    []string{"q-1"},
	}
	parsed, err := ParseObject(raw)
	require.NoError(t, err)
	assert.Equal(t, KindBacklogItem, parsed.TargetKind)
	assert.Equal(t, "BLI-1", parsed.TargetID)
	assert.Equal(t, "create", parsed.Operation)
	assert.Equal(t, "high", parsed.Severity)
	roundTrip := parsed.ToMap()
	assert.Equal(t, []string{"art-1"}, roundTrip[FieldKeyArtifacts])
	assert.Equal(t, []string{"dep-1"}, roundTrip[FieldKeyDependencies])
	assert.Equal(t, []string{"stk-1"}, roundTrip[FieldKeyStakeholders])
	assert.Equal(t, []string{"q-1"}, roundTrip[FieldKeyQuestions])

	// field_versioning.go boundaries
	fdef := map[string]any{
		fieldVerKeyVersionInfo: map[string]any{
			fieldVerKeyDeletedAt: "2026-01-01T00:00:00Z",
			fieldVerKeyDeletedBy: "auditor",
		},
	}
	vi := GetFieldVersionInfo(fdef)
	assert.Equal(t, "2026-01-01T00:00:00Z", vi.DeletedAt)
	assert.Equal(t, "auditor", vi.DeletedBy)

	breaking, reasons := DetectBreakingChange(
		map[string]any{"traits": []any{"readable", "writable"}},
		map[string]any{"traits": []any{"readable"}},
	)
	assert.True(t, breaking)
	assert.NotEmpty(t, reasons)

	for _, bad := range []string{"1", "x.1", "1.x", "1.2.x"} {
		_, _, _, ok := parseSemVerCore(bad)
		assert.False(t, ok, bad)
	}
	assert.Equal(t, "not-semver", incrementMajorVersion("not-semver"))
	assert.Equal(t, "not-semver", incrementMinorVersion("not-semver"))

	// yaml_fast_inspect.go boundaries
	dir := t.TempDir()
	assert.Empty(t, ExtractPropertiesFromFile(filepath.Join(dir, "any.yaml")))

	smallPath := writeTempYAML(t, dir, "small.yaml", "\xef\xbb\xbfid: \"BOM-1\",\ntitle: bare")
	props := ExtractPropertiesFromFile(smallPath, "id", "missing_key")
	assert.Equal(t, "BOM-1", props["id"])
	assert.Equal(t, "", props["missing_key"])

	exact4K := strings.Repeat("#", defaultYAMLInspectReadLimit-10) + "\nid: X4096"
	exact4K = exact4K + strings.Repeat(" ", defaultYAMLInspectReadLimit-len(exact4K))
	exactPath := writeTempYAML(t, dir, "exact4k.yaml", exact4K)
	props4K := ExtractPropertiesFromFile(exactPath, "missing_prop")
	assert.Equal(t, "", props4K["missing_prop"])

	val, ok := parseLineValue([]byte("   "))
	assert.True(t, ok)
	assert.Equal(t, "", val)
	val, ok = parseLineValue([]byte("plain_eof"))
	assert.True(t, ok)
	assert.Equal(t, "plain_eof", val)
}

func TestObjectsTier1_SpecKindDraftHighVolumeAndFieldKeys(t *testing.T) {
	t.Parallel()

	specsDir := filepath.Join(t.TempDir(), "specs")
	writeTempYAML(t, specsDir, "base_object.yaml", "ontology: base_object\nfields:\n  id:\n    type: string\n")
	writeTempYAML(t, specsDir, "no_defaults_parent.yaml", "ontology: no_defaults_parent\nfields:\n  id:\n    type: string\n")
	loader := NewSpecLoader(specsDir)

	// Empty extendsName defaults to base_object; parent without schema_version/visibility/storage_profile triggers fallback branches.
	draftDefault, err := GenerateObjectSpecKindDraft(loader, "tier1_kind", "")
	require.NoError(t, err)
	assert.Contains(t, draftDefault, "extends: base_object")
	assert.Contains(t, draftDefault, "storage_profile is unset on the parent chain")

	_, err = GenerateObjectSpecKindDraft(loader, "tier1_kind", "nonexistent_parent")
	assert.Error(t, err)

	// High-volume kinds validation boundaries
	assert.NoError(t, validateHighVolumeKindsYAMLStructure(nil))
	assert.Error(t, validateHighVolumeKindsYAMLStructure(&highVolumeKindsYAML{
		Kinds: []struct {
			Kind    string `yaml:"kind"`
			Storage string `yaml:"storage"`
		}{{Kind: "  ", Storage: "stream"}},
	}))
	assert.NoError(t, ValidateHighVolumeStreamKindsMatchSpecIndex(nil, ""))

	hvRoot := t.TempDir()
	hvPath := filepath.Join(hvRoot, paths.ProcessInternalConfigsDir, paths.HighVolumeKindsConfigFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(hvPath)))
	require.NoError(t, fileutil.WriteSecureFile(hvPath, []byte("kinds:\n  - kind: missing_stream_kind\n    storage: stream\n")))
	assert.Error(t, ValidateHighVolumeStreamKindsMatchSpecIndex(nil, hvRoot))
	assert.Error(t, ValidateHighVolumeStreamKindsMatchSpecIndex(&SpecIndex{Kinds: map[string]SpecKindSummary{}}, hvRoot))

	require.NoError(t, fileutil.WriteSecureFile(hvPath, []byte(":\tinvalid: [yaml\n")))
	assert.Error(t, ValidateHighVolumeStreamKindsMatchSpecIndex(&SpecIndex{Kinds: map[string]SpecKindSummary{}}, hvRoot))

	// field_keys_generate.go boundaries
	assert.Equal(t, "FooBar", FieldKeyConstName("foo__bar"))
	_, err = BuildUnionFieldKeyNames(filepath.Join(t.TempDir(), "missing_specs"))
	assert.Error(t, err)
	_, err = GenerateFieldKeysGoSource(filepath.Join(t.TempDir(), "missing_specs"))
	assert.Error(t, err)
	_, err = FormatGeneratedGoSource([]byte("package broken {{{"))
	assert.Error(t, err)

	dupSpecsDir := filepath.Join(t.TempDir(), "dup_specs")
	writeTempYAML(t, dupSpecsDir, "dup_kind.yaml", "schema_version: \"2.0.0\"\nontology: dup_kind\nfields:\n  \"___\":\n    type: string\n  foo_bar:\n    type: string\n  foo__bar:\n    type: string\n")
	_, err = GenerateFieldKeysGoSource(dupSpecsDir)
	assert.Error(t, err)

	blankOnlySpecsDir := filepath.Join(t.TempDir(), "blank_field_specs")
	writeTempYAML(t, blankOnlySpecsDir, "blank_kind.yaml", "schema_version: \"2.0.0\"\nontology: blank_kind\nfields:\n  \"___\":\n    type: string\n  clean_name:\n    type: string\n")
	srcBytes, err := GenerateFieldKeysGoSource(blankOnlySpecsDir)
	require.NoError(t, err)
	assert.Contains(t, string(srcBytes), "FieldKeyCleanName")
}

func newTier1SpecLoaderFixture(t *testing.T) *SpecLoader {
	t.Helper()
	specsDir := filepath.Join(t.TempDir(), "specs")
	writeTempYAML(t, specsDir, "base_object.yaml", "schema_version: \"2.0.0\"\nontology: base_object\nfields:\n  id:\n    type: string\n")
	writeTempYAML(t, specsDir, "yaml_fallback.yaml", "schema_version: \"2.0.0\"\nontology: yaml_fallback\nextends: base_object\nfields:\n  title:\n    type: string\n")
	writeTempYAML(t, specsDir, "bad_profile.yaml", "schema_version: \"2.0.0\"\nontology: bad_profile\nstorage_profile: nonexistent_profile\nfields:\n  id:\n    type: string\n")
	writeTempYAML(t, specsDir, "bad_compose.yaml", "schema_version: \"2.0.0\"\nontology: bad_compose\ncomposes:\n  - missing_mixin_xyz\nfields:\n  id:\n    type: string\n")
	writeTempYAML(t, specsDir, "cycle_a.yaml", "schema_version: \"2.0.0\"\nontology: cycle_a\nextends: cycle_b\n")
	writeTempYAML(t, specsDir, "cycle_b.yaml", "schema_version: \"2.0.0\"\nontology: cycle_b\nextends: cycle_a\n")
	return NewSpecLoader(specsDir)
}

func TestObjectsTier1_SpecLoaderAndComposeBuilderRegistryBoundaries(t *testing.T) {
	t.Parallel()
	loader := newTier1SpecLoaderFixture(t)

	// resolveSpecFilePath and loadFieldReference edge guards
	assert.Equal(t, "", loader.resolveSpecFilePath(""))
	assert.Contains(t, loader.resolveSpecFilePath("nested/base_object.yaml"), "base_object.yaml")
	assert.Contains(t, loader.resolveSpecFilePath("yaml_fallback"), "yaml_fallback.yaml")
	assert.Nil(t, loader.loadFieldReference(""))
	assert.Nil(t, loader.loadFieldReference("nonexistent_field_ref_xyz"))

	// ValidateDependencyGraph and GetLoadOrder error paths
	nilDepLoader := &SpecLoader{dependencyGraph: NewSpecDependencyGraph(nil)}
	graphErrs := nilDepLoader.ValidateDependencyGraph()
	require.NotEmpty(t, graphErrs)
	assert.Equal(t, "build_error", graphErrs[0].Type)
	_, err := nilDepLoader.GetLoadOrder()
	assert.Error(t, err)
	_, err = loader.GetLoadOrder()
	assert.Error(t, err)

	// ValidateTraitContracts nil spec, non-map field, and unexpandable trait
	vErrs := loader.ValidateTraitContracts([]*Spec{
		nil,
		{
			Ontology:       "bad_traits_spec",
			ResolvedTraits: []string{"nonexistent_trait_tier1"},
			ResolvedFields: map[string]any{
				"raw_scalar": "not-a-map",
				"tagged":     map[string]any{"traits": []any{"readable"}},
			},
		},
	})
	assert.NotEmpty(t, vErrs)

	// mergeResolvedOverlay with nil dst.ResolvedFields
	dst := &Spec{}
	mergeResolvedOverlay(dst, &Spec{ResolvedFields: map[string]any{"f": "v"}})
	assert.Equal(t, "v", dst.ResolvedFields["f"])
}

func TestObjectsTier1_SpecLoaderBuilderRegistryAndInvalidProfile(t *testing.T) {
	t.Parallel()
	loader := newTier1SpecLoaderFixture(t)

	// Builder registry path for LoadSpecByVersion, resolveSpecInheritance (parent), and loadComposeMixin
	stubReg := &tier1StubBuilderRegistry{
		builders: map[string]map[string]SpecBuilderInterface{
			"parent_bldr": {
				"v1_0_0": &tier1StubSpecBuilder{
					ontology: "parent_bldr",
					version:  "v1_0_0",
					spec: &Spec{
						Ontology:       "parent_bldr",
						StorageProfile: "cas_entity",
						Fields:         map[string]any{"parent_field": map[string]any{"type": "string"}},
					},
				},
			},
			"mixin_bldr": {
				"v1_0_0": &tier1StubSpecBuilder{
					ontology: "mixin_bldr",
					version:  "v1_0_0",
					spec: &Spec{
						Ontology: "mixin_bldr",
						Fields:   map[string]any{"mixin_field": map[string]any{"type": "string"}},
					},
				},
			},
			"child_bldr": {
				"v1_0_0": &tier1StubSpecBuilder{
					ontology: "child_bldr",
					version:  "v1_0_0",
					spec: &Spec{
						Ontology: "child_bldr",
						Extends:  "parent_bldr",
						Composes: []string{"mixin_bldr"},
						Fields:   map[string]any{"child_field": map[string]any{"type": "string"}},
					},
				},
			},
		},
	}
	loader.SetBuilderRegistry(stubReg)

	resolved, err := loader.LoadSpecByVersion("child_bldr", "1.0.0")
	require.NoError(t, err)
	assert.Contains(t, resolved.ResolvedFields, "parent_field")
	assert.Contains(t, resolved.ResolvedFields, "mixin_field")
	assert.Contains(t, resolved.ResolvedFields, "child_field")

	// Fallback to YAML when ontology is missing from builder registry
	fb, err := loader.LoadSpecByVersion("yaml_fallback", "2.0.0")
	require.NoError(t, err)
	assert.Equal(t, "yaml_fallback", fb.Ontology)

	// Missing in both builder registry and YAML returns error
	_, err = loader.LoadSpecByVersion("completely_absent_kind", "2.0.0")
	assert.Error(t, err)

	// Invalid storage_profile and missing composed mixin fail closed
	_, err = loader.LoadSpecWithInheritance("bad_profile.yaml")
	assert.Error(t, err)
	_, err = loader.LoadSpecWithInheritance("bad_compose.yaml")
	assert.Error(t, err)
}

func TestObjectsTier1_InstanceTraitsNormalizeAndTraitRegistryBoundaries(t *testing.T) {
	t.Parallel()

	specsDir := filepath.Join(t.TempDir(), "specs")
	writeTempYAML(t, specsDir, "bad_trait_kind.yaml", "schema_version: \"2.0.0\"\nontology: bad_trait_kind\ntraits:\n  - unknown_spec_trait_xyz\n")
	writeTempYAML(t, specsDir, "good_kind.yaml", "schema_version: \"2.0.0\"\nontology: good_kind\ntraits:\n  - readable\n")
	loader := NewSpecLoader(specsDir)
	tr := NewTraitRegistry()

	// instance_traits_normalize.go boundaries
	var typedNilSlice []string
	objTypedNil := map[string]any{FieldKeyKind: "good_kind", "traits": typedNilSlice}
	MaybeStripRedundantTopLevelTraits(objTypedNil, loader, tr)
	assert.Contains(t, objTypedNil, "traits")

	objEmptyTraits := map[string]any{FieldKeyKind: "good_kind", "traits": []any{}}
	MaybeStripRedundantTopLevelTraits(objEmptyTraits, loader, tr)

	objNonSlice := map[string]any{FieldKeyKind: "good_kind", "traits": 123}
	MaybeStripRedundantTopLevelTraits(objNonSlice, loader, tr)

	objWithVersion := map[string]any{FieldKeyKind: "missing_kind_xyz", FieldKeySchemaVersion: "2.0.0", "traits": []string{"readable"}}
	MaybeStripRedundantTopLevelTraits(objWithVersion, loader, tr)

	objUnknownInstTrait := map[string]any{FieldKeyKind: "good_kind", "traits": []string{"unknown_inst_trait_xyz"}}
	MaybeStripRedundantTopLevelTraits(objUnknownInstTrait, loader, tr)

	objUnknownSpecTrait := map[string]any{FieldKeyKind: "bad_trait_kind", "traits": []string{"readable"}}
	MaybeStripRedundantTopLevelTraits(objUnknownSpecTrait, loader, tr)
}

func TestObjectsTier1_TraitRegistryValidationAndLoadingBoundaries(t *testing.T) {
	t.Parallel()

	// trait_registry.go boundaries on an isolated registry
	localTR := NewTraitRegistry()
	localTR.initOnce.Do(func() {})
	localTR.RegisterTrait(&TraitDefinition{Name: "field_only_t", FieldLevel: true, ObjectLevel: false})
	localTR.RegisterTrait(&TraitDefinition{Name: "conflict_a", ObjectLevel: true, Conflicts: []string{"conflict_b"}})
	localTR.RegisterTrait(&TraitDefinition{Name: "conflict_b", ObjectLevel: true})
	localTR.RegisterTrait(&TraitDefinition{Name: "grp_bad_inc", Category: "base-group", ObjectLevel: true, Includes: []string{"missing_inc"}})
	localTR.RegisterTrait(&TraitDefinition{Name: "grp_cyc_a", Category: "base-group", ObjectLevel: true, Includes: []string{"grp_cyc_b"}})
	localTR.RegisterTrait(&TraitDefinition{Name: "grp_cyc_b", Category: "base-group", ObjectLevel: true, Includes: []string{"grp_cyc_a"}})
	localTR.RegisterTrait(&TraitDefinition{Name: "parent_inc", ObjectLevel: true, Includes: []string{"", "conflict_b", "conflict_b"}})

	valErrs := localTR.ValidateTraits([]string{"field_only_t", "conflict_a", "conflict_b"}, "object")
	assert.NotEmpty(t, valErrs)

	assert.Empty(t, localTR.includeClosure(""))
	assert.Empty(t, localTR.includeClosure("unknown_t"))
	assert.True(t, localTR.includeClosure("parent_inc")["conflict_b"])

	redErrs := localTR.ValidateRedundantIncludes([]string{"", "parent_inc", " ", "conflict_b"})
	assert.Len(t, redErrs, 1)

	consErrs := localTR.ValidateTraitFieldConsistency([]string{"grp_bad_inc"}, []string{"field_only_t"}, "f")
	assert.NotEmpty(t, consErrs)

	_, err := localTR.ExpandTraitGroup("grp_bad_inc")
	assert.Error(t, err)
	cycExpanded, err := localTR.ExpandTraitGroup("grp_cyc_a")
	require.NoError(t, err)
	assert.Empty(t, cycExpanded)

	pres := localTR.traitPresence([]string{"grp_bad_inc"}, nil)
	assert.True(t, pres["grp_bad_inc"])

	// parseTraitFile and LoadTraitsFromDirectory boundaries
	traitsDir := t.TempDir()
	_, err = parseTraitFile(filepath.Join(traitsDir, "missing.yaml"))
	assert.Error(t, err)

	noName := writeTempYAML(t, traitsDir, "no_name.yaml", "description: missing name\n")
	_, err = parseTraitFile(noName)
	assert.Error(t, err)

	noDesc := writeTempYAML(t, traitsDir, "no_desc.yaml", "name: no_desc\n")
	_, err = parseTraitFile(noDesc)
	assert.Error(t, err)

	draftDir := filepath.Join(t.TempDir(), "traits_load")
	writeTempYAML(t, draftDir, "draft_trait.yaml", "name: draft_t\ndescription: skipped draft\nstatus: draft\n")
	writeTempYAML(t, draftDir, "active_trait.yaml", "name: active_t\ndescription: active default cat\nconfig:\n  \"\": ignored\n  key: val\n")
	loadTR := NewTraitRegistry()
	loadTR.initOnce.Do(func() {})
	require.NoError(t, loadTR.LoadTraitsFromDirectory(draftDir))
	def, err := loadTR.GetTrait("active_t")
	require.NoError(t, err)
	assert.Equal(t, "standard", def.Category)
	assert.Equal(t, "val", def.Config["key"])
	assert.False(t, loadTR.IsValidTrait("draft_t"))
}

func TestObjectsTier1_StatusCheckerLifecycleAndKindMappingsBoundaries(t *testing.T) {
	t.Parallel()

	// status_checker.go boundaries: nil loader fallback, unknown status, active without role
	scNil := NewStatusChecker(nil)
	scNil.IsPreliminary(KindBacklogItem, ObjectStatusExploring)
	require.NotNil(t, scNil.loader)
	scNil2 := NewStatusChecker(nil)
	scNil2.IsTerminal(KindBacklogItem, ObjectStatusComplete)
	require.NotNil(t, scNil2.loader)

	lcDir := filepath.Join(t.TempDir(), "lifecycles")
	writeTempYAML(t, lcDir, "base_object_lifecycle.yaml", "object_type: base_object\nstatuses:\n  - value: active\n    display: Active\n  - value: proposed\n    display: Proposed\n    origin: true\n    preliminary: true\n  - value: archived\n    display: Archived\n    archive: true\ntransitions:\n  - from: proposed\n    to: active\n")
	writeTempYAML(t, lcDir, "empty_statuses_lifecycle.yaml", "object_type: empty_statuses\nstatuses: []\n")

	ll := NewLifecycleLoader(lcDir)
	sc := NewStatusChecker(ll)
	assert.True(t, sc.IsActive("base_object", "active"))
	assert.False(t, sc.IsActive("base_object", "nonexistent_status"))

	// lifecycle_loader.go boundaries: empty statuses, repair park, normalize empty, missing dir errors
	allowed, err := ll.GetAllowedStatuses("empty_statuses")
	require.NoError(t, err)
	assert.Nil(t, allowed)
	forRole, err := ll.StatusesForRole("empty_statuses", LifecycleRoleShovelReady)
	require.NoError(t, err)
	assert.Nil(t, forRole)

	assert.False(t, IsRepairParkStatus("active"))
	valid, err := ll.IsValidTransition("base_object", "illegal_from", "active")
	assert.False(t, valid)
	assert.Error(t, err)

	normEmpty, err := ll.NormalizeStatusForKind("base_object", "")
	require.NoError(t, err)
	assert.Equal(t, "", normEmpty)

	// Missing lifecycle dir triggers error branches across LifecycleLoader & StatusChecker
	badLC := NewLifecycleLoader(filepath.Join(t.TempDir(), "no_such_lc_dir"))
	assert.False(t, NewStatusChecker(badLC).IsPreliminary("base_object", "active"))
	_, err = badLC.IsValidStatus("base_object", "active")
	assert.Error(t, err)
	_, err = badLC.GetAllowedStatuses("base_object")
	assert.Error(t, err)
	_, err = badLC.StatusesForRole("base_object", LifecycleRoleShovelReady)
	assert.Error(t, err)
	_, err = badLC.IsValidTransition("base_object", "proposed", "active")
	assert.Error(t, err)
	_, err = badLC.GetAllowedTransitions("base_object", "proposed")
	assert.Error(t, err)

	// doEnsureReady with sibling configs directory containing valid config YAML
	readyRoot := t.TempDir()
	readyLC := filepath.Join(readyRoot, "lifecycles")
	readyCfg := filepath.Join(readyRoot, filepath.Base(paths.ProcessInternalConfigsDir))
	writeTempYAML(t, readyLC, "base_object_lifecycle.yaml", "object_type: base_object\nstatuses:\n  - value: proposed\n    display: Proposed\n    origin: true\n")
	require.NoError(t, fileutil.MkdirAll(readyCfg, paths.DirPerm750))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(readyCfg, "sample.yaml"), []byte("key: val\n")))
	readyLoader := NewLifecycleLoader(readyLC)
	assert.NoError(t, readyLoader.EnsureReady(context.Background()))

	// kind_mappings_config.go boundaries: backend merge with MultiKindDirs, legacy fallbacks
	cfg := &KindMappingsConfig{
		currentBackend:  "graph",
		KindToDirectory: map[string]string{"legacy_k": "legacy_d"},
		DirectoryToKind: map[string]string{"legacy_d": "legacy_k"},
		MultiKindDirs:   map[string]MultiKindConfig{"legacy_multi": {DefaultKind: "lm_kind"}},
		Backends: map[string]BackendConfig{
			"default": {
				KindToDirectory: map[string]string{"def_k": "def_d"},
			},
			"graph": {
				KindToDirectory: map[string]string{"g_k": "g_d"},
				MultiKindDirs:   map[string]MultiKindConfig{"g_multi": {DefaultKind: "gm_kind"}},
			},
		},
	}
	assert.Equal(t, "g_d", cfg.GetDirectoryFromKind("g_k"))
	assert.Equal(t, "legacy_d", cfg.GetDirectoryFromKind("legacy_k"))
	dirExp, ok := cfg.ExplicitDirectoryFromKind("legacy_k")
	assert.True(t, ok)
	assert.Equal(t, "legacy_d", dirExp)
	assert.Equal(t, "lm_kind", cfg.GetKindFromDirectory("legacy_multi"))
	assert.Equal(t, "legacy_k", cfg.GetKindFromDirectory("legacy_d"))
	assert.Equal(t, "gm_kind", cfg.GetKindFromDirectory("g_multi"))
}

func TestObjectsTier1_DynamicKindMapperSpecIndexAndCacheBufferBoundaries(t *testing.T) {
	t.Parallel()

	// kind_mappings_dynamic.go boundaries
	root := t.TempDir()
	procDir := filepath.Join(root, "process")
	specsDir := filepath.Join(root, "specs")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "_internal"), paths.DirPerm750))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "custom_widgets"), paths.DirPerm750))
	writeTempYAML(t, specsDir, "custom_widget.yaml", "schema_version: \"2.0.0\"\n")

	dkm := NewDynamicKindMapper(procDir, specsDir)
	require.NoError(t, dkm.Initialize())
	// Already-initialized second doInitialize call hits alreadyInitialized == true
	require.NoError(t, dkm.doInitialize(time.Now(), GetKindMappingsMetrics()))
	// GetDirectoryFromKind returns cached entry for spec-only kind
	assert.Equal(t, "custom_widgets", dkm.GetDirectoryFromKind("custom_widget"))
	// Directory exists on disk for inferred name (unregistered kind)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "inferred_kinds"), paths.DirPerm750))
	assert.Equal(t, "inferred_kinds", dkm.GetDirectoryFromKind("inferred_kind"))

	// Unreadable processDir (regular file instead of dir) fails scanProcessDirectories
	fileAsDir := filepath.Join(root, "not_a_dir")
	require.NoError(t, fileutil.WriteSecureFile(fileAsDir, []byte("x")))
	dkmErr := NewDynamicKindMapper(fileAsDir, "")
	assert.Error(t, dkmErr.Initialize())
	assert.Equal(t, "", dkmErr.GetDirectoryFromKind("unknown_xyz"))
	assert.Equal(t, "", dkmErr.GetKindFromDirectory("unknown_xyz"))
	assert.Empty(t, dkmErr.GetAllKinds())

	// spec_index.go boundaries
	badSpecsDir := filepath.Join(t.TempDir(), "bad_specs")
	writeTempYAML(t, badSpecsDir, "no_ontology.yaml", "schema_version: \"2.0.0\"\nfields:\n  id:\n    type: string\n")
	idx, err := BuildSpecIndexFromSpecsDir(badSpecsDir)
	require.NoError(t, err)
	assert.Contains(t, idx.Kinds, "no_ontology")

	// WriteSpecIndex error paths (blocked parent dir, target is existing dir)
	blockingFile := filepath.Join(root, "block_parent")
	require.NoError(t, fileutil.WriteSecureFile(blockingFile, []byte("x")))
	assert.Error(t, WriteSpecIndex(filepath.Join(blockingFile, "idx.json"), idx))
	existingDir := filepath.Join(root, "idx_is_dir")
	require.NoError(t, fileutil.MkdirAll(existingDir, paths.DirPerm750))
	assert.Error(t, WriteSpecIndex(existingDir, idx))

	// BuildAndWriteMaterializedSpecIndex & RefreshMaterializedSpecIndex error paths
	_, err = BuildAndWriteMaterializedSpecIndex(filepath.Join(root, "missing_specs"), filepath.Join(root, "out.json"))
	assert.Error(t, err)
	_, err = BuildAndWriteMaterializedSpecIndex(badSpecsDir, existingDir)
	assert.Error(t, err)
	_, err = RefreshMaterializedSpecIndex(filepath.Join(root, "missing_proj"))
	assert.Error(t, err)

	// RefreshMaterializedSpecIndex failing ValidateHighVolumeStreamKindsMatchSpecIndex
	hvProj := t.TempDir()
	hvSpecs := filepath.Join(hvProj, paths.ProcessInternalObjectSpecsDir)
	writeTempYAML(t, hvSpecs, "simple_kind.yaml", "schema_version: \"2.0.0\"\nontology: simple_kind\nfields:\n  id:\n    type: string\n")
	hvCfg := filepath.Join(hvProj, paths.ProcessInternalConfigsDir, paths.HighVolumeKindsConfigFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(hvCfg)))
	require.NoError(t, fileutil.WriteSecureFile(hvCfg, []byte("kinds:\n  - kind: simple_kind\n    storage: stream\n")))
	_, err = RefreshMaterializedSpecIndex(hvProj)
	assert.Error(t, err)

	// hasTrait error fallback when trait name is unknown
	assert.False(t, hasTrait([]string{"unknown_trait_for_index"}, "filterable"))
}

func TestObjectsTier1_CacheBufferAndHybridProjectionBoundaries(t *testing.T) {
	t.Parallel()

	// SpecCacheUpdateBuffer: idle Enqueue timeout fallback and ctx cancellation exit
	buf := NewSpecCacheUpdateBuffer(1, 4, time.Hour)
	shard := &specShard{}
	buf.Enqueue(&CacheUpdate{Type: CacheUpdateSpec, Key: "k1", Value: "v1", Shard: shard})
	// workerActive is 0 and buffer is full -> 10ms timer fires and falls back to direct store
	buf.Enqueue(&CacheUpdate{Type: CacheUpdateSpec, Key: "k2", Value: "v2", Shard: shard})
	v2, ok := shard.cache.Load("k2")
	assert.True(t, ok)
	assert.Equal(t, "v2", v2)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	buf2 := NewSpecCacheUpdateBuffer(2, 1, 5*time.Millisecond)
	shard2 := &specShard{}
	buf2.Start(ctx)
	buf2.Enqueue(&CacheUpdate{Type: CacheUpdateSpec, Key: "ready", Value: "yes", Shard: shard2})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := shard2.cache.Load("ready"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cache worker to start")
		}
		runtime.Gosched()
	}
	cancel()
	exitTimer := time.NewTimer(5 * time.Second)
	defer exitTimer.Stop()
	select {
	case <-buf2.doneCh:
	case <-exitTimer.C:
		t.Fatal("timed out waiting for cache worker to exit on ctx cancel")
	}

	// projection_hybrid.go: MergeHybridMask with differing non-empty kinds, ProjectMapHybrid with ext bit
	merged := MergeHybridMask(
		HybridProjectionMask{Kind: KindGoal, Global: 1},
		HybridProjectionMask{Kind: KindBacklogItem, Global: 2},
	)
	assert.Equal(t, KindBacklogItem, merged.Kind)
	extMask := HybridMaskFromFields(KindBacklogItem, []string{FieldKeyPriorityTier})
	proj := ProjectMapHybrid(map[string]any{FieldKeyPriorityTier: "P1"}, extMask)
	assert.Equal(t, "P1", proj[FieldKeyPriorityTier])
}

func TestObjectsTier1_MapProjectionPromoteAndCloneBoundaries(t *testing.T) {
	t.Parallel()

	// map_projection.go boundaries
	assert.Nil(t, PickDotPaths(map[string]any{"a": 1}, []string{"  ", ""}))
	picked := PickDotPaths(map[string]any{"b": 2, "a": 1}, []string{"b", "a"})
	assert.Equal(t, map[string]any{"a": 1, "b": 2}, picked)
	_, ok := getDotPath(map[string]any{"a": 1}, nil)
	assert.False(t, ok)
	_, ok = getDotPath(map[string]any{"a": map[string]any{"b": "scalar"}}, []string{"a", "b", "c"})
	assert.False(t, ok)
	dstMap := map[string]any{}
	setDotPath(dstMap, nil, "ignored")
	assert.Empty(t, dstMap)

	// lifecycle_yaml_parse.go boundaries
	assert.NoError(t, FormatLifecycleYAMLIssues(nil))
	warnLifecycleYAMLIssues("test", nil)

	// lifecycle_promote.go boundaries: tie-break sort, self-loop skip, hop cap & visited skip
	lc := &Lifecycle{
		Statuses: []Status{
			{Value: "s10", Display: "S10"},
			{Value: "s9", Display: "S9"},
			{Value: "s8", Display: "S8"},
			{Value: "s7", Display: "S7"},
			{Value: "s6", Display: "S6"},
			{Value: "s5", Display: "S5"},
			{Value: "s4", Display: "S4"},
			{Value: "s3", Display: "S3"},
			{Value: "s2", Display: "S2"},
			{Value: "s1a", Display: "S1A"},
			{Value: "s1b", Display: "S1B"},
		},
		PercentComplete: PercentCompleteConfig{
			DefaultByStatus: map[string]any{
				"s10": 100, "s9": 90, "s8": 80, "s7": 70, "s6": 60,
				"s5": 50, "s4": 40, "s3": 30, "s2": 20, "s1a": 10, "s1b": 10,
			},
		},
		Transitions: []Transition{
			{From: "s10", To: "s10", Manual: true},
			{From: "s10", To: "s9", Manual: true},
			{From: "s9", To: "s8", Manual: true},
			{From: "s9", To: "s7", Manual: true},
			{From: "s8", To: "s7", Manual: true},
			{From: "s7", To: "s6", Manual: true},
			{From: "s6", To: "s5", Manual: true},
			{From: "s5", To: "s4", Manual: true},
			{From: "s4", To: "s3", Manual: true},
			{From: "s3", To: "s2", Manual: true},
			{From: "s2", To: "s1b", Manual: true},
			{From: "s2", To: "s1a", Manual: true},
		},
	}
	assert.Equal(t, []string{"s1a", "s1b"}, DemoteTransitionTargets(lc, "s2"))
	assert.NotEmpty(t, ReachableDemoteTargets(lc, "s10"))
	_, found := DemotePath(lc, "s10", "s1a")
	assert.True(t, found)
	_, found = DemotePath(lc, "s10", "unreachable_status")
	assert.False(t, found)

	// parsed_clone.go nil typed containers in deepCloneValue
	var nilStrMap map[string]string
	var nilAnyMap map[any]any
	var nilAnySlice []any
	var nilBytes []byte
	var nilMapSlice []map[string]any
	cloned := DeepCloneMap(map[string]any{
		"ms": nilStrMap,
		"ma": nilAnyMap,
		"sa": nilAnySlice,
		"b":  nilBytes,
		"sm": nilMapSlice,
	})
	assert.Nil(t, cloned["ms"])
	assert.Nil(t, cloned["ma"])
	assert.Nil(t, cloned["sa"])
	assert.Nil(t, cloned["b"])
	assert.Nil(t, cloned["sm"])
}
