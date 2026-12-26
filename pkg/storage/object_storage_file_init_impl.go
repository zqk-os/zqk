package storage

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
)

// NewFileObjectStorage creates a new file-based object storage.
// If projectRoot is empty, it will attempt to find the project root.
// opts is optional (pass nil or omit); when opts != nil && opts.SkipGlobalWiring is true,
// global audit buffer and IO queue manager are not wired (test isolation).
// NOTE: Explicit projectRoot parameter takes precedence over environment variables
// to allow clean context switching between projects without shell-specific env vars.
func NewFileObjectStorage(projectRoot string, opts ...*FileObjectStorageOptions) (*FileObjectStorage, error) {
	var opt *FileObjectStorageOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	resolvedRoot, processDir, err := resolveFileObjectStorageProjectAndProcessDir(projectRoot)
	if err != nil {
		return nil, err
	}

	if err := EnsurePathAliasCacheReady(resolvedRoot); err != nil {
		return nil, errfmt.Newf(ConstStreamEnsurePathAliasCache).Wrap(err)
	}

	f := buildBaseFileObjectStorage(resolvedRoot, processDir)
	if IsTestOrTempProjectRoot(resolvedRoot) {
		ensureTestIdentityCacheHandler()
	}

	if opt != nil && opt.SkipGlobalWiring {
		f.skipGlobalWiring = true
		return f, nil
	}

	BindReverseReferenceIndexProjectRoot(resolvedRoot)

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	wireGlobalAuditBufferForStorage(f, resolvedRoot, logger)
	wireGlobalIOQueueManagerForStorage(f, resolvedRoot)

	if !f.skipGlobalWiring {
		InitializeAsyncValidationStrategies(resolvedRoot)
	}

	if err := initFileObjectStorageWriteBehind(f, resolvedRoot, opt, logger); err != nil {
		return nil, err
	}

	if err := rejectWriteBehindOnPrivilegedWriterRole(f); err != nil {
		return nil, err
	}

	return f, nil
}

func resolveFileObjectStorageProjectAndProcessDir(projectRoot string) (string, string, error) {
	explicitProjectRoot := projectRoot != emptyValue
	if projectRoot == emptyValue {
		projectRoot = paths.ResolveProjectRoot(".")
	}
	if projectRoot == emptyValue {
		return "", "", errfmt.Errorf(ConstStreamCouldNotFindProjectRoot)
	}

	var processDir string
	testDataDir := config.PathsTestDataDir().OrDefault("")
	when.When(func() bool {
		return !explicitProjectRoot && testDataDir != emptyValue && projectRoot == zqkenv.TestRoot().Get()
	}).Then(func() {
		absDataDir, err := filepath.Abs(testDataDir)
		when.When(func() bool {
			if err != nil {
				return false
			}
			rel, relErr := filepath.Rel(projectRoot, absDataDir)
			return relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}).Then(func() {
			processDir = absDataDir
		}).OrElse(func() {
			processDir = paths.ResolvePathFromCacheOrConstant(projectRoot, "process", paths.ProcessDir)
		}).Run()
	}).OrElse(func() {
		processDir = paths.ResolvePathFromCacheOrConstant(projectRoot, "process", paths.ProcessDir)
	}).Run()

	if _, err := fileutil.Stat(processDir); err != nil {
		if fileutil.IsNotExist(err) {
			if mkErr := fileutil.MkdirAll(processDir, paths.DirPerm755); mkErr != nil {
				return "", "", errfmt.Newf(ConstStreamProcessDirectoryNotFound).Wrap(mkErr)
			}
		} else {
			return "", "", errfmt.Newf(ConstStreamProcessDirectoryNotFound).Wrap(err)
		}
	}

	return projectRoot, processDir, nil
}

func buildBaseFileObjectStorage(projectRoot, processDir string) *FileObjectStorage {
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	if _, err := fileutil.Stat(specsDir); fileutil.IsNotExist(err) {
		specsDir = filepath.Join(processDir, "_internal", "object_specs")
	}
	specLoader := objects.NewSpecLoader(specsDir)

	lifecyclesDir := filepath.Join(projectRoot, paths.ProcessInternalLifecyclesDir)
	if _, err := fileutil.Stat(lifecyclesDir); fileutil.IsNotExist(err) {
		lifecyclesDir = filepath.Join(processDir, "_internal", "lifecycles")
	}
	lifecycleLoader := objects.NewLifecycleLoader(lifecyclesDir)

	specLoader.SetBuilderRegistry(builders.NewSpecLoaderAdapter(builders.GetGlobalRegistry()))
	if err := specLoader.EnsureReady(context.Background()); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Debug(LogEventStorageObjectFileSpecEnsureReadyWarnDebug).WithError(err).Log()
	}

	validator := validation.NewGoValidatorWithLoaders(specLoader, lifecycleLoader)
	idValidator := validation.NewIDValidator(specsDir)
	bucketStrategyRegistry := (*DefaultBucketStrategyRegistry)(nil)

	return &FileObjectStorage{
		projectRoot:            projectRoot,
		processDir:             processDir,
		validator:              validator,
		idValidator:            idValidator,
		specLoader:             specLoader,
		lifecycleLoader:        lifecycleLoader,
		bucketStrategyRegistry: bucketStrategyRegistry,
		wgManager:              NewWaitGroupManager(),
		casCache:               &ResourceCache[*filecas.ContentAddressableStorage]{},
		hashRegistryCache:      &ResourceCache[*HashRegistry]{},
	}
}

func wireGlobalAuditBufferForStorage(f *FileObjectStorage, projectRoot string, logger logging.Logger) {
	buffer := GetGlobalAuditEventBuffer()
	var existingFileStorage *FileObjectStorage

	err := concurrency.RunInRLockWithLogger(&buffer.mu, locknames.LockNameAuditBufferGetFilestorage, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		existingFileStorage = buffer.fileStorage
		return nil
	})
	if err != nil {
		StorageLog(logger).Warn(LogEventStorageObjectFileAuditBufferReadFailedWarn).WithError(err).Log()
	}
	when.When(func() bool { return existingFileStorage == nil }).Then(func() {
		buffer.SetFileStorage(f)
		buffer.SetProjectRoot(projectRoot)
	}).OrElseWhen(func() bool {
		return existingFileStorage != nil && existingFileStorage.GetProjectRoot() == projectRoot
	}).Then(func() {
		buffer.SetFileStorage(f)
		buffer.SetProjectRoot(projectRoot)
	}).OrElse(func() {
		existingRoot := "unknown"
		if existingFileStorage != nil {
			existingRoot = existingFileStorage.GetProjectRoot()
		}
		f.logGlobalWiringSkip(ConstStreamSkippingSetfilestorageOnGlobalAuditBuffer, existingRoot, projectRoot)
	}).Run()
}

func wireGlobalIOQueueManagerForStorage(f *FileObjectStorage, projectRoot string) {
	ioQueueManager := GetGlobalIOQueueManager(pkgctx.NewSystemContext())
	existingQueueProjectRoot := ioQueueManager.GetProjectRoot()
	var existingStorage ObjectStorageProvider
	if storage := ioQueueManager.GetStorage(); storage != nil {
		if storageProvider, ok := storage.(ObjectStorageProvider); ok {
			existingStorage = storageProvider
		}
	}
	when.When(func() bool { return existingStorage == nil || existingQueueProjectRoot == projectRoot }).Then(func() {
		ioQueueManager.SetStorage(f)
		ioQueueManager.SetProjectRoot(projectRoot)
	}).OrElse(func() {
		f.logGlobalWiringSkip(
			"Skipping SetStorage/SetProjectRoot on global IO queue manager - different project root already set",
			existingQueueProjectRoot,
			projectRoot,
		)
	}).Run()
}

func (f *FileObjectStorage) logGlobalWiringSkip(msg, existingRoot, projectRoot string) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if IsTestOrTempProjectRoot(projectRoot) {
		StorageLog(logger).Debug(msg).
			String(ConstStreamExistingProjectRoot, existingRoot).
			String(ConstStreamNewProjectRoot, projectRoot).
			Log()
		return
	}
	StorageLog(logger).Warn(msg).
		String(ConstStreamExistingProjectRoot, existingRoot).
		String(ConstStreamNewProjectRoot, projectRoot).
		Log()
}

func initFileObjectStorageWriteBehind(f *FileObjectStorage, projectRoot string, opt *FileObjectStorageOptions, logger logging.Logger) error {
	if projectRoot == emptyValue || f.skipGlobalWiring || zqkenv.PrivilegedWriterDaemonRole() {
		return nil
	}
	wal, err := AcquireObjectWAL(projectRoot)
	if err != nil {
		StorageLog(logger).Warn(LogEventStorageObjectFileWALInitFailedSyncFallbackWarn).WithError(err).Log()
		return nil
	}
	f.storeWAL(wal)
	if !tryClaimWriteBehindOwner(projectRoot, f) {
		logWriteBehindOwnerSkipped(projectRoot)
		return nil
	}

	writeBuf := NewObjectWriteBuffer()
	worker := NewObjectWriteBehindWorker(writeBuf, wal, projectRoot, f)
	f.storeWriteBuffer(writeBuf)
	f.storeWriteBehindWorker(worker)
	initCtx := context.Background()
	if opt != nil && opt.InitContext != nil {
		initCtx = opt.InitContext
	}
	f.initCtxMu.Lock()
	f.initCtx = initCtx
	f.initCtxMu.Unlock()
	defer func() {
		f.initCtxMu.Lock()
		f.initCtx = nil
		f.initCtxMu.Unlock()
	}()
	if startErr := worker.Start(initCtx); startErr != nil {
		releaseWriteBehindOwner(projectRoot, f)
		logging.LogSwallowedError(ReleaseObjectWAL(projectRoot, wal))
		f.storeWriteBehindWorker(nil)
		f.storeWriteBuffer(nil)
		f.storeWAL(nil)
		return startErr
	}
	GetGlobalShutdownCoordinator().RegisterQueue(worker)
	return nil
}
