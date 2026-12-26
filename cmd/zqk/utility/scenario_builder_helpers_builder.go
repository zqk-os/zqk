package utility

import (
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/cmd/zqk/system"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func ensureScenarioBuilderDirs(targetDir string) error {
	if err := fileutil.MkdirAll(targetDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create target directory").Wrap(err)
	}
	processDir := datacell.ProcessPrimaryDir(targetDir)
	if err := fileutil.MkdirAll(processDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create process directory").Wrap(err)
	}
	return nil
}

func resolveScenarioBuilderProfile(proc *cli.Processor) string {
	profile := ScenarioBuilderProfileName
	if cliCtx := proc.Context(); cliCtx != nil && cliCtx.Profile != emptyValue {
		return cliCtx.Profile
	}
	if procOpCtx := proc.OperationContext(); procOpCtx != nil {
		if loggingCtx := pkgctx.GetLoggingContext(procOpCtx); loggingCtx != nil {
			return string(loggingCtx.Profile)
		}
	}
	return profile
}

func registerScenarioCacheHandler(builder *ScenarioBuilder, targetDir string, objectIDCache *system.ObjectIDCache) {
	storage.SetCacheOperationHandler(func(cacheCtx *pkgctx.CacheContext) error {
		switch cacheCtx.Operation {
		case pkgctx.CacheOperationUpdate:
			return handleScenarioCacheUpdate(builder, targetDir, objectIDCache, cacheCtx)
		case pkgctx.CacheOperationInvalidate:
			system.InvalidateObjectIDCache(cacheCtx.OldID)
			storage.ClearObjectIDCachePending(targetDir, cacheCtx.OldID)
			if err := objectIDCache.SaveCache(targetDir); err != nil {
				logging.LogSwallowedError(err)
			}
			return nil
		case pkgctx.CacheOperationInvalidateAndUpdate:
			system.InvalidateObjectIDCache(cacheCtx.OldID)
			storage.ClearObjectIDCachePending(targetDir, cacheCtx.OldID)
			if err := system.UpdateObjectIDCache(cacheCtx.NewID, cacheCtx.Kind, cacheCtx.FilePath); err != nil {
				return err
			}
			storage.ClearObjectIDCachePending(targetDir, cacheCtx.NewID)
			if err := objectIDCache.SaveCache(targetDir); err != nil {
				logging.LogSwallowedError(err)
			}
			return nil
		default:
			return nil
		}
	})
}

func handleScenarioCacheUpdate(builder *ScenarioBuilder, targetDir string, objectIDCache *system.ObjectIDCache, cacheCtx *pkgctx.CacheContext) error {
	if cacheCtx.FilePath == emptyValue {
		return nil
	}
	if err := system.UpdateObjectIDCache(cacheCtx.NewID, cacheCtx.Kind, cacheCtx.FilePath); err != nil {
		builder.emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
			"Cache update failed",
			map[string]any{
				"object_id":          cacheCtx.NewID,
				objects.FieldKeyKind: cacheCtx.Kind,
				"error":              err,
			})
		return err
	}
	storage.ClearObjectIDCachePending(targetDir, cacheCtx.NewID)
	if err := objectIDCache.SaveCache(targetDir); err != nil {
		builder.emitCoordinatorEvent(pkgctx.NewSystemContext(), ScenarioBuilderProfileName, scenarioBuilderStatusWarning,
			"Failed to save object ID cache",
			map[string]any{
				"object_id":          cacheCtx.NewID,
				objects.FieldKeyKind: cacheCtx.Kind,
				"error":              err,
			})
	}
	return nil
}

// createScenarioBuilder creates and initializes a scenario builder using the Processor pattern
func createScenarioBuilder(cmd *cobra.Command, targetDir string) (*ScenarioBuilder, error) {
	if err := ensureScenarioBuilderDirs(targetDir); err != nil {
		return nil, err
	}

	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return nil, errfmt.Newf("failed to create processor").Wrap(err)
	}

	storageProvider, err := storage.GetFileObjectStorage(targetDir, &storage.FileObjectStorageOptions{
		InitContext: cmd.Context(),
	})
	if err != nil {
		return nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}

	auditRouter := coordination.StorageAuditRouterForProject(targetDir, storageProvider)
	coordinator := coordination.NewCoordinator(coordination.CoordinatorConfig{
		LoggingRouter:     &coordination.DefaultLoggingRouter{},
		AuditRouter:       auditRouter,
		MetricsRouter:     nil,
		OperationalRouter: &coordination.DefaultOperationalRouter{},
	})

	builder := NewScenarioBuilder(targetDir, storageProvider, coordinator)
	builder.logger = proc.Logger()
	builder.secCtx = proc.SecurityContext()
	builder.config.TargetDir = targetDir

	subscriber := NewScenarioBuilderEventSubscriber(resolveScenarioBuilderProfile(proc))
	coordinator.Subscribe(subscriber)

	objectIDCache := system.GetGlobalObjectIDCache()
	if _, err := objectIDCache.LoadCache(targetDir); err != nil {
		logging.LogSwallowedError(err)
	}
	cacheDir := filepath.Join(targetDir, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		logging.LogSwallowedError(err)
	}

	registerScenarioCacheHandler(builder, targetDir, objectIDCache)

	return builder, nil
}
