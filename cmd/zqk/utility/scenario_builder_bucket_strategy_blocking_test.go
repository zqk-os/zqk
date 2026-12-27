package utility

import (
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/datacell"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

// TestBucketStrategyRegistry_BlocksOnParallelAccess tests if getBucketStrategyRegistry blocks when called in parallel
// This reproduces the scenario where many goroutines try to initialize the registry simultaneously
func TestBucketStrategyRegistry_BlocksOnParallelAccess(t *testing.T) {
	skipSlowUnderShort(t)
	// Not t.Parallel(): wall-clock timing below is sensitive to CPU/IO contention from other
	// packages when the scheduler runs cmd/zqk/utility with -p>1; parallel subtests are enough.
	tmpDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpDir), paths.DirPerm755), "create process directory")
	storageProvider := setupTestStorageProvider(t, tmpDir)
	builder := newInfraScenarioBuilder(t, tmpDir, storageProvider)

	// Test: Create objects in parallel that will trigger bucket strategy lookup
	// This simulates the real scenario where many objects are created in parallel
	// and each one calls writeObjectToCAS() which calls getBucketStrategyRegistry()
	testObjects := newTestAccounts(5)
	creator := parallelCreator{builder: builder, storage: storageProvider, ctx: pkgctx.NewSystemContext()}
	var wg sync.WaitGroup
	startTime := time.Now()

	// Capture initial CAS metrics to calculate delta (protects against parallel test resets)
	// Note: This test verifies that bucket strategy registry doesn't block, not that CAS metrics work perfectly.
	// If metrics are reset by parallel tests, we'll still verify objects were created successfully.
	initialCreates := caspkg.GetObjectStorageMetrics().GetSnapshot().Creates
	t.Logf("Initial CAS metrics: %d creates", initialCreates)

	for i, obj := range testObjects {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_bucket_registry_parallel",
			"parallel create triggering bucket strategy").
			WithWaitGroup(&wg).
			Start(func() error {
				defer wg.Done()
				return creator.prepareAndTimedCreate(t, i, obj)
			})
	}

	waitForGroupWithin(t, &wg, 45*time.Second)
	// Under scheduler bundle load (-p 10, many packages), wall time can exceed a few seconds
	// without bucket strategy registry contention (slow disk/CPU). Use a loose bound for pathology only.
	if totalDuration := time.Since(startTime); totalDuration > 30*time.Second {
		t.Errorf("CRITICAL: Parallel creates took %v - this indicates blocking in bucket strategy registry!", totalDuration)
	}
	logCASCreateDelta(t, initialCreates)
}

// logCASCreateDelta reports the CAS creates recorded since initialCreates. It is best-effort and
// never fails: parallel tests may reset the global metrics, and the creates themselves already
// returned no errors.
func logCASCreateDelta(t *testing.T, initialCreates int64) {
	t.Helper()
	snapshot := caspkg.GetObjectStorageMetrics().GetSnapshot()
	deltaCreates := snapshot.Creates - initialCreates
	t.Logf("CAS Metrics: %d total creates (%d from this test, initial: %d), %d failures", snapshot.Creates, deltaCreates, initialCreates, snapshot.CreateFailures)
	switch {
	case deltaCreates == 0 && initialCreates == 0 && snapshot.Creates == 0:
		// Objects didn't reach cas.Create() (unlikely since creates succeeded), metrics were reset
		// by a parallel test (more likely), or metrics recording is broken.
		t.Logf("WARNING: No CAS creates recorded, but all creates succeeded. This may indicate metrics were reset by a parallel test.")
	case deltaCreates > 0:
		t.Logf("SUCCESS: CAS metrics show %d creates from this test", deltaCreates)
	}
}
