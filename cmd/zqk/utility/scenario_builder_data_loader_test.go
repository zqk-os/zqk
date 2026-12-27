package utility

import (
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// buildWithAccountDataFileObjects seeds the builder with a single account data-file object,
// captures coordinator events and runs Build.
func buildWithAccountDataFileObjects(h scenarioHarness) (*testEventLogger, error) {
	h.builder.dataFileObjects = []map[string]any{
		{
			objects.FieldKeyKind:     "account",
			objects.FieldKeyTitle:    "Test Account",
			objects.FieldKeyID:       "ACC-TEST",
			objects.FieldKeyUsername: "test",
			objects.FieldKeyStatus:   scenarioBuilderStatusActive,
		},
	}
	testLogger := subscribeTestEventLogger(h.coordinator)
	return testLogger, h.builder.Build(pkgctx.NewSystemContext())
}

func hasInfoLogMessage(logs []testLogEntry, message string) bool {
	for _, log := range logs {
		if log.message == message {
			return true
		}
	}
	return false
}

// TestHandleLoadDataFile_ParsesYAMLArray tests that handleLoadDataFile correctly parses YAML array format
func TestHandleLoadDataFile_ParsesYAMLArray(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true})

	// Create test YAML file with array format (starting with -)
	dataFile := writeScenarioDataFile(t, h.root, `- kind: account
  title: System Account
  username: system
  status: active
- kind: workstream
  id: WS-001
  title: Test Workstream
  status: active
- kind: goal
  id: GOAL-001
  title: Test Goal
  status: active
`)
	loadScenarioDataFile(t, h.builder, dataFile)

	// Verify objects were loaded
	if len(h.builder.dataFileObjects) != 3 {
		t.Errorf("Expected 3 objects, got %d", len(h.builder.dataFileObjects))
	}

	// Verify all objects are present (order may vary due to dependency sorting)
	want := map[string]struct{ field, value string }{
		"account":    {objects.FieldKeyUsername, "system"},
		"workstream": {objects.FieldKeyID, "WS-001"},
		"goal":       {objects.FieldKeyID, "GOAL-001"},
	}
	found := make(map[string]bool, len(want))
	for _, obj := range h.builder.dataFileObjects {
		kind := objects.GetString(obj, objects.FieldKeyKind)
		if w, known := want[kind]; known && objects.GetString(obj, w.field) == w.value {
			found[kind] = true
		}
	}
	for kind, w := range want {
		if !found[kind] {
			t.Errorf("Expected to find %s object with %s %q", kind, w.field, w.value)
		}
	}
}

// TestHandleLoadDataFile_YAMLListFormat tests that YAML list format (starting with -) is parsed correctly
// This matches the actual scenario-data.yaml format
func TestHandleLoadDataFile_YAMLListFormat(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true})

	// Create YAML file in list format (starting with -) like scenario-data.yaml
	dataFile := writeScenarioDataFile(t, h.root, `- kind: account
  title: System Account
  username: system
  status: active
- kind: account
  title: Project Owner
  username: project-owner
  status: active
- kind: workstream
  id: WS-001
  title: Main Development Stream
  status: active
`)
	loadScenarioDataFile(t, h.builder, dataFile)

	// Verify objects were loaded
	if len(h.builder.dataFileObjects) != 3 {
		t.Errorf("Expected 3 objects from YAML list format, got %d", len(h.builder.dataFileObjects))
	}

	// Verify all objects have correct structure
	for i, obj := range h.builder.dataFileObjects {
		if obj[objects.FieldKeyKind] == nil {
			t.Errorf("Object %d missing 'kind' field", i)
		}
		if obj[objects.FieldKeyTitle] == nil {
			t.Errorf("Object %d missing 'title' field", i)
		}
	}
}

// TestBuildFromDataFile_IsCalledWhenDataFileObjectsSet tests that BuildFromDataFile is called when dataFileObjects is set
func TestBuildFromDataFile_IsCalledWhenDataFileObjectsSet(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true, configTargetDir: true})

	// Call Build with dataFileObjects set - should call BuildFromDataFile
	testLogger, buildErr := buildWithAccountDataFileObjects(h)

	// Check if BuildFromDataFile was called (should emit "Building scenario from data file")
	infoLogs := testLogger.getInfoLogs()
	if !hasInfoLogMessage(infoLogs, "Building scenario from data file") {
		t.Error("BuildFromDataFile was not called - 'Building scenario from data file' event not found")
		t.Logf("Info logs received: %v", infoLogs)
	}

	// Build should not return error for this simple case (even if object creation fails)
	// We're just checking that BuildFromDataFile was called
	if buildErr != nil {
		t.Logf("Build returned error (may be expected): %v", buildErr)
	}
}

// TestBuildFromDataFile_EmptyDataFileObjects tests that BuildFromDataFile returns error when no objects
func TestBuildFromDataFile_EmptyDataFileObjects(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true, configTargetDir: true})

	// Don't set dataFileObjects (should be empty)
	buildErr := h.builder.BuildFromDataFile(pkgctx.NewSystemContext())

	if buildErr == nil {
		t.Error("Expected error when dataFileObjects is empty, but got nil")
	} else if buildErr.Error() != "no objects loaded from data file" {
		t.Errorf("Expected error 'no objects loaded from data file', got: %v", buildErr)
	}
}

// TestBuild_DataFileObjectsTakesPrecedence tests that dataFileObjects takes precedence over config.Kinds
func TestBuild_DataFileObjectsTakesPrecedence(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true, configTargetDir: true})
	h.builder.config.Kinds = []string{scenarioBuilderKindBacklogItem} // Set kinds (should be ignored if dataFileObjects is set)

	// Set dataFileObjects - should take precedence
	testLogger, err := buildWithAccountDataFileObjects(h)
	if err != nil {
		t.Errorf("Build: %v", err)
	}

	// Verify BuildFromDataFile was called (not the regular Build path)
	infoLogs := testLogger.getInfoLogs()
	if !hasInfoLogMessage(infoLogs, "Building scenario from data file") {
		t.Error("Expected 'Building scenario from data file' event (BuildFromDataFile path)")
	}
	if hasInfoLogMessage(infoLogs, "Building test scenario") {
		t.Error("Did not expect 'Building test scenario' event (regular Build path) when dataFileObjects is set")
	}
}

// TestFullCommandFlow_DataFileLoadAndBuild tests the full command flow: handleLoadDataFile -> Build -> BuildFromDataFile
// Runs without t.Parallel() so temp dir cleanup can succeed: async hash registry save worker may still
// be draining (saveBatchTimeout 100ms); a short wait allows it to finish before RemoveAll.
func TestFullCommandFlow_DataFileLoadAndBuild(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true, configTargetDir: true})

	// Create test YAML file
	dataFile := writeScenarioDataFile(t, h.root, `- kind: account
  title: System Account
  username: system
  status: active
- kind: workstream
  id: WS-001
  title: Test Workstream
  status: active
`)

	// Capture events - subscribe BEFORE loading data file
	testLogger := subscribeTestEventLogger(h.coordinator)

	// Step 1: Load data file (simulating handleLoadDataFile)
	loadScenarioDataFile(t, h.builder, dataFile)

	// Verify data was loaded
	if len(h.builder.dataFileObjects) == 0 {
		t.Fatal("Expected dataFileObjects to be populated after handleLoadDataFile")
	}

	// Wait for "Loaded objects from data file" event using callback
	if !testLogger.waitForInfoLog(func(entry testLogEntry) bool {
		return entry.message == "Loaded objects from data file"
	}, 2*time.Second) {
		infoLogs := testLogger.getInfoLogs()
		t.Errorf("Expected 'Loaded objects from data file' event after handleLoadDataFile, but got: %v", infoLogs)
	}

	// Step 2: Call Build (simulating runScenarioBuilder -> builder.Build())
	buildErr := h.builder.Build(pkgctx.NewSystemContext())

	// Wait for "Building scenario from data file" event using callback
	if !testLogger.waitForInfoLog(func(entry testLogEntry) bool {
		return entry.message == "Building scenario from data file"
	}, 2*time.Second) {
		infoLogs := testLogger.getInfoLogs()
		t.Error("Expected 'Building scenario from data file' event after Build()")
		t.Logf("Info logs received: %v", infoLogs)
	}

	// Build may return error for incomplete setup, but BuildFromDataFile should have been called
	if buildErr != nil {
		t.Logf("Build returned error (may be expected for test setup): %v", buildErr)
	}
	// Hash registry shutdown and teardown draining are handled deterministically by setupTestStorageProvider cleanup.
}

// TestHandleLoadDataFile_ActualYAMLFile tests with the actual scenario-data.yaml format
func TestHandleLoadDataFile_ActualYAMLFile(t *testing.T) {
	t.Parallel()
	// Use the actual scenario-data.yaml file if it exists (relative to project root)
	// Try multiple possible locations
	var dataFile string
	possiblePaths := []string{
		"test-scenarios/ai-job-search-tool/scenario-data.yaml",
		"../test-scenarios/ai-job-search-tool/scenario-data.yaml",
		filepath.Join("..", "..", "test-scenarios", "ai-job-search-tool", "scenario-data.yaml"),
	}

	found := false
	for _, path := range possiblePaths {
		if _, err := fileutil.Stat(path); err == nil {
			dataFile = path
			found = true
			break
		}
	}

	if !found {
		t.Skip("scenario-data.yaml not found in any expected location, skipping test")
	}

	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, logger: true})
	loadScenarioDataFile(t, h.builder, dataFile)

	// Verify objects were loaded
	if len(h.builder.dataFileObjects) == 0 {
		t.Error("Expected objects to be loaded from scenario-data.yaml, but got 0")
	} else {
		t.Logf("Successfully loaded %d objects from scenario-data.yaml", len(h.builder.dataFileObjects))
	}

	// Verify we have expected kinds
	kinds := make(map[string]int)
	for _, obj := range h.builder.dataFileObjects {
		if kind := objects.GetString(obj, objects.FieldKeyKind); kind != "" {
			kinds[kind]++
		}
	}

	// Check for expected kinds from the scenario
	expectedKinds := []string{"account", "workstream", "goal", scenarioBuilderKindBacklogItem}
	for _, expectedKind := range expectedKinds {
		if count, ok := kinds[expectedKind]; !ok || count == 0 {
			t.Errorf("Expected to find at least one %s object, but found %d", expectedKind, count)
		}
	}
}
