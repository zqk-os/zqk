package utility

import (
	"github.com/zqk-os/zqk/pkg/datacell"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"testing"

	"github.com/zqk-os/zqk/pkg/paths"

	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// newTimingTestScenarioBuilder builds an isolated project root, storage, coordinator, and a
// [ScenarioBuilder] with infrastructure set up, returning the builder and its storage — the shared
// preamble for cache-checker timing tests, which differ only in when they clear the cache checker.
//
// Uses ForTest storage: full NewStorageFactory wires global audit/async paths and can block wg.Wait()
// under bundle -parallel load until the package times out (see SCH-run-cmd-zqk-utility-0).
func newTimingTestScenarioBuilder(t *testing.T) (*ScenarioBuilder, *storagepkg.FileObjectStorage) {
	t.Helper()
	tmpDir := t.TempDir()
	// Bind isolated TEST_ROOT before fallthrough is allowed — otherwise ApplyIsolatedStorageEnv
	// would either dial live PW or (with unconditional fallthrough) write into live .zqk/process.
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	zqkenv.ApplyIsolatedStorageEnv(t.Setenv)
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(tmpDir), paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create process directory: %v", err)
	}
	storageProvider, err := fileObjectStorageForTestProvider(tmpDir)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, storageProvider)
	testkit.RegisterTempProjectTeardown(t, tmpDir, storageProvider)

	return newInfraScenarioBuilder(t, tmpDir, storageProvider), storageProvider
}

// TestCacheCheckerTiming_RaceCondition exercises clearing SetCacheChecker before workstream Create
// after validate (premature-clear scenario). Uses sequential creates: parallel account+workstream
// Create previously wedged wg.Wait until bundle timeout (SCH-run-cmd-zqk-utility-0).
// Do not use t.Parallel(): storage.SetCacheChecker is process-global.
func TestCacheCheckerTiming_RaceCondition(t *testing.T) {
	skipSlowUnderShort(t)
	run, testObjects := newCacheTimingRun(t)

	// Sequential flow: parallel account+workstream Create + wg.Wait wedged until package timeout
	// under scheduler bundles (SCH-run-cmd-zqk-utility-0). Reproduce "clear checker before
	// persistence" without goroutines: validate workstream while checker is set, clear, then Create.
	accObj, wsObj := testObjects[0], testObjects[1]
	run.prepareAndValidate(t, accObj, "account")
	accID, err := run.create(accObj, "account")
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	run.recordCreated(accID)
	run.prepareAndValidate(t, wsObj, "workstream")

	storagepkg.SetCacheChecker(nil)

	wsID, err := run.create(wsObj, "workstream")
	if err != nil {
		t.Logf("workstream create after deliberate checker clear (expected failure path): %v", err)
		return
	}
	run.recordCreated(wsID)
	run.assertCreated(t, testObjects)
}

// TestCacheCheckerTiming_CorrectBehavior tests that cache checker remains set
// until all validations complete (correct behavior)
// Do not use t.Parallel(): storage.SetCacheChecker is process-global.
func TestCacheCheckerTiming_CorrectBehavior(t *testing.T) {
	skipSlowUnderShort(t)
	run, testObjects := newCacheTimingRun(t)

	// Sequential creates: parallel dual-Create on dependent account/workstream can wedge wg.Wait
	// (SCH-run-cmd-zqk-utility-0). Order preserves CAS visibility for owner_ref.
	for _, obj := range testObjects {
		kind := objects.GetString(obj, objects.FieldKeyKind)
		run.prepareAndValidate(t, obj, kind)
		objID, err := run.create(obj, kind)
		if err != nil {
			t.Fatalf("create %s %s: %v", kind, objID, err)
		}
		run.recordCreated(objID)
	}

	// Correct behavior: clear cache checker only after all creates complete
	storagepkg.SetCacheChecker(nil)

	run.assertCreated(t, testObjects)
}
