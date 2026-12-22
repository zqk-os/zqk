package system

import (
	"path/filepath"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	cleanupsvc "github.com/zqk-os/zqk/pkg/systemservice/cleanup"
)

// KindProgressFunc is an optional callback invoked when a kind completes during cleanup.
type KindProgressFunc = cleanupsvc.KindProgressFunc

// CleanupDuplicatesContext groups state for duplicate cleanup operations.
type CleanupDuplicatesContext = cleanupsvc.DuplicatesContext

// KindCleanupResult contains cleanup results for a single kind.
type KindCleanupResult = cleanupsvc.KindCleanupResult

type gitFileState = cleanupsvc.GitFileState

const (
	gitStateCleanTracked    = cleanupsvc.GitStateCleanTracked
	gitStateModifiedTracked = cleanupsvc.GitStateModifiedTracked
	gitStateDeletedTracked  = cleanupsvc.GitStateDeletedTracked
	gitStateUntracked       = cleanupsvc.GitStateUntracked
	idHeadBytes             = cleanupsvc.IDHeadBytes
)

var hashFilePattern = cleanupsvc.HashFilePattern

func initializeCleanupContext(cmd *cobra.Command, args []string) (*CleanupDuplicatesContext, error) {
	projectRoot := ProjectRootOrResolve("")
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("project root not found")
	}

	processDir := datacell.ProcessPrimaryDir(projectRoot)
	dryRun, verbose, err := readCleanupCommonFlags(cmd)
	if err != nil {
		return nil, err
	}
	hashDupes, err := cmd.Flags().GetBool("hash-duplicates")
	if err != nil {
		return nil, err
	}
	deleteHashDupes, err := cmd.Flags().GetBool("delete-hash-duplicates")
	if err != nil {
		return nil, err
	}
	quarantineDir, err := cmd.Flags().GetString("quarantine-dir")
	if err != nil {
		return nil, err
	}
	if quarantineDir == emptyValue {
		quarantineDir = filepath.Join(projectRoot, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir, "hash-duplicates")
	}

	kinds, err := resolveCleanupTargetKinds(cmd, args, projectRoot, processDir)
	if err != nil {
		return nil, err
	}
	var deleteForKindsMap map[string]bool
	if hashDupes {
		if cfg := storage.GetGlobalBlockingCheckConfig(); cfg != nil {
			if bypass := cfg.GetBypassKinds(); len(bypass) > 0 {
				deleteForKindsMap = make(map[string]bool, len(bypass))
				for _, k := range bypass {
					deleteForKindsMap[k] = true
				}
			}
		}
	}

	return &CleanupDuplicatesContext{
		ProjectRoot:                  projectRoot,
		ProcessDir:                   processDir,
		Kinds:                        kinds,
		DryRun:                       dryRun,
		Verbose:                      verbose,
		HashDuplicates:               hashDupes,
		DeleteHashDuplicates:         deleteHashDupes,
		DeleteHashDuplicatesForKinds: deleteForKindsMap,
		QuarantineDir:                quarantineDir,
		Logger:                       logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		OnCacheInvalidate:            ClearCASDuplicateIDInventoryCache,
	}, nil
}

func resolveCleanupTargetKinds(cmd *cobra.Command, args []string, projectRoot, processDir string) ([]string, error) {
	if len(args) == 0 {
		return discoverObjectKinds(processDir), nil
	}
	if k, ok := cli.KindCanonicalFromPRERun(cli.KindAnnotKeysSystem, cmd); ok {
		return []string{k}, nil
	}
	k, err := objects.ResolveAndValidateKindForProject(projectRoot, args[0])
	if err != nil {
		return nil, err
	}
	return []string{k}, nil
}

func buildHashFilePath(dirPath, hash, bucketKey string) string {
	return cleanupsvc.BuildHashFilePath(dirPath, hash, bucketKey)
}

func isTraditionalYAMLFile(name string, isDir bool) bool {
	return cleanupsvc.IsTraditionalYAMLFile(name, isDir)
}

func extractObjectIDFromYAMLHead(filePath string, maxBytes int) (string, error) {
	return cleanupsvc.ExtractObjectIDFromYAMLHead(filePath, maxBytes)
}

func objectIDFromHashFile(path string, verbose bool, logger logging.Logger) (string, error) {
	return cleanupsvc.ObjectIDFromHashFile(path, verbose, logger)
}

func scanHashFiles(dirPath string, verbose bool, logger logging.Logger) (map[string]string, map[string][]string) {
	return cleanupsvc.ScanHashFiles(dirPath, verbose, logger)
}

func quarantineOrDeleteDuplicateHashFile(ctx *CleanupDuplicatesContext, kind, objectID, filePath string) (bool, error) {
	return cleanupsvc.QuarantineOrDeleteDuplicateHashFile(ctx, kind, objectID, filePath)
}

func inspectGitStatusForPaths(projectRoot string, filePaths []string) map[string]gitFileState {
	return cleanupsvc.InspectGitStatusForPaths(projectRoot, filePaths)
}

func selectKeeperCASPath(candidatePaths []string, objectID string, cas *storage.ContentAddressableStorage, projectRoot string) string {
	return cleanupsvc.SelectKeeperCASPath(candidatePaths, objectID, cas, projectRoot)
}

func reconcileCASIndexMapping(cas *storage.ContentAddressableStorage, kind, objectID, keepFilePath string) error {
	return cleanupsvc.ReconcileCASIndexMapping(cas, kind, objectID, keepFilePath)
}

func cleanupHashDuplicatesForKind(ctx *CleanupDuplicatesContext, kind, kindDir string, duplicates map[string][]string) (int, int, []error) {
	return cleanupsvc.CleanupHashDuplicatesForKind(ctx, kind, kindDir, duplicates)
}

// RunHashDuplicatesCleanupForKinds runs hash-duplicates cleanup for the given kinds without Cobra wiring.
func RunHashDuplicatesCleanupForKinds(projectRoot string, kinds []string, dryRun, deleteHashDuplicates bool, logger logging.Logger, onKindProgress KindProgressFunc, deleteForKinds []string) (int, []error) {
	return cleanupsvc.RunHashDuplicatesCleanupForKinds(projectRoot, kinds, dryRun, deleteHashDuplicates, logger, onKindProgress, deleteForKinds, ClearCASDuplicateIDInventoryCache)
}
