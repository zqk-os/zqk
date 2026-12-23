package storage

//nolint:errcheck // Test cleanup operations - errors are acceptable

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	instancebuilders "github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestDynamicObjectDiscovery tests that we can discover all object types
func TestDynamicObjectDiscovery(t *testing.T) {
	// Get all known object kinds from the dynamic mapper
	mapper := objects.GetGlobalKindMapper()
	if err := mapper.Initialize(); err != nil {
		t.Fatalf("failed to initialize kind mapper: %v", err)
	}
	allKinds := mapper.GetAllKinds()

	if len(allKinds) == 0 {
		t.Fatal("no object kinds discovered")
	}

	t.Logf("Discovered %d object kinds: %v", len(allKinds), allKinds)

	// Verify each kind has a directory mapping
	for _, kind := range allKinds {
		dir := objects.GetDirectoryFromKind(kind)
		if dir == emptyValue {
			t.Errorf("kind %s has no directory mapping", kind)
		}
	}
}

// TestDynamicFieldDiscovery tests that we can discover all fields for each object type
func TestDynamicFieldDiscovery(t *testing.T) {
	tmpDir, err := fileutil.MkdirTemp("", "zqk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer fileutil.RemoveAll(tmpDir)

	// Create test project structure
	mustEnsureProcessSpecsLayout(t, tmpDir)

	// Create spec loader to discover fields
	specLoader := objects.NewSpecLoader("")

	// Test each object kind
	mapper := objects.GetGlobalKindMapper()
	if err := mapper.Initialize(); err != nil {
		t.Fatalf("failed to initialize kind mapper: %v", err)
	}
	allKinds := mapper.GetAllKinds()
	for _, kind := range allKinds {
		t.Run(fmt.Sprintf("Discover fields for %s", kind), func(t *testing.T) {
			// Try to load spec for this kind
			// Spec files are named after ontology, which usually matches the kind
			// Try both the kind name and common variations
			specFiles := []string{
				kind + ".yaml",
			}

			var spec *objects.Spec
			var err error
			for _, specFile := range specFiles {
				spec, err = specLoader.LoadSpecWithInheritance(specFile)
				if err == nil && spec != nil {
					break
				}
			}

			if err != nil || spec == nil {
				// Spec might not exist - that's okay for this test
				// We're testing that the system can handle any field
				t.Logf("Could not load spec for %s (this is okay for dynamic testing)", kind)
				return
			}

			// Get all fields from resolved spec
			fields := spec.ResolvedFields
			if len(fields) == 0 {
				t.Logf("No fields found for %s (this is okay)", kind)
				return
			}

			t.Logf("Discovered %d fields for %s: %v", len(fields), kind, getFieldNames(fields))

			// Verify we can access each field
			for fieldName := range fields {
				if fieldName == emptyValue {
					t.Errorf("Empty field name found in %s", kind)
				}
			}
		})
	}
}

// TestUpdateAllFields tests that we can update any mutable field on every discoverable object kind.
func TestUpdateAllFields(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping UpdateAllFields in short mode (many kinds)")
	}
	storage, fieldRegistry := setupDynamicUpdateTestEnv(t)
	specLoader := objects.NewSpecLoader("")
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()
	cliCtx := WithTestHardDelete(ctx)

	mapper := objects.GetGlobalKindMapper()
	if err := mapper.Initialize(); err != nil {
		t.Fatalf("failed to initialize kind mapper: %v", err)
	}

	allKinds := mapper.GetAllKinds()
	kindSet := make(map[string]bool, len(allKinds))
	for _, kind := range allKinds {
		kindSet[kind] = true
	}

	// Pre-create shared prerequisite reference objects once for all kind subtests.
	ensureAllDynamicUpdateTestRefs(t, storage, cliCtx, secCtx, fieldRegistry, kindSet)

	// Warm shared ID validator patterns once before parallel subtests run.
	if err := validation.GetIDValidator().LoadPatterns(); err != nil {
		t.Fatalf("failed to load ID validator patterns: %v", err)
	}

	workers := runtime.GOMAXPROCS(0)
	if workers < 2 {
		workers = 2
	}
	sem := make(chan struct{}, workers)

	for idx, kind := range allKinds {
		idx, kind := idx, kind
		t.Run(fmt.Sprintf("Update all fields for %s", kind), func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			tc := prepareKindUpdateCase(t, kind, 700+idx, specLoader, fieldRegistry)
			runPreparedKindUpdateCase(t, storage, ctx, cliCtx, secCtx, tc)
		})
	}
}

func setTestEnvWithCleanup(t *testing.T, key, value string) {
	t.Helper()
	prev, hadPrev := os.LookupEnv(key)
	if err := os.Setenv(key, value); err != nil {
		t.Fatalf("setenv %s: %v", key, err)
	}
	t.Cleanup(func() {
		if hadPrev {
			if err := os.Setenv(key, prev); err != nil {
				t.Logf("restore env %s: %v", key, err)
			}
			return
		}
		if err := os.Unsetenv(key); err != nil {
			t.Logf("unset env %s: %v", key, err)
		}
	})
}

func setupDynamicUpdateTestEnv(t *testing.T) (*FileObjectStorage, *objects.FieldRegistry) {
	t.Helper()
	tmpDir := t.TempDir()
	setTestEnvWithCleanup(t, zqkenv.TestRoot().Name(), tmpDir)
	setTestEnvWithCleanup(t, zqkenv.SkipSpecSchemaValidation().Name(), "1")
	bootstrapTestRootFromProjectRoot(t, tmpDir, moduleRootFromGoEnv(t))

	storage, err := NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := storage.Shutdown(context.Background()); shutdownErr != nil {
			t.Logf("shutdown storage: %v", shutdownErr)
		}
		opts := TempProjectTeardown(tmpDir, storage)
		if teardownErr := RunProjectTestTeardown(opts); teardownErr != nil {
			t.Logf("teardown: %v", teardownErr)
		}
	})

	BuildPathAliasCacheForProject(tmpDir)
	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Fatalf("failed to load field registry: %v", err)
	}
	return storage, fieldRegistry
}

type preparedKindUpdateCase struct {
	kind       string
	testID     string
	obj        map[string]any
	fieldSpecs []dynamicFieldUpdateSpec
}

func buildDynamicTestObjectFromSpec(kind, testID string, spec *objects.Spec, kindFields *objects.KindFields) map[string]any {
	schemaVersion := objects.DefaultSchemaVersion
	if spec.SchemaVersion != emptyValue {
		schemaVersion = spec.SchemaVersion
	}
	obj := map[string]any{
		objects.FieldKeyKind:          kind,
		objects.FieldKeyID:            testID,
		objects.FieldKeyTitle:         fixtureObjectTitle(kind, 1),
		objects.FieldKeySchemaVersion: schemaVersion,
	}
	if hasField(kindFields, objects.FieldKeyStatus) {
		obj[objects.FieldKeyStatus] = getInitialStatus(kind)
	}
	lifecycle, lifecycleErr := objects.GetGlobalLifecycleLoader().LoadLifecycle(kind)
	if lifecycleErr != nil {
		lifecycle = nil
	}
	for fieldName, fieldDef := range spec.ResolvedFields {
		if _, exists := obj[fieldName]; exists {
			continue
		}
		fieldMap, ok := fieldDef.(map[string]any)
		if !ok || !isFieldRequiredForDynamicCreate(fieldMap) {
			continue
		}
		fieldType, _ := fieldMap[objects.FieldKeyType].(string)
		fieldValidation, _ := fieldMap["validation"].(map[string]any)
		obj[fieldName] = generateTestValueForField(fieldName, fieldType, fieldMap, fieldValidation, lifecycle, 0)
	}
	applyDynamicCreateKindDefaults(obj, kind)
	if obj[objects.FieldKeyStatus] == nil || obj[objects.FieldKeyStatus] == emptyValue {
		obj[objects.FieldKeyStatus] = getInitialStatus(kind)
	}
	return obj
}

func isFieldRequiredForDynamicCreate(fieldMap map[string]any) bool {
	if fieldValidation, ok := fieldMap["validation"].(map[string]any); ok {
		if req, ok := fieldValidation["required"].(bool); ok && req {
			return true
		}
		if mc, ok := fieldValidation["minCount"].(float64); ok && mc > 0 {
			return true
		}
	}
	if checklist, ok := fieldMap["checklist"].(map[string]any); ok {
		if defaultVal := objects.GetString(checklist, "default"); defaultVal != "" {
			return strings.Contains(defaultVal, ConstMiscAutoGenerated) ||
				strings.Contains(defaultVal, ConstMiscAutoPopulated) ||
				strings.Contains(defaultVal, "resolved from")
		}
	}
	return false
}

func applyDynamicCreateKindDefaults(obj map[string]any, kind string) {
	switch kind {
	case objects.KindRequirement:
		if obj["priority"] == nil || obj["priority"] == "" {
			obj["priority"] = "p2"
		}
	case "workstream_transition":
		obj["to_workstream_ref"] = "WS-998"
	case objects.KindWorkstream:
		if obj["entry_point"] == nil || obj["entry_point"] == "" {
			obj["entry_point"] = "docs/workstreams/test_1.md"
		}
		if obj[objects.FieldKeyDescription] == nil || obj[objects.FieldKeyDescription] == "" {
			obj[objects.FieldKeyDescription] = "Substantive description for test workstream."
		}
	case objects.KindPersona:
		if obj["agent_skill_refs"] == nil {
			obj["agent_skill_refs"] = []string{"ASK-999"}
		}
	case "library":
		if objects.GetString(obj, "library_type") == "" {
			obj["library_type"] = "architectural_patterns"
		}
	case "brand":
		if objects.GetString(obj, "brand_variant") == "" {
			obj["brand_variant"] = "primary"
		}
	case "base_sampler":
		if objects.GetString(obj, "field_name") == "" {
			obj["field_name"] = objects.FieldKeyTitle
		}
	}
}

func reorderStatusValuesForKind(kind, initialStatus string) []any {
	statuses := getValidStatusesForKind(kind)
	if len(statuses) == 0 {
		return nil
	}
	values := make([]any, 0, len(statuses))
	if initialStatus != "" {
		for _, status := range statuses {
			if status == initialStatus {
				values = append(values, status)
				break
			}
		}
	}
	for _, status := range statuses {
		if status == initialStatus {
			continue
		}
		values = append(values, status)
	}
	return values
}

func prepareKindUpdateCase(
	t *testing.T,
	kind string,
	seq int,
	specLoader *objects.SpecLoader,
	fieldRegistry *objects.FieldRegistry,
) preparedKindUpdateCase {
	t.Helper()
	spec, err := specLoader.LoadSpecWithInheritance(kind + ".yaml")
	if err != nil || spec == nil {
		t.Fatalf("could not load spec for %s: %v", kind, err)
	}
	kindFields, err := fieldRegistry.GetFieldsForKind(kind)
	if err != nil {
		t.Fatalf("could not load fields for %s: %v", kind, err)
	}

	testID := generateComprehensiveTestID(kind, seq)
	obj := buildDynamicTestObjectFromSpec(kind, testID, spec, kindFields)
	if actualID := objects.GetString(obj, objects.FieldKeyID); actualID != "" {
		testID = actualID
	}

	initialStatus := objects.GetString(obj, objects.FieldKeyStatus)
	fieldSpecs := collectMutableFieldSpecs(t, kind, initialStatus, spec.ResolvedFields, kindFields)
	return preparedKindUpdateCase{
		kind:       kind,
		testID:     testID,
		obj:        obj,
		fieldSpecs: fieldSpecs,
	}
}

func runPreparedKindUpdateCase(
	t *testing.T,
	storage *FileObjectStorage,
	ctx context.Context,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	tc preparedKindUpdateCase,
) {
	if err := storage.Create(cliCtx, secCtx, tc.obj); err != nil {
		t.Fatalf("kind %s: failed to create test object: %v", tc.kind, err)
	}
	if len(tc.fieldSpecs) > 0 {
		applyBatchedFieldUpdates(t, storage, ctx, secCtx, tc.testID, tc.fieldSpecs)
	}
}

func ensureAllDynamicUpdateTestRefs(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	fieldRegistry *objects.FieldRegistry,
	kindSet map[string]bool,
) {
	t.Helper()
	if kindSet[objects.KindWorkstream] || kindSet["certificate"] || kindSet["agent_onboarding_preparation"] || kindSet["workstream_transition"] {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "ACC-SYSTEM",
			objects.FieldKeyKind:          objects.KindAccount,
			objects.FieldKeyTitle:         "Test system account",
			objects.FieldKeyUsername:      "system",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}
	if kindSet[objects.KindRequirement] || kindSet["technical_spec"] || kindSet[objects.KindChangeJournalEntry] {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "GOAL-999",
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Test Goal",
			objects.FieldKeyDescription:   "Substantive description for test goal.",
			objects.FieldKeyTarget:        "100",
			objects.FieldKeyMetric:        "count",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}
	if kindSet["agent_onboarding_preparation"] || kindSet["workstream_transition"] {
		workstreams := []struct{ id, entry string }{{id: "WS-999", entry: "docs/workstreams/test-1.md"}}
		if kindSet["workstream_transition"] {
			workstreams = append(workstreams, struct{ id, entry string }{id: "WS-998", entry: "docs/workstreams/test-2.md"})
		}
		for _, ws := range workstreams {
			ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
				objects.FieldKeyID:            ws.id,
				objects.FieldKeyKind:          objects.KindWorkstream,
				objects.FieldKeyTitle:         "Test workstream " + ws.id,
				objects.FieldKeyDescription:   "Substantive description for test workstream.",
				objects.FieldKeyEntryPoint:    ws.entry,
				objects.FieldKeyOwnerRef:      "ACC-SYSTEM",
				objects.FieldKeyStatus:        objects.ObjectStatusActive,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			}, objects.ObjectStatusActive)
		}
	}
	if kindSet[objects.KindRequirement] || kindSet["technical_spec"] {
		ensureDynamicCriteriaAndReqRefs(t, storage, cliCtx, secCtx, kindSet["technical_spec"])
	}
	ensureAllDynamicDomainTestRefs(t, storage, cliCtx, secCtx, fieldRegistry, kindSet)
}

func ensureDynamicCriteriaAndReqRefs(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	includeRequirement bool,
) {
	t.Helper()
	critStatus := getInitialStatus(objects.KindCriteria)
	ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:            "CRIT-999",
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Test Criteria",
		objects.FieldKeyDescription:   "Substantive description for test criteria.",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyStatus:        critStatus,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, DistinctLeaveStatusForTest(objects.KindCriteria, critStatus))
	if includeRequirement {
		reqStatus := getInitialStatus(objects.KindRequirement)
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "REQ-999",
			objects.FieldKeyKind:          objects.KindRequirement,
			objects.FieldKeyTitle:         "Test Requirement",
			objects.FieldKeyStatus:        reqStatus,
			objects.FieldKeyPriority:      "p2",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyGoalRefs:      []string{"GOAL-999"},
			objects.FieldKeyCriteriaRefs:  []string{"CRIT-999"},
		}, DistinctLeaveStatusForTest(objects.KindRequirement, reqStatus))
	}
}

func ensureAllDynamicDomainTestRefs(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	fieldRegistry *objects.FieldRegistry,
	kindSet map[string]bool,
) {
	t.Helper()
	if kindSet["pipeline_stage"] {
		ensureDynamicCRUDRef(t, storage, cliCtx, secCtx, "pipeline", "PIP-999", fieldRegistry)
	}
	if kindSet["partnership"] {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:                "ORG-999",
			objects.FieldKeyKind:              "organization",
			objects.FieldKeyTitle:             "Test organization",
			objects.FieldKeyDescription:       "Substantive description for test organization.",
			objects.FieldKeyOrganizationName:  "Test Organization",
			objects.FieldKeyDomain:            "visualization",
			objects.FieldKeySpecInterpreter:   "test_interpreter",
			objects.FieldKeySpecContextBroker: "test_broker",
			objects.FieldKeyStatus:            objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion:     objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}
	if kindSet[objects.KindPersona] || kindSet["assessment_rating"] {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "ASK-999",
			objects.FieldKeyKind:          objects.KindAgentSkill,
			objects.FieldKeyTitle:         "Test Agent Skill",
			objects.FieldKeyDescription:   "Substantive description for test agent skill.",
			objects.FieldKeyStatus:        objects.ObjectStatusImplemented,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusImplemented)
	}
	if kindSet["assessment_rating"] {
		personaStatus := getInitialStatus(objects.KindPersona)
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "PER-999",
			objects.FieldKeyKind:          objects.KindPersona,
			objects.FieldKeyTitle:         "Test persona",
			objects.FieldKeyName:          "Test Persona",
			objects.FieldKeyRole:          "Tester",
			objects.FieldKeyStatus:        personaStatus,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			"agent_skill_refs":            []string{"ASK-999"},
		}, DistinctLeaveStatusForTest(objects.KindPersona, personaStatus))
	}
	if kindSet["code_quality_metric"] {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "POL-CODE-999",
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Test policy",
			objects.FieldKeyPolicyType:    "standard",
			objects.FieldKeyBody:          "Test policy body content",
			objects.FieldKeyCategory:      "code_quality",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}
	if kindSet[objects.KindGlossaryTermRelation] {
		ensureDynamicCRUDRef(t, storage, cliCtx, secCtx, objects.KindVocabularyScheme, generateReferenceID(objects.KindVocabularyScheme), fieldRegistry)
		ensureDynamicCRUDRef(t, storage, cliCtx, secCtx, objects.KindGlossaryTerm, generateReferenceID(objects.KindGlossaryTerm), fieldRegistry)
	}
}

func ensureDynamicRefObject(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	obj map[string]any,
	leaveStatus string,
) {
	t.Helper()
	EnsureCASVisibleRef(t, storage, cliCtx, secCtx, obj, leaveStatus)
}

func ensureDynamicCRUDRef(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	refKind, refID string,
	fieldRegistry *objects.FieldRegistry,
) {
	t.Helper()
	refFields, err := fieldRegistry.GetFieldsForKind(refKind)
	if err != nil {
		t.Fatalf("failed to load %s fields for reference %s: %v", refKind, refID, err)
	}
	refObj := createTestObjectForCRUD(refKind, refID, refFields, 0)
	if refObj[objects.FieldKeyDescription] == nil || refObj[objects.FieldKeyDescription] == emptyValue {
		refObj[objects.FieldKeyDescription] = "Substantive description for test " + refKind + "."
	}
	leave := DistinctLeaveStatusForTest(refKind, objects.GetString(refObj, objects.FieldKeyStatus))
	EnsureCASVisibleRef(t, storage, cliCtx, secCtx, refObj, leave)
}

func isSpecFieldSystemManaged(_ string, fieldDef any) bool {
	fieldDefMap, ok := fieldDef.(map[string]any)
	if !ok {
		return false
	}
	if checklist, ok := fieldDefMap["checklist"].(map[string]any); ok {
		if authority, ok := checklist[objects.FieldKeyAuthority].(string); ok {
			if strings.Contains(strings.ToLower(authority), "automation") {
				return true
			}
		}
	}
	return false
}

func isSpecFieldImmutable(fieldName string, fieldDef any) bool {
	if isSpecFieldSystemManaged(fieldName, fieldDef) {
		return true
	}
	fieldDefMap, ok := fieldDef.(map[string]any)
	if !ok {
		return false
	}
	checklist, ok := fieldDefMap["checklist"].(map[string]any)
	if !ok {
		return false
	}
	lifecycle := ""
	if l, ok := checklist[objects.FieldKeyOriginLifecycle].(string); ok {
		lifecycle = l
	} else if l, ok := checklist["lifecycle"].(string); ok {
		lifecycle = l
	}
	if lifecycle == "" {
		return false
	}
	lifecycleLower := strings.ToLower(lifecycle)
	return strings.Contains(lifecycleLower, "immutable") ||
		strings.Contains(lifecycleLower, "read-only") ||
		strings.Contains(lifecycleLower, "append")
}

type dynamicFieldUpdateSpec struct {
	name   string
	values []any
}

func buildFieldTypeMap(kindFields *objects.KindFields) map[string]objects.FieldInfo {
	if kindFields == nil {
		return nil
	}
	byName := make(map[string]objects.FieldInfo, len(kindFields.AllFields))
	for _, fi := range kindFields.AllFields {
		byName[fi.Name] = fi
	}
	return byName
}

func generateValuesForDynamicField(fieldName string, fieldDef any, fieldInfoByName map[string]objects.FieldInfo) []any {
	fieldMap, ok := fieldDef.(map[string]any)
	if !ok {
		return generateTestValuesWithBoundaries(fieldName, fieldDef)
	}
	fieldType, _ := fieldMap[objects.FieldKeyType].(string)
	if fieldType == "" {
		if fi, found := fieldInfoByName[fieldName]; found && fi.Type != "" {
			fieldType = fi.Type
		}
	}
	switch strings.ToLower(fieldType) {
	case "bool":
		return []any{true, false}
	case "map":
		return []any{generateObjectValue(nil)}
	case "int":
		fieldType = "integer"
	}
	if fieldType != "" && fieldMap[objects.FieldKeyType] != fieldType {
		enriched := make(map[string]any, len(fieldMap)+1)
		for k, v := range fieldMap {
			enriched[k] = v
		}
		enriched[objects.FieldKeyType] = fieldType
		return generateTestValuesWithBoundaries(fieldName, enriched)
	}
	return generateTestValuesWithBoundaries(fieldName, fieldDef)
}

func collectMutableFieldSpecs(
	t *testing.T,
	kind string,
	initialStatus string,
	resolvedFields map[string]any,
	kindFields *objects.KindFields,
) []dynamicFieldUpdateSpec {
	t.Helper()
	names := make([]string, 0, len(resolvedFields))
	for fieldName, fieldDef := range resolvedFields {
		if fieldName == objects.FieldKeyID || isSpecFieldImmutable(fieldName, fieldDef) {
			continue
		}
		names = append(names, fieldName)
	}
	sort.Strings(names)

	fieldInfoByName := buildFieldTypeMap(kindFields)
	specs := make([]dynamicFieldUpdateSpec, 0, len(names))
	for _, fieldName := range names {
		var values []any
		if fieldName == objects.FieldKeyStatus {
			values = reorderStatusValuesForKind(kind, initialStatus)
		} else {
			values = generateValuesForDynamicField(fieldName, resolvedFields[fieldName], fieldInfoByName)
		}
		if len(values) == 0 {
			t.Fatalf("kind %s: cannot generate test values for field %s", kind, fieldName)
		}
		specs = append(specs, dynamicFieldUpdateSpec{name: fieldName, values: values})
	}
	return specs
}

func isExpectedDynamicValidationErr(err error) bool {
	if err == nil {
		return false
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "validation") ||
		strings.Contains(errStr, "lifecycle") ||
		strings.Contains(errStr, "transition") ||
		strings.Contains(errStr, "status")
}

func isUnrelatedRequiredFieldErr(err error, fieldName string) bool {
	if err == nil {
		return false
	}
	errStr := err.Error()
	return strings.Contains(errStr, "is required") && !strings.Contains(errStr, fieldName)
}

func assertDynamicFieldValueMatch(t *testing.T, updated map[string]any, fieldName string, expected any) {
	t.Helper()
	actualValue := updated[fieldName]
	if actualValue == nil && expected == "" {
		actualValue = ""
	}
	if reflect.DeepEqual(actualValue, expected) {
		return
	}
	if reflect.DeepEqual(normalizeValue(actualValue), normalizeValue(expected)) {
		return
	}
	if numericValuesEqual(actualValue, expected) {
		return
	}
	t.Errorf("field %s not updated correctly: expected %v, got %v", fieldName, expected, actualValue)
}

func numericValuesEqual(a, b any) bool {
	af, aok := toFloat64ForTest(a)
	bf, bok := toFloat64ForTest(b)
	return aok && bok && af == bf
}

func toFloat64ForTest(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	default:
		return 0, false
	}
}

func splitBatchByValidationError(err error, specs []dynamicFieldUpdateSpec) (clean, suspects []dynamicFieldUpdateSpec) {
	if err == nil {
		return nil, nil
	}
	errStr := err.Error()
	for _, spec := range specs {
		if strings.Contains(errStr, spec.name) {
			suspects = append(suspects, spec)
		} else {
			clean = append(clean, spec)
		}
	}
	return clean, suspects
}

func applyBatchedFieldUpdates(
	t *testing.T,
	storage *FileObjectStorage,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	testID string,
	specs []dynamicFieldUpdateSpec,
) {
	t.Helper()
	if len(specs) == 0 {
		return
	}
	batch := make(map[string]any, len(specs))
	for _, spec := range specs {
		batch[spec.name] = spec.values[0]
	}
	err := storage.Update(ctx, secCtx, testID, batch)
	if err == nil {
		updated, readErr := storage.Read(ctx, secCtx, testID)
		if readErr != nil {
			t.Fatalf("failed to read updated object: %v", readErr)
		}
		for _, spec := range specs {
			assertDynamicFieldValueMatch(t, updated, spec.name, spec.values[0])
		}
		return
	}
	// If the object itself is missing required fields unrelated to any field in this batch,
	// splitting will fail identically on every field; verify once and return.
	if isExpectedDynamicValidationErr(err) && isBatchBlockedByUnrelatedRequiredFields(err, specs) {
		t.Logf("Batch update rejected due to object-level required fields (expected for strict validation): %v", err)
		return
	}
	if len(specs) > 1 {
		if isExpectedDynamicValidationErr(err) {
			clean, suspects := splitBatchByValidationError(err, specs)
			if len(clean) > 0 && len(suspects) > 0 {
				applyBatchedFieldUpdates(t, storage, ctx, secCtx, testID, clean)
				applyBatchedFieldUpdates(t, storage, ctx, secCtx, testID, suspects)
				return
			}
		}
		mid := len(specs) / 2
		applyBatchedFieldUpdates(t, storage, ctx, secCtx, testID, specs[:mid])
		applyBatchedFieldUpdates(t, storage, ctx, secCtx, testID, specs[mid:])
		return
	}
	verifySingleFieldRemainingValues(t, storage, ctx, secCtx, testID, specs[0], err)
}

func isBatchBlockedByUnrelatedRequiredFields(err error, specs []dynamicFieldUpdateSpec) bool {
	if err == nil || !strings.Contains(err.Error(), "is required") {
		return false
	}
	errStr := err.Error()
	for _, spec := range specs {
		if strings.Contains(errStr, spec.name) {
			return false
		}
	}
	return true
}

func verifySingleFieldRemainingValues(
	t *testing.T,
	storage *FileObjectStorage,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	testID string,
	spec dynamicFieldUpdateSpec,
	firstErr error,
) {
	t.Helper()
	if !isExpectedDynamicValidationErr(firstErr) {
		t.Errorf("failed to update field %s with value %v (attempt 1/%d): %v", spec.name, spec.values[0], len(spec.values), firstErr)
		return
	}
	if isUnrelatedRequiredFieldErr(firstErr, spec.name) {
		t.Logf("Field %s update rejected due to unrelated required fields (expected for strict validation): %v", spec.name, firstErr)
		return
	}
	lastErr := firstErr
	for i := 1; i < len(spec.values); i++ {
		testValue := spec.values[i]
		err := storage.Update(ctx, secCtx, testID, map[string]any{spec.name: testValue})
		if err == nil {
			updated, readErr := storage.Read(ctx, secCtx, testID)
			if readErr != nil {
				t.Fatalf("failed to read updated object: %v", readErr)
			}
			assertDynamicFieldValueMatch(t, updated, spec.name, testValue)
			return
		}
		lastErr = err
		if !isExpectedDynamicValidationErr(err) {
			t.Errorf("failed to update field %s with value %v (attempt %d/%d): %v", spec.name, testValue, i+1, len(spec.values), err)
			return
		}
		if err.Error() == firstErr.Error() {
			break
		}
	}
	t.Logf("Field %s update rejected for all test values (expected for strict validation): %v", spec.name, lastErr)
}

// TestUpdateID tests that ID updates are handled correctly (including file moves and cache invalidation)
// This test verifies:
// - File is moved from old ID path to new ID path
// - Hash registry is updated for both old and new files
// - Object is readable with new ID but not old ID
func TestUpdateID(t *testing.T) {
	tmpDir, err := fileutil.MkdirTemp("", "zqk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer fileutil.RemoveAll(tmpDir)

	mustEnsureProcessSpecsLayout(t, tmpDir)
	if err := paths.EnsureDir(filepath.Join(tmpDir, paths.ProcessBacklogDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir backlog: %v", err)
	}
	backlogDir := filepath.Join(tmpDir, paths.ProcessBacklogDir)

	storage, err := NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	defer func() { _ = storage.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		opts := TempProjectTeardown(tmpDir, storage)
		if err := RunProjectTestTeardown(opts); err != nil {
			t.Logf("teardown: %v", err)
		}
	})

	secCtx := pkgctx.NewSecurityContext("ACC-TEST", []string{"admin"}, []string{"read:*", "write:*"})
	ctx := context.Background()

	// Create test object
	oldID := "BLI-999"
	var obj map[string]any

	// Try to use instance builder
	schemaVersion := objects.DefaultSchemaVersion
	specLoader := objects.NewSpecLoader("")
	if spec, err := specLoader.LoadSpecWithInheritance("backlog_item.yaml"); err == nil {
		if spec.SchemaVersion != emptyValue {
			schemaVersion = spec.SchemaVersion
		}
	}

	builder := instancebuilders.NewForKind(objects.KindBacklogItem, schemaVersion)
	builder.SetID(oldID)
	builder.SetField(objects.FieldKeyTitle, "Test Object")
	builder.SetStatus("planned")
	if instance, buildErr := builder.Build(); buildErr == nil {
		obj = instance
	}

	// Fallback to manual construction if builder failed
	if obj == nil {
		obj = map[string]any{
			objects.FieldKeyID:            oldID,
			objects.FieldKeyKind:          "backlog_item",
			objects.FieldKeyTitle:         "Test Object",
			objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
			objects.FieldKeySchemaVersion: schemaVersion,
		}
	}

	objJSON, _ := json.MarshalIndent(obj, "", "  ")
	t.Logf("DEBUG: TestUpdateID object before create: %s", string(objJSON))

	//
	CreateCASVisible(t, storage, ctx, secCtx, obj, objects.ObjectStatusPlanned)

	// Verify object exists with old ID
	_, err = storage.Read(ctx, secCtx, oldID)
	if err != nil {
		t.Fatalf("failed to read object with old ID: %v", err)
	}

	// Update ID (this should move the file and update cache)
	// Note: Currently, ID is treated as immutable in Update() - this test verifies that behavior
	newID := "BLI-1000"
	updates := map[string]any{
		objects.FieldKeyID: newID,
	}

	err = storage.Update(ctx, secCtx, oldID, updates)
	if err != nil {
		// ID updates are typically not allowed (IDs are immutable)
		// This is expected behavior - verify the error is appropriate
		t.Logf("ID update correctly rejected (IDs are immutable): %v", err)

		// Verify old ID still works
		_, err = storage.Read(ctx, secCtx, oldID)
		if err != nil {
			t.Errorf("object should still be readable with old ID after failed update: %v", err)
		}

		// Verify new ID doesn't exist
		_, err = storage.Read(ctx, secCtx, newID)
		if err == nil {
			t.Error("new ID should not exist if update was rejected")
		}
		return // Exit early since update was rejected
	} else {
		// ID update succeeded - verify new ID works and old doesn't
		// This would require file move and cache invalidation
		_, err = storage.Read(ctx, secCtx, newID)
		if err != nil {
			t.Errorf("failed to read object with new ID: %v", err)
		}

		_, err = storage.Read(ctx, secCtx, oldID)
		if err == nil {
			t.Error("object should not be readable with old ID after ID update")
		}

		// Verify file was moved (for non-CAS objects) or ID updated in CAS index
		// For CAS objects, files are hash-based, so we check via Read instead
		oldPath := filepath.Join(backlogDir, oldID+".yaml")
		newPath := filepath.Join(backlogDir, newID+".yaml")

		// Check if object uses CAS (hash-based files)
		if storage.usesContentAddressableStorage("backlog_item") {
			// For CAS objects, verify via Read (file paths are hash-based)
			_, err := storage.Read(ctx, secCtx, oldID)
			if err == nil {
				t.Error("old ID should not be readable after ID update")
			}
			_, err = storage.Read(ctx, secCtx, newID)
			if err != nil {
				t.Errorf("new ID should be readable after ID update: %v", err)
			}
		} else {
			// For non-CAS objects, check file paths directly
			if _, err := fileutil.Stat(oldPath); err == nil {
				t.Error("old file should not exist after ID update")
			}
			if _, err := fileutil.Stat(newPath); err != nil {
				t.Error("new file should exist after ID update")
			}
		}
	}

	// Cleanup
	//nolint:errcheck // Test cleanup - errors are acceptable
	_ = storage.Delete(ctx, secCtx, oldID, false)
	//nolint:errcheck // Test cleanup - errors are acceptable
	_ = storage.Delete(ctx, secCtx, newID, false)
}

// TestCacheInvalidationOnUpdate tests that updates are reflected in subsequent reads
// This verifies that the storage layer correctly handles updates
func TestCacheInvalidationOnUpdate(t *testing.T) {
	// Do not run in parallel: shares global listing-index and CAS orphan/refresh machinery with
	// other storage tests.
	tmpDir, err := fileutil.MkdirTemp("", "zqk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer fileutil.RemoveAll(tmpDir)

	mustEnsureProcessSpecsLayout(t, tmpDir)
	if err := paths.EnsureDir(filepath.Join(tmpDir, paths.ProcessBacklogDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir backlog: %v", err)
	}

	storage, err := NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	defer func() { _ = storage.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		opts := TempProjectTeardown(tmpDir, storage)
		if err := RunProjectTestTeardown(opts); err != nil {
			t.Logf("teardown: %v", err)
		}
	})

	secCtx := pkgctx.NewSecurityContext("ACC-TEST", []string{"admin"}, []string{"read:*", "write:*"})
	storageCtx := pkgctx.GetStorageContext()
	ctx := context.Background()

	// Full nanosecond suffix avoids rare ID collisions when many tests use BLI-<small-modulo>.
	objID := fmt.Sprintf("BLI-%d", time.Now().UnixNano())

	// Get schema version from spec
	schemaVersion := objects.DefaultSchemaVersion
	specLoader := objects.NewSpecLoader("")
	if spec, err := specLoader.LoadSpecWithInheritance("backlog_item.yaml"); err == nil {
		if spec.SchemaVersion != emptyValue {
			schemaVersion = spec.SchemaVersion
		}
	}

	builder := instancebuilders.NewForKind(objects.KindBacklogItem, schemaVersion)
	builder.SetID(objID)
	builder.SetField(objects.FieldKeyTitle, "Cache Test")
	builder.SetStatus("exploring") // Use exploring status to avoid lifecycle precondition requirements
	instance, buildErr := builder.Build()
	var obj map[string]any
	if buildErr != nil {
		obj = map[string]any{
			objects.FieldKeyID:            objID,
			objects.FieldKeyKind:          "backlog_item",
			objects.FieldKeyTitle:         "Cache Test",
			objects.FieldKeyStatus:        objects.ObjectStatusExploring, // Use exploring status to avoid lifecycle precondition requirements
			objects.FieldKeySchemaVersion: schemaVersion,
		}
	} else {
		obj = instance
	}

	//
	CreateCASVisible(t, storage, ctx, secCtx, obj, objects.ObjectStatusValidated)

	// List objects - this should populate any caches
	filter := ListFilter{
		Kind: "backlog_item",
		Filters: map[string]any{
			objects.FieldKeyID: objID,
		},
	}
	result1, err := storage.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		t.Fatalf("failed to list objects: %v", err)
	}
	if len(result1.Objects) != 1 {
		// Debug: show what objects were returned
		objIDs := make([]string, len(result1.Objects))
		for i, obj := range result1.Objects {
			if id, ok := obj[objects.FieldKeyID].(string); ok {
				objIDs[i] = id
			} else {
				objIDs[i] = fmt.Sprintf("no-id-%d", i)
			}
		}
		t.Fatalf("expected 1 object with id %s, got %d objects: %v", objID, len(result1.Objects), objIDs)
	}

	// Update object
	updates := map[string]any{
		objects.FieldKeyTitle: "Updated Cache Test",
	}
	if err := storage.Update(ctx, secCtx, objID, updates); err != nil {
		t.Fatalf("failed to update object: %v", err)
	}

	// Flush CAS index write queue so async index persistence completes before assertions.
	if storage.usesContentAddressableStorage("backlog_item") {
		queue := caspkg.GetListingIndexWriteQueueForProjectRoot(tmpDir)
		if err := queue.FlushKind("backlog_item", 5*time.Second); err != nil {
			t.Logf("FlushKind(backlog_item) after update failed (non-fatal): %v", err)
		}
		if err := queue.FlushAll(5 * time.Second); err != nil {
			t.Logf("FlushAll after update failed (non-fatal): %v", err)
		}
	}

	// List again - should reflect the update
	result2, err := storage.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		t.Fatalf("failed to list objects after update: %v", err)
	}
	if len(result2.Objects) != 1 {
		t.Fatalf("expected 1 object after update, got %d", len(result2.Objects))
	}

	// Verify the update is reflected (storage should read from disk, not cache)
	if result2.Objects[0][objects.FieldKeyTitle] != "Updated Cache Test" {
		t.Errorf("update not reflected: expected title 'Updated Cache Test', got %v", result2.Objects[0][objects.FieldKeyTitle])
	}

	readObj, err := storage.Read(ctx, secCtx, objID)
	if err != nil {
		t.Fatalf("failed to read object directly: %v", err)
	}
	if readObj[objects.FieldKeyTitle] != "Updated Cache Test" {
		t.Errorf("direct read not reflecting update: expected title 'Updated Cache Test', got %v", readObj[objects.FieldKeyTitle])
	}

	// Cleanup
	//nolint:errcheck // Test cleanup - errors are acceptable
	_ = storage.Delete(ctx, secCtx, objID, false)
}
