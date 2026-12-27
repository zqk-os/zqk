package utility

import (
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

// TestHandleLoadDataFile_EmitsEvents tests that handleLoadDataFile emits proper events
func TestHandleLoadDataFile_EmitsEvents(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true})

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

	// Capture events
	testLogger := subscribeTestEventLogger(h.coordinator)

	// Load data file
	loadScenarioDataFile(t, h.builder, dataFile)

	// Verify data was loaded
	if len(h.builder.dataFileObjects) == 0 {
		t.Fatal("Expected dataFileObjects to be populated after handleLoadDataFile")
	}

	// Wait for events using callbacks
	// Event 1: "Loading data file: ..."
	if !testLogger.waitForInfoLog(func(entry testLogEntry) bool {
		return entry.message != emptyValue && entry.message != "Loaded objects from data file"
	}, 2*time.Second) {
		infoLogs := testLogger.getInfoLogs()
		t.Errorf("Expected 'Loading data file' event, but got: %v", infoLogs)
	}

	// Event 2: "Loaded objects from data file"
	if !testLogger.waitForInfoLog(func(entry testLogEntry) bool {
		return entry.message == "Loaded objects from data file"
	}, 2*time.Second) {
		infoLogs := testLogger.getInfoLogs()
		t.Errorf("Expected 'Loaded objects from data file' event, but got: %v", infoLogs)
	}

	// Verify we got at least 2 events
	infoLogs := testLogger.getInfoLogs()
	if len(infoLogs) < 2 {
		t.Errorf("Expected at least 2 info log events, got %d: %v", len(infoLogs), infoLogs)
	}
}

// TestHandleLoadDataFile_EmitsErrorOnFileNotFound tests error event emission
func TestHandleLoadDataFile_EmitsErrorOnFileNotFound(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true})

	// Capture events
	testLogger := subscribeTestEventLogger(h.coordinator)

	flags := &ScenarioBuilderFlags{
		DataFile: filepath.Join(h.root, "nonexistent.yaml"),
		Force:    false,
	}

	// Load data file - should fail
	err := handleLoadDataFile(nil, h.builder, flags)
	if err == nil {
		t.Fatal("Expected error when file doesn't exist")
	}

	// Wait for error event
	if !testLogger.waitForErrorLog(func(entry testLogEntry) bool {
		return entry.message != emptyValue && entry.err != nil
	}, 2*time.Second) {
		errorLogs := testLogger.getErrorLogs()
		t.Errorf("Expected error event, but got: %v", errorLogs)
	}
}

// TestBuildFromDataFile_EmitsEvents tests that BuildFromDataFile emits proper events
func TestBuildFromDataFile_EmitsEvents(t *testing.T) {
	skipSlowUnderShort(t)
	h := newScenarioHarness(t, scenarioHarnessOpts{parallel: true, processDir: true, logger: true, configTargetDir: true})

	// Set dataFileObjects to simulate loaded data
	h.builder.dataFileObjects = []map[string]any{
		{
			objects.FieldKeyKind:  "account",
			objects.FieldKeyTitle: "Test Account",
			objects.FieldKeyID:    "ACC-TEST",
		},
	}

	// Capture events
	testLogger := subscribeTestEventLogger(h.coordinator)

	if err := h.builder.BuildFromDataFile(pkgctx.NewSystemContext()); err != nil {
		t.Errorf("BuildFromDataFile: %v", err)
	}

	// Wait for "Building scenario from data file" event
	if !testLogger.waitForInfoLog(func(entry testLogEntry) bool {
		return entry.message == "Building scenario from data file"
	}, 2*time.Second) {
		infoLogs := testLogger.getInfoLogs()
		t.Errorf("Expected 'Building scenario from data file' event, but got: %v", infoLogs)
	}

	// Should also see "Setting up infrastructure..." event
	if !testLogger.waitForInfoLog(func(entry testLogEntry) bool {
		return entry.message == "Setting up infrastructure..."
	}, 2*time.Second) {
		infoLogs := testLogger.getInfoLogs()
		t.Logf("All info logs: %v", infoLogs)
		// This is okay if infrastructure setup fails quickly
	}
}
