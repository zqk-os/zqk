package utility

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestResolveReferencesFromIDStream(t *testing.T) {
	t.Parallel()
	// Create coordinator (required for ScenarioBuilder)
	coordinator := coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})

	sb := &ScenarioBuilder{
		logger:      logging.NewEventLogger(pkgctx.NewSystemContext()),
		coordinator: coordinator,
	}
	idStream := make(map[string]string)
	idStreamMu := &sync.Mutex{}

	// Setup: Add some IDs to the stream
	idStreamMu.Lock()
	idStream["WS-001"] = "WS-001"               // Workstream ID
	idStream["GOAL-001"] = "GOAL-001"           // Goal ID
	idStream["ACC-TEST-USER"] = "ACC-TEST-USER" // Account ID
	idStreamMu.Unlock()

	tests := []struct {
		name     string
		obj      map[string]any
		expected map[string]any
	}{
		{
			name: "resolve single reference",
			obj: map[string]any{
				objects.FieldKeyKind:          "goal",
				objects.FieldKeyTitle:         "Test Goal",
				objects.FieldKeyWorkstreamRef: "WS-001",
			},
			expected: map[string]any{
				objects.FieldKeyKind:          "goal",
				objects.FieldKeyTitle:         "Test Goal",
				objects.FieldKeyWorkstreamRef: "WS-001", // Should remain WS-001 (already in stream)
			},
		},
		{
			name: "resolve list reference",
			obj: map[string]any{
				objects.FieldKeyKind:          "requirement",
				objects.FieldKeyTitle:         "Test Requirement",
				objects.FieldKeyGoalRefs:      []any{"GOAL-001", "GOAL-002"},
				objects.FieldKeyMilestoneRefs: []any{"MIL-001"},
			},
			expected: map[string]any{
				objects.FieldKeyKind:          "requirement",
				objects.FieldKeyTitle:         "Test Requirement",
				objects.FieldKeyGoalRefs:      []any{"GOAL-001", "GOAL-002"}, // GOAL-001 resolved, GOAL-002 not in stream
				objects.FieldKeyMilestoneRefs: []any{"MIL-001"},              // Not in stream
			},
		},
		{
			name: "resolve account reference",
			obj: map[string]any{
				objects.FieldKeyKind:     "workstream",
				objects.FieldKeyTitle:    "Test Workstream",
				objects.FieldKeyOwnerRef: "ACC-TEST-USER",
			},
			expected: map[string]any{
				objects.FieldKeyKind:     "workstream",
				objects.FieldKeyTitle:    "Test Workstream",
				objects.FieldKeyOwnerRef: "ACC-TEST-USER", // Already correct format
			},
		},
		{
			name: "no references to resolve",
			obj: map[string]any{
				objects.FieldKeyKind:  "milestone",
				objects.FieldKeyTitle: "Test Milestone",
			},
			expected: map[string]any{
				objects.FieldKeyKind:  "milestone",
				objects.FieldKeyTitle: "Test Milestone",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a copy of the object to avoid modifying the original
			objCopy := make(map[string]any)
			for k, v := range tt.obj {
				objCopy[k] = v
			}

			// Resolve references
			sb.resolveReferencesFromIDStream(objCopy, idStream, idStreamMu)

			// Check single references
			for fieldName, expectedValue := range tt.expected {
				if strings.HasSuffix(fieldName, "_ref") {
					actualValue := objCopy[fieldName]
					if actualValue != expectedValue {
						t.Errorf("Field %s: expected %v, got %v", fieldName, expectedValue, actualValue)
					}
				}
			}

			// Check list references
			for fieldName, expectedValue := range tt.expected {
				if strings.HasSuffix(fieldName, "_refs") {
					actualList := objCopy[fieldName]
					expectedList := expectedValue.([]any)
					if actualList == nil {
						t.Errorf("Field %s: expected list, got nil", fieldName)
						continue
					}
					actualListTyped := actualList.([]any)
					if len(actualListTyped) != len(expectedList) {
						t.Errorf("Field %s: expected length %d, got %d", fieldName, len(expectedList), len(actualListTyped))
						continue
					}
					// Check that resolved IDs are in the list
					for i, expectedID := range expectedList {
						if i < len(actualListTyped) {
							actualID := actualListTyped[i]
							// If expected ID is in stream, actual should match stream value
							if streamValue, inStream := idStream[expectedID.(string)]; inStream {
								if actualID != streamValue {
									t.Errorf("Field %s[%d]: expected %v (from stream), got %v", fieldName, i, streamValue, actualID)
								}
							} else {
								// Not in stream, should remain unchanged
								if actualID != expectedID {
									t.Errorf("Field %s[%d]: expected %v, got %v", fieldName, i, expectedID, actualID)
								}
							}
						}
					}
				}
			}
		})
	}
}

func TestCopyBootstrapConfigFiles_Idempotent(t *testing.T) {
	skipSlowUnderShort(t)
	// No t.Parallel(): this test calls os.Chdir, which mutates the working directory of the
	// whole test binary. Running it concurrently makes every relative path read by another
	// parallel test resolve against an arbitrary directory.
	// The function walks up from current directory to find .zqk/specs, so the source must be
	// reachable by walking up from the test's working directory.
	tmpDir := t.TempDir()
	sourceDir := filepath.Join(tmpDir, paths.ProcessInternalDir)
	targetDir := datacell.CellCASPrimaryDir(filepath.Join(tmpDir, "target"), "_internal")
	require.NoError(t, fileutil.MkdirAll(sourceDir, paths.DirPerm755), "create source directory")
	require.NoError(t, fileutil.MkdirAll(targetDir, paths.DirPerm755), "create target directory")

	// Create a test config file in source
	configContent := `version: "1.0.0"
kind_to_prefixes:
  test_kind:
    - TEST-
`
	sourceFile := filepath.Join(sourceDir, "id_prefixes_config.yaml")
	require.NoError(t, fileutil.WriteFile(sourceFile, []byte(configContent), paths.FilePerm644), "write source file")

	// Change to a subdirectory so the function can walk up to find the source
	testSubDir := filepath.Join(tmpDir, "test_subdir")
	require.NoError(t, fileutil.MkdirAll(testSubDir, paths.DirPerm755), "create test subdirectory")
	chdirForTest(t, testSubDir)

	// Create scenario builder with absolute target path
	absTargetDir, err := filepath.Abs(filepath.Join(tmpDir, "target"))
	require.NoError(t, err, "absolute target path")
	sb := &ScenarioBuilder{
		config: &ScenarioBuilderConfig{
			TargetDir: absTargetDir,
		},
		logger: logging.NewEventLogger(pkgctx.NewSystemContext()),
	}

	// Test 1: First copy should succeed
	require.NoError(t, sb.copyBootstrapConfigFiles(targetDir), "first copy")
	targetFile := filepath.Join(targetDir, "id_prefixes_config.yaml")
	if _, err := fileutil.Stat(targetFile); fileutil.IsNotExist(err) {
		t.Fatal("Target file was not created")
	}
	requireFileContent(t, targetFile, configContent, "Target file content doesn't match source")

	// Backdate both source and target mtimes deterministically so a rewrite would produce a strictly newer mtime.
	pastTime := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	require.NoError(t, os.Chtimes(sourceFile, pastTime, pastTime))
	require.NoError(t, os.Chtimes(targetFile, pastTime, pastTime))
	targetMTime1 := fileModTime(t, targetFile)

	// Second copy should not change the file (source hasn't changed). When every file is up to
	// date the function reports "no bootstrap config files found to copy", which is the expected
	// idempotent outcome; any other error is a failure.
	err = sb.copyBootstrapConfigFiles(targetDir)
	if err != nil && !strings.Contains(err.Error(), "no bootstrap config files found to copy") {
		t.Fatalf("Second copy failed with unexpected error: %v", err)
	}

	// Mtime should be preserved (not updated) since source hasn't changed
	// Note: On some filesystems, mtime might be slightly different due to precision
	// So we check that it's close (within 1 second)
	targetMTime2 := fileModTime(t, targetFile)
	if targetMTime2.After(targetMTime1.Add(1 * time.Second)) {
		t.Errorf("Target file mtime changed when it shouldn't have (idempotent check failed)")
	}

	// Test 3: Update source file and verify it gets copied
	updatedContent := `version: "1.0.0"
kind_to_prefixes:
  test_kind:
    - TEST-
    - TEST2-
`
	require.NoError(t, fileutil.WriteFile(sourceFile, []byte(updatedContent), paths.FilePerm644), "update source file")

	// Advance source mtime deterministically past target mtime
	newerTime := targetMTime2.Add(5 * time.Second)
	require.NoError(t, os.Chtimes(sourceFile, newerTime, newerTime))

	// Third copy should update the target (source is newer)
	require.NoError(t, sb.copyBootstrapConfigFiles(targetDir), "third copy")
	requireFileContent(t, targetFile, updatedContent, "Target file was not updated with new content")
}

func TestConfigFileWatcher_RegisterAndDetectChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping ConfigFileWatcher test in short mode (long poll/sleep and goroutine teardown)")
	}
	tmpDir := t.TempDir()
	internalDir := filepath.Join(tmpDir, paths.ProcessInternalDir)
	if err := fileutil.MkdirAll(internalDir, paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create internal directory: %v", err)
	}

	// Create a mock coordinator
	coordinator := coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	watcher := NewConfigFileWatcher(tmpDir, coordinator, logger)
	watcher.SetPollInterval(50 * time.Millisecond)

	// Register a test file
	var reloadCalled atomic.Bool
	watcher.RegisterFile("test_config.yaml", "config_test_changed", func() error {
		reloadCalled.Store(true)
		return nil
	})

	// Create the file
	testFile := filepath.Join(internalDir, "test_config.yaml")
	initialContent := "version: 1.0.0\n"
	if err := fileutil.WriteFile(testFile, []byte(initialContent), paths.FilePerm644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Start watcher
	ctx := pkgctx.NewSystemContext()
	if err := watcher.Start(ctx); err != nil {
		t.Fatalf("Failed to start watcher: %v", err)
	}
	defer watcher.Stop()

	// Wait deterministically for initial file state to be recorded by watcher
	require.Eventually(t, func() bool {
		watcher.mu.RLock()
		defer watcher.mu.RUnlock()
		st, ok := watcher.watchedFiles["test_config.yaml"]
		return ok && !st.MTime.IsZero()
	}, 2*time.Second, 10*time.Millisecond, "Watcher did not record initial file state")
	reloadCalled.Store(false)

	// Modify the file with a strictly newer mtime so change detection does not depend on wall-clock sleep
	updatedContent := "version: 2.0.0\n"
	if err := fileutil.WriteFile(testFile, []byte(updatedContent), paths.FilePerm644); err != nil {
		t.Fatalf("Failed to update test file: %v", err)
	}
	futureTime := time.Now().Add(2 * time.Second)
	require.NoError(t, os.Chtimes(testFile, futureTime, futureTime))

	// Wait deterministically for watcher to detect change
	require.Eventually(t, func() bool {
		return reloadCalled.Load()
	}, 2*time.Second, 20*time.Millisecond, "Reload function was not called when file changed")
}
