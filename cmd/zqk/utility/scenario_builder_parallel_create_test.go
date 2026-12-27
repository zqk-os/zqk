package utility

import (
	"fmt"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/datacell"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// TestParallelCreate_ReproducesIssue tests parallel object creation to reproduce the CAS metrics issue
// This isolates the problem to see if storage.Create() is actually being called and reaching cas.Create()
//
// Uses NewFileObjectStorageForTest (no WAL, synchronous Create) like TestParallelCreate_WithValidation.
// NewStorageFactory + parallel goroutines can deadlock: async validation scanners / write-behind
// leave Create blocked so wg.Wait never returns (see bundle utility test timeouts).
func TestParallelCreate_ReproducesIssue(t *testing.T) {
	skipSlowUnderShort(t)
	allowMetricsRecording(t)
	proj := newUtilityTestProject(t, utilityProjectOpts{kind: "utility.parallel_create"})
	builder := newInfraScenarioBuilder(t, proj.Root, proj.FileStorage)
	requireGeneratedSpecs(t, proj.Root)

	// Create test objects (simple ones without dependencies)
	testObjects := newTestAccounts(3)

	// Reset CAS metrics before test
	caspkg.ResetObjectStorageMetrics()

	// Create objects in parallel (simulating the scenario builder behavior)
	creator := parallelCreator{builder: builder, storage: proj.FileStorage, ctx: pkgctx.NewSystemContext()}
	var wg sync.WaitGroup
	var createErrors []error
	var createErrorsMu sync.Mutex
	for i, obj := range testObjects {
		// Do not call wg.Add here: goroutinelabels.Start already adds to the WaitGroup.
		goroutinelabels.NewGoroutine("test_parallel_create",
			"parallel create test").
			WithWaitGroup(&wg).
			WithErrorHandler(func(err error) {
				createErrorsMu.Lock()
				createErrors = append(createErrors, err)
				createErrorsMu.Unlock()
			}).
			Start(func() error { return creator.prepareAndTimedCreate(t, i, obj) })
	}
	wg.Wait()

	snapshot := logCASMetrics(t, "CAS Metrics After Parallel Create")
	t.Logf("Errors from goroutines: %d", len(createErrors))
	for i, err := range createErrors {
		t.Logf("Error %d: %v", i, err)
	}

	if snapshot.Creates == 0 {
		t.Errorf("CRITICAL: No CAS Create operations recorded! This reproduces the issue.")
		t.Errorf("storage.Create() was called %d times but cas.Create() was never reached", len(testObjects))
	}
	if snapshot.Creates != int64(len(testObjects)) {
		t.Errorf("Expected %d creates, got %d", len(testObjects), snapshot.Creates)
	}
	if len(createErrors) > 0 {
		t.Errorf("Got %d errors during creation: %v", len(createErrors), createErrors)
	}
}

// TestParallelCreate_WithValidation tests parallel creation with validation to see if validation is blocking.
// Runs without t.Parallel() so it does not contend with other tests for global CAS project root;
// otherwise "Skipping SetProjectRoot/SetStorage... different project root already set" causes flaky failures.
// Uses NewFileObjectStorageForTest (no WAL) so Create is synchronous and ref validation sees just-created objects.
func TestParallelCreate_WithValidation(t *testing.T) {
	skipSlowUnderShort(t)
	allowMetricsRecording(t)
	tmpDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpDir), paths.DirPerm755), "create process directory")

	// Use test storage (no WAL) so Create is synchronous and ref validation sees just-created objects.
	fileStorage, err := fileObjectStorageForTestProvider(tmpDir)
	require.NoError(t, err, "create storage")
	testkit.RegisterStorageTestCleanup(t, tmpDir, fileStorage)
	builder := newInfraScenarioBuilder(t, tmpDir, fileStorage)

	// Create test objects with references (to trigger validation)
	// schema_version is required (Tier 2) for validation to allow save.
	testObjects := []map[string]any{
		{
			objects.FieldKeyKind:          "account",
			objects.FieldKeyID:            "ACC-1785920548450214008-ce03e2b5",
			objects.FieldKeyTitle:         "Owner Account",
			objects.FieldKeyUsername:      "owner",
			objects.FieldKeyStatus:        scenarioBuilderStatusActive,
			objects.FieldKeySchemaVersion: scenarioBuilderSchemaV2,
		},
		{
			objects.FieldKeyKind:          "workstream",
			objects.FieldKeyID:            "WS-001",
			objects.FieldKeyTitle:         "Test Workstream",
			objects.FieldKeyStatus:        scenarioBuilderStatusActive,
			objects.FieldKeyOwnerRef:      "ACC-1785920548450214008-ce03e2b5", // Reference to first object
			objects.FieldKeyEntryPoint:    "README.md",                        // Required Tier 2 field
			objects.FieldKeySchemaVersion: scenarioBuilderSchemaV2,
		},
	}

	// Reset CAS metrics
	caspkg.ResetObjectStorageMetrics()

	// Create objects sequentially first (to establish dependencies) through the draft-plane
	// create / promote membrane.
	ctx := pkgctx.NewSystemContext()
	for i, obj := range testObjects {
		kind := objects.GetString(obj, objects.FieldKeyKind)
		t.Logf("Sequential create %d: %s %s", i, kind, objects.GetString(obj, objects.FieldKeyID))
		storage.CreateCASVisible(t, fileStorage, ctx, builder.secCtx, obj, scenarioBuilderStatusActive)
		// Flush this kind's CAS index so reference validation can find the object (next create or parallel).
		require.NoError(t, storage.FlushListingIndexForProjectRoot(tmpDir, kind), "flush CAS index for %s", kind)
	}

	// Now try parallel creation of objects that reference existing ones
	var parallelObjects []map[string]any
	for n := 1; n <= 2; n++ {
		parallelObjects = append(parallelObjects, map[string]any{
			objects.FieldKeyKind:          "goal",
			objects.FieldKeyID:            fmt.Sprintf("GOAL-%03d", n),
			objects.FieldKeyTitle:         fmt.Sprintf("Test Goal %d", n),
			objects.FieldKeyStatus:        scenarioBuilderStatusActive,
			objects.FieldKeyWorkstreamRef: "WS-001",
			objects.FieldKeySchemaVersion: scenarioBuilderSchemaV2,
		})
	}

	creator := parallelCreator{builder: builder, storage: fileStorage, ctx: ctx}
	var wg sync.WaitGroup
	for i, obj := range parallelObjects {
		goroutinelabels.NewGoroutine("test_parallel_with_refs",
			"parallel create with references").
			WithWaitGroup(&wg).
			Start(func() error { return creator.timedCreate(t, i, obj, true) })
	}
	waitForGroupWithin(t, &wg, 10*time.Second)

	snapshot := logCASMetrics(t, "CAS Metrics After Parallel Create With References")
	t.Logf("Expected: %d creates (2 sequential + 2 parallel)", len(testObjects)+len(parallelObjects))

	if snapshot.Creates == 0 && snapshot.Updates == 0 {
		t.Errorf("CRITICAL: No CAS Create/Update operations recorded!")
	}

	totalWrites := snapshot.Creates + snapshot.Updates
	if totalWrites < int64(len(testObjects)) {
		t.Errorf("Expected at least %d durable writes (sequential), got creates=%d updates=%d", len(testObjects), snapshot.Creates, snapshot.Updates)
	}
}
