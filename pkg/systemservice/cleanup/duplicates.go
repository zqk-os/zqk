package cleanup

import (
	"bufio"
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// IDHeadBytes bounds the lightweight header read used to extract top-level YAML object IDs.
const IDHeadBytes = 4096

var (
	// HashFilePattern matches canonical 64-hex CAS YAML blob filenames.
	HashFilePattern = regexp.MustCompile(`^[a-f0-9]{64}\.yaml$`)
	idLineRegex     = regexp.MustCompile(`(?m)^id\s*:\s*(.+)$`)
)

func resolveLogger(logger logging.Logger) logging.Logger {
	if logger != nil {
		return logger
	}
	return logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

// GetCachedCASForKind returns a cached CAS instance for kind when available.
func GetCachedCASForKind(ctx context.Context, projectRoot, kind string) (*storage.ContentAddressableStorage, bool) {
	if projectRoot == "" || kind == "" {
		return nil, false
	}
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}
	provider, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, projectRoot)
	if err != nil {
		return nil, false
	}
	fileStorage, ok := provider.(*storage.FileObjectStorage)
	if !ok {
		return nil, false
	}
	cas, err := fileStorage.GetContentAddressableStorage(kind)
	if err != nil || cas == nil {
		return nil, false
	}
	return cas, true
}

// BuildDuplicatesResult constructs the structured result payload for CLI/JSON reporting.
func BuildDuplicatesResult(ctx *DuplicatesContext, totalDeleted, totalSkipped int, errs []error) DuplicatesResult {
	res := DuplicatesResult{
		Removed: totalDeleted,
		Skipped: totalSkipped,
	}
	if ctx != nil {
		res.DryRun = ctx.DryRun
		res.KindsScanned = len(ctx.Kinds)
		res.HashDuplicates = ctx.HashDuplicates
		if len(ctx.Kinds) <= ResultKindEchoLimit {
			res.Kinds = ctx.Kinds
		}
		if ctx.HashDuplicates && !ctx.DeleteHashDuplicates {
			res.QuarantineDir = ctx.QuarantineDir
		}
	}
	for _, e := range errs {
		if e != nil {
			res.Errors = append(res.Errors, e.Error())
		}
	}
	return res
}

// CASIndexProvider exposes the CAS index used for duplicate keeper selection and index reconciliation.
type CASIndexProvider interface {
	GetIndex() *storage.IDIndex
}

// casStoreFactory is the injectable CAS storage provider used when no cached CAS instance is available.
var casStoreFactory = storage.NewContentAddressableStorage

func openCASForKind(kindDir, kind string) *storage.ContentAddressableStorage {
	return casStoreFactory(kindDir, kind)
}

func resolveCASForKind(ctx context.Context, projectRoot, kindDir, kind string) *storage.ContentAddressableStorage {
	if projectRoot != "" {
		if c, ok := GetCachedCASForKind(ctx, projectRoot, kind); ok {
			return c
		}
	}
	return openCASForKind(kindDir, kind)
}

// PrimaryFromCASIndex builds objectID -> primary hash file path from the CAS index.
func PrimaryFromCASIndex(ctx context.Context, dirPath, kind, projectRoot string) (map[string]string, error) {
	if strings.TrimSpace(dirPath) == "" || strings.TrimSpace(kind) == "" {
		return nil, nil
	}
	cas := resolveCASForKind(ctx, projectRoot, dirPath, kind)
	ids, err := cas.ListIDs()
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	mappings, err := cas.GetAllMappings()
	if err != nil {
		return nil, err
	}
	if len(mappings) == 0 {
		return nil, nil
	}
	primary := make(map[string]string, len(ids))
	idx := cas.GetIndex()
	for _, objectID := range ids {
		hash, ok := mappings[objectID]
		if !ok || hash == "" {
			continue
		}
		bucketKey := ""
		if idx != nil {
			bucketKey = idx.GetBucketKey(objectID)
		}
		primary[objectID] = BuildHashFilePath(dirPath, hash, bucketKey)
	}
	return primary, nil
}

// BuildHashFilePath returns the path to a hash-named YAML file (optionally bucketed).
func BuildHashFilePath(dirPath, hash, bucketKey string) string {
	if bucketKey != "" {
		return filepath.Join(dirPath, bucketKey, hash+".yaml")
	}
	return filepath.Join(dirPath, hash+".yaml")
}

// IsTraditionalYAMLFile reports whether name is a non-hash, non-hidden YAML file.
func IsTraditionalYAMLFile(name string, isDir bool) bool {
	if isDir || HashFilePattern.MatchString(name) || strings.HasPrefix(name, ".") {
		return false
	}
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
}

// ExtractObjectIDFromYAMLHead reads up to maxBytes from filePath and returns the top-level id value.
func ExtractObjectIDFromYAMLHead(filePath string, maxBytes int) (string, error) {
	if strings.TrimSpace(filePath) == "" || maxBytes <= 0 {
		return "", nil
	}
	f, err := fileutil.Open(filePath)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			logging.LogSwallowedError(cerr)
		}
	}()
	r := bufio.NewReader(f)
	var buf []byte
	for len(buf) < maxBytes {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			buf = append(buf, line...)
		}
		if rerr != nil {
			break
		}
	}
	if len(buf) > maxBytes {
		buf = buf[:maxBytes]
	}
	matches := idLineRegex.FindSubmatch(buf)
	if len(matches) < 2 {
		return "", nil
	}
	return strings.Trim(strings.TrimSpace(string(matches[1])), `"'`), nil
}

// ObjectIDFromHashFile extracts the object ID using a head read first, falling back to full YAML parsing.
func ObjectIDFromHashFile(path string, verbose bool, logger logging.Logger) (string, error) {
	logger = resolveLogger(logger)
	objectID, err := ExtractObjectIDFromYAMLHead(path, IDHeadBytes)
	if err != nil {
		return "", err
	}
	if objectID != "" {
		return objectID, nil
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if verbose {
			logging.Fluent(logger).Warn("Failed to read hash file").File(path).WithError(err).Log()
		}
		return "", err
	}
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		if verbose {
			logging.Fluent(logger).Warn("Failed to parse hash file").File(path).WithError(err).Log()
		}
		return "", err
	}
	id, _ := obj[objects.FieldKeyID].(string)
	return id, nil
}

// ScanHashFiles walks dirPath recursively and groups hash-based YAML files by object ID.
func ScanHashFiles(dirPath string, verbose bool, logger logging.Logger) (map[string]string, map[string][]string) {
	logger = resolveLogger(logger)
	primary := make(map[string]string)
	duplicates := make(map[string][]string)
	if strings.TrimSpace(dirPath) == "" {
		return primary, duplicates
	}

	err := filepath.Walk(dirPath, func(path string, info fileutil.FileInfo, walkErr error) error {
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
			return nil
		}
		if info.IsDir() || !HashFilePattern.MatchString(info.Name()) {
			return nil
		}
		objectID, readErr := ObjectIDFromHashFile(path, verbose, logger)
		if readErr != nil || objectID == "" {
			if objectID == "" && verbose {
				logging.Fluent(logger).Debug("Hash file missing object ID").File(path).Log()
			}
			return nil
		}
		if _, exists := primary[objectID]; !exists {
			primary[objectID] = path
			return nil
		}
		if len(duplicates[objectID]) == 0 {
			duplicates[objectID] = append(duplicates[objectID], primary[objectID])
		}
		duplicates[objectID] = append(duplicates[objectID], path)
		return nil
	})
	if err != nil {
		logging.Fluent(logger).Warn("Error walking directory").Dir(dirPath).WithError(err).Log()
	}
	return primary, duplicates
}

// QuarantineOrDeleteDuplicateHashFile moves a duplicate hash file into quarantine or deletes it.
func QuarantineOrDeleteDuplicateHashFile(ctx *DuplicatesContext, kind, objectID, filePath string) (bool, error) {
	if ctx == nil || strings.TrimSpace(filePath) == "" {
		return false, nil
	}
	logger := resolveLogger(ctx.Logger)
	deleteIt := ctx.DeleteHashDuplicates ||
		(ctx.DeleteHashDuplicatesForKinds != nil && ctx.DeleteHashDuplicatesForKinds[kind])
	if ctx.DryRun {
		if deleteIt {
			logging.Fluent(logger).Info("Would delete hash-duplicate").File(filePath).Kind(kind).ObjectID(objectID).Log()
		} else {
			logging.Fluent(logger).Info("Would quarantine hash-duplicate").File(filePath).Kind(kind).ObjectID(objectID).
				String("quarantine_dir", ctx.QuarantineDir).Log()
		}
		return true, nil
	}
	if deleteIt {
		if err := fileutil.RemoveFile(filePath); err != nil && !fileutil.IsNotExist(err) {
			return false, err
		}
		return true, nil
	}
	qDir := ctx.QuarantineDir
	if qDir == "" {
		qDir = caspkg.DefaultCASDuplicateQuarantineDir(ctx.ProjectRoot)
	}
	if err := caspkg.QuarantineCASHashFile(filePath, qDir, kind); err != nil {
		if fileutil.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	return true, nil
}

func readAndParseTraditionalFile(filePath string, ctx *DuplicatesContext) (map[string]any, error) {
	logger := resolveLogger(ctx.Logger)
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		if ctx.Verbose {
			logging.Fluent(logger).Warn("Failed to read traditional file").File(filePath).WithError(err).Log()
		}
		return nil, err
	}
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		if ctx.Verbose {
			logging.Fluent(logger).Warn("Failed to parse traditional file").File(filePath).WithError(err).Log()
		}
		return nil, err
	}
	return obj, nil
}

func handleDuplicateFile(filePath, hashFilePath string, ctx *DuplicatesContext) (bool, error) {
	logger := resolveLogger(ctx.Logger)
	if ctx.DryRun {
		logging.Fluent(logger).Info("Would delete duplicate").File(filePath).HashFile(filepath.Base(hashFilePath)).Log()
		return true, nil
	}
	if err := fileutil.RemoveFile(filePath); err != nil {
		logging.Fluent(logger).Error("Failed to delete duplicate file", err).File(filePath).Log()
		return false, err
	}
	if ctx.Verbose {
		logging.Fluent(logger).Info("Deleted duplicate").File(filePath).HashFile(filepath.Base(hashFilePath)).Log()
	}
	return true, nil
}

func processTraditionalFile(filePath string, hashFileIDs map[string]string, ctx *DuplicatesContext) (deleted, skipped bool, err error) {
	objectID, extractErr := ExtractObjectIDFromYAMLHead(filePath, IDHeadBytes)
	if extractErr != nil {
		return false, true, extractErr
	}
	if objectID == "" {
		obj, parseErr := readAndParseTraditionalFile(filePath, ctx)
		if parseErr != nil {
			return false, true, parseErr
		}
		var ok bool
		objectID, ok = obj[objects.FieldKeyID].(string)
		if !ok || objectID == "" {
			return false, false, nil
		}
	}
	hashFilePath, exists := hashFileIDs[objectID]
	if !exists {
		return false, false, nil
	}
	if _, statErr := fileutil.Stat(hashFilePath); statErr != nil {
		logging.Fluent(resolveLogger(ctx.Logger)).Warn("Refusing to delete traditional duplicate; hash-based equivalent missing").
			File(filePath).ObjectID(objectID).WithError(statErr).Log()
		return false, true, nil
	}
	wasDeleted, err := handleDuplicateFile(filePath, hashFilePath, ctx)
	if err != nil {
		return false, true, err
	}
	return wasDeleted, false, nil
}

func scanTraditionalFiles(dirPath string, hashFileIDs map[string]string, ctx *DuplicatesContext) (deleted, skipped int, errs []error) {
	err := filepath.Walk(dirPath, func(path string, info fileutil.FileInfo, walkErr error) error {
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
			return nil
		}
		if !IsTraditionalYAMLFile(info.Name(), info.IsDir()) {
			return nil
		}
		wasDeleted, wasSkipped, fileErr := processTraditionalFile(path, hashFileIDs, ctx)
		if fileErr != nil {
			errs = append(errs, fileErr)
		}
		if wasSkipped {
			skipped++
		} else if wasDeleted {
			deleted++
		}
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	return deleted, skipped, errs
}

// CleanupKind reconciles traditional and optional hash duplicates for a single kind.
func CleanupKind(ctx *DuplicatesContext, kind string) KindCleanupResult {
	if ctx == nil || strings.TrimSpace(ctx.ProcessDir) == "" {
		return KindCleanupResult{Kind: kind}
	}
	kindDir := objects.GetDirectoryFromKind(kind)
	if kindDir == "" {
		return KindCleanupResult{Kind: kind}
	}
	dirPath := filepath.Join(ctx.ProcessDir, kindDir)
	if _, err := fileutil.Stat(dirPath); fileutil.IsNotExist(err) {
		return KindCleanupResult{Kind: kind}
	}

	var hashFileIDs map[string]string
	var hashDuplicates map[string][]string
	if !ctx.HashDuplicates {
		if primary, err := PrimaryFromCASIndex(context.Background(), dirPath, kind, ctx.ProjectRoot); err == nil && len(primary) > 0 { // Background: request-or-shutdown derived
			hashFileIDs = primary
		} else if err != nil {
			logging.LogSwallowedError(err)
		}
	}
	if hashFileIDs == nil {
		hashFileIDs, hashDuplicates = ScanHashFiles(dirPath, ctx.Verbose, ctx.Logger)
	}

	deleted, skipped, errs := scanTraditionalFiles(dirPath, hashFileIDs, ctx)
	if ctx.HashDuplicates && len(hashDuplicates) > 0 {
		dd, ss, hashErrs := CleanupHashDuplicatesForKind(ctx, kind, dirPath, hashDuplicates)
		deleted += dd
		skipped += ss
		errs = append(errs, hashErrs...)
	}
	return KindCleanupResult{
		Kind:    kind,
		Deleted: deleted,
		Skipped: skipped,
		Errors:  errs,
	}
}

// CleanupKindsInParallel processes all configured kinds using a bounded worker pool.
func CleanupKindsInParallel(ctx *DuplicatesContext) (int, int, []error) {
	if ctx == nil || len(ctx.Kinds) == 0 {
		return 0, 0, nil
	}
	results := make(chan KindCleanupResult, len(ctx.Kinds))
	var wg sync.WaitGroup
	nk := len(ctx.Kinds)
	poolCtx := context.Background() // Background: request-or-shutdown derived

	workerCount := min(16, nk)
	if workerCount < 1 {
		workerCount = 1
	}
	queueSize := min(nk, 256)
	pool := goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), "cleanup_duplicates_worker", "cleaning up duplicates", workerCount, queueSize)
	pool.Start(poolCtx)
	defer pool.Stop()

	var submitErrs []error
	for _, kind := range ctx.Kinds {
		k := kind
		wg.Add(1)
		if err := pool.Submit(poolCtx, func(context.Context) error {
			defer wg.Done()
			results <- CleanupKind(ctx, k)
			return nil
		}); err != nil {
			wg.Done()
			submitErrs = append(submitErrs, err)
		}
	}

	collectorBud := goroutinelabels.DefaultBudget()
	collectorBuilder := goroutinelabels.NewGoroutine("cleanup_duplicates_collector", "collecting duplicate cleanup results").
		WithCleanup(func() { close(results) })
	if collectorBud != nil {
		collectorBuilder = collectorBuilder.WithBudget(collectorBud)
	}
	collectorBuilder.StartSimple(func() { wg.Wait() })

	totalDeleted := 0
	totalSkipped := 0
	allErrors := append([]error(nil), submitErrs...)
	completedIndex := 0
	for r := range results {
		totalDeleted += r.Deleted
		totalSkipped += r.Skipped
		allErrors = append(allErrors, r.Errors...)
		completedIndex++
		if ctx.OnKindProgress != nil {
			ctx.OnKindProgress(r.Kind, completedIndex, nk)
		}
	}
	if ctx.ProjectRoot != "" && totalDeleted > 0 && ctx.OnCacheInvalidate != nil {
		ctx.OnCacheInvalidate(ctx.ProjectRoot)
	}
	return totalDeleted, totalSkipped, allErrors
}

// RunHashDuplicatesCleanupForKinds runs hash-duplicate cleanup across kinds without Cobra wiring.
func RunHashDuplicatesCleanupForKinds(
	projectRoot string,
	kinds []string,
	dryRun, deleteHashDuplicates bool,
	logger logging.Logger,
	onKindProgress KindProgressFunc,
	deleteForKinds []string,
	onCacheInvalidate func(string),
) (int, []error) {
	if strings.TrimSpace(projectRoot) == "" || len(kinds) == 0 {
		return 0, nil
	}
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	quarantineDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir, "hash-duplicates")
	deleteForKindsMap := make(map[string]bool, len(deleteForKinds))
	for _, k := range deleteForKinds {
		deleteForKindsMap[k] = true
	}
	ctx := &DuplicatesContext{
		ProjectRoot:                  projectRoot,
		ProcessDir:                   processDir,
		Kinds:                        kinds,
		DryRun:                       dryRun,
		HashDuplicates:               true,
		DeleteHashDuplicates:         deleteHashDuplicates,
		DeleteHashDuplicatesForKinds: deleteForKindsMap,
		QuarantineDir:                quarantineDir,
		Logger:                       resolveLogger(logger),
		OnKindProgress:               onKindProgress,
		OnCacheInvalidate:            onCacheInvalidate,
	}
	totalDeleted, _, allErrors := CleanupKindsInParallel(ctx)
	return totalDeleted, allErrors
}
