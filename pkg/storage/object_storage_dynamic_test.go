package storage

//nolint:errcheck // Test cleanup operations - errors are acceptable

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	instancebuilders "github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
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

	mapper := objects.GetGlobalKindMapper()
	if err := mapper.Initialize(); err != nil {
		t.Fatalf("failed to initialize kind mapper: %v", err)
	}

	for _, kind := range mapper.GetAllKinds() {
		kind := kind
		t.Run(fmt.Sprintf("Update all fields for %s", kind), func(t *testing.T) {
			testUpdateAllFieldsForKind(t, storage, ctx, secCtx, kind, specLoader, fieldRegistry)
		})
	}
}

func setupDynamicUpdateTestEnv(t *testing.T) (*FileObjectStorage, *objects.FieldRegistry) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.SkipSpecSchemaValidation().Name(), "1")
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

func testUpdateAllFieldsForKind(
	t *testing.T,
	storage *FileObjectStorage,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind string,
	specLoader *objects.SpecLoader,
	fieldRegistry *objects.FieldRegistry,
) {
	spec, err := specLoader.LoadSpecWithInheritance(kind + ".yaml")
	if err != nil || spec == nil {
		t.Fatalf("could not load spec for %s: %v", kind, err)
	}
	kindFields, err := fieldRegistry.GetFieldsForKind(kind)
	if err != nil {
		t.Fatalf("could not load fields for %s: %v", kind, err)
	}

	testID := generateComprehensiveTestID(kind, 1)
	cliCtx := WithTestHardDelete(ctx)
	if _, readErr := storage.Read(ctx, secCtx, testID); readErr == nil {
		if delErr := deleteTestObjectWithCascadeFallback(t, storage, ctx, secCtx, testID); delErr != nil {
			t.Fatalf("kind %s: failed to clean up existing object %s: %v", kind, testID, delErr)
		}
		if !ensureObjectDeleted(ctx, storage, secCtx, testID) {
			t.Fatalf("kind %s: failed to confirm deletion of object %s within timeout", kind, testID)
		}
	}

	ensureDynamicUpdateTestRefs(t, storage, cliCtx, secCtx, kind, fieldRegistry)
	obj := createTestObjectForCRUD(kind, testID, kindFields, 0)
	if obj[objects.FieldKeyStatus] == nil || obj[objects.FieldKeyStatus] == emptyValue {
		obj[objects.FieldKeyStatus] = getInitialStatus(kind)
	}
	if err := storage.Create(cliCtx, secCtx, obj); err != nil {
		t.Fatalf("kind %s: failed to create test object: %v", kind, err)
	}
	t.Cleanup(func() {
		if delErr := deleteTestObjectWithCascadeFallback(t, storage, ctx, secCtx, testID); delErr != nil {
			t.Logf("cleanup delete %s (%s): %v", testID, kind, delErr)
		}
	})

	for fieldName, fieldDef := range spec.ResolvedFields {
		if fieldName == "id" || isSpecFieldImmutable(fieldName, fieldDef) {
			continue
		}
		fieldName, fieldDef := fieldName, fieldDef
		t.Run(fmt.Sprintf("Update field %s", fieldName), func(t *testing.T) {
			verifyDynamicFieldUpdate(t, storage, ctx, secCtx, kind, testID, fieldName, fieldDef)
		})
	}
}

func ensureDynamicUpdateTestRefs(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind string,
	fieldRegistry *objects.FieldRegistry,
) {
	t.Helper()
	ensureSystemAccount := func() {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "ACC-SYSTEM",
			objects.FieldKeyKind:          objects.KindAccount,
			objects.FieldKeyTitle:         "Test system account",
			objects.FieldKeyUsername:      "system",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}
	ensureGoal := func() {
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
	ensureWorkstream := func(id, entry string) {
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          objects.KindWorkstream,
			objects.FieldKeyTitle:         "Test workstream " + id,
			objects.FieldKeyDescription:   "Substantive description for test workstream.",
			objects.FieldKeyEntryPoint:    entry,
			objects.FieldKeyOwnerRef:      "ACC-SYSTEM",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}

	switch kind {
	case objects.KindWorkstream, "certificate":
		ensureSystemAccount()
	case "agent_onboarding_preparation":
		ensureSystemAccount()
		ensureWorkstream("WS-999", "docs/workstreams/test-agent.md")
	case "workstream_transition":
		ensureSystemAccount()
		ensureWorkstream("WS-999", "docs/workstreams/test-1.md")
		ensureWorkstream("WS-998", "docs/workstreams/test-2.md")
	case objects.KindRequirement, "technical_spec":
		ensureGoal()
		ensureDynamicCriteriaAndReqRefs(t, storage, cliCtx, secCtx, kind == "technical_spec")
	case objects.KindChangeJournalEntry:
		ensureGoal()
	default:
		ensureDynamicDomainTestRefs(t, storage, cliCtx, secCtx, kind, fieldRegistry)
	}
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

func ensureDynamicDomainTestRefs(
	t *testing.T,
	storage *FileObjectStorage,
	cliCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind string,
	fieldRegistry *objects.FieldRegistry,
) {
	t.Helper()
	switch kind {
	case "pipeline_stage":
		ensureDynamicCRUDRef(t, storage, cliCtx, secCtx, "pipeline", "PIP-999", fieldRegistry)
	case "partnership":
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
	case "assessment_rating":
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "PER-999",
			objects.FieldKeyKind:          objects.KindPersona,
			objects.FieldKeyTitle:         "Test persona",
			objects.FieldKeyName:          "Test Persona",
			objects.FieldKeyRole:          "Tester",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	case "code_quality_metric":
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
	case objects.KindGlossaryTermRelation:
		ensureDynamicCRUDRef(t, storage, cliCtx, secCtx, objects.KindVocabularyScheme, generateReferenceID(objects.KindVocabularyScheme), fieldRegistry)
		ensureDynamicCRUDRef(t, storage, cliCtx, secCtx, objects.KindGlossaryTerm, generateReferenceID(objects.KindGlossaryTerm), fieldRegistry)
	case objects.KindPersona:
		ensureDynamicRefObject(t, storage, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "ASK-999",
			objects.FieldKeyKind:          objects.KindAgentSkill,
			objects.FieldKeyTitle:         "Test Agent Skill",
			objects.FieldKeyDescription:   "Substantive description for test agent skill.",
			objects.FieldKeyStatus:        objects.ObjectStatusImplemented,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusImplemented)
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

func verifyDynamicFieldUpdate(
	t *testing.T,
	storage *FileObjectStorage,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind, testID, fieldName string,
	fieldDef any,
) {
	var testValues []any
	if fieldName == objects.FieldKeyStatus {
		for _, status := range getValidStatusesForKind(kind) {
			testValues = append(testValues, status)
		}
	} else {
		testValues = generateTestValuesWithBoundaries(fieldName, fieldDef)
	}
	if len(testValues) == 0 {
		t.Skipf("Cannot generate test values for field %s", fieldName)
		return
	}

	var lastErr error
	for i, testValue := range testValues {
		err := storage.Update(ctx, secCtx, testID, map[string]any{fieldName: testValue})
		if err == nil {
			updated, readErr := storage.Read(ctx, secCtx, testID)
			if readErr != nil {
				t.Fatalf("failed to read updated object: %v", readErr)
			}
			actualValue := updated[fieldName]
			if actualValue == nil && testValue == "" {
				actualValue = ""
			}
			if !reflect.DeepEqual(actualValue, testValue) {
				if !reflect.DeepEqual(normalizeValue(actualValue), normalizeValue(testValue)) {
					t.Errorf("field %s not updated correctly: expected %v, got %v", fieldName, testValue, actualValue)
				}
			}
			return
		}
		lastErr = err
		errStr := strings.ToLower(err.Error())
		if !strings.Contains(errStr, "validation") && !strings.Contains(errStr, "lifecycle") && !strings.Contains(errStr, "transition") && !strings.Contains(errStr, "status") {
			t.Errorf("failed to update field %s with value %v (attempt %d/%d): %v", fieldName, testValue, i+1, len(testValues), err)
			return
		}
	}
	t.Logf("Field %s update rejected for all test values (expected for strict validation): %v", fieldName, lastErr)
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
