package objects

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/loader"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/locknames"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// kindSynonymsObjectDirectory is the on-disk folder for KindSynonym (plural name).
const kindSynonymsObjectDirectory = "kind_synonyms"

// DynamicKindMapper discovers and caches kind-to-directory mappings dynamically.
// EnsureReady(ctx) uses the component loader pattern (pkg/loader.Runner) for deterministic init, timeouts, and telemetry.
type DynamicKindMapper struct {
	processDir      string
	specsDir        string
	specLoader      *SpecLoader
	config          *KindMappingsConfig // Configuration for mappings
	cache           map[string]string   // kind -> directory
	reverseCache    map[string]string   // directory -> kind
	mu              sync.RWMutex
	initialized     bool
	initOnce        sync.Once
	readyRunner     *loader.Runner
	readyRunnerOnce sync.Once
}

var (
	globalKindMapper     *DynamicKindMapper
	globalKindMapperOnce sync.Once
	globalKindMapperMu   sync.Mutex
)

// GetGlobalKindMapper returns the singleton instance of DynamicKindMapper
func GetGlobalKindMapper() *DynamicKindMapper {
	globalKindMapperMu.Lock()
	defer globalKindMapperMu.Unlock()
	globalKindMapperOnce.Do(func() {
		globalKindMapper = NewDynamicKindMapper("", "")
	})
	return globalKindMapper
}

// ResetGlobalKindMapperForTesting resets the global kind mapper singleton.
// This is required for test isolation when tests modify ZQK_TEST_ROOT.
func ResetGlobalKindMapperForTesting() {
	globalKindMapperMu.Lock()
	defer globalKindMapperMu.Unlock()
	globalKindMapperOnce = sync.Once{}
	globalKindMapper = nil
}

// NewDynamicKindMapper creates a new dynamic kind mapper
func NewDynamicKindMapper(processDir, specsDir string) *DynamicKindMapper {
	if processDir == emptyValue {
		processDir = findProcessDir()
	}
	var specLoader *SpecLoader
	if specsDir == emptyValue {
		specsDir = findSpecsDir()
		globalLoader := GetGlobalSpecLoader()
		if globalLoader != nil && globalLoader.specsDir == specsDir {
			specLoader = globalLoader
		}
	}
	if specLoader == nil {
		specLoader = NewSpecLoader(specsDir)
	}

	return &DynamicKindMapper{
		processDir:   processDir,
		specsDir:     specsDir,
		specLoader:   specLoader,
		config:       GetGlobalKindMappingsConfig(),
		cache:        make(map[string]string),
		reverseCache: make(map[string]string),
		initialized:  false,
	}
}

// Initialize discovers and caches all kind-to-directory mappings
func (dkm *DynamicKindMapper) Initialize() error {
	start := time.Now()
	metrics := GetKindMappingsMetrics()

	var initErr error
	dkm.initOnce.Do(func() {
		initErr = dkm.doInitialize(start, metrics)
	})
	return initErr
}

func (dkm *DynamicKindMapper) doInitialize(start time.Time, metrics *KindMappingsMetrics) error {
	alreadyInitialized, err := dkm.checkInitializedForInit()
	if err != nil {
		return err
	}
	if alreadyInitialized {
		return nil
	}

	mappings, reverseMappings, err := dkm.scanProcessDirectories(metrics)
	if err != nil {
		metrics.RecordInitialization(time.Since(start), err)
		return err
	}

	dkm.discoverSpecOnlyMappings(mappings, reverseMappings, metrics)

	if err := dkm.commitDiscoveredMappings(mappings, reverseMappings); err != nil {
		return err
	}

	metrics.RecordInitialization(time.Since(start), nil)
	return nil
}

func (dkm *DynamicKindMapper) checkInitializedForInit() (bool, error) {
	var alreadyInitialized bool
	err := concurrency.RunInLockWithLogger(
		&dkm.mu, LockNameKindMapperInitializeCheck, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			alreadyInitialized = dkm.initialized
			return nil
		},
	)
	return alreadyInitialized, err
}

func (dkm *DynamicKindMapper) scanProcessDirectories(metrics *KindMappingsMetrics) (map[string]string, map[string]string, error) {
	var entries []fileutil.DirEntry
	if dkm.processDir != emptyValue {
		e, err := fileutil.ReadDir(dkm.processDir)
		if err != nil {
			if !fileutil.IsNotExist(err) {
				return nil, nil, errfmt.Newf("failed to read process directory").Wrap(err)
			}
		} else {
			entries = e
		}
	}

	mappings := make(map[string]string)
	reverseMappings := make(map[string]string)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		metrics.RecordDirectoryScan()
		if dkm.config.ShouldSkipDirectory(dirName) {
			continue
		}
		if kind := dkm.discoverKindForDirectory(dirName); kind != emptyValue {
			mappings[kind] = dirName
			reverseMappings[dirName] = kind
			metrics.RecordMappingDiscovered()
		}
	}

	return mappings, reverseMappings, nil
}

func (dkm *DynamicKindMapper) discoverSpecOnlyMappings(mappings, reverseMappings map[string]string, metrics *KindMappingsMetrics) {
	if dkm.specsDir == emptyValue {
		return
	}
	ontologies, err := dkm.specLoader.DiscoverOntologies()
	if err != nil {
		return
	}
	for _, baseName := range ontologies {
		metrics.RecordSpecScan()
		if dkm.config.ShouldSkipSpec(baseName) || dkm.config.ShouldSkipSpec(baseName+".yaml") {
			continue
		}
		kind := dkm.specLoader.getOntologyFromFile(dkm.specLoader.absSpecPath(baseName + ".yaml"))
		if kind == emptyValue {
			kind = baseName
		}
		if _, exists := mappings[kind]; exists {
			continue
		}
		dirName := dkm.resolveDirectoryForSpecKind(kind, baseName)
		if dirName == emptyValue || !dkm.shouldRegisterSpecDirectory(kind, dirName) {
			continue
		}
		mappings[kind] = dirName
		reverseMappings[dirName] = kind
		metrics.RecordMappingDiscovered()
	}
}

func (dkm *DynamicKindMapper) explicitDirectoryForKind(kind string) (string, bool) {
	if dkm.config != nil {
		if dir, ok := dkm.config.ExplicitDirectoryFromKind(kind); ok {
			return dir, true
		}
	}
	if dir, ok := legacyKindToDirectory[kind]; ok {
		return dir, true
	}
	return "", false
}

func (dkm *DynamicKindMapper) resolveDirectoryForSpecKind(kind, baseName string) string {
	if dir, ok := dkm.explicitDirectoryForKind(kind); ok {
		return dir
	}
	return dkm.inferDirectoryName(kind, baseName)
}

func (dkm *DynamicKindMapper) shouldRegisterSpecDirectory(kind, dirName string) bool {
	potentialPath := filepath.Join(dkm.processDir, dirName)
	if info, err := fileutil.Stat(potentialPath); err == nil && info.IsDir() {
		return true
	}
	return dkm.config != nil && (dkm.config.GetDirectoryFromKind(kind) != emptyValue || dkm.config.IsOnDemandKind(kind))
}

func (dkm *DynamicKindMapper) commitDiscoveredMappings(mappings, reverseMappings map[string]string) error {
	return concurrency.RunInLockWithLogger(
		&dkm.mu, LockNameKindMapperInitializeUpdate, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if dkm.initialized {
				return nil
			}
			for kind, dir := range mappings {
				dkm.cache[kind] = dir
			}
			for dir, kind := range reverseMappings {
				dkm.reverseCache[dir] = kind
			}
			dkm.initialized = true
			return nil
		},
	)
}

func (dkm *DynamicKindMapper) isInitializedWithLockName(lockName string) bool {
	var initialized bool
	if err := concurrency.RunInRLockWithLogger(
		&dkm.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			initialized = dkm.initialized
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
	return initialized
}

// getReadyRunner returns the shared loader.Runner for "ensure kind mapper ready" (lazily created).
func (dkm *DynamicKindMapper) getReadyRunner() *loader.Runner {
	dkm.readyRunnerOnce.Do(func() {
		dkm.readyRunner = loader.NewRunner("kind_mapper", func(ctx context.Context) error {
			return dkm.Initialize()
		})
	})
	return dkm.readyRunner
}

// EnsureReady ensures the kind mapper is initialized (discover and cache kind-to-directory mappings).
// Uses the component loader pattern (pkg/loader.Runner) so concurrent callers wait with timeout and telemetry is consistent.
func (dkm *DynamicKindMapper) EnsureReady(ctx context.Context) error {
	return dkm.getReadyRunner().Load(ctx)
}

// discoverKindForDirectory tries to discover the object kind for a given directory.
// Only explicit configuration and legacy directory mappings are supported (no spec-filename inference).
func (dkm *DynamicKindMapper) discoverKindForDirectory(dirName string) string {
	// Strategy 0: Check config mappings first (including multi-kind defaults)
	if dkm.config != nil {
		// Use GetKindFromDirectory which handles backend-specific configs
		if kind := dkm.config.GetKindFromDirectory(dirName); kind != emptyValue && kind != dirName {
			return kind
		}
	}

	// Strategy 0.5: Check legacy mappings (for backward compatibility)
	if kind, ok := legacyDirectoryToKind[dirName]; ok {
		return kind
	}

	return ""
}

// inferDirectoryName infers a directory name from a kind name
func (dkm *DynamicKindMapper) inferDirectoryName(kind, _ string) string {
	// Use config-based inference first (includes explicit mappings and pattern rules)
	if dkm.config != nil {
		if dir, ok := dkm.config.ExplicitDirectoryFromKind(kind); ok {
			return dir
		}
	}

	// Fallback: Only use simple pattern-based inference if config doesn't have rules
	// These are minimal fallbacks for cases where config might not be available
	// All explicit mappings should be in the config file, not here

	// Pattern: Remove _item suffix (e.g., backlog_item -> backlog)
	if strings.HasSuffix(kind, "_item") {
		return strings.TrimSuffix(kind, "_item")
	}

	// Pattern: Metric types go to metrics directory
	if strings.HasSuffix(kind, "_metric") {
		return "metrics"
	}

	// Default: try pluralizing (simple fallback)
	if !strings.HasSuffix(kind, "s") {
		if strings.HasSuffix(kind, "y") && kind != "boy" && kind != "toy" && kind != "way" && kind != "day" {
			return strings.TrimSuffix(kind, "y") + "ies"
		}
		return kind + "s"
	}

	return kind
}

// GetDirectoryFromKind returns the directory name for a given object kind
func (dkm *DynamicKindMapper) GetDirectoryFromKind(kind string) string {
	// Check explicit config and legacy mappings FIRST (before initialization)
	// to avoid deadlocks when Initialize() holds a write lock and preserve
	// explicit directories (including same-name mappings like qa_success).
	if dir, ok := dkm.explicitDirectoryForKind(kind); ok {
		return dir
	}

	// Only now check if we need to initialize (for unknown kinds)
	if !dkm.isInitializedWithLockName(LockNameKindMapperGetDirCheckInit) {
		if err := dkm.Initialize(); err != nil {
			return ""
		}
	}

	var dir string
	var exists bool
	var processDir string
	if err := concurrency.RunInRLockWithLogger(
		&dkm.mu, LockNameKindMapperGetDirLookup, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			var ok bool
			dir, ok = dkm.cache[kind]
			exists = ok
			processDir = dkm.processDir
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}

	if exists {
		return dir
	}

	// Fallback: use inference if directory exists or for known patterns
	// This allows kinds to work even if not yet discovered
	inferredDir := dkm.inferDirectoryName(kind, "")
	if inferredDir != emptyValue {
		// Verify directory exists (for test environments)
		potentialPath := filepath.Join(processDir, inferredDir)
		if _, err := fileutil.Stat(potentialPath); err == nil {
			return inferredDir
		}
		// Also allow if it's an on-demand kind (directories will be created on-demand)
		if dkm.config != nil && dkm.config.IsOnDemandKind(kind) {
			return inferredDir
		}
	}

	// For truly unknown kinds, return empty string
	return ""
}

// GetKindFromDirectory returns the object kind for a given directory name
func (dkm *DynamicKindMapper) GetKindFromDirectory(dirName string) string {
	if !dkm.isInitializedWithLockName(LockNameKindMapperGetKindCheckInit) {
		if err := dkm.Initialize(); err != nil {
			return ""
		}
	}

	// Check config first (before cache) for multi-kind directories
	// This ensures config takes precedence over discovered mappings
	if dkm.config != nil {
		// Use GetKindFromDirectory which handles backend-specific configs
		if kind := dkm.config.GetKindFromDirectory(dirName); kind != emptyValue && kind != dirName {
			return kind
		}
	}

	var cachedKind string
	var hasCache bool
	if err := concurrency.RunInRLockWithLogger(
		&dkm.mu, LockNameKindMapperGetKindLookup, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			var ok bool
			cachedKind, ok = dkm.reverseCache[dirName]
			hasCache = ok
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}

	if hasCache {
		return cachedKind
	}

	// Fallback: try to discover
	return dkm.discoverKindForDirectory(dirName)
}

// GetAllKinds returns all known object kinds
func (dkm *DynamicKindMapper) GetAllKinds() []string {
	if !dkm.isInitializedWithLockName(LockNameKindMappingsDynamicGetAllCheckInit) {
		if err := dkm.Initialize(); err != nil {
			return []string{}
		}
	}

	var kinds []string
	if err := concurrency.RunInRLockWithLogger(
		&dkm.mu, LockNameKindMappingsDynamicGetAll, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			kinds = make([]string, 0, len(dkm.cache))
			for kind := range dkm.cache {
				kinds = append(kinds, kind)
			}
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
	return kinds
}

func (dkm *DynamicKindMapper) resetCachesLocked() {
	dkm.cache = make(map[string]string)
	dkm.reverseCache = make(map[string]string)
	dkm.initialized = false
}

// Reload clears the cache and reinitializes
func (dkm *DynamicKindMapper) Reload() error {
	err := concurrency.RunInLockWithLogger(
		&dkm.mu, LockNameKindMapperReload, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			dkm.resetCachesLocked()
			return nil
		},
	)
	if err != nil {
		return err
	}

	return dkm.Initialize()
}

// SetDirectories sets the process and specs directories and resets initialization state.
// Call this when storage is created with a known project root so the global mapper
// uses the correct paths instead of findProcessDir()/findSpecsDir() (which use Getwd()).
// Next call to Initialize() will use the new directories. Thread-safe.
func (dkm *DynamicKindMapper) SetDirectories(processDir, specsDir string) {
	if err := concurrency.RunInLockWithLogger(
		&dkm.mu, LockNameKindMapperSetDirectories, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			dkm.processDir = processDir
			dkm.specsDir = specsDir
			if specsDir != emptyValue {
				dkm.specLoader = NewSpecLoader(specsDir)
			}
			dkm.resetCachesLocked()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

// GetDirectories returns the process and specs directories used by the mapper. Thread-safe.
func (dkm *DynamicKindMapper) GetDirectories() (string, string) {
	var processDir, specsDir string
	if err := concurrency.RunInRLockWithLogger(
		&dkm.mu, locknames.LockNameKindMapperGetDirectories, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			processDir = dkm.processDir
			specsDir = dkm.specsDir
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
	return processDir, specsDir
}

// findProcessDir attempts to find the process directory
func findProcessDir() string {
	if testRoot := zqkenv.TestRoot().Get(); testRoot != emptyValue {
		processDir := datacell.ProcessPrimaryDir(testRoot)
		if info, err := fileutil.Stat(processDir); err == nil && info.IsDir() {
			return processDir
		}
	}

	return paths.FirstExistingFromCwd(paths.ProcessInternalDir)
}
