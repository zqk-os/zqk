package storage

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	lockContentionLargeRefCount   = 2000
	lockContentionDepsPerRef      = 3
	lockContentionReloadWorkers   = 2
	lockContentionLoadWorkers     = 2
	lockContentionSaveWorkers     = 2
	lockContentionReaderWorkers   = 4
	lockContentionWriterWorkers   = 2
	lockContentionReloadIters     = 6
	lockContentionLoadIters       = 6
	lockContentionSaveIters       = 6
	lockContentionReaderIters     = 20
	lockContentionWriterIters     = 30
	lockContentionPersistFileName = "reverse_reference_index_persist.go"
	lockContentionWrongVersion    = "999.0"
)

func persistSourcePathForTest(t *testing.T) string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed to locate test file")
	}
	return filepath.Join(filepath.Dir(currentFile), lockContentionPersistFileName)
}

func findFuncDeclByName(file *ast.File, funcName string) *ast.FuncDecl {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name != nil && fn.Name.Name == funcName {
			return fn
		}
	}
	return nil
}

func isSelectorNamed(expr ast.Expr, selName string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel != nil && sel.Sel.Name == selName
}

func isLenOfFieldCall(expr ast.Expr, fieldName string) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	ident, ok := call.Fun.(*ast.Ident)
	if !ok || ident.Name != "len" {
		return false
	}
	return isSelectorNamed(call.Args[0], fieldName)
}

func assertSaveCacheStaticFloor(t *testing.T, saveFn *ast.FuncDecl) {
	t.Helper()
	if saveFn == nil {
		t.Fatal("SaveCache declaration not found in reverse_reference_index_persist.go")
	}

	var (
		hasSaveGetCountLock     bool
		hasReadLockCall         bool
		savePrepareLockCount    int
		entryCountFromIndexInWL bool
		entryCountAssignedInWL  bool
	)

	ast.Inspect(saveFn.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if node.Sel != nil && node.Sel.Name == "LockNameReverseReferenceIndexSaveGetCount" {
				hasSaveGetCountLock = true
			}
		case *ast.CallExpr:
			if isSelectorNamed(node.Fun, "withReadLock") {
				hasReadLockCall = true
			}
			if isSelectorNamed(node.Fun, "withWriteLock") && len(node.Args) >= 2 &&
				isSelectorNamed(node.Args[0], "LockNameReverseReferenceIndexSavePrepare") {
				savePrepareLockCount++
				ast.Inspect(node.Args[1], func(inner ast.Node) bool {
					switch stmt := inner.(type) {
					case *ast.AssignStmt:
						for i, rhs := range stmt.Rhs {
							if i < len(stmt.Lhs) && isLenOfFieldCall(rhs, "index") {
								if lhsIdent, ok := stmt.Lhs[i].(*ast.Ident); ok && lhsIdent.Name == "entryCount" {
									entryCountFromIndexInWL = true
								}
							}
						}
					case *ast.KeyValueExpr:
						if keyIdent, ok := stmt.Key.(*ast.Ident); ok && keyIdent.Name == "EntryCount" {
							entryCountAssignedInWL = true
						}
					}
					return true
				})
			}
		}
		return true
	})

	if hasSaveGetCountLock {
		t.Error("SaveCache must not reference LockNameReverseReferenceIndexSaveGetCount")
	}
	if hasReadLockCall {
		t.Error("SaveCache must not acquire withReadLock before SavePrepare")
	}
	if savePrepareLockCount != 1 {
		t.Errorf("SaveCache SavePrepare write lock count = %d, want 1", savePrepareLockCount)
	}
	if !entryCountFromIndexInWL || !entryCountAssignedInWL {
		t.Errorf("SaveCache must compute entryCount from len(r.index) and assign EntryCount inside SavePrepare (fromIndex=%v, assigned=%v)",
			entryCountFromIndexInWL, entryCountAssignedInWL)
	}
}

func assertLoadCacheFromDiskStaticFloor(t *testing.T, loadFn *ast.FuncDecl) {
	t.Helper()
	if loadFn == nil {
		t.Fatal("loadCacheFromDisk declaration not found in reverse_reference_index_persist.go")
	}

	var (
		buildCallPos       token.Pos
		writeLockPos       token.Pos
		buildInsideLock    bool
		hasLoadLockName    bool
		writeLockCallCount int
	)

	ast.Inspect(loadFn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == "buildReverseReferenceMapsFromCache" {
			if !buildCallPos.IsValid() {
				buildCallPos = call.Pos()
			}
		}
		if isSelectorNamed(call.Fun, "withWriteLock") {
			writeLockCallCount++
			if !writeLockPos.IsValid() {
				writeLockPos = call.Pos()
			}
			if len(call.Args) >= 1 && isSelectorNamed(call.Args[0], "LockNameReverseReferenceIndexLoad") {
				hasLoadLockName = true
			}
			if len(call.Args) >= 2 {
				ast.Inspect(call.Args[1], func(inner ast.Node) bool {
					if innerCall, ok := inner.(*ast.CallExpr); ok {
						if ident, ok := innerCall.Fun.(*ast.Ident); ok && ident.Name == "buildReverseReferenceMapsFromCache" {
							buildInsideLock = true
						}
					}
					return true
				})
			}
		}
		return true
	})

	if !buildCallPos.IsValid() {
		t.Fatal("loadCacheFromDisk must call buildReverseReferenceMapsFromCache off-lock")
	}
	if !writeLockPos.IsValid() || !hasLoadLockName || writeLockCallCount != 1 {
		t.Fatalf("loadCacheFromDisk must acquire LockNameReverseReferenceIndexLoad once (count=%d, hasLockName=%v)",
			writeLockCallCount, hasLoadLockName)
	}
	if buildInsideLock || buildCallPos >= writeLockPos {
		t.Fatalf("buildReverseReferenceMapsFromCache must execute strictly before withWriteLock (buildPos=%d, lockPos=%d, inside=%v)",
			buildCallPos, writeLockPos, buildInsideLock)
	}
}

func assertCommitLoadedMapsStaticFloor(t *testing.T, commitFn *ast.FuncDecl) {
	t.Helper()
	if commitFn == nil {
		t.Fatal("commitLoadedMapsLocked declaration not found in reverse_reference_index_persist.go")
	}
	ast.Inspect(commitFn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == "mergeReverseReferenceMapsOffLock" {
			t.Fatal("commitLoadedMapsLocked must never call mergeReverseReferenceMapsOffLock under r.mu")
		}
		return true
	})
}

func assertStringSliceMapSetsEqual(t *testing.T, label string, got, want map[string][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: map length = %d, want %d (got=%v, want=%v)", label, len(got), len(want), got, want)
	}
	for k, wantVals := range want {
		gotVals, exists := got[k]
		if !exists {
			t.Fatalf("%s: missing key %q", label, k)
		}
		gotCopy := append([]string(nil), gotVals...)
		wantCopy := append([]string(nil), wantVals...)
		sort.Strings(gotCopy)
		sort.Strings(wantCopy)
		if !slices.Equal(gotCopy, wantCopy) {
			t.Fatalf("%s[%q] = %v, want %v", label, k, gotCopy, wantCopy)
		}
		for i := 1; i < len(gotCopy); i++ {
			if gotCopy[i] == gotCopy[i-1] {
				t.Fatalf("%s[%q] contains duplicate element %q", label, k, gotCopy[i])
			}
		}
	}
}

func withReverseRefIndexReadSnapshot(idx *ReverseReferenceIndex, fn func(index, forwardIndex map[string][]string)) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	fn(idx.index, idx.forwardIndex)
}

func assertReverseRefBidirectionalIntegrity(t *testing.T, idx *ReverseReferenceIndex) {
	t.Helper()
	withReverseRefIndexReadSnapshot(idx, func(index, forwardIndex map[string][]string) {
		for referencedID, deps := range index {
			seen := make(map[string]struct{}, len(deps))
			for _, dep := range deps {
				if _, dup := seen[dep]; dup {
					t.Fatalf("duplicate dependent %q under referencedID %q", dep, referencedID)
				}
				seen[dep] = struct{}{}
				if !slices.Contains(forwardIndex[dep], referencedID) {
					t.Fatalf("missing forward edge %q -> %q present in reverse index", dep, referencedID)
				}
			}
		}
		for objectID, refs := range forwardIndex {
			seen := make(map[string]struct{}, len(refs))
			for _, ref := range refs {
				if _, dup := seen[ref]; dup {
					t.Fatalf("duplicate forward ref %q under objectID %q", ref, objectID)
				}
				seen[ref] = struct{}{}
				if !slices.Contains(index[ref], objectID) {
					t.Fatalf("missing reverse edge %q <- %q present in forward index", ref, objectID)
				}
			}
		}
	})
}

func seedLargeReverseRefCacheForTest(t *testing.T, projectRoot string) {
	t.Helper()
	rawLarge := make(map[string][]string, lockContentionLargeRefCount)
	for refNum := range lockContentionLargeRefCount {
		refID := fmt.Sprintf("REQ-LARGE-%04d", refNum)
		deps := make([]string, 0, lockContentionDepsPerRef)
		for depIdx := range lockContentionDepsPerRef {
			deps = append(deps, fmt.Sprintf("BLI-LARGE-%04d-%d", refNum, depIdx))
		}
		rawLarge[refID] = deps
	}
	seedIdx := NewReverseReferenceIndexForProject(projectRoot)
	seedIdx.index, seedIdx.forwardIndex = buildReverseReferenceMapsFromCache(rawLarge)
	seedIdx.isReady.Store(true)
	if err := seedIdx.SaveCache(projectRoot); err != nil {
		t.Fatalf("seed SaveCache: %v", err)
	}
}

func assertMergeLoadPreservesPreexistingEdges(t *testing.T, projectRoot string) {
	t.Helper()
	mergeIdx := NewReverseReferenceIndexForProject(projectRoot)
	mergeIdx.AddReference("BLI-PREEXISTING", "REQ-PREEXISTING")
	loadedMerge, err := mergeIdx.LoadCache(projectRoot)
	if err != nil || !loadedMerge {
		t.Fatalf("merge LoadCache: loaded=%v err=%v", loadedMerge, err)
	}
	if deps := mergeIdx.GetDependents("REQ-PREEXISTING"); !slices.Equal(deps, []string{"BLI-PREEXISTING"}) {
		t.Fatalf("merge LoadCache lost pre-existing in-memory edge: got %v", deps)
	}
	if mergeIdx.ReferencedIDCount() != lockContentionLargeRefCount+1 {
		t.Fatalf("merge LoadCache ReferencedIDCount = %d, want %d", mergeIdx.ReferencedIDCount(), lockContentionLargeRefCount+1)
	}
	assertReverseRefBidirectionalIntegrity(t, mergeIdx)
}

func spawnContextWorker(ctx stdcontext.Context, wg *sync.WaitGroup, worker func(stdcontext.Context)) {
	wg.Add(1)
	goroutinelabels.NewGoroutine(
		"reverse_ref_lock_contention_worker",
		"run concurrent reverse reference index contention worker",
	).StartSimple(func() {
		defer wg.Done()
		worker(ctx)
	})
}

func spawnReverseRefCacheOps(
	ctx stdcontext.Context,
	wg *sync.WaitGroup,
	workers, iters int,
	recordErr func(error),
	op func() error,
) {
	for range workers {
		spawnContextWorker(ctx, wg, func(workerCtx stdcontext.Context) {
			for range iters {
				if err := workerCtx.Err(); err != nil {
					recordErr(err)
					return
				}
				if err := op(); err != nil {
					recordErr(err)
					return
				}
			}
		})
	}
}

func runConcurrentReverseRefStress(ctx stdcontext.Context, idx *ReverseReferenceIndex, projectRoot string) []error {
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		opErrors []error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		opErrors = append(opErrors, err)
		errMu.Unlock()
	}

	spawnReverseRefCacheOps(ctx, &wg, lockContentionReloadWorkers, lockContentionReloadIters, recordErr, func() error {
		ok, reloadErr := idx.reloadCacheFromDisk(projectRoot)
		if reloadErr != nil {
			return fmt.Errorf("reloadCacheFromDisk: %w", reloadErr)
		}
		if !ok {
			return fmt.Errorf("reloadCacheFromDisk returned ok=false on valid cache")
		}
		return nil
	})

	spawnReverseRefCacheOps(ctx, &wg, lockContentionLoadWorkers, lockContentionLoadIters, recordErr, func() error {
		ok, loadErr := idx.LoadCache(projectRoot)
		if loadErr != nil {
			return fmt.Errorf("LoadCache: %w", loadErr)
		}
		if !ok {
			return fmt.Errorf("LoadCache returned ok=false on valid cache")
		}
		return nil
	})

	spawnReverseRefCacheOps(ctx, &wg, lockContentionSaveWorkers, lockContentionSaveIters, recordErr, func() error {
		if saveErr := idx.SaveCache(projectRoot); saveErr != nil {
			return fmt.Errorf("SaveCache: %w", saveErr)
		}
		return nil
	})

	for workerID := range lockContentionReaderWorkers {
		id := workerID
		spawnContextWorker(ctx, &wg, func(workerCtx stdcontext.Context) {
			for iter := range lockContentionReaderIters {
				refNum := (id*lockContentionReaderIters + iter) % lockContentionLargeRefCount
				refID := fmt.Sprintf("REQ-LARGE-%04d", refNum)
				if _, depErr := idx.GetDependentsWithContext(workerCtx, refID); depErr != nil {
					recordErr(fmt.Errorf("GetDependentsWithContext(%s): %w", refID, depErr))
					return
				}
				if refs := idx.GetReferencedObjectIDs(fmt.Sprintf("BLI-LARGE-%04d-0", refNum)); len(refs) == 0 {
					recordErr(fmt.Errorf("GetReferencedObjectIDs returned empty for seeded edge %d", refNum))
					return
				}
				if count := idx.ReferencedIDCount(); count < lockContentionLargeRefCount {
					recordErr(fmt.Errorf("ReferencedIDCount shrunk to %d (< %d)", count, lockContentionLargeRefCount))
					return
				}
			}
		})
	}

	for workerID := range lockContentionWriterWorkers {
		id := workerID
		spawnContextWorker(ctx, &wg, func(workerCtx stdcontext.Context) {
			for iter := range lockContentionWriterIters {
				if err := workerCtx.Err(); err != nil {
					recordErr(err)
					return
				}
				refID := fmt.Sprintf("REQ-CONC-%02d-%03d", id, iter)
				depID := fmt.Sprintf("BLI-CONC-%02d-%03d", id, iter)
				idx.AddReference(depID, refID)
			}
		})
	}

	wg.Wait()
	return opErrors
}

func assertPersistedReverseRefCacheConsistent(t *testing.T, projectRoot string, idx *ReverseReferenceIndex) {
	t.Helper()
	if err := idx.SaveCache(projectRoot); err != nil {
		t.Fatalf("final SaveCache: %v", err)
	}
	assertReverseRefBidirectionalIntegrity(t, idx)

	cachePath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	rawBytes, err := fileutil.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", cachePath, err)
	}
	var persisted reverseReferenceCacheData
	if err := json.Unmarshal(rawBytes, &persisted); err != nil {
		t.Fatalf("Unmarshal persisted cache: %v", err)
	}
	if persisted.Metadata == nil {
		t.Fatal("persisted cache metadata is nil")
	}
	if persisted.Metadata.EntryCount != len(persisted.Index) {
		t.Fatalf("persisted metadata.EntryCount = %d, want len(Index) = %d", persisted.Metadata.EntryCount, len(persisted.Index))
	}
	if len(persisted.Index) < lockContentionLargeRefCount {
		t.Fatalf("persisted index shrunk unexpectedly: len=%d, want >= %d", len(persisted.Index), lockContentionLargeRefCount)
	}

	reloaded := NewReverseReferenceIndexForProject(projectRoot)
	reloadedOK, err := reloaded.LoadCache(projectRoot)
	if err != nil || !reloadedOK {
		t.Fatalf("verification LoadCache: loaded=%v err=%v", reloadedOK, err)
	}
	if reloaded.ReferencedIDCount() != persisted.Metadata.EntryCount {
		t.Fatalf("reloaded ReferencedIDCount = %d, want %d", reloaded.ReferencedIDCount(), persisted.Metadata.EntryCount)
	}
	assertReverseRefBidirectionalIntegrity(t, reloaded)
}

func assertSentinelEdgesIntact(t *testing.T, label string, idx *ReverseReferenceIndex) {
	t.Helper()
	wantIndex := map[string][]string{
		"REF-SENTINEL-1": {"DEP-SENTINEL-1"},
		"REF-SENTINEL-2": {"DEP-SENTINEL-2"},
	}
	wantForward := map[string][]string{
		"DEP-SENTINEL-1": {"REF-SENTINEL-1"},
		"DEP-SENTINEL-2": {"REF-SENTINEL-2"},
	}
	withReverseRefIndexReadSnapshot(idx, func(index, forwardIndex map[string][]string) {
		assertStringSliceMapSetsEqual(t, label+".index", index, wantIndex)
		assertStringSliceMapSetsEqual(t, label+".forwardIndex", forwardIndex, wantForward)
	})
}

type adversarialReverseRefCacheCase struct {
	name  string
	setup func()
}

func buildAdversarialReverseRefCacheCases(t *testing.T, projectRoot, otherRoot, cachePath string) []adversarialReverseRefCacheCase {
	t.Helper()
	mustWritePayload := func(payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if err := fileutil.EnsureDir(filepath.Dir(cachePath)); err != nil {
			t.Fatalf("EnsureDir: %v", err)
		}
		if err := fileutil.WriteStandardFile(cachePath, b); err != nil {
			t.Fatalf("WriteStandardFile: %v", err)
		}
	}

	return []adversarialReverseRefCacheCase{
		{
			name: "missing_cache_file",
			setup: func() {
				if err := fileutil.Remove(cachePath); err != nil && !fileutil.IsNotExist(err) {
					t.Fatalf("Remove(%s): %v", cachePath, err)
				}
			},
		},
		{
			name: "corrupt_json",
			setup: func() {
				if err := fileutil.EnsureDir(filepath.Dir(cachePath)); err != nil {
					t.Fatalf("EnsureDir: %v", err)
				}
				if err := fileutil.WriteStandardFile(cachePath, []byte("{corrupt-json")); err != nil {
					t.Fatalf("WriteStandardFile: %v", err)
				}
			},
		},
		{
			name: "nil_metadata",
			setup: func() {
				mustWritePayload(reverseReferenceCacheData{
					Metadata: nil,
					Index:    map[string][]string{"REF-ADV": {"DEP-ADV"}},
				})
			},
		},
		{
			name: "wrong_schema_version",
			setup: func() {
				mustWritePayload(reverseReferenceCacheData{
					Metadata: &ReverseReferenceIndexMetadata{
						Version:     lockContentionWrongVersion,
						BuildTime:   time.Now(),
						ProjectRoot: projectRoot,
						EntryCount:  1,
					},
					Index: map[string][]string{"REF-ADV": {"DEP-ADV"}},
				})
			},
		},
		{
			name: "mismatched_project_root",
			setup: func() {
				mustWritePayload(reverseReferenceCacheData{
					Metadata: &ReverseReferenceIndexMetadata{
						Version:     reverseReferenceIndexVersion,
						BuildTime:   time.Now(),
						ProjectRoot: otherRoot,
						EntryCount:  1,
					},
					Index: map[string][]string{"REF-ADV": {"DEP-ADV"}},
				})
			},
		},
	}
}

// TestReverseReferenceIndexLockContention_StaticFloorInvariant verifies via Go AST inspection
// that SaveCache eliminates the redundant SaveGetCount read lock and computes EntryCount
// authoritatively inside SavePrepare, loadCacheFromDisk builds maps off-lock before acquiring
// the write lock, and buildReverseReferenceMapsFromCache matches addReferenceLocked semantics.
func TestReverseReferenceIndexLockContention_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	persistPath := persistSourcePathForTest(t)
	parsedFile, err := parser.ParseFile(fset, persistPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", persistPath, err)
	}

	assertSaveCacheStaticFloor(t, findFuncDeclByName(parsedFile, "SaveCache"))
	assertLoadCacheFromDiskStaticFloor(t, findFuncDeclByName(parsedFile, "loadCacheFromDisk"))
	assertCommitLoadedMapsStaticFloor(t, findFuncDeclByName(parsedFile, "commitLoadedMapsLocked"))

	// Verify buildReverseReferenceMapsFromCache matches addReferenceLocked edge semantics
	// identically across duplicate edges, empty slices, and empty IDs.
	rawIndex := map[string][]string{
		"REQ-001":   {"BLI-001", "BLI-002", "BLI-001"},
		"REQ-002":   {"BLI-002", "BLI-003", "BLI-003"},
		"REQ-EMPTY": {},
		"REQ-BLANK": {emptyValue, "BLI-004", emptyValue},
		emptyValue:  {"BLI-005", "BLI-005"},
	}

	gotIndex, gotForward := buildReverseReferenceMapsFromCache(rawIndex)

	baseline := NewReverseReferenceIndex()
	for referencedID, deps := range rawIndex {
		for _, dep := range deps {
			baseline.addReferenceLocked(dep, referencedID)
		}
	}

	assertStringSliceMapSetsEqual(t, "index", gotIndex, baseline.index)
	assertStringSliceMapSetsEqual(t, "forwardIndex", gotForward, baseline.forwardIndex)

	emptyIdx, emptyFwd := buildReverseReferenceMapsFromCache(nil)
	if emptyIdx == nil || emptyFwd == nil || len(emptyIdx) != 0 || len(emptyFwd) != 0 {
		t.Fatalf("buildReverseReferenceMapsFromCache(nil) = (%v, %v), want non-nil empty maps", emptyIdx, emptyFwd)
	}
}

// TestReverseReferenceIndexLockContention_OperationalDynamicProof verifies that concurrent
// reloadCacheFromDisk, LoadCache, SaveCache, GetDependents, and AddReference on a large
// 6,000+ edge index run cleanly under -race with zero lock timeouts, exact EntryCount, and
// bidirectional index/forwardIndex integrity.
func TestReverseReferenceIndexLockContention_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	t.Cleanup(func() {
		EvictReverseReferenceIndexForProject(tmpDir)
	})

	seedLargeReverseRefCacheForTest(t, tmpDir)
	assertMergeLoadPreservesPreexistingEdges(t, tmpDir)

	idx := NewReverseReferenceIndexForProject(tmpDir)
	loaded, err := idx.LoadCache(tmpDir)
	if err != nil || !loaded {
		t.Fatalf("initial LoadCache: loaded=%v err=%v", loaded, err)
	}

	if opErrors := runConcurrentReverseRefStress(t.Context(), idx, tmpDir); len(opErrors) > 0 {
		t.Fatalf("concurrent reverse-reference operations failed (%d errors); first: %v", len(opErrors), opErrors[0])
	}

	assertPersistedReverseRefCacheConsistent(t, tmpDir, idx)
}

// TestReverseReferenceIndexLockContention_NegativeAdversarialBoundary verifies fail-closed
// cache loading (corrupt JSON, missing file, nil metadata, wrong schema version, mismatched
// projectRoot) preserves in-memory index/forwardIndex state without hanging, and SaveCache
// is a safe no-op for empty or unbound project roots.
func TestReverseReferenceIndexLockContention_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	otherDir := t.TempDir()
	unboundDir := t.TempDir()
	markTestProjectRootUnbound(unboundDir)
	t.Cleanup(func() {
		EvictReverseReferenceIndexForProject(tmpDir)
		EvictReverseReferenceIndexForProject(otherDir)
		EvictReverseReferenceIndexForProject(unboundDir)
		unmarkTestProjectRootUnbound(unboundDir)
	})

	idx := NewReverseReferenceIndexForProject(tmpDir)
	idx.AddReference("DEP-SENTINEL-1", "REF-SENTINEL-1")
	idx.AddReference("DEP-SENTINEL-2", "REF-SENTINEL-2")
	cachePath := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)

	for _, tc := range buildAdversarialReverseRefCacheCases(t, tmpDir, otherDir, cachePath) {
		tc.setup()

		loaded, err := idx.LoadCache(tmpDir)
		if err != nil || loaded {
			t.Fatalf("%s LoadCache = (%v, %v), want (false, nil)", tc.name, loaded, err)
		}
		assertSentinelEdgesIntact(t, tc.name+"/LoadCache", idx)

		reloaded, err := idx.reloadCacheFromDisk(tmpDir)
		if err != nil || reloaded {
			t.Fatalf("%s reloadCacheFromDisk = (%v, %v), want (false, nil)", tc.name, reloaded, err)
		}
		assertSentinelEdgesIntact(t, tc.name+"/reloadCacheFromDisk", idx)
	}

	emptyIdx := NewReverseReferenceIndex()
	emptyIdx.AddReference("DEP-EMPTY-ROOT", "REF-EMPTY-ROOT")
	if err := emptyIdx.SaveCache(emptyValue); err != nil {
		t.Fatalf("SaveCache(empty) returned error: %v", err)
	}

	unboundIdx := NewReverseReferenceIndexForProject(unboundDir)
	unboundIdx.AddReference("DEP-UNBOUND", "REF-UNBOUND")
	if err := unboundIdx.SaveCache(unboundDir); err != nil {
		t.Fatalf("SaveCache(unbound) returned error: %v", err)
	}
	unboundCachePath := filepath.Join(unboundDir, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	if fileutil.Exists(unboundCachePath) {
		t.Fatalf("SaveCache(unbound) unexpectedly created %s", unboundCachePath)
	}
}

const (
	revRefLockBudgetMinFloor      = 500 * time.Millisecond
	revRefLockBudgetContendHold   = 100 * time.Millisecond
	revRefLockBudgetShortDeadline = 30 * time.Millisecond
)

type lockBudgetCaptureLogger struct {
	mu       sync.Mutex
	timeouts []string
}

func (l *lockBudgetCaptureLogger) Debug(_ string, _ ...concurrency.LockField) {}

func (l *lockBudgetCaptureLogger) Warn(_ string, fields ...concurrency.LockField) {
	for _, field := range fields {
		if field.Key == "timeout" {
			if timeoutStr, ok := field.Value.(string); ok {
				l.mu.Lock()
				l.timeouts = append(l.timeouts, timeoutStr)
				l.mu.Unlock()
			}
		}
	}
}

func (l *lockBudgetCaptureLogger) lastTimeout() (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.timeouts) == 0 {
		return 0, false
	}
	dur, err := time.ParseDuration(l.timeouts[len(l.timeouts)-1])
	if err != nil {
		return 0, false
	}
	return dur, true
}

func assertAllReverseRefLockBudgetsExceedFloor(t *testing.T) {
	t.Helper()
	revRefLockNames := []string{
		locknames.LockNameReverseReferenceIndexAddReference,
		locknames.LockNameReverseReferenceIndexClear,
		locknames.LockNameReverseReferenceIndexGetDependents,
		locknames.LockNameReverseReferenceIndexGetReferencedIDs,
		locknames.LockNameReverseReferenceIndexLoad,
		locknames.LockNameReverseReferenceIndexReferencedIDCount,
		locknames.LockNameReverseReferenceIndexRemoveObject,
		locknames.LockNameReverseReferenceIndexRemoveReference,
		locknames.LockNameReverseReferenceIndexSaveGetCount,
		locknames.LockNameReverseReferenceIndexSavePrepare,
		locknames.LockNameReverseReferenceIndexUpdateReferences,
	}

	var rw sync.RWMutex
	rw.Lock()
	defer rw.Unlock()

	canceledCtx, cancel := stdcontext.WithCancel(t.Context())
	cancel()

	logger := &lockBudgetCaptureLogger{}
	for _, lockName := range revRefLockNames {
		err := concurrency.WithRLockTimeout(&rw, canceledCtx, nil, logger, lockName, func() error {
			t.Fatalf("unexpected callback execution for %s under canceled context", lockName)
			return nil
		})
		if !errors.Is(err, stdcontext.Canceled) {
			t.Fatalf("%s: expected context.Canceled, got %v", lockName, err)
		}
		effectiveTimeout, ok := logger.lastTimeout()
		if !ok {
			t.Fatalf("%s: missing logged timeout field", lockName)
		}
		if effectiveTimeout <= revRefLockBudgetMinFloor {
			t.Fatalf("%s: effective timeout %v <= %v floor", lockName, effectiveTimeout, revRefLockBudgetMinFloor)
		}
	}
}

func newSeededReverseRefIndexForTest(t *testing.T, depID, refID string) *ReverseReferenceIndex {
	t.Helper()
	tmpDir := t.TempDir()
	t.Cleanup(func() {
		EvictReverseReferenceIndexForProject(tmpDir)
	})
	idx := NewReverseReferenceIndexForProject(tmpDir)
	idx.AddReference(depID, refID)
	return idx
}

func assertGetDependentsSucceedsUnderContention(t *testing.T) {
	t.Helper()
	idx := newSeededReverseRefIndexForTest(t, "DEP-BUDGET-0", "REQ-BUDGET-0")

	var (
		holderWG sync.WaitGroup
		workerWG sync.WaitGroup
	)
	errCh := make(chan error, lockContentionReaderWorkers)

	lockedCh := make(chan struct{})
	holderWG.Add(1)
	goroutinelabels.NewGoroutine(
		"reverse_ref_lock_budget_holder",
		"hold write lock past legacy 61ms default to prove 2s budget resilience",
	).StartSimple(func() {
		defer holderWG.Done()
		idx.mu.Lock()
		defer idx.mu.Unlock()
		close(lockedCh)
		timer := time.NewTimer(revRefLockBudgetContendHold)
		defer timer.Stop()
		<-timer.C
	})
	<-lockedCh

	for range lockContentionReaderWorkers {
		spawnContextWorker(t.Context(), &workerWG, func(workerCtx stdcontext.Context) {
			deps, err := idx.GetDependentsWithContext(workerCtx, "REQ-BUDGET-0")
			if err != nil {
				errCh <- fmt.Errorf("GetDependentsWithContext: %w", err)
				return
			}
			if !slices.Equal(deps, []string{"DEP-BUDGET-0"}) {
				errCh <- fmt.Errorf("GetDependentsWithContext = %v, want [DEP-BUDGET-0]", deps)
			}
		})
	}

	for writerID := range lockContentionWriterWorkers {
		id := writerID
		spawnContextWorker(t.Context(), &workerWG, func(_ stdcontext.Context) {
			idx.AddReference(fmt.Sprintf("DEP-CONC-BUDGET-%d", id), fmt.Sprintf("REQ-CONC-BUDGET-%d", id))
		})
	}

	workerWG.Wait()
	holderWG.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent GetDependentsWithContext failed: %v", err)
	}
}

func assertGetDependentsNegativeBoundaries(t *testing.T) {
	t.Helper()
	idx := newSeededReverseRefIndexForTest(t, "DEP-NEG-0", "REQ-NEG-0")

	canceledCtx, cancel := stdcontext.WithCancel(t.Context())
	cancel()
	startCanceled := time.Now()
	depsCanceled, errCanceled := idx.GetDependentsWithContext(canceledCtx, "REQ-NEG-0")
	if !errors.Is(errCanceled, stdcontext.Canceled) {
		t.Fatalf("canceled context: got err=%v, want context.Canceled", errCanceled)
	}
	if depsCanceled != nil {
		t.Fatalf("canceled context: got deps=%v, want nil", depsCanceled)
	}
	if elapsed := time.Since(startCanceled); elapsed > 200*time.Millisecond {
		t.Fatalf("canceled context did not fail immediately: elapsed=%v", elapsed)
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	shortCtx, shortCancel := stdcontext.WithTimeout(t.Context(), revRefLockBudgetShortDeadline)
	defer shortCancel()
	startDeadline := time.Now()
	depsDeadline, errDeadline := idx.GetDependentsWithContext(shortCtx, "REQ-NEG-0")
	if !errors.Is(errDeadline, stdcontext.DeadlineExceeded) {
		t.Fatalf("short deadline: got err=%v, want context.DeadlineExceeded", errDeadline)
	}
	if depsDeadline != nil {
		t.Fatalf("short deadline: got deps=%v, want nil", depsDeadline)
	}
	if elapsed := time.Since(startDeadline); elapsed >= revRefLockBudgetMinFloor {
		t.Fatalf("short deadline hung instead of failing closed promptly: elapsed=%v", elapsed)
	}
}

// TestReverseReferenceIndexLockBudget_ThreeFoldProof verifies that all 11 reverse_reference_index_*
// operations have explicit >500ms timeout budgets in pkg/concurrency, GetDependentsWithContext succeeds
// under >61ms lock contention, and canceled or short-deadline contexts fail closed immediately.
func TestReverseReferenceIndexLockBudget_ThreeFoldProof(t *testing.T) {
	t.Parallel()
	t.Run("StaticFloor", assertAllReverseRefLockBudgetsExceedFloor)
	t.Run("OperationalDynamicProof", assertGetDependentsSucceedsUnderContention)
	t.Run("NegativeAdversarialBoundary", assertGetDependentsNegativeBoundaries)
}
