package utility

import (
	"context"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func setupTestStorageProvider(t *testing.T, projectRoot string) storage.ObjectStorageProvider {
	t.Helper()

	factory := storage.NewTestingFactory()
	anyStorage, err := factory.CreateFileStorage(projectRoot)
	if err != nil {
		t.Fatalf("Failed to create test file storage: %v", err)
	}

	provider, ok := anyStorage.(storage.ObjectStorageProvider)
	if !ok {
		t.Fatalf("Expected file storage provider type, got %T", anyStorage)
	}

	t.Cleanup(func() {
		cli.UnregisterStorageForProjectRoot(projectRoot)
		storage.ShutdownHashRegistriesForProjectTesting(projectRoot)
	})
	testkit.RegisterStorageTestCleanup(t, projectRoot, anyStorage)

	return provider
}

// TestBuildDependencyGraphAndSort_BasicOrdering tests that objects are sorted by dependencies
func TestBuildDependencyGraphAndSort_BasicOrdering(t *testing.T) {
	skipSlowUnderShort(t)
	// Create objects with dependencies: goal depends on workstream, workstream depends on account
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:          "goal",
			objects.FieldKeyID:            "GOAL-001",
			objects.FieldKeyTitle:         "Test Goal",
			objects.FieldKeyWorkstreamRef: "WS-001",
		},
		{
			objects.FieldKeyKind:     "workstream",
			objects.FieldKeyID:       "WS-001",
			objects.FieldKeyTitle:    "Test Workstream",
			objects.FieldKeyOwnerRef: "ACC-TEST",
		},
		{
			objects.FieldKeyKind:     "account",
			objects.FieldKeyID:       "ACC-TEST",
			objects.FieldKeyTitle:    "Test Account",
			objects.FieldKeyUsername: "test",
		},
	})

	// Account first (no dependencies), then workstream (depends on account), then goal
	assertSortedIDs(t, sorted, "ACC-TEST", "WS-001", "GOAL-001")
}

// TestBuildDependencyGraphAndSort_ForwardReferences tests that forward references within data file are allowed
func TestBuildDependencyGraphAndSort_ForwardReferences(t *testing.T) {
	skipSlowUnderShort(t)
	// Create objects with forward reference: goal references workstream that comes later in the list
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:          "goal",
			objects.FieldKeyID:            "GOAL-001",
			objects.FieldKeyTitle:         "Test Goal",
			objects.FieldKeyWorkstreamRef: "WS-001", // Forward reference
		},
		{
			objects.FieldKeyKind:  "workstream",
			objects.FieldKeyID:    "WS-001",
			objects.FieldKeyTitle: "Test Workstream",
		},
	})

	// Workstream first (no dependencies), then goal
	assertSortedIDs(t, sorted, "WS-001", "GOAL-001")
}

// TestBuildDependencyGraphAndSort_ComplexChain tests a complex dependency chain
func TestBuildDependencyGraphAndSort_ComplexChain(t *testing.T) {
	skipSlowUnderShort(t)
	// Create complex chain: account -> workstream -> goal -> milestone -> backlog_item
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:          "backlog_item",
			objects.FieldKeyID:            "BLI-001",
			objects.FieldKeyTitle:         "Test Backlog Item",
			objects.FieldKeyMilestoneRefs: []string{"MIL-001"},
		},
		{
			objects.FieldKeyKind:  "milestone",
			objects.FieldKeyID:    "MIL-001",
			objects.FieldKeyTitle: "Test Milestone",
			"goal_ref":            "GOAL-001",
		},
		{
			objects.FieldKeyKind:          "goal",
			objects.FieldKeyID:            "GOAL-001",
			objects.FieldKeyTitle:         "Test Goal",
			objects.FieldKeyWorkstreamRef: "WS-001",
		},
		{
			objects.FieldKeyKind:     "workstream",
			objects.FieldKeyID:       "WS-001",
			objects.FieldKeyTitle:    "Test Workstream",
			objects.FieldKeyOwnerRef: "ACC-TEST",
		},
		{
			objects.FieldKeyKind:     "account",
			objects.FieldKeyID:       "ACC-TEST",
			objects.FieldKeyTitle:    "Test Account",
			objects.FieldKeyUsername: "test",
		},
	})

	assertSortedIDs(t, sorted, "ACC-TEST", "WS-001", "GOAL-001", "MIL-001", "BLI-001")
}

// TestBuildDependencyGraphAndSort_ObjectsWithoutIDs tests that objects without IDs are handled
func TestBuildDependencyGraphAndSort_ObjectsWithoutIDs(t *testing.T) {
	skipSlowUnderShort(t)
	// Create objects: one with ID, one without
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:  "account",
			objects.FieldKeyID:    "ACC-TEST",
			objects.FieldKeyTitle: "Test Account",
		},
		{
			objects.FieldKeyKind: "workstream",
			// No ID - should be handled gracefully
			objects.FieldKeyTitle: "Test Workstream",
		},
	})

	if len(sorted) != 2 {
		t.Fatalf("Expected 2 objects, got %d", len(sorted))
	}
	// Object without ID should be included (will be created with auto-generated ID)
	if len(fieldIndexes(sorted, objects.FieldKeyID, "ACC-TEST")) == 0 {
		t.Error("Expected to find account object")
	}
	if len(fieldIndexes(sorted, objects.FieldKeyKind, "workstream")) == 0 {
		t.Error("Expected to find workstream object without ID")
	}
}

// TestBuildDependencyGraphAndSort_AccountUsernameMapping tests account username to ID mapping
func TestBuildDependencyGraphAndSort_AccountUsernameMapping(t *testing.T) {
	skipSlowUnderShort(t)
	// Create account with username (should auto-generate account:username ID)
	// and workstream that references it
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:     "workstream",
			objects.FieldKeyID:       "WS-001",
			objects.FieldKeyTitle:    "Test Workstream",
			objects.FieldKeyOwnerRef: "ACC-TEST", // References account by username format
		},
		{
			objects.FieldKeyKind:     "account",
			objects.FieldKeyTitle:    "Test Account",
			objects.FieldKeyUsername: "test", // No ID, but has username
		},
	})

	// Account first with its ID auto-generated from username, then workstream
	assertSortedIDs(t, sorted, "ACC-TEST", "WS-001")
	if kind := objects.GetString(sorted[0], objects.FieldKeyKind); kind != "account" {
		t.Errorf("Expected account to be first, got %v", sorted[0][objects.FieldKeyKind])
	}
}

// TestBuildDependencyGraphAndSort_MultipleReferences tests objects with multiple references
func TestBuildDependencyGraphAndSort_MultipleReferences(t *testing.T) {
	skipSlowUnderShort(t)
	// Create backlog item with multiple milestone references
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:          "backlog_item",
			objects.FieldKeyID:            "BLI-001",
			objects.FieldKeyTitle:         "Test Backlog Item",
			objects.FieldKeyMilestoneRefs: []string{"MIL-001", "MIL-002"},
		},
		{
			objects.FieldKeyKind:  "milestone",
			objects.FieldKeyID:    "MIL-001",
			objects.FieldKeyTitle: "Milestone 1",
		},
		{
			objects.FieldKeyKind:  "milestone",
			objects.FieldKeyID:    "MIL-002",
			objects.FieldKeyTitle: "Milestone 2",
		},
	})

	if len(sorted) != 3 {
		t.Fatalf("Expected 3 objects, got %d", len(sorted))
	}
	// Both milestones (in any order) must precede the backlog item that depends on them
	if milestones := fieldIndexes(sorted, objects.FieldKeyKind, "milestone"); len(milestones) != 2 {
		t.Errorf("Expected 2 milestones, found %d", len(milestones))
	}
	backlogItem := fieldIndexes(sorted, objects.FieldKeyID, "BLI-001")
	if len(backlogItem) != 1 || backlogItem[0] != 2 {
		t.Errorf("Expected backlog item to be last, found at indexes %v", backlogItem)
	}
}

// TestBuildDependencyGraphAndSort_CircularDependency tests that circular dependencies are handled gracefully
func TestBuildDependencyGraphAndSort_CircularDependency(t *testing.T) {
	skipSlowUnderShort(t)
	// Create circular dependency: A depends on B, B depends on A. Sorting must not error, but may
	// not produce perfect ordering.
	sorted := sortWithParallelBuilder(t, []map[string]any{
		{
			objects.FieldKeyKind:          "goal",
			objects.FieldKeyID:            "GOAL-A",
			objects.FieldKeyTitle:         "Goal A",
			objects.FieldKeyWorkstreamRef: "WS-B",
		},
		{
			objects.FieldKeyKind:  "workstream",
			objects.FieldKeyID:    "WS-B",
			objects.FieldKeyTitle: "Workstream B",
			"goal_ref":            "GOAL-A", // Circular reference
		},
	})

	if len(sorted) != 2 {
		t.Fatalf("Expected 2 objects, got %d", len(sorted))
	}
	for _, id := range []string{"GOAL-A", "WS-B"} {
		if len(fieldIndexes(sorted, objects.FieldKeyID, id)) == 0 {
			t.Errorf("Expected to find %s", id)
		}
	}
}

// TestBuildDependencyGraphAndSort_ExternalReferences tests that external references (not in data file) are ignored
func TestBuildDependencyGraphAndSort_ExternalReferences(t *testing.T) {
	tmpDir, storageProvider := newFactoryStorageRoot(t, "zqk-external-refs-*")
	builder := NewScenarioBuilder(tmpDir, storageProvider, newTestCoordinator())
	builder.logger = logging.NewEventLogger(pkgctx.NewSystemContext())

	// Create object that references external object (not in data file)
	sorted := sortDependencyLayers(t, builder, []map[string]any{
		{
			objects.FieldKeyKind:          "goal",
			objects.FieldKeyID:            "GOAL-001",
			objects.FieldKeyTitle:         "Test Goal",
			objects.FieldKeyWorkstreamRef: "WS-EXTERNAL", // External reference (not in data file)
		},
	})

	// External references don't affect sorting
	assertSortedIDs(t, sorted, "GOAL-001")
}

// TestReferenceExistsMemoized tests the memoized reference cache
func TestReferenceExistsMemoized(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true})
	ctx := pkgctx.NewSystemContext()
	state := h.layer
	exists := func(refID string) bool {
		return h.builder.referenceExistsMemoized(ctx, refID, state.idStream, state.idStreamMu, state.referenceCache, state.referenceCacheMu)
	}

	// Pre-populate cache with existing object
	state.referenceCache["ACC-TEST"] = true

	// Test 1: Check ID stream (should return true)
	state.idStream["WS-001"] = "WS-001"
	if !exists("WS-001") {
		t.Error("Expected reference to exist in ID stream")
	}

	// Test 2: Check reference cache (should return true)
	if !exists("ACC-TEST") {
		t.Error("Expected reference to exist in cache")
	}

	// Test 3: Check non-existent reference (should return false and cache negative result)
	if exists("NON-EXISTENT") {
		t.Error("Expected reference to not exist")
	}

	// Verify negative result was cached
	state.referenceCacheMu.Lock()
	cached, present := state.referenceCache["NON-EXISTENT"]
	state.referenceCacheMu.Unlock()
	if !present {
		t.Error("Expected negative result to be cached")
	}
	if cached {
		t.Error("Expected cached value to be false")
	}
}

// TestVerifyReferencedObjectsExistMemoized tests reference validation with memoized cache
func TestVerifyReferencedObjectsExistMemoized(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true})
	ctx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), 5*time.Second)
	defer cancel()
	state := h.layer
	verify := func(obj map[string]any) error {
		return h.builder.verifyReferencedObjectsExistMemoized(ctx, obj, "goal", state.idStream, state.idStreamMu, state.referenceCache, state.referenceCacheMu)
	}

	// Pre-populate cache with existing references
	state.referenceCache["WS-001"] = true
	state.referenceCache["ACC-TEST"] = true

	// Test 1: Object with valid references (should pass)
	err := verify(map[string]any{
		objects.FieldKeyKind:          "goal",
		objects.FieldKeyID:            "GOAL-001",
		objects.FieldKeyTitle:         "Test Goal",
		objects.FieldKeyWorkstreamRef: "WS-001",
		objects.FieldKeyOwnerRef:      "ACC-TEST",
	})
	if err != nil {
		t.Errorf("Expected no error for valid references, got: %v", err)
	}

	// Test 2: Object with missing reference (should fail)
	// Use a reference that's not in cache and won't exist in storage
	err = verify(map[string]any{
		objects.FieldKeyKind:          "goal",
		objects.FieldKeyID:            "GOAL-002",
		objects.FieldKeyTitle:         "Test Goal 2",
		objects.FieldKeyWorkstreamRef: "WS-MISSING-12345", // Use a clearly non-existent ID
	})
	if err == nil {
		t.Error("Expected error for missing reference")
	}
}
