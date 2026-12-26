package storage

import (
	stdcontext "context"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/scanner"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	reverseReferenceIndexFile    = "reverse-reference-index.json"
	reverseReferenceIndexVersion = "1.0"
)

type reverseRefDeltaKind uint8

const (
	reverseRefDeltaAdd reverseRefDeltaKind = iota
	reverseRefDeltaRemove
	reverseRefDeltaRemoveObject
)

type reverseRefDelta struct {
	kind         reverseRefDeltaKind
	objectID     string
	referencedID string
}

// ReverseReferenceIndexMetadata holds metadata about the reverse reference index cache
type ReverseReferenceIndexMetadata struct {
	Version     string    `json:"version"`
	BuildTime   time.Time `json:"build_time"`
	ProjectRoot string    `json:"project_root"`
	EntryCount  int       `json:"entry_count"`
}

// ReverseReferenceIndex is a thread-safe cache for reverse references (referencedID -> []dependentIDs)
type ReverseReferenceIndex struct {
	mu           sync.RWMutex
	index        map[string][]string // referencedID -> []dependentIDs
	forwardIndex map[string][]string // objectID -> []referencedIDs
	metadata     *ReverseReferenceIndexMetadata
	cacheDir     string // Directory where cache file is stored
	projectRoot  string // Associated project root directory
	isReady      atomic.Bool

	deferredLoad   atomic.Bool
	deferredRoot   atomic.Value // string
	deferredLoadMu sync.Mutex

	projectRootAtomic     atomic.Value // string
	cacheModTimeUnixNano  atomic.Int64
	cacheFileSize         atomic.Int64
	cacheFingerprintValid atomic.Bool
	reloadMu              sync.Mutex
	loadMu                sync.Mutex

	replaceEpoch uint64
	activeMerges int
	mergeDeltas  []reverseRefDelta
}

// Global cache instance and project-scoped registry
var (
	globalReverseReferenceIndex *ReverseReferenceIndex
	reverseReferenceIndexOnce   sync.Once

	projectScopedIndices   = make(map[string]*ReverseReferenceIndex)
	projectScopedIndicesMu sync.RWMutex
)

// GetReverseReferenceIndexForProject returns the isolated reverse reference index for the specified project root.
func GetReverseReferenceIndexForProject(projectRoot string) *ReverseReferenceIndex {
	normalized := filepath.Clean(projectRoot)
	if projectRoot == "" {
		normalized = ""
	}

	projectScopedIndicesMu.RLock()
	idx, exists := projectScopedIndices[normalized]
	projectScopedIndicesMu.RUnlock()
	if exists && idx != nil {
		return idx
	}

	projectScopedIndicesMu.Lock()
	defer projectScopedIndicesMu.Unlock()
	if idx, exists := projectScopedIndices[normalized]; exists && idx != nil {
		return idx
	}

	idx = NewReverseReferenceIndexForProject(normalized)
	projectScopedIndices[normalized] = idx
	return idx
}

// EvictReverseReferenceIndexForProject removes the project-scoped reverse reference index
// for projectRoot (used by test teardown to avoid retaining temp root state).
func EvictReverseReferenceIndexForProject(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	normalized := filepath.Clean(projectRoot)
	projectScopedIndicesMu.Lock()
	delete(projectScopedIndices, normalized)
	projectScopedIndicesMu.Unlock()
}

// GetGlobalReverseReferenceIndex returns the global reverse reference index instance.
// Deprecated: Prefer GetReverseReferenceIndexForProject(projectRoot) or explicit dependency injection (TDE-CEF-F-ARCH-003).
func GetGlobalReverseReferenceIndex() *ReverseReferenceIndex {
	reverseReferenceIndexOnce.Do(func() {
		globalReverseReferenceIndex = NewReverseReferenceIndex()
	})
	return globalReverseReferenceIndex
}

// NewReverseReferenceIndex creates a new reverse reference index without a project root.
// Deprecated: Prefer NewReverseReferenceIndexForProject(projectRoot) for project isolation (TDE-CEF-F-ARCH-003).
func NewReverseReferenceIndex() *ReverseReferenceIndex {
	return NewReverseReferenceIndexForProject("")
}

// NewReverseReferenceIndexForProject creates a new reverse reference index bound to an explicit project root.
func NewReverseReferenceIndexForProject(projectRoot string) *ReverseReferenceIndex {
	normalized := filepath.Clean(projectRoot)
	if projectRoot == "" {
		normalized = ""
	}
	idx := &ReverseReferenceIndex{
		index:        make(map[string][]string),
		forwardIndex: make(map[string][]string),
		metadata:     nil,
		cacheDir:     "",
		projectRoot:  normalized,
	}
	idx.projectRootAtomic.Store(normalized)
	return idx
}

// ProjectRoot returns the project root directory associated with this index instance.
func (r *ReverseReferenceIndex) ProjectRoot() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.projectRoot
}

func (r *ReverseReferenceIndex) setProjectRoot(projectRoot string) {
	if r == nil {
		return
	}
	normalized := filepath.Clean(projectRoot)
	if projectRoot == emptyValue {
		normalized = emptyValue
	}
	r.mu.Lock()
	r.projectRoot = normalized
	r.projectRootAtomic.Store(normalized)
	r.mu.Unlock()
}

func (r *ReverseReferenceIndex) projectRootFast() string {
	if r == nil {
		return emptyValue
	}
	if v := r.projectRootAtomic.Load(); v != nil {
		if root, ok := v.(string); ok {
			return root
		}
	}
	return emptyValue
}

func (r *ReverseReferenceIndex) setCacheFingerprint(modTimeUnixNano, size int64) {
	r.cacheModTimeUnixNano.Store(modTimeUnixNano)
	r.cacheFileSize.Store(size)
	r.cacheFingerprintValid.Store(true)
}

func (r *ReverseReferenceIndex) clearCacheFingerprint() {
	r.cacheFingerprintValid.Store(false)
	r.cacheModTimeUnixNano.Store(0)
	r.cacheFileSize.Store(0)
}

func (r *ReverseReferenceIndex) matchesCacheFingerprint(modTimeUnixNano, size int64) bool {
	return r.cacheFingerprintValid.Load() &&
		r.cacheModTimeUnixNano.Load() == modTimeUnixNano &&
		r.cacheFileSize.Load() == size
}

func (r *ReverseReferenceIndex) refreshIfDiskCacheChanged() {
	if r == nil || !r.isReady.Load() {
		return
	}
	if root := r.projectRootFast(); root != emptyValue {
		reloadReverseReferenceIndexIfDiskChanged(r, root)
	}
}

// IsReady returns true if the index has been successfully loaded from cache or built from scan.
func (r *ReverseReferenceIndex) IsReady() bool {
	r.loadDeferredReverseReferenceIndex()
	return r.isReady.Load()
}

// GetCacheFilePath returns the path to the cache file for a project root (for reporting).
func (r *ReverseReferenceIndex) GetCacheFilePath(projectRoot string) string {
	return r.getCacheFilePath(projectRoot)
}

// getCacheFilePath returns the path to the cache file.
// When projectRoot is non-empty, always use it so SaveCache(projectRoot) writes to the correct project.
func (r *ReverseReferenceIndex) getCacheFilePath(projectRoot string) string {
	targetRoot := projectRoot
	if targetRoot == emptyValue {
		r.mu.RLock()
		targetRoot = r.projectRoot
		r.mu.RUnlock()
	}
	if targetRoot != emptyValue {
		cacheDir := filepath.Join(targetRoot, paths.ProjectDataDir, paths.CacheDir)
		return filepath.Join(cacheDir, reverseReferenceIndexFile)
	}
	r.mu.RLock()
	dir := r.cacheDir
	r.mu.RUnlock()
	if dir != emptyValue {
		return filepath.Join(dir, reverseReferenceIndexFile)
	}
	return ""
}

// LoadCache loads the cache from disk if it exists and is still valid
// Returns true if cache was successfully loaded, false if cache needs to be rebuilt
func newReverseRefIndexLockContext() (stdcontext.Context, stdcontext.CancelFunc) {
	return stdcontext.WithTimeout(pkgctx.NewSystemContext(), 5*time.Second)
}

func newReverseRefIndexLockLogger() logging.Logger {
	return logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func (r *ReverseReferenceIndex) initMapsLocked() {
	if r.index == nil {
		r.index = make(map[string][]string)
	}
	if r.forwardIndex == nil {
		r.forwardIndex = make(map[string][]string)
	}
}

func (r *ReverseReferenceIndex) withReadLock(lockName string, op func() error) error {
	ctx, cancel := newReverseRefIndexLockContext()
	defer cancel()
	return concurrency.WithRLockTimeout(
		&r.mu,
		ctx,
		nil,
		logging.NewLockLoggerAdapter(newReverseRefIndexLockLogger()),
		lockName,
		op,
	)
}

func (r *ReverseReferenceIndex) withWriteLock(lockName string, op func() error) error {
	ctx, cancel := newReverseRefIndexLockContext()
	defer cancel()
	return concurrency.WithLockTimeout(
		&r.mu,
		ctx,
		nil,
		logging.NewLockLoggerAdapter(newReverseRefIndexLockLogger()),
		lockName,
		op,
	)
}

// ReferencedIDCount returns the total count of referenced IDs tracked in the index.
func (r *ReverseReferenceIndex) ReferencedIDCount() int {
	r.loadDeferredReverseReferenceIndex()
	r.refreshIfDiskCacheChanged()
	var count int
	if err := r.withReadLock(locknames.LockNameReverseReferenceIndexReferencedIDCount, func() error {
		if r.index != nil {
			count = len(r.index)
		}
		return nil
	}); err != nil {
		logging.LogSwallowedError(err)
	}
	return count
}

// GetDependentsWithContext retrieves all dependent object IDs with fail-closed error propagation
// using the provided context for lock acquisition timeout.
func (r *ReverseReferenceIndex) GetDependentsWithContext(ctx stdcontext.Context, referencedID string) ([]string, error) {
	r.loadDeferredReverseReferenceIndex()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.refreshIfDiskCacheChanged()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	var dependents []string
	err := concurrency.WithRLockTimeout(
		&r.mu,
		ctx,
		nil,
		logging.NewLockLoggerAdapter(logger),
		locknames.LockNameReverseReferenceIndexGetDependents,
		func() error {
			if r.index == nil {
				return nil
			}
			deps, exists := r.index[referencedID]
			if exists {
				dependents = make([]string, len(deps))
				copy(dependents, deps)
			}
			return nil
		},
	)
	if err != nil {
		return nil, errfmt.Errorf("reverse reference index lock timeout getting dependents for %s: %w", referencedID, err)
	}
	return dependents, nil
}

// GetDependentsWithError retrieves all dependent object IDs with fail-closed error propagation
// if the read lock times out or cannot be acquired.
func (r *ReverseReferenceIndex) GetDependentsWithError(referencedID string) ([]string, error) {
	ctx, cancel := newReverseRefIndexLockContext()
	defer cancel()
	return r.GetDependentsWithContext(ctx, referencedID)
}

func (r *ReverseReferenceIndex) GetDependents(referencedID string) []string {
	deps, err := r.GetDependentsWithError(referencedID)
	if err != nil {
		logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)).
			Error("reverse_ref_index_get_dependents_failed", logging.SanitizeLogError(err))
		return nil
	}
	return deps
}

func (r *ReverseReferenceIndex) AddReference(objectID, referencedID string) {
	r.loadDeferredReverseReferenceIndex()
	if referencedID == emptyValue || objectID == emptyValue {
		return
	}
	err := r.withWriteLock(locknames.LockNameReverseReferenceIndexAddReference, func() error {
		r.initMapsLocked()
		r.addReferenceLocked(objectID, referencedID)
		r.recordMergeDeltaLocked(reverseRefDelta{
			kind:         reverseRefDeltaAdd,
			objectID:     objectID,
			referencedID: referencedID,
		})
		return nil
	})
	if err != nil {
		logging.LogSwallowedError(err)
	}
}

// RemoveReference removes a reference relationship (objectID no longer references referencedID)
func (r *ReverseReferenceIndex) RemoveReference(objectID, referencedID string) {
	r.loadDeferredReverseReferenceIndex()
	if referencedID == emptyValue || objectID == emptyValue {
		return
	}
	err := r.withWriteLock(locknames.LockNameReverseReferenceIndexRemoveReference, func() error {
		if r.index == nil {
			return nil
		}
		r.removeReferenceLocked(objectID, referencedID)
		r.recordMergeDeltaLocked(reverseRefDelta{
			kind:         reverseRefDeltaRemove,
			objectID:     objectID,
			referencedID: referencedID,
		})
		return nil
	})
	if err != nil {
		logging.LogSwallowedError(err)
	}
}

// RemoveObject removes all references for an object (when object is deleted)
func (r *ReverseReferenceIndex) RemoveObject(objectID string) {
	r.loadDeferredReverseReferenceIndex()
	if objectID == emptyValue {
		return
	}
	err := r.withWriteLock(locknames.LockNameReverseReferenceIndexRemoveObject, func() error {
		if r.index == nil {
			return nil
		}
		r.removeObjectLocked(objectID)
		r.recordMergeDeltaLocked(reverseRefDelta{
			kind:     reverseRefDeltaRemoveObject,
			objectID: objectID,
		})
		return nil
	})
	if err != nil {
		logging.LogSwallowedError(err)
	}
}

// removeObjectLocked removes all incoming and outgoing references for objectID.
// Must be called with the write lock held.
func (r *ReverseReferenceIndex) removeObjectLocked(objectID string) {
	if r.index == nil {
		return
	}

	// Objects that reference the deleted object are recorded as its dependents.
	// Drop the deleted object from those objects' forward references.
	incoming := append([]string(nil), r.index[objectID]...)

	if r.forwardIndex != nil {
		refs := r.forwardIndex[objectID]
		for _, referencedID := range refs {
			r.removeDependentLocked(referencedID, objectID)
		}
		delete(r.forwardIndex, objectID)
		for _, dependentID := range incoming {
			r.removeForwardReferenceLocked(dependentID, objectID)
		}
	} else {
		// Fallback: full scan only if forward index structure was not initialized
		for referencedID, deps := range r.index {
			if !slices.Contains(deps, objectID) {
				continue
			}
			r.removeDependentLocked(referencedID, objectID)
		}
	}

	// The deleted object's own reverse-reference entry lists objects that
	// referenced it. Those references point at an object that no longer exists.
	delete(r.index, objectID)
}

// UpdateReferences updates references for an object (removes old refs, adds new refs)
func (r *ReverseReferenceIndex) UpdateReferences(objectID string, oldRefs, newRefs []string) {
	r.loadDeferredReverseReferenceIndex()
	if objectID == emptyValue {
		return
	}
	err := r.withWriteLock(locknames.LockNameReverseReferenceIndexUpdateReferences, func() error {
		r.initMapsLocked()

		for _, oldRef := range oldRefs {
			if oldRef != emptyValue {
				r.removeReferenceLocked(objectID, oldRef)
				r.recordMergeDeltaLocked(reverseRefDelta{
					kind:         reverseRefDeltaRemove,
					objectID:     objectID,
					referencedID: oldRef,
				})
			}
		}

		for _, newRef := range newRefs {
			if newRef != emptyValue {
				r.addReferenceLocked(objectID, newRef)
				r.recordMergeDeltaLocked(reverseRefDelta{
					kind:         reverseRefDeltaAdd,
					objectID:     objectID,
					referencedID: newRef,
				})
			}
		}
		return nil
	})
	if err != nil {
		logging.LogSwallowedError(err)
	}
}

// removeDependentLocked removes objectID from the dependent list of referencedID.
// Must be called with the write lock held.
func (r *ReverseReferenceIndex) removeDependentLocked(referencedID, objectID string) {
	deps, exists := r.index[referencedID]
	if !exists {
		return
	}
	newDeps := make([]string, 0, len(deps))
	for _, dep := range deps {
		if dep != objectID {
			newDeps = append(newDeps, dep)
		}
	}
	if len(newDeps) == 0 {
		delete(r.index, referencedID)
	} else {
		r.index[referencedID] = newDeps
	}
}

// removeForwardReferenceLocked removes referencedID from the forward references of objectID.
// Must be called with the write lock held.
func (r *ReverseReferenceIndex) removeForwardReferenceLocked(objectID, referencedID string) {
	if r.forwardIndex == nil {
		return
	}
	refs, exists := r.forwardIndex[objectID]
	if !exists {
		return
	}
	newRefs := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref != referencedID {
			newRefs = append(newRefs, ref)
		}
	}
	if len(newRefs) == 0 {
		delete(r.forwardIndex, objectID)
	} else {
		r.forwardIndex[objectID] = newRefs
	}
}

// removeReferenceLocked removes a reference (must be called with lock held)
func (r *ReverseReferenceIndex) removeReferenceLocked(objectID, referencedID string) {
	r.removeDependentLocked(referencedID, objectID)
	r.removeForwardReferenceLocked(objectID, referencedID)
}

// addReferenceLocked adds a reference (must be called with lock held).
// Slices stored in index and forwardIndex are treated as immutable so shallow map
// snapshots (maps.Clone) taken by SaveCache or off-lock merge remain race-free.
func (r *ReverseReferenceIndex) addReferenceLocked(objectID, referencedID string) {
	deps := r.index[referencedID]
	if !slices.Contains(deps, objectID) {
		r.index[referencedID] = append(slices.Clip(deps), objectID)
	}

	if r.forwardIndex == nil {
		r.forwardIndex = make(map[string][]string)
	}
	refs := r.forwardIndex[objectID]
	if !slices.Contains(refs, referencedID) {
		r.forwardIndex[objectID] = append(slices.Clip(refs), referencedID)
	}
}

func (r *ReverseReferenceIndex) recordMergeDeltaLocked(delta reverseRefDelta) {
	if r.activeMerges > 0 {
		r.mergeDeltas = append(r.mergeDeltas, delta)
	}
}

func (r *ReverseReferenceIndex) markFullReplacementLocked() {
	r.replaceEpoch++
	r.mergeDeltas = nil
}

func (r *ReverseReferenceIndex) releaseActiveMergeLocked() {
	if r.activeMerges > 0 {
		r.activeMerges--
	}
	if r.activeMerges == 0 {
		r.mergeDeltas = nil
	}
}

func (r *ReverseReferenceIndex) applyMergeDeltasLocked(deltas []reverseRefDelta) {
	for _, delta := range deltas {
		switch delta.kind {
		case reverseRefDeltaAdd:
			r.initMapsLocked()
			r.addReferenceLocked(delta.objectID, delta.referencedID)
		case reverseRefDeltaRemove:
			if r.index != nil {
				r.removeReferenceLocked(delta.objectID, delta.referencedID)
			}
		case reverseRefDeltaRemoveObject:
			r.removeObjectLocked(delta.objectID)
		}
	}
}

// Clear clears the entire index (for rebuild)
func (r *ReverseReferenceIndex) Clear() {
	r.deferredLoad.Store(false)
	if err := r.withWriteLock(locknames.LockNameReverseReferenceIndexClear, func() error {
		r.index = make(map[string][]string)
		r.forwardIndex = make(map[string][]string)
		r.metadata = nil
		r.markFullReplacementLocked()
		r.clearCacheFingerprint()
		r.isReady.Store(false)
		return nil
	}); err != nil {
		logging.LogSwallowedError(err)
	}
}

// BuildFromScan populates the index by scanning all object YAML files under processDir for the given kinds.
// Clear is implied at the start so the index is fully replaced. Used when LoadCache returns false
// (e.g. cold start or cache invalid). projectRoot is used for cache path; processDir should be
// datacell.ProcessPrimaryDir(projectRoot).
func (r *ReverseReferenceIndex) BuildFromScan(projectRoot, processDir string, kinds []string) error {
	r.Clear()
	if projectRoot != emptyValue {
		r.mu.Lock()
		if r.projectRoot == emptyValue {
			r.projectRoot = filepath.Clean(projectRoot)
			r.projectRootAtomic.Store(r.projectRoot)
		}
		r.mu.Unlock()
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	scanReverse := make(map[string][]string)
	scanForward := make(map[string][]string)
	reverseSeen := make(map[string]map[string]struct{})
	forwardSeen := make(map[string]map[string]struct{})
	scannedIDs := make([]string, 0)
	for _, kind := range kinds {
		dirName := objects.GetDirectoryFromKind(kind)
		if dirName == emptyValue {
			continue
		}
		kindDir := filepath.Join(processDir, dirName)
		scnr := scanner.NewYAMLScanner(kindDir)
		files, err := scnr.Scan()
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			// Log and continue so one missing or unreadable kind dir does not abort the whole build
			StorageLog(logger).Debug(LogEventStorageReverseRefIndexSkipKindDirDebug).
				String("kind_dir", kindDir).
				Kind(kind).
				WithError(err).
				Log()
			continue
		}
		for _, file := range files {
			data, err := fileutil.ReadFile(file.Path)
			if err != nil {
				continue
			}
			var obj map[string]any
			if err := yaml.Unmarshal(data, &obj); err != nil {
				continue
			}
			id, _ := obj[objects.FieldKeyID].(string)
			if id == emptyValue {
				id = file.ObjectID
			}
			if id == emptyValue {
				continue
			}
			scannedIDs = append(scannedIDs, id)
			if !shouldIndexInReverseReferenceIndexForProject(projectRoot, id, obj) {
				continue
			}
			for _, refID := range extractReferenceIDsFromObject(obj) {
				if refID == emptyValue {
					continue
				}
				if reverseSeen[refID] == nil {
					reverseSeen[refID] = make(map[string]struct{})
				}
				if _, exists := reverseSeen[refID][id]; !exists {
					reverseSeen[refID][id] = struct{}{}
					scanReverse[refID] = append(scanReverse[refID], id)
				}
				if forwardSeen[id] == nil {
					forwardSeen[id] = make(map[string]struct{})
				}
				if _, exists := forwardSeen[id][refID]; !exists {
					forwardSeen[id][refID] = struct{}{}
					scanForward[id] = append(scanForward[id], refID)
				}
			}
		}
	}
	liveIDs := collectLiveReverseReferenceObjectIDs(projectRoot, processDir)
	for _, id := range scannedIDs {
		liveIDs[id] = struct{}{}
	}
	pruneReverseReferenceEntriesForMissingObjects(scanReverse, scanForward, liveIDs)

	if err := r.withWriteLock(locknames.LockNameReverseReferenceIndexClear, func() error {
		r.index = scanReverse
		r.forwardIndex = scanForward
		r.markFullReplacementLocked()
		return nil
	}); err != nil {
		return err
	}
	r.isReady.Store(true)

	StorageLog(logger).Debug(LogEventStorageReverseRefIndexBuiltFromScanDebug).
		ProjectRoot(projectRoot).
		Int("kinds", len(kinds)).
		Log()
	return nil
}

// GetReferencedObjectIDs returns all object IDs referenced by the given object (one level).
// Used by lifecycle dependency propagation to walk one level up (refs) or down (dependents).
func (r *ReverseReferenceIndex) GetReferencedObjectIDs(objectID string) []string {
	r.loadDeferredReverseReferenceIndex()
	if objectID == emptyValue {
		return nil
	}
	r.refreshIfDiskCacheChanged()
	var refs []string
	if err := r.withReadLock(locknames.LockNameReverseReferenceIndexGetReferencedIDs, func() error {
		if r.forwardIndex == nil {
			return nil
		}
		if list, exists := r.forwardIndex[objectID]; exists {
			refs = make([]string, len(list))
			copy(refs, list)
		}
		return nil
	}); err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	return refs
}
