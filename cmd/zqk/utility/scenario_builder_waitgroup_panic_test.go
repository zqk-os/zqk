package utility

import (
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"fmt"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"

	_ "github.com/zqk-os/zqk/pkg/specbuilder/bldr_lifecycle_v1"
	_ "github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2"
)

// cleanupStorageTestRoot registers the standard temp-project teardown pipeline (WAL, listing index,
// strip/scrub) so t.TempDir cleanup does not flake on leftover .zqk / process artifacts.
func cleanupStorageTestRoot(t *testing.T, tmpDir string, storageProvider storagepkg.ObjectStorageProvider) {
	t.Helper()
	storagepkg.SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return nil })
	t.Cleanup(func() {
		cli.UnregisterStorageForProjectRoot(tmpDir)
		storagepkg.ShutdownHashRegistriesForProjectTesting(tmpDir)
		if fs, ok := nildecode.DecodeNonNilPayload[*storagepkg.FileObjectStorage](storageProvider); ok {
			if err := storagepkg.RunProjectTestTeardown(storagepkg.TempProjectTeardown(tmpDir, fs)); err != nil {
				t.Logf("project test teardown: %v", err)
			}
		}
		if err := fileutil.RemoveAll(tmpDir); err != nil {
			t.Logf("remove storage test root: %v", err)
		}
	})
}

// TestWaitGroupPanic_Reproduce tests the WaitGroup panic that occurs when objects already exist
// This test reproduces the exact scenario: creating objects that already exist triggers audit events
// which may use WaitGroups internally, causing a "negative WaitGroup counter" panic
func TestWaitGroupPanic_Reproduce(t *testing.T) {
	skipSlowUnderShort(t)
	t.Parallel()
	f := newWaitGroupPanicFixture(t, "zqk-waitgroup-reproduce-*")

	// Create the account again (fails with "already exists"); this is the scenario that
	// triggers the WaitGroup panic.
	run := &duplicateCreateRun{}
	goroutinelabels.NewGoroutine("test_waitgroup_panic", "testing WaitGroup panic on duplicate create").
		WithWaitGroup(&run.layerWg).
		WithPanicHandler(run.onPanic(t)).
		StartSimple(func() {
			defer run.trackValidation(t)()
			f.createDuplicate(t, f.accountObj)
		})

	run.waitAndAssertNoPanics(t)
}

// TestWaitGroupPanic_ConcurrentDuplicateCreates tests concurrent creation of duplicate objects
// This more closely matches the scenario builder's concurrent processing
func TestWaitGroupPanic_ConcurrentDuplicateCreates(t *testing.T) {
	skipSlowUnderShort(t)
	t.Parallel()
	f := newWaitGroupPanicFixture(t, "zqk-waitgroup-dup-*")

	// Several goroutines create the same duplicate, simulating concurrent layer processing.
	run := &duplicateCreateRun{}
	concurrency := 3
	for i := 0; i < concurrency; i++ {
		goroutinelabels.NewGoroutine(fmt.Sprintf("scenario_builder_create_account_%d", i), fmt.Sprintf("creating account object ACC-TEST-USER in layer 1 (attempt %d)", i)).
			WithWaitGroup(&run.layerWg).
			WithPanicHandler(run.onPanic(t)).
			Start(func() error {
				defer run.trackValidation(t)()
				localAccountObj := map[string]any{
					objects.FieldKeyKind:          "account",
					objects.FieldKeyID:            "ACC-TEST-USER",
					objects.FieldKeyTitle:         "Test User Account",
					objects.FieldKeyStatus:        scenarioBuilderStatusActive,
					objects.FieldKeySchemaVersion: scenarioBuilderSchemaV2,
				}
				f.createDuplicate(t, localAccountObj)
				return nil
			})
	}

	run.waitAndAssertNoPanics(t)
}

// TestWaitGroupPanic_WithActiveValidations tests the exact scenario from scenario builder
// where activeValidations WaitGroup is used alongside layer WaitGroup
func TestWaitGroupPanic_WithActiveValidations(t *testing.T) {
	skipSlowUnderShort(t)
	t.Parallel()
	f := newWaitGroupPanicFixture(t, "zqk-waitgroup-activeval-*")

	// In the scenario builder an early return (e.g. prepareObjectFromDataFile failing) happens
	// before activeValidations.Add(1), so Done must only run once the validation is tracked even
	// if the duplicate create panics.
	run := &duplicateCreateRun{}
	goroutinelabels.NewGoroutine("scenario_builder_create_account_0", "creating account object ACC-TEST-USER in layer 1").
		WithWaitGroup(&run.layerWg).
		WithPanicHandler(run.onPanic(t)).
		Start(func() error {
			defer run.trackValidation(t)()
			f.createDuplicate(t, f.accountObj)
			return nil
		})

	run.waitAndAssertNoPanics(t)
}
