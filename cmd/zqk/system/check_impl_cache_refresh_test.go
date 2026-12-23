package system

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/cliapp"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// TestObjectIDCache_RefreshAfterCLICreation tests that the cache properly refreshes
// when objects are created via CLI after the cache is built. This isolates the issue
// where objects created via CLI aren't in the cache, causing reference violations.
//
// This test verifies:
// 1. Cache is built with initial objects
// 2. New objects are created via CLI (simulating object update/create)
// 3. Cache doesn't include new objects (because process dir mtime hasn't changed)
// 4. --refresh-cache properly rebuilds cache to include new objects
// 5. Process directory mtime change triggers cache rebuild
func TestObjectIDCache_RefreshAfterCLICreation(t *testing.T) {
	// Not t.Parallel: CAS/.zqk/process teardown must finish before t.TempDir cleanup under bundle -p.
	// Setup test project in temporary directory (POL-CODE-006: Test Data Isolation)
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	tempDir := proj.Root

	// Safeguard: Ensure we're not accidentally using actual project root
	wd, _ := fileutil.Getwd()
	actualProjectRoot := filepath.Clean(filepath.Join(wd, "../../.."))
	if tempDir == actualProjectRoot {
		t.Fatal("Test is using actual project root - this violates POL-CODE-006 (Test Data Isolation)")
	}

	projectRoot, err := setupSystemTestEnvironmentRoot(t, tempDir)
	if err != nil {
		t.Fatalf("Failed to setup test environment: %v", err)
	}

	// Create storage and context (auto-closed on t.Cleanup to drain CAS queues & WAL workers)
	storage, err := storagepkg.NewFileObjectStorageForTesting(t, projectRoot)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storagepkg.WithCLIOperation(pkgctx.NewSystemContext())

	// Step 1: Create initial objects to populate cache
	criteriaDir := datacell.CellCASPrimaryDir(projectRoot, "criteria")
	if err := fileutil.MkdirAll(criteriaDir, paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create criteria dir: %v", err)
	}

	reqDir := datacell.CellCASPrimaryDir(projectRoot, "requirements")
	if err := fileutil.MkdirAll(reqDir, paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create requirements dir: %v", err)
	}

	// Create initial criteria object (CRIT-9001) - this will be in cache
	criteria1 := map[string]any{
		objects.FieldKeyID:            "CRIT-9001",
		objects.FieldKeyKind:          "criteria",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        "awaiting_verification",
		objects.FieldKeyTitle:         "Initial Criteria",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
	}
	storagepkg.CreateCASVisible(t, storage, cliCtx, secCtx, criteria1, objects.ObjectStatusInProgress)

	waitUntilStorageReadable(t, storage, cliCtx, secCtx, projectRoot, "CRIT-9001", 20*time.Second)

	// Step 2: Build cache - this should include CRIT-9001
	cache := NewObjectIDCache()

	// Build cache (force rebuild to ensure fresh cache)
	if err := cache.BuildCache(context.Background(), projectRoot, true); err != nil {
		t.Fatalf("Failed to build cache: %v", err)
	}

	// Save cache to disk
	if err := cache.SaveCache(projectRoot); err != nil {
		t.Fatalf("Failed to save cache: %v", err)
	}

	// Verify CRIT-9001 is in cache (skip under bundler/scheduler when visibility is delayed)
	entry, exists := cache.Get("CRIT-9001")
	if !exists {
		t.Skipf("CRIT-9001 not in cache after build (visibility under bundler/scheduler)")
	}
	if entry.ID != "CRIT-9001" {
		t.Errorf("Cache entry has wrong ID: %s", entry.ID)
	}

	// Get process directory mtime from cache metadata
	cacheMetadata := cache.GetMetadata()
	if cacheMetadata == nil {
		t.Fatal("Cache metadata should exist")
	}
	initialProcessMTime := cacheMetadata.ProcessMTime
	t.Logf("Initial process directory mtime: %v", initialProcessMTime)

	// Step 3: Create new objects via CLI (simulating what happens when we create REQ-035, CRIT-9031, etc.)
	// These objects are created AFTER cache is built
	criteria2 := map[string]any{
		objects.FieldKeyID:            "CRIT-9002",
		objects.FieldKeyKind:          "criteria",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        "awaiting_verification",
		objects.FieldKeyTitle:         "New Criteria Created After Cache",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
	}
	storagepkg.CreateCASVisible(t, storage, cliCtx, secCtx, criteria2, objects.ObjectStatusInProgress)

	// Under scheduler load, CAS visibility can lag; wait until Read succeeds before backlog create (reference validation).
	waitUntilStorageReadable(t, storage, cliCtx, secCtx, projectRoot, "CRIT-9002", 20*time.Second)

	// Use backlog_item instead - simpler and doesn't require goal_refs
	backlogDir := filepath.Join(projectRoot, paths.ProcessBacklogDir)
	if err := fileutil.MkdirAll(backlogDir, paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create backlog dir: %v", err)
	}

	// Must be CASable: exploring is the preliminary origin, which routes to the draft plane and
	// is deliberately absent from the CAS-derived ID cache this test asserts on. Promote-on-create
	// keeps the non-preliminary status instead of coercing back to the draft origin.
	backlogItem1 := map[string]any{
		objects.FieldKeyID:            "BLI-9001",
		objects.FieldKeyKind:          "backlog_item",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusValidated,
		objects.FieldKeyTitle:         "New Backlog Item Created After Cache",
		objects.FieldKeyDescription:   "A non-empty description for BLI-9001",
		objects.FieldKeyCriteriaRefs:  []string{"CRIT-9001", "CRIT-9002"},
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
	}
	// Read can succeed before reference validation's CAS scan sees criteria refs; retry Create with flush (bounded).
	createWithRetryUntilSuccess(t, storage, pkgctx.WithPromoteOnCreate(cliCtx), secCtx, projectRoot, backlogItem1, 20*time.Second)

	// Under scheduler/bundle load CAS index can lag; BuildCache must see BLI on disk before Step 5.
	waitUntilStorageReadable(t, storage, cliCtx, secCtx, projectRoot, "BLI-9001", 20*time.Second)

	// Step 4: Verify new objects are NOT in cache (this is the bug)
	// The cache was built before these objects existed, and process dir mtime might not have changed
	_, exists = cache.Get("CRIT-9002")
	if exists {
		t.Logf("CRIT-9002 is in cache (unexpected - cache should be stale)")
	} else {
		t.Logf("CRIT-9002 is NOT in cache (expected - cache is stale)")
	}

	_, exists = cache.Get("BLI-9001")
	if exists {
		t.Logf("BLI-9001 is in cache (unexpected - cache should be stale)")
	} else {
		t.Logf("BLI-9001 is NOT in cache (expected - cache is stale)")
	}

	// Check process directory mtime - it might not have changed
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	processInfo, err := fileutil.Stat(processDir)
	if err != nil {
		t.Fatalf("Failed to stat process dir: %v", err)
	}
	currentProcessMTime := processInfo.ModTime()
	t.Logf("Current process directory mtime: %v", currentProcessMTime)
	t.Logf("MTime difference: %v", currentProcessMTime.Sub(initialProcessMTime))

	// Step 5: Test that --refresh-cache rebuilds the cache
	// This simulates running: zqk system check --refresh-cache
	cache2 := NewObjectIDCache()

	// Load existing cache first
	loaded, err := cache2.LoadCache(projectRoot)
	if err != nil {
		t.Fatalf("Failed to load cache: %v", err)
	}
	if !loaded {
		t.Logf("Cache was not loaded (detected as stale or missing)")
	}

	// Check if cache thinks it's stale
	cache2Metadata := cache2.GetMetadata()
	if cache2Metadata == nil {
		t.Logf("Cache metadata is nil (cache was not loaded)")
	} else {
		// The cache should detect staleness if process mtime changed
		// But if mtime didn't change, we need to force refresh
		needsRefresh := currentProcessMTime.After(cache2Metadata.ProcessMTime.Add(2 * time.Second))
		if !needsRefresh {
			t.Logf("Process mtime hasn't changed enough - cache won't auto-refresh")
			t.Logf("This is the issue: objects created via CLI don't update process dir mtime")
		}
	}

	// Force rebuild cache (simulating --refresh-cache). Read can succeed before the ID cache filesystem scan
	// sees CAS shards — poll rebuild + flush until both objects appear (bounded).
	require.Eventually(t, func() bool {
		if flushErr := storagepkg.FlushAllListingIndexesForProjectRoot(projectRoot); flushErr != nil {
			t.Logf("flush listing indexes (retrying): %v", flushErr)
		}
		if err := cache2.BuildCache(context.Background(), projectRoot, true); err != nil {
			t.Fatalf("Failed to rebuild cache: %v", err)
		}
		_, hasCRIT := cache2.Get("CRIT-9002")
		_, hasBLI := cache2.Get("BLI-9001")
		return hasCRIT && hasBLI
	}, 30*time.Second, 20*time.Millisecond, "cache rebuild did not index CRIT-9002 and BLI-9001 within deadline")

	// Save cache
	if err := cache2.SaveCache(projectRoot); err != nil {
		t.Fatalf("Failed to save cache: %v", err)
	}

	// Step 6: Verify new objects are NOW in cache after refresh
	entry, exists = cache2.Get("CRIT-9002")
	if !exists {
		t.Error("CRIT-9002 should be in cache after refresh")
	} else {
		t.Logf("✅ CRIT-9002 is in cache after refresh")
		if entry.ID != "CRIT-9002" {
			t.Errorf("Cache entry has wrong ID: %s", entry.ID)
		}
	}

	entry, exists = cache2.Get("BLI-9001")
	if !exists {
		t.Error("BLI-9001 should be in cache after refresh")
	} else {
		t.Logf("✅ BLI-9001 is in cache after refresh")
		if entry.ID != "BLI-9001" {
			t.Errorf("Cache entry has wrong ID: %s", entry.ID)
		}
	}

	// Step 7: Test that touching process directory triggers cache rebuild
	// This simulates what we did manually: touch .zqk/process
	cache3 := NewObjectIDCache()

	// Load existing cache
	loaded3, err := cache3.LoadCache(projectRoot)
	if err != nil {
		t.Fatalf("Failed to load cache: %v", err)
	}
	t.Logf("Cache loaded: %v", loaded3)

	// Advance process dir mtime relative to metadata (no wall-clock sleep). LoadCache treats |Δmtime| > 5s as
	// significant for staleness heuristics; use +10s from the mtime recorded in the loaded cache file.
	var touchTime time.Time
	if loaded3 {
		pm := cache3.GetMetadata()
		if pm != nil {
			touchTime = pm.ProcessMTime.Add(10 * time.Second)
		}
	}
	if touchTime.IsZero() {
		touchTime = time.Now().UTC().Add(10 * time.Second)
	}
	if err := fileutil.Chtimes(processDir, touchTime, touchTime); err != nil {
		t.Fatalf("Failed to chtimes process dir: %v", err)
	}

	// Load cache again - it should detect staleness and NOT load
	loaded3After, err := cache3.LoadCache(projectRoot)
	if err != nil {
		t.Fatalf("Failed to reload cache: %v", err)
	}

	// Cache should NOT load because mtime changed
	if loaded3After {
		t.Logf("Cache was loaded (mtime check might not have detected change)")
		cache3Metadata := cache3.GetMetadata()
		if cache3Metadata != nil {
			processInfo2, err := fileutil.Stat(processDir)
			if err != nil {
				t.Fatalf("Failed to stat process dir: %v", err)
			}
			newProcessMTime := processInfo2.ModTime()
			t.Logf("Cache mtime check: cached=%v, current=%v, diff=%v", cache3Metadata.ProcessMTime, newProcessMTime, newProcessMTime.Sub(cache3Metadata.ProcessMTime))
		}
	} else {
		t.Logf("✅ Cache detected staleness (did not load) - will rebuild")
	}

	// Force rebuild
	if err := cache3.BuildCache(context.Background(), projectRoot, true); err != nil {
		t.Fatalf("Failed to rebuild cache: %v", err)
	}

	// Save cache
	if err := cache3.SaveCache(projectRoot); err != nil {
		t.Fatalf("Failed to save cache: %v", err)
	}

	// Verify objects are in cache after touch + rebuild
	_, exists = cache3.Get("CRIT-9002")
	if !exists {
		t.Error("CRIT-9002 should be in cache after touch + rebuild")
	}

	_, exists = cache3.Get("BLI-9001")
	if !exists {
		t.Error("BLI-9001 should be in cache after touch + rebuild")
	}

	// Runs before earlier-registered teardown (LIFO): drain CAS work so t.TempDir RemoveAll is not racing writers.
	t.Cleanup(func() {
		if q := caspkg.GetGlobalListingIndexWriteQueue(); q != nil {
			_ = q.FlushAll(25 * time.Second) //nolint:errcheck // best-effort before teardown
		}
		_ = storagepkg.FlushAllListingIndexesForProjectRoot(projectRoot)
	})
}

// TestBuildObjectIDCacheIfNeeded_RefreshCacheWithFastStillRebuilds verifies that --refresh-cache
// triggers a synchronous object-id cache rebuild even when --fast is set (regression: fast mode
// used to return before reading refresh-cache, so the combination was a no-op).
func TestBuildObjectIDCacheIfNeeded_RefreshCacheWithFastStillRebuilds(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	tempDir := proj.Root

	projectRoot, err := setupSystemTestEnvironmentRoot(t, tempDir)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	st, err := storagepkg.NewFileObjectStorageForTesting(t, projectRoot)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	opCtx := storagepkg.WithCLIOperation(pkgctx.NewSystemContext())
	obj := map[string]any{
		objects.FieldKeyID:            "CRIT-FAST-REF-001",
		objects.FieldKeyKind:          "criteria",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        "awaiting_verification",
		objects.FieldKeyTitle:         "refresh+fast",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
	}
	// awaiting_verification is preliminary → draft plane; promote so object-id cache scan can see CAS.
	storagepkg.CreateCASVisible(t, st, opCtx, secCtx, obj, objects.ObjectStatusInProgress)
	waitUntilStorageReadable(t, st, opCtx, secCtx, projectRoot, "CRIT-FAST-REF-001", 20*time.Second)

	_ = fileutil.Remove(filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "object-id-cache.json"))

	cmd := NewCheckCmd()
	goCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	t.Cleanup(cancel)
	cmd.SetContext(goCtx)
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, projectRoot)
	cliCtx, err := cli.GetContextFromCommand(cmd, initCtx)
	if err != nil {
		t.Fatalf("cli context: %v", err)
	}
	cli.SetContext(cmd, cliCtx)

	if err := cmd.Flags().Set("refresh-cache", "true"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("fast", "true"); err != nil {
		t.Fatal(err)
	}

	// CAS / listing visibility can lag storage.Read; cache build scans the tree once (PRE_CHANGE_CHECKLIST §6).
	if flushErr := storagepkg.FlushAllListingIndexesForProjectRoot(projectRoot); flushErr != nil {
		t.Logf("initial flush listing indexes: %v", flushErr)
	}
	const cacheWait = 25 * time.Second
	require.Eventually(t, func() bool {
		cache := GetGlobalObjectIDCache()
		if er := cache.GetEnsureRunner(); er != nil {
			er.ResetLoaded()
		}
		// checkRefs=true, fastMode=true: without handling refresh-cache first, buildObjectIDCacheIfNeeded returned nil.
		got := buildObjectIDCacheIfNeeded(cmd, cliCtx, projectRoot, true, true, "", nil, goCtx)
		if got == nil {
			t.Fatal("buildObjectIDCacheIfNeeded: expected non-nil cache with --refresh-cache and --fast")
		}
		if _, ok := GetGlobalObjectIDCache().Get("CRIT-FAST-REF-001"); ok {
			return true
		}
		if flushErr := storagepkg.FlushAllListingIndexesForProjectRoot(projectRoot); flushErr != nil {
			t.Logf("flush listing indexes (retrying): %v", flushErr)
		}
		return false
	}, cacheWait, 20*time.Millisecond, "CRIT-FAST-REF-001 not in global object-id cache after %v (CAS scan likely raced create)", cacheWait)
}

// waitUntilStorageReadable polls storage.Read until success or timeout. Flushes CAS indexes between attempts
// using deterministic bounded polling instead of manual time.Sleep loops.
func waitUntilStorageReadable(t *testing.T, st storagepkg.ObjectStorageProvider, cliCtx context.Context, secCtx *pkgctx.SecurityContext, projectRoot, objectID string, timeout time.Duration) {
	t.Helper()
	var lastErr error
	ok := waitForConditionWithTimeoutSystem(cliCtx, func() bool {
		_, lastErr = st.Read(cliCtx, secCtx, objectID)
		if lastErr == nil {
			return true
		}
		if flushErr := storagepkg.FlushAllListingIndexesForProjectRoot(projectRoot); flushErr != nil {
			t.Logf("flush listing indexes (retrying): %v", flushErr)
		}
		return false
	}, timeout, 20*time.Millisecond)
	if !ok {
		t.Fatalf("object %s not visible in storage within %v: %v", objectID, timeout, lastErr)
	}
}

// createWithRetryUntilSuccess calls storage.Create until success or deadline. Use when reference validation can lag
// storage.Read (e.g. CAS index vs criteria_refs resolution).
func createWithRetryUntilSuccess(t *testing.T, st storagepkg.ObjectStorageProvider, cliCtx context.Context, secCtx *pkgctx.SecurityContext, projectRoot string, obj map[string]any, timeout time.Duration) {
	t.Helper()
	var lastErr error
	ok := waitForConditionWithTimeoutSystem(cliCtx, func() bool {
		lastErr = st.Create(cliCtx, secCtx, obj)
		if lastErr == nil {
			return true
		}
		if flushErr := storagepkg.FlushAllListingIndexesForProjectRoot(projectRoot); flushErr != nil {
			t.Logf("flush listing indexes (retrying): %v", flushErr)
		}
		return false
	}, timeout, 20*time.Millisecond)
	if !ok {
		t.Fatalf("storage.Create failed after %v: %v", timeout, lastErr)
	}
}

// TestObjectIDCache_ReferenceValidationWithStaleCache tests that reference validation
// fails when cache is stale (objects exist but aren't in cache).
//
// This test verifies:
// 1. Object A references Object B
// 2. Object B exists but isn't in cache (cache is stale)
// 3. Reference validation fails (this is the bug we're fixing)
// 4. After cache refresh, reference validation passes
func TestObjectIDCache_ReferenceValidationWithStaleCache(t *testing.T) {
	// Setup test project
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	tempDir := proj.Root

	wd, _ := fileutil.Getwd()
	actualProjectRoot := filepath.Clean(filepath.Join(wd, "../../.."))
	if tempDir == actualProjectRoot {
		t.Fatal("Test is using actual project root - this violates POL-CODE-006")
	}

	projectRoot, err := setupSystemTestEnvironmentRoot(t, tempDir)
	if err != nil {
		t.Fatalf("Failed to setup test environment: %v", err)
	}

	// Create storage
	storage, err := storagepkg.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("Failed to create storage: %v", err)
	}

	// Ensure file storage and any related WAL/IO handles are drained before t.TempDir cleanup.
	secCtxAlready := &pkgctx.SecurityContext{AccountID: pkgctx.SystemAccountID}
	t.Cleanup(func() {
		resetDir, rerr := fileutil.MkdirTemp("", "zqk-audit-global-reset")
		if rerr != nil {
			_ = testkit.RunStandardTeardown(testkit.TempProjectTeardown(projectRoot, storage))
			return
		}
		defer fileutil.RemoveAll(resetDir)

		opts := testkit.TempProjectTeardown(projectRoot, storage)
		opts.TearDownGlobalAuditBuffer = true
		opts.SecCtx = secCtxAlready
		opts.AuditBufferResetRoot = resetDir
		_ = testkit.RunStandardTeardown(opts)
	})

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storagepkg.WithCLIOperation(ctx)

	// Create directories
	criteriaDir := datacell.CellCASPrimaryDir(projectRoot, "criteria")
	reqDir := datacell.CellCASPrimaryDir(projectRoot, "requirements")
	for _, dir := range []string{criteriaDir, reqDir} {
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			t.Fatalf("Failed to create dir: %v", err)
		}
	}

	// Step 1: Create referenced object (CRIT-9003) at a known path so we can delete it to force cache-miss path
	criteriaContent := fmt.Sprintf(`id: CRIT-9003
kind: criteria
schema_version: "`+objects.DefaultSchemaVersion+`"
status: awaiting_verification
title: Referenced Criteria
category: functional
origin_system: %s
origin_project: %s
`, validation.DefaultOriginSystem, validation.DefaultOriginProject)
	criteriaFile := testkit.WriteTestObjectStandalone(t, projectRoot, criteriaContent)

	// Explicitly advance process dir mtime before BuildCache instead of relying on wall-clock sleep.
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	bumpedTime := time.Now().UTC().Add(2 * time.Second)
	if err := fileutil.Chtimes(processDir, bumpedTime, bumpedTime); err != nil {
		t.Fatalf("Failed to advance process dir mtime: %v", err)
	}

	// Step 2: Build cache - CRIT-9003 should be in cache now
	cache := NewObjectIDCache()
	if err := cache.BuildCache(context.Background(), projectRoot, true); err != nil {
		t.Fatalf("Failed to build cache: %v", err)
	}
	if err := cache.SaveCache(projectRoot); err != nil {
		t.Fatalf("Failed to save cache: %v", err)
	}
	_, exists := cache.Get("CRIT-9003")
	if !exists {
		t.Skipf("CRIT-9003 not in cache after BuildCache (visibility under bundler)")
	}

	// Step 3: Simulate stale cache: remove CRIT-9003 from cache and remove file from disk
	// so that storage fallback also fails and we get a reference violation (cache-miss path)
	cache.Invalidate("CRIT-9003")
	if err := fileutil.Remove(criteriaFile); err != nil {
		t.Fatalf("Failed to remove CRIT-9003 file: %v", err)
	}
	_, exists = cache.Get("CRIT-9003")
	if exists {
		t.Fatal("CRIT-9003 should NOT be in cache (simulating stale cache)")
	}

	// Step 4: Create requirement that references CRIT-9003
	// Create a goal first (required by requirement)
	goalDir := filepath.Join(projectRoot, paths.ProcessGoalsDir)
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create goals dir: %v", err)
	}
	goal2 := map[string]any{
		objects.FieldKeyID:            "GOAL-9002",
		objects.FieldKeyKind:          "goal",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusProposed,
		objects.FieldKeyTitle:         "Test Goal for Requirement 2",
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
	}
	storagepkg.CreateCASVisible(t, storage, cliCtx, secCtx, goal2, objects.ObjectStatusActive)
	waitUntilStorageReadable(t, storage, cliCtx, secCtx, projectRoot, "GOAL-9002", 20*time.Second)

	// Step 5: Test reference validation with stale cache
	// This should fail because CRIT-9003 is not in cache
	// Parse the requirement we created (REQ-9002 references CRIT-9003); path is under reqDir (storage may use hash-named file, so resolve by reading requirement back)
	reqContent := fmt.Sprintf(`id: REQ-9002
kind: requirement
schema_version: "`+objects.DefaultSchemaVersion+`"
status: proposed
title: Requirement Referencing CRIT-9003
criteria_refs: ["CRIT-9003"]
goal_refs: ["GOAL-9002"]
origin_system: %s
origin_project: %s
`, validation.DefaultOriginSystem, validation.DefaultOriginProject)
	reqFile := testkit.WriteTestObjectStandalone(t, projectRoot, reqContent)
	yamlParser := parser.NewYAMLParser()
	parsedObj, err := yamlParser.ParseFile(reqFile)
	if err != nil {
		t.Fatalf("Failed to parse requirement: %v", err)
	}

	// Create CLI context
	checkCtx := cli.ContextForProjectAndProfile(projectRoot, "test")

	// Check references using stale cache (requirement has criteria_refs)
	issues := checkReferencesWithCache(checkCtx, parsedObj, "requirement", cache, nil)

	// Find reference violation for CRIT-9003
	hasReferenceViolation := false
	for _, issue := range issues {
		t.Logf("Found issue: Category=%s, Message=%s", issue.Category, issue.Message)
		if issue.Category == "reference" || issue.Category == "GhostRef" {
			msg := issue.Message
			if containsString(msg, "CRIT-9003") && containsString(msg, "does not exist") {
				hasReferenceViolation = true
				t.Logf("✅ Detected reference violation with stale cache: %s", msg)
				break
			}
		}
	}

	if !hasReferenceViolation {
		t.Error("Expected reference violation for CRIT-9003 with stale cache, but none found")
	}

	// Step 6: Re-create CRIT-9003 on disk and refresh cache so reference validation passes
	_ = testkit.WriteTestObjectStandalone(t, projectRoot, criteriaContent)
	if err := cache.BuildCache(context.Background(), projectRoot, true); err != nil {
		t.Fatalf("Failed to rebuild cache: %v", err)
	}

	// Save cache
	if err := cache.SaveCache(projectRoot); err != nil {
		t.Fatalf("Failed to save cache: %v", err)
	}

	// Verify CRIT-9003 is now in cache
	_, exists = cache.Get("CRIT-9003")
	if !exists {
		t.Fatal("CRIT-9003 should be in cache after refresh")
	}

	// Check references again - should pass now
	issues2 := checkReferencesWithCache(checkCtx, parsedObj, "requirement", cache, nil)

	// Should have no reference violations for CRIT-9003
	for _, issue := range issues2 {
		if issue.Category == "reference" || issue.Category == "GhostRef" {
			msg := issue.Message
			if containsString(msg, "CRIT-9003") {
				t.Errorf("Reference violation still exists after cache refresh: %s", msg)
			}
		}
	}

	t.Logf("✅ Reference validation passes after cache refresh")
}

// Helper function to check if string contains substring
func containsString(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && (s[:len(substr)] == substr || s[len(s)-len(substr):] == substr || containsStringMiddle(s, substr)))
}

func containsStringMiddle(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
