package system

import (
	"path/filepath"

	"github.com/spf13/cobra"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	cleanupsvc "github.com/zqk-os/zqk/pkg/systemservice/cleanup"
)

// CleanupQuarantineContext holds state for cleanup-quarantine.
type CleanupQuarantineContext = cleanupsvc.QuarantineContext

func readCleanupCommonFlags(cmd *cobra.Command) (dryRun, verbose bool, err error) {
	dryRun, err = cmd.Flags().GetBool("dry-run")
	if err != nil {
		return false, false, err
	}
	verbose, err = cmd.Flags().GetBool("verbose")
	if err != nil {
		return false, false, err
	}
	return dryRun, verbose, nil
}

func initializeCleanupQuarantineContext(cmd *cobra.Command) (*CleanupQuarantineContext, error) {
	projectRoot := ProjectRootOrResolve("")
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("project root not found")
	}
	quarantineRoot := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	olderThan, err := cmd.Flags().GetDuration("older-than")
	if err != nil {
		return nil, err
	}
	dryRun, verbose, err := readCleanupCommonFlags(cmd)
	if err != nil {
		return nil, err
	}
	return &CleanupQuarantineContext{
		ProjectRoot:    projectRoot,
		QuarantineRoot: quarantineRoot,
		OlderThan:      olderThan,
		DryRun:         dryRun,
		Verbose:        verbose,
		Logger:         logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}, nil
}

// RunCleanupQuarantine delegates quarantine pruning to pkg/systemservice/cleanup.
func RunCleanupQuarantine(ctx *CleanupQuarantineContext) (int, []error) {
	return cleanupsvc.RunQuarantine(ctx)
}
