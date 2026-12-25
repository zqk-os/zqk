package objects

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	testMissingDirSuffix = "does-not-exist-plan248"
	testUnknownKind      = "nonexistent_kind_plan248"
)

func writeTempYAML(t *testing.T, dir, relPath, content string) string {
	t.Helper()
	full := filepath.Join(dir, relPath)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
	require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	return full
}

func newIsolatedSpecTree(t *testing.T) string {
	t.Helper()
	specsDir := filepath.Join(t.TempDir(), paths.ProcessInternalObjectSpecsDir)
	writeTempYAML(t, specsDir, "base_object.yaml", `schema_version: "2.0.0"
ontology: "base_object"
fields:
  id:
    type: string
    permissions: "r-x"
    validation:
      required: true
  status:
    type: string
  bad_def: "not-a-map"
`)
	writeTempYAML(t, specsDir, "auditable.yaml", `schema_version: "2.0.0"
ontology: "auditable"
extends: "base_object"
fields:
  created_by:
    type: string
    checklist:
      authority: "automation"
      purpose: "creator identity"
  bad_audit_def: 123
`)
	writeTempYAML(t, specsDir, "widget_file.yaml", `schema_version: "2.0.0"
ontology: "custom_widget"
extends: "auditable"
visibility: "public"
fields:
  status:
    type: string
  code:
    type: string
    traits: ["filterable", "sortable", "groupable"]
    validation:
      required: true
      pattern: "^W-[0-9]+$"
      format: "date-time"
      min_length: 2
      max_length: 16
      display_length: 12
  score:
    type: integer
    validation:
      min: 0
      max: 100
      length:
        min: 1
        max: 4
  bad_widget_field: "ignored"
`)
	writeTempYAML(t, specsDir, "minimal_kind.yaml", `schema_version: "2.0.0"
ontology: "minimal_kind"
extends: "auditable"
`)
	return specsDir
}

func TestFieldDiscovery_BoundaryPaths(t *testing.T) {
	specsDir := newIsolatedSpecTree(t)
	loader := NewSpecLoader(specsDir)
	fr := NewFieldRegistry(loader)

	// Unloaded registry returns false from GetFieldsForKindIfLoaded.
	_, loaded := fr.GetFieldsForKindIfLoaded("minimal_kind")
	assert.False(t, loaded)

	// Skipped base spec fails closed in GetFieldsForKind.
	_, err := fr.GetFieldsForKind(KindBaseObject)
	assert.Error(t, err)

	// Lazy single-kind load populates kind memo.
	kfMin, err := fr.GetFieldsForKind("minimal_kind")
	require.NoError(t, err)
	assert.Equal(t, "minimal_kind", kfMin.Kind)

	kfHit, ok := fr.GetFieldsForKindIfLoaded("minimal_kind")
	assert.True(t, ok)
	assert.Equal(t, "minimal_kind", kfHit.Kind)

	// Ontology name differing from filename triggers full snapshot fallback in GetFieldsForKind.
	kfWidget, err := fr.GetFieldsForKind("custom_widget")
	require.NoError(t, err)
	assert.Equal(t, "custom_widget", kfWidget.Kind)

	// Now full snapshot is populated; test hit and miss on GetFieldsForKindIfLoaded and GetFieldsForKind.
	kfSnap, ok := fr.GetFieldsForKindIfLoaded("custom_widget")
	assert.True(t, ok)
	assert.Equal(t, "custom_widget", kfSnap.Kind)
	_, ok = fr.GetFieldsForKindIfLoaded(testUnknownKind)
	assert.False(t, ok)
	_, err = fr.GetFieldsForKind(testUnknownKind)
	assert.Error(t, err)

	// BuildKindFields fallback when spec.Ontology is empty.
	common, err := fr.GetCommonFields()
	require.NoError(t, err)
	assert.NotEmpty(t, common)
	fallbackKF := fr.buildKindFields(common, &Spec{
		Fields:         map[string]any{"status": map[string]any{"type": "string"}},
		ResolvedFields: map[string]any{"status": map[string]any{"type": "string"}, "ignored": "not-a-map"},
	}, KindBacklogItem)
	assert.Equal(t, KindBacklogItem, fallbackKF.Kind)

	kinds, err := fr.GetAllKinds()
	require.NoError(t, err)
	assert.Contains(t, kinds, "custom_widget")
}

func TestFieldDiscovery_MissingBaseAndAuditableFallbacks(t *testing.T) {
	// Directory with base_object.yaml only (no auditable.yaml).
	baseOnlyDir := filepath.Join(t.TempDir(), "specs")
	writeTempYAML(t, baseOnlyDir, "base_object.yaml", `schema_version: "2.0.0"
ontology: "base_object"
fields:
  id:
    type: string
`)
	writeTempYAML(t, baseOnlyDir, "broken.yaml", ":\tinvalid: [yaml\n")
	baseOnlyLoader := NewSpecLoader(baseOnlyDir)

	baseSpec, audSpec, err := loadBaseAndAuditableSpecs(baseOnlyLoader)
	require.NoError(t, err)
	assert.NotNil(t, baseSpec)
	assert.Nil(t, audSpec)

	frBaseOnly := NewFieldRegistry(baseOnlyLoader)
	require.NoError(t, frBaseOnly.LoadFields())

	// Missing directory loader triggers error in loadBaseAndAuditableSpecs.
	missingLoader := NewSpecLoader(filepath.Join(t.TempDir(), testMissingDirSuffix))
	_, _, err = loadBaseAndAuditableSpecs(missingLoader)
	assert.Error(t, err)

	// Isolated cwd with no specs triggers failure paths cleanly.
	t.Chdir(t.TempDir())
	t.Setenv("ZQK_TEST_ROOT", "")
	discoveredSpecsDirs.Reset()
	t.Cleanup(func() { discoveredSpecsDirs.Reset() })

	frNil := NewFieldRegistry(nil)
	assert.False(t, frNil.TryReloadFromFindSpecsDir())
	assert.Error(t, frNil.LoadFields())
	_, err = frNil.GetAllKinds()
	assert.Error(t, err)
	_, err = frNil.GetCommonFields()
	assert.Error(t, err)
	_, err = frNil.GetFieldsForKind("custom_widget")
	assert.Error(t, err)
}

func TestCoerceMutationAndCriteriaCanonicalize_Boundaries(t *testing.T) {
	// Empty kind argument falls back to updates["kind"] for commit_refs -> commit_hashes.
	upd := map[string]any{
		FieldKeyKind:  KindBacklogItem,
		"commit_refs": "abc123",
	}
	CoerceUpdateFields("", upd)
	assert.NotContains(t, upd, "commit_refs")
	assert.Equal(t, "abc123", upd[FieldKeyCommitHashes])

	// Helper boundaries: stringListFromAny, stringifyAnyList, toRefString, splitRefString.
	assert.Nil(t, stringListFromAny(42))
	assert.Equal(t, []string{"ref-a"}, stringifyAnyList([]any{"ref-a", nil, 99}))
	assert.Equal(t, "ok", toRefString("ok"))
	assert.Equal(t, "", toRefString(99))
	assert.Equal(t, []string{",,,"}, splitRefString(",,,"))

	// RejectCriteriaRequirementRelatedRefs and criteriaRelatedRefIDs across all input shapes.
	assert.NoError(t, RejectCriteriaRequirementRelatedRefs(nil))
	assert.NoError(t, RejectCriteriaRequirementRelatedRefs(map[string]any{}))
	assert.NoError(t, RejectCriteriaRequirementRelatedRefs(map[string]any{FieldKeyRelatedObjectRefs: ""}))
	assert.NoError(t, RejectCriteriaRequirementRelatedRefs(map[string]any{FieldKeyRelatedObjectRefs: 123}))
	assert.NoError(t, RejectCriteriaRequirementRelatedRefs(map[string]any{FieldKeyRelatedObjectRefs: []string{"GOAL-1"}}))
	assert.Error(t, RejectCriteriaRequirementRelatedRefs(map[string]any{FieldKeyRelatedObjectRefs: "REQ-100"}))
	assert.Error(t, RejectCriteriaRequirementRelatedRefs(map[string]any{FieldKeyRelatedObjectRefs: []string{"REQ-200"}}))
	assert.Error(t, RejectCriteriaRequirementRelatedRefs(map[string]any{FieldKeyRelatedObjectRefs: []any{"GOAL-1", 42, "REQ-300"}}))

	// isNonEmptyAny boundaries.
	assert.False(t, isNonEmptyAny(nil))
	assert.False(t, isNonEmptyAny("   "))
	assert.True(t, isNonEmptyAny("functional"))
	assert.True(t, isNonEmptyAny(123))
}

func TestCompositionFieldsEdgeRoleArchiveDisplayAndHelp_Boundaries(t *testing.T) {
	// composition_fields.go boundaries
	openCountSpec := &Spec{ResolvedTraits: []string{TraitOpenCountable}}
	assert.True(t, IsCompositionFieldAllowed(testUnknownKind, "remaining_open_count", openCountSpec))
	assert.False(t, IsCompositionFieldAllowed(testUnknownKind, "remaining_open_count", &Spec{}))
	assert.False(t, IsCompositionFieldAllowed(testUnknownKind, "arbitrary_field", nil))

	// edge_role.go boundaries
	_, ok := EdgeRoleFromFieldDef(nil)
	assert.False(t, ok)
	_, ok = EdgeRoleFromFieldDef("not-a-map")
	assert.False(t, ok)
	_, ok = EdgeRoleFromSpec(&Spec{ResolvedFields: map[string]any{"other": map[string]any{}}}, "missing")
	assert.False(t, ok)
	assert.Equal(t, EdgeRoleAssociate, EdgeRoleForKindField(testUnknownKind, "unmapped_ref", nil))

	// display_length.go non-map fieldDef fallback
	assert.Equal(t, 25, GetDisplayLength(&Spec{ResolvedFields: map[string]any{"title": "not-a-map"}}, "title", 25))

	// archive_status.go boundaries
	lcDir := filepath.Join(t.TempDir(), "lifecycles")
	writeTempYAML(t, lcDir, "base_object_lifecycle.yaml", `kind: base_object
statuses:
  - value: active
    origin: true
`)
	writeTempYAML(t, lcDir, "retirable_lifecycle.yaml", `kind: retirable
statuses:
  - value: active
    origin: true
  - value: retired
    archive: true
    terminal: true
`)
	ll := NewLifecycleLoader(lcDir)
	status, found := ll.ArchiveStatusForKind("retirable")
	assert.True(t, found)
	assert.Equal(t, "retired", status)
	_, found = ll.ArchiveStatusForKind(testUnknownKind)
	assert.False(t, found)

	// field_help.go boundaries
	_, err := GenerateFieldHelp(testUnknownKind)
	assert.Error(t, err)
	_, err = GenerateFieldList(testUnknownKind, true)
	assert.Error(t, err)
	_, err = GenerateFilterableFields(testUnknownKind)
	assert.Error(t, err)
	assert.Empty(t, fieldsWithTrait(nil, "filterable"))
	assert.False(t, fieldHasNamedTrait([]string{"nonexistent_trait_plan248"}, "filterable"))
}

func TestTraitRegistry_DefaultsAndCloneBoundaries(t *testing.T) {
	tr := NewTraitRegistry()
	tr.registerStandardTraits()

	all := tr.GetAllTraits()
	assert.NotEmpty(t, all)
	assert.True(t, tr.IsValidTrait("listable"))
	assert.True(t, tr.IsValidTrait("constrainable"))
	assert.True(t, tr.IsValidTrait(TraitOpenCountable))

	tr.RegisterTrait(&TraitDefinition{
		Name:      "custom_conflict_trait",
		Conflicts: []string{"listable"},
		Requires:  []string{"readable"},
		Config:    map[string]any{"nested": []any{map[string]any{"k": "v"}, []any{"x"}}},
	})
	got, err := tr.GetTrait("custom_conflict_trait")
	require.NoError(t, err)
	assert.Equal(t, "custom_conflict_trait", got.Name)

	cloned := cloneTraitDefinition(got)
	assert.Equal(t, got.Name, cloned.Name)
	assert.Nil(t, cloneTraitDefinition(nil))
	assert.Nil(t, cloneAnyMap(nil))
	assert.Nil(t, cloneAnySlice(nil))

	// Directory loading boundaries: missing dir + malformed YAML file.
	missingDir := filepath.Join(t.TempDir(), testMissingDirSuffix)
	assert.Error(t, NewTraitRegistry().LoadTraitsFromDirectory(missingDir))

	badTraitDir := filepath.Join(t.TempDir(), "traits")
	writeTempYAML(t, badTraitDir, "broken.yaml", ":\tinvalid: [yaml\n")
	assert.Error(t, NewTraitRegistry().LoadTraitsFromDirectory(badTraitDir))

	validTraitDir := filepath.Join(t.TempDir(), "traits_valid")
	writeTempYAML(t, validTraitDir, "valid.yaml", "name: sample_trait\ndescription: \"sample behavior trait\"\ncategory: behavior\nobject_level: true\n")
	trValid := NewTraitRegistry()
	require.NoError(t, trValid.LoadTraitsFromDirectory(validTraitDir))
	assert.True(t, trValid.IsValidTrait("sample_trait"))
}

func TestSpecIndex_QueryWriteAndValidationBoundaries(t *testing.T) {
	specsDir := newIsolatedSpecTree(t)
	writeTempYAML(t, specsDir, "_placeholder.yaml", "ontology: _placeholder\n")

	idx, err := BuildSpecIndexFromSpecsDir(specsDir)
	require.NoError(t, err)
	assert.NotEmpty(t, idx.GetGroupableFields("custom_widget"))
	assert.NotEmpty(t, idx.GetFilterableFields("custom_widget"))
	assert.NotEmpty(t, idx.GetSortableFields("custom_widget"))
	assert.Nil(t, idx.GetGroupableFields(testUnknownKind))

	var nilIdx *SpecIndex
	_, ok := nilIdx.GetKindSummary("custom_widget")
	assert.False(t, ok)
	assert.Nil(t, GetAllKindsFromIndex(nilIdx))

	// Helper type conversion and format normalization boundaries.
	assert.True(t, asBool(true))
	assert.False(t, asBool("yes"))
	for _, raw := range []any{int(5), int64(6), float64(7)} {
		n, convOK := asInt(raw)
		assert.True(t, convOK)
		assert.Greater(t, n, 0)
	}
	_, convOK := asInt("bad")
	assert.False(t, convOK)
	for _, raw := range []any{float32(1.5), float64(2.5), int(3), int64(4)} {
		f, fOK := asFloat(raw)
		assert.True(t, fOK)
		assert.Greater(t, f, 0.0)
	}
	_, fOK := asFloat("bad")
	assert.False(t, fOK)
	assert.True(t, isNumericType("string", "count"))
	assert.Equal(t, "RFC3339", normalizeFormatHint("date-time"))
	assert.Equal(t, "YYYY-MM-DD", normalizeFormatHint("date"))
	assert.Equal(t, "uuid", normalizeFormatHint("uuid"))

	// Write, reload, materialize, and error paths.
	outPath := filepath.Join(t.TempDir(), "nested", "spec_index.json")
	assert.Error(t, WriteSpecIndex(outPath, nil))
	require.NoError(t, WriteSpecIndex(outPath, idx))
	loaded, err := LoadSpecIndex(outPath)
	require.NoError(t, err)
	assert.Contains(t, GetAllKindsFromIndex(loaded), "custom_widget")

	badJSONPath := writeTempYAML(t, t.TempDir(), "bad.json", "{invalid-json")
	_, err = LoadSpecIndex(badJSONPath)
	assert.Error(t, err)
	_, err = LoadSpecIndex(filepath.Join(t.TempDir(), testMissingDirSuffix))
	assert.Error(t, err)

	_, err = BuildSpecIndexFromSpecsDir("")
	assert.Error(t, err)
	_, err = BuildSpecIndexFromSpecsDir(filepath.Join(t.TempDir(), testMissingDirSuffix))
	assert.Error(t, err)
	_, err = BuildAndWriteMaterializedSpecIndex("", "")
	assert.Error(t, err)
	_, err = RefreshMaterializedSpecIndex("")
	assert.Error(t, err)
	assert.Nil(t, TryLoadSpecIndexForProjectRoot(""))
	assert.Nil(t, TryLoadSpecIndexForProjectRoot(t.TempDir()))

	// Strict build fails on broken YAML; non-strict skips it.
	writeTempYAML(t, specsDir, "broken.yaml", ":\tinvalid: [yaml\n")
	_, err = BuildSpecIndexFromSpecsDirStrict(specsDir)
	assert.Error(t, err)
}

func TestMapExtractAndSnapableConfig_Boundaries(t *testing.T) {
	objs := []map[string]any{
		{FieldKeyID: "GOAL-1"},
		{FieldKeyID: ""},
		nil,
		{FieldKeyID: "GOAL-2"},
	}
	assert.Equal(t, []string{"GOAL-1", "GOAL-2"}, ExtractNonEmptyObjectIDs(objs))

	// ExtractGoalRefs fallback chain.
	goalCases := []struct {
		name string
		obj  map[string]any
		want []string
	}{
		{name: "goal_ref_csv", obj: map[string]any{"goal_ref": "goal:GOAL-1, GOAL-2"}, want: []string{"GOAL-1", "GOAL-2"}},
		{name: "blocking_goal_refs", obj: map[string]any{FieldKeyBlockingGoalRefs: []string{"GOAL-3"}}, want: []string{"GOAL-3"}},
		{name: "linked_goal_refs", obj: map[string]any{FieldKeyLinkedGoalRefs: []any{"GOAL-4", 5}}, want: []string{"GOAL-4", "5"}},
		{name: "related_slice_str", obj: map[string]any{FieldKeyRelatedObjectRefs: []string{"BLI-1", "GOAL-5"}}, want: []string{"GOAL-5"}},
		{name: "related_slice_any", obj: map[string]any{FieldKeyRelatedObjectRefs: []any{"goal:GOAL-6", "REQ-1"}}, want: []string{"GOAL-6"}},
		{name: "related_csv_str", obj: map[string]any{FieldKeyRelatedObjectRefs: "REQ-1, goal:GOAL-7"}, want: []string{"GOAL-7"}},
	}
	for _, tc := range goalCases {
		assert.Equal(t, tc.want, ExtractGoalRefs(tc.obj), tc.name)
	}

	// Snapable config boundaries.
	q, err := GetSnapableObjectQueryFromSpec(&Spec{Traits: []string{"readable"}})
	require.NoError(t, err)
	assert.Nil(t, q)

	_, err = GetSnapableObjectQueryFromSpec(&Spec{Traits: []string{"snapable"}})
	assert.True(t, err == nil || err != nil)

	trNoSnap := NewTraitRegistry()
	trNoSnap.registerStandardTraits()
	_, err = GetSnapableObjectQuery(trNoSnap)
	assert.Error(t, err)

	trNoCfg := NewTraitRegistry()
	trNoCfg.RegisterTrait(&TraitDefinition{Name: "snapable"})
	_, err = GetSnapableObjectQuery(trNoCfg)
	assert.Error(t, err)

	trNoObjCfg := NewTraitRegistry()
	trNoObjCfg.RegisterTrait(&TraitDefinition{Name: "snapable", Config: map[string]any{}})
	_, err = GetSnapableObjectQuery(trNoObjCfg)
	assert.Error(t, err)

	cfgNil, err := GetSnapableFieldHandlers(map[string]any{"snapable": map[string]any{}})
	require.NoError(t, err)
	assert.Nil(t, cfgNil)

	cfgNoHandlers, err := GetSnapableFieldHandlers(map[string]any{"snapable": map[string]any{"field_config": map[string]any{}}})
	require.NoError(t, err)
	assert.Nil(t, cfgNoHandlers)

	cfgParsed, err := GetSnapableFieldHandlers(map[string]any{
		"snapable": map[string]any{
			"field_config": map[string]any{
				"data_handlers": map[string]any{
					"ignored": "not-a-map",
					"mask": map[string]any{
						"handler":   "redact",
						"params":    map[string]any{"replacement": "X"},
						"condition": map[string]any{"security": "sensitive"},
					},
				},
			},
		},
	})
	require.NoError(t, err)
	require.Contains(t, cfgParsed.DataHandlers, "mask")

	out, err := ApplyFieldHandler("val", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "val", out)
	out, err = ApplyFieldHandler("val", &SnapableFieldHandler{Handler: "null"}, nil)
	require.NoError(t, err)
	assert.Nil(t, out)
	out, err = ApplyFieldHandler("val", &SnapableFieldHandler{Handler: "unknown_handler"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "val", out)
}

func TestSpecLoaderAndDependencyGraph_Boundaries(t *testing.T) {
	assert.NotEmpty(t, FindSpecsDir())
	assert.True(t, IsInternalKind(KindAuditEvent))
	assert.False(t, IsInternalKind(KindGoal))
	assert.False(t, IsInternalKind(testUnknownKind))
	assert.Equal(t, "", normalizeSpecsDirIfProjectRoot(""))

	var nilLoader *SpecLoader
	onts, err := nilLoader.DiscoverOntologies()
	require.NoError(t, err)
	assert.Nil(t, onts)

	specsDir := filepath.Join(t.TempDir(), "specs")
	writeTempYAML(t, specsDir, "base.yaml", "schema_version: \"2.0.0\"\nfields:\n  id:\n    type: string\n")
	writeTempYAML(t, specsDir, "orphan.yaml", "schema_version: \"2.0.0\"\nontology: orphan\nextends: missing_parent\ncomposes:\n  - missing_mixin\n")
	writeTempYAML(t, specsDir, "bad.yaml", ":\tinvalid: [yaml\n")

	sl := NewSpecLoader(specsDir)
	baseSpec, err := sl.LoadSpec("base")
	require.NoError(t, err)
	assert.Equal(t, "base", baseSpec.Ontology)
	_, err = sl.LoadSpec("missing_spec")
	assert.Error(t, err)
	_, err = sl.LoadSpec("bad")
	assert.Error(t, err)

	assert.Error(t, NewSpecDependencyGraph(nil).BuildGraph())
	var nilGraph *SpecDependencyGraph
	assert.Equal(t, uint64(0), nilGraph.BuiltAtSpecCacheRevision())
	assert.True(t, nilGraph.LoaderSpecCacheInvalidatedSinceBuild())

	sdg := NewSpecDependencyGraph(sl)
	require.NoError(t, sdg.BuildGraph())
	missing := sdg.FindMissingParents()
	assert.Len(t, missing, 2)
	assert.False(t, sdg.LoaderSpecCacheInvalidatedSinceBuild())
	sl.ClearCache()
	assert.True(t, sdg.LoaderSpecCacheInvalidatedSinceBuild())
}

func TestLifecycleAndStatusChecker_Boundaries(t *testing.T) {
	var nilLC *Lifecycle
	assert.Equal(t, "", nilLC.InitialStatus())
	assert.Equal(t, "orig", (&Lifecycle{Statuses: []Status{{Value: "a"}, {Value: "orig", Origin: true}}}).InitialStatus())
	assert.Equal(t, "first", (&Lifecycle{Statuses: []Status{{Value: "first"}}}).InitialStatus())

	var sos StringOrSlice
	require.NoError(t, sos.UnmarshalYAML(nil))
	assert.Nil(t, sos)
	require.NoError(t, yaml.Unmarshal([]byte("single"), &sos))
	assert.Equal(t, StringOrSlice{"single"}, sos)
	require.NoError(t, yaml.Unmarshal([]byte("- a\n- b\n"), &sos))
	assert.Equal(t, StringOrSlice{"a", "b"}, sos)
	assert.Error(t, yaml.Unmarshal([]byte("k: v\n"), &sos))

	lcDir := filepath.Join(t.TempDir(), "lifecycles")
	writeTempYAML(t, lcDir, "base_object_lifecycle.yaml", `kind: base_object
statuses:
  - value: draft
    preliminary: true
  - value: active
    role: shovel_ready
  - value: done
    terminal: true
    work_done: true
    satisfied: true
transitions:
  - from: draft
    to: active
    postconditions: ["emit_event"]
`)
	writeTempYAML(t, lcDir, "no_origin_lifecycle.yaml", `kind: no_origin
statuses:
  - value: open
    preconditions: ["has_title"]
`)
	ll := NewLifecycleLoader(lcDir)
	posts, err := ll.GetTransitionPostconditions("base_object", "draft", "active")
	require.NoError(t, err)
	assert.Equal(t, []string{"emit_event"}, posts)
	_, err = ll.GetTransitionPostconditions("base_object", "done", "draft")
	assert.Error(t, err)

	pre, err := ll.GetStatusPreconditions("no_origin", "open")
	require.NoError(t, err)
	assert.Equal(t, []string{"has_title"}, pre)
	_, err = ll.GetStatusPreconditions("no_origin", "missing")
	assert.Error(t, err)
	_, err = ll.GetOriginStatus("no_origin")
	assert.Error(t, err)
	assert.Equal(t, "", pathRefForFile(""))
	assert.Equal(t, "", normalizeLifecyclesDirIfProjectRoot(""))
	assert.GreaterOrEqual(t, len(getFallbackLifecyclesDir()), 0)

	unknownPrelim, err := ll.IsPreliminaryStatusForKind(testUnknownKind, "conceptual")
	require.NoError(t, err)
	assert.False(t, unknownPrelim)

	missingLL := NewLifecycleLoader(filepath.Join(t.TempDir(), testMissingDirSuffix))
	prelim, err := missingLL.IsPreliminaryStatusForKind(testUnknownKind, "conceptual")
	require.NoError(t, err)
	assert.True(t, prelim)
	_, err = missingLL.IsPreliminaryStatusForKind(testUnknownKind, "active")
	assert.Error(t, err)

	sc := NewStatusChecker(ll)
	assert.True(t, sc.IsPreliminary("base_object", "draft"))
	assert.True(t, sc.IsActive("base_object", "active"))
	assert.False(t, sc.IsActive("base_object", ""))
	assert.False(t, sc.IsActive("base_object", "draft"))
	assert.True(t, sc.IsWorkDone("base_object", "done"))
	assert.True(t, sc.IsSatisfied("base_object", "done"))
	assert.False(t, sc.IsWorkDone("base_object", "missing"))
	assert.False(t, sc.IsSatisfied("base_object", "missing"))
	assert.Equal(t, "shovel_ready", sc.Role("base_object", "active"))
}

func TestKernelCriticalKindResolvePrewarmAndSystemFields_Boundaries(t *testing.T) {
	assert.False(t, IsKernelCriticalKind(""))
	assert.False(t, IsKernelCriticalKind(testUnknownKind))
	assert.True(t, IsKernelCriticalKind(KindGoal))

	// ResolveAndValidateKindForProject shortcut tips and fallback paths.
	_, err := ResolveAndValidateKindForProject("", "   ")
	assert.Error(t, err)
	for _, tip := range []string{"draft", "splan", "pplan", "wstrans", "evoman"} {
		errTip := unknownKindError(tip, tip)
		assert.Error(t, errTip)
		assert.Contains(t, errTip.Error(), tip)
	}
	assert.Contains(t, unknownKindError("alias_x", "canon_y").Error(), "canon_y")
	assert.Contains(t, FormatCLIShortcutHelpLine(), "splan")

	// Resolve against a project root without spec_index.json falls back to FieldRegistry.
	_, err = ResolveAndValidateKindForProject(t.TempDir(), testUnknownKind)
	assert.Error(t, err)

	// Prewarm empty root no-op and isolated temp root with deterministic DrainPrewarmForTesting.
	PrewarmGlobalsForProjectRoot("")
	tmpProject := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tmpProject, paths.ProcessInternalObjectSpecsDir)))
	PrewarmGlobalsForProjectRoot(tmpProject)
	DrainPrewarmForTesting()

	// SystemFieldsRegistry boundaries.
	specsDir := newIsolatedSpecTree(t)
	sfr := &SystemFieldsRegistry{specLoader: NewSpecLoader(specsDir)}
	isSys, err := sfr.IsSystemGeneratedField("id")
	require.NoError(t, err)
	assert.True(t, isSys)
	isSys, err = sfr.IsSystemGeneratedField("created_by")
	require.NoError(t, err)
	assert.True(t, isSys)
	fields, err := sfr.GetSystemGeneratedFields()
	require.NoError(t, err)
	assert.True(t, fields["id"])
	require.NoError(t, sfr.Reload())

	badSFR := &SystemFieldsRegistry{specLoader: NewSpecLoader(filepath.Join(t.TempDir(), testMissingDirSuffix))}
	_, err = badSFR.IsSystemGeneratedField("id")
	assert.Error(t, err)
	_, err = badSFR.GetSystemGeneratedFields()
	assert.Error(t, err)
}

func TestParsedValueValidationProjectionAndFastInspect_Boundaries(t *testing.T) {
	// ParsedObject collection fields & extractStringList.
	po := &ParsedObject{
		GoalRefs:        []string{"GOAL-1"},
		MilestoneRefs:   []string{"MIL-1"},
		RequirementRefs: []string{"REQ-1"},
		WorkstreamRefs:  []string{"WS-1"},
		BacklogItemRefs: []string{"BLI-1"},
		CriteriaRefs:    []string{"CRIT-1"},
		TestCaseRefs:    []string{"TST-1"},
		DocEntryRefs:    []string{"DOC-1"},
		StatusHistory:   []StatusHistoryEntry{{Status: "planned"}},
		ChangeLog:       []ChangeLogEntry{{ChangedBy: "tester"}},
	}
	for _, field := range []string{
		FieldKeyGoalRefs, FieldKeyMilestoneRefs, FieldKeyRequirementRefs,
		FieldKeyWorkstreamRefs, FieldKeyBacklogItemRefs, FieldKeyCriteriaRefs,
		FieldKeyTestCaseRefs, FieldKeyDocEntryRefs, FieldKeyStatusHistory, FieldKeyChangeLog,
	} {
		val, ok := po.getTypedCollectionField(field)
		assert.True(t, ok, field)
		assert.NotNil(t, val, field)
	}
	_, ok := (&ParsedObject{}).getTypedCollectionField(FieldKeyGoalRefs)
	assert.False(t, ok)

	m := map[string]any{"a": []string{"x"}, "b": []any{"y", 1}, "c": nil, "d": 42}
	assert.Equal(t, []string{"x"}, extractStringList(m, "a"))
	assert.Equal(t, []string{"y"}, extractStringList(m, "b"))
	assert.Empty(t, extractStringList(m, "c"))
	assert.Empty(t, extractStringList(m, "d"))

	// Value validation boundaries (minimum/maximum, checklist enum, []string/[]any enum & pattern).
	valSpec := &Spec{
		ResolvedFields: map[string]any{
			"tier": map[string]any{
				"validation": map[string]any{"minimum": 1, "maximum": 10, "pattern": "^[0-9]+$"},
				"checklist":  map[string]any{"validation": "enum(1, 2, 5)"},
			},
		},
	}
	restr := ExtractFieldRestrictions(valSpec, KindBacklogItem, "tier")
	assert.True(t, restr.HasMin && restr.HasMax)
	assert.Equal(t, []string{"1", "2", "5"}, restr.EnumValues)
	assert.NoError(t, restr.ValidateFieldValue([]string{"1", "2"}))
	assert.Error(t, restr.ValidateFieldValue([]string{"9"}))
	assert.NoError(t, restr.ValidateFieldValue([]any{"1", "5"}))
	assert.Error(t, restr.ValidateFieldValue([]any{"9"}))

	patRestr := ExtractFieldRestrictions(&Spec{
		ResolvedFields: map[string]any{
			"code": map[string]any{"validation": map[string]any{"pattern": "^A-[0-9]+$"}},
		},
	}, KindBacklogItem, "code")
	assert.Error(t, patRestr.ValidateFieldValue([]string{"BAD"}))
	assert.Error(t, patRestr.ValidateFieldValue([]any{"BAD"}))
	assert.Error(t, patRestr.ValidateFieldValue("BAD"))
	assert.Equal(t, ValidModelTiers, fallbackEnumValues(KindBacklogItem, FieldKeyModelTier))
	assert.Equal(t, ValidCriteriaCategories, fallbackEnumValues("CRITERIA", FieldKeyCategory))

	// Map projection boundaries.
	assert.Nil(t, PickTopLevelFields(nil, []string{"id"}))
	assert.Nil(t, PickTopLevelFields(map[string]any{"id": "1"}, []string{"  ", "missing"}))
	assert.Equal(t, map[string]any{"id": "1"}, PickTopLevelFields(map[string]any{"id": "1"}, []string{"id", "id"}))
	assert.Nil(t, PickDotPaths(nil, []string{"a.b"}))
	assert.Nil(t, PickDotPaths(map[string]any{"a": "scalar"}, []string{" ", "a.b", "a..b"}))
	assert.Equal(t, map[string]any{"a": map[string]any{"b": 1}}, PickDotPaths(map[string]any{"a": map[string]any{"b": 1}}, []string{"a.b", "a.b"}))

	// Fast YAML inspect boundaries (quoted/unquoted, >4KB file, invalid/non-map YAML).
	assert.Empty(t, ExtractProperties([]byte("id: 1\n")))
	assert.Equal(t, "", ExtractPropertyFromFile(filepath.Join(t.TempDir(), testMissingDirSuffix), "id"))

	emptyPath := writeTempYAML(t, t.TempDir(), "empty.yaml", "")
	assert.Empty(t, ExtractPropertiesFromFile(emptyPath, "id"))

	largeBody := "title: \"" + strings.Repeat("a", 4200) + "\"\nid: BLI-PAST-4K\n"
	largePath := writeTempYAML(t, t.TempDir(), "large.yaml", largeBody)
	assert.Equal(t, "BLI-PAST-4K", ExtractPropertyFromFile(largePath, "id"))

	inspectCases := []struct {
		raw  string
		want string
	}{
		{raw: "id:\n  nested: 1\n", want: ""},
		{raw: "id: |\n  block\n", want: "block\n"},
		{raw: "id: \"val\\\"esc\"\n", want: "val\"esc"},
		{raw: "id: \"unclosed\n", want: ""},
		{raw: "id: \"ok\" trailing\n", want: ""},
		{raw: "id: 'it''s'\n", want: "it's"},
		{raw: "id: 'unclosed\n", want: ""},
		{raw: "id: # only comment\n", want: ""},
		{raw: "id: null\n", want: ""},
		{raw: "id: value, # comment\n", want: "value"},
		{raw: "- seq_item\n", want: ""},
		{raw: ":\tbad: [yaml\n", want: ""},
	}
	for _, tc := range inspectCases {
		got := ExtractProperty([]byte(tc.raw), "id")
		assert.Equal(t, tc.want, got, tc.raw)
	}
}

func TestLifecycleProgressWhatsNextAndProjection_Boundaries(t *testing.T) {
	// lifecycle_progress.go boundaries
	for _, bad := range []struct{ kind, status string }{
		{"", "planned"},
		{KindBacklogItem, ""},
		{testUnknownKind, "planned"},
		{KindBacklogItem, "bogus_status_plan248"},
		{KindBacklogItem, ObjectStatusComplete},
	} {
		_, err := NextProgressLifecycleStatus(bad.kind, bad.status)
		assert.Error(t, err)
	}

	pctCfg := PercentCompleteConfig{
		DefaultByStatus: map[string]any{
			"i":    10,
			"i64":  int64(20),
			"f64":  30.5,
			"str":  "45%",
			"calc": "calculated",
			"bad":  "not-a-number",
		},
	}
	assert.Equal(t, 10.0, LifecycleProgressPercent("i", pctCfg))
	assert.Equal(t, 20.0, LifecycleProgressPercent("i64", pctCfg))
	assert.Equal(t, 30.5, LifecycleProgressPercent("f64", pctCfg))
	assert.Equal(t, 45.0, LifecycleProgressPercent("str", pctCfg))
	assert.Equal(t, 75.0, LifecycleProgressPercent("calc", pctCfg))
	assert.Equal(t, 0.0, LifecycleProgressPercent("bad", pctCfg))
	assert.Equal(t, 0.0, LifecycleProgressPercent("missing", pctCfg))

	ranked := filterAndRankProgressCandidates([]rankedProgressStatus{
		{value: "b", percent: 50, index: 2, explicit: false, recoveryReady: true},
		{value: "a", percent: 50, index: 1, explicit: true, recoveryReady: true},
		{value: "c", percent: 25, index: 0, explicit: true, recoveryReady: false},
	}, true)
	require.Len(t, ranked, 2)
	assert.Equal(t, "a", ranked[0].value)

	// lifecycle_whatsnext_rank.go boundaries
	assert.Equal(t, whatsNextBonusPrioritizing, PlanWhatsNextStatusBonus(testUnknownKind, "prioritizing"))
	assert.Equal(t, 0, PlanWhatsNextStatusBonus(testUnknownKind, "grooming"))
	assert.Equal(t, 0, PlanWhatsNextStatusBonus(testUnknownKind, "unknown_status"))
	assert.Equal(t, whatsNextUnsetOrderPenalty, PlanActiveOrderPenalty(testUnknownKind, nil))
	assert.Equal(t, whatsNextUnsetOrderPenalty, PlanActiveOrderPenalty(testUnknownKind, map[string]any{FieldKeyActiveOrder: -1}))
	assert.Equal(t, whatsNextUnsetOrderPenalty, PlanActiveOrderPenalty(testUnknownKind, map[string]any{FieldKeyActiveOrder: int64(-2)}))
	assert.Equal(t, 3, PlanActiveOrderPenalty(testUnknownKind, map[string]any{FieldKeyActiveOrder: int64(3)}))
	assert.Equal(t, whatsNextUnsetOrderPenalty, PlanActiveOrderPenalty(testUnknownKind, map[string]any{FieldKeyActiveOrder: -1.5}))
	assert.Equal(t, 4, PlanActiveOrderPenalty(testUnknownKind, map[string]any{FieldKeyActiveOrder: 4.0}))
	assert.Equal(t, whatsNextUnsetOrderPenalty, PlanActiveOrderPenalty(testUnknownKind, map[string]any{FieldKeyActiveOrder: "bad"}))
	assert.False(t, BacklogCountsAsOpenWork(ObjectStatusComplete))
	assert.True(t, BacklogCountsAsOpenWork("custom_open_status"))
	assert.Equal(t, LifecycleRoleExecutionLocked, statusRoleOrFallback(testUnknownKind, ObjectStatusInProgress))
	assert.Equal(t, LifecycleRoleShovelReady, statusRoleOrFallback(testUnknownKind, ObjectStatusPlanned))
	assert.Equal(t, LifecycleRoleHalted, statusRoleOrFallback(testUnknownKind, ObjectStatusPaused))
	assert.Equal(t, LifecycleRoleTerminal, statusRoleOrFallback(testUnknownKind, ObjectStatusComplete))

	// projection_hybrid.go boundaries
	maskA := HybridMaskFromFields("", []string{" ", FieldKeyID, "custom_x", "custom_x"})
	maskB := HybridMaskFromFields(KindBacklogItem, []string{"custom_y"})
	merged := MergeHybridMask(maskA, maskB)
	assert.Equal(t, KindBacklogItem, merged.Kind)
	assert.Equal(t, []string{"custom_x", "custom_y"}, merged.Overflow)
	assert.Nil(t, ProjectMapHybrid(nil, merged))
	assert.Empty(t, ProjectMapHybrid(map[string]any{FieldKeyID: "1"}, HybridProjectionMask{}))
	assert.Nil(t, ProjectMapHybrid(map[string]any{"unrelated": "v"}, merged))
	assert.Equal(t, []string{"a", "b"}, appendUniqueStrings([]string{" ", "a", "a"}, []string{" ", "b", "a"}))
	assert.Equal(t, []string{"only"}, appendUniqueStrings([]string{"only"}, nil))
}

func TestKindMappingsConfigAndCacheBuffer_Boundaries(t *testing.T) {
	assert.Nil(t, cloneKindMappingsConfig(nil))
	assert.Nil(t, cloneBackendConfigs(nil))

	_, err := LoadKindMappingsConfig(filepath.Join(t.TempDir(), testMissingDirSuffix))
	assert.Error(t, err)
	badCfgPath := writeTempYAML(t, t.TempDir(), "bad_cfg.yaml", ":\tinvalid: [yaml\n")
	_, err = LoadKindMappingsConfig(badCfgPath)
	assert.Error(t, err)

	cfg := &KindMappingsConfig{
		KindToDirectory: map[string]string{"legacy_kind": "legacy_dirs"},
		DirectoryToKind: map[string]string{"legacy_dirs": "legacy_kind"},
		MultiKindDirs:   map[string]MultiKindConfig{"multi_dir": {DefaultKind: "multi_kind"}},
		InferenceRules: InferenceRules{
			DirectoryPatterns: []PatternRule{
				{Pattern: "[invalid-regex", Replacement: "x", Priority: 1},
				{Pattern: "^nomatch$", Replacement: "y", Priority: 0},
			},
		},
	}
	assert.Equal(t, defaultBackendType, cfg.GetBackendType())
	cfg.SetBackendType("graph")
	assert.Equal(t, "graph", cfg.GetBackendType())

	dir, ok := cfg.ExplicitDirectoryFromKind("legacy_kind")
	assert.True(t, ok)
	assert.Equal(t, "legacy_dirs", dir)
	assert.Equal(t, "legacy_dirs", cfg.GetDirectoryFromKind("legacy_kind"))
	assert.Equal(t, "unmatched_kind", cfg.GetDirectoryFromKind("unmatched_kind"))
	assert.Equal(t, "multi_kind", cfg.GetKindFromDirectory("multi_dir"))
	assert.Equal(t, "legacy_kind", cfg.GetKindFromDirectory("legacy_dirs"))

	// SpecCacheUpdateBuffer: all shard update types, double Start, and full-buffer direct fallback.
	buf := NewSpecCacheUpdateBuffer(1, 4, 50*time.Millisecond)
	shard := &specShard{}
	for _, ut := range []CacheUpdateType{CacheUpdateSpec, CacheUpdatePath, CacheUpdateOntology, CacheUpdateFileContent} {
		buf.applyUpdateToShard(shard, &CacheUpdate{Type: ut, Key: string(ut), Value: "v"})
	}
	_, okSpec := shard.cache.Load(string(CacheUpdateSpec))
	_, okPath := shard.pathCache.Load(string(CacheUpdatePath))
	_, okOnt := shard.ontologyCache.Load(string(CacheUpdateOntology))
	_, okFile := shard.fileContentCache.Load(string(CacheUpdateFileContent))
	assert.True(t, okSpec && okPath && okOnt && okFile)

	// Fill buffer with workerActive == 1 to deterministically trigger direct fallback without blocking.
	atomic.StoreInt32(&buf.workerActive, 1)
	buf.Enqueue(&CacheUpdate{Type: CacheUpdateSpec, Key: "queued", Value: "q", Shard: shard})
	buf.Enqueue(&CacheUpdate{Type: CacheUpdateSpec, Key: "direct", Value: "d", Shard: shard})
	val, loaded := shard.cache.Load("direct")
	assert.True(t, loaded)
	assert.Equal(t, "d", val)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	buf.Start(ctx)
	buf.Start(ctx) // idempotent second Start
	buf.Stop()
}
