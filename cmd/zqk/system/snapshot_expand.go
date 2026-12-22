package system

import (
	"context"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	snapshotsvc "github.com/zqk-os/zqk/pkg/systemservice/snapshot"
)

type snapshotExpandEventData = snapshotsvc.ExpandEventData

// NewSnapshotExpandCmd creates the snapshot-expand command.
func NewSnapshotExpandCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Expand a compressed snapshot file",
		"Expand a compressed snapshot (.csnap) file back to original objects.",
		"",
		"This command reads a compressed snapshot file and expands it, optionally",
		"writing the expanded objects to a directory or outputting them.",
	).
		AddExample("Expand and verify snapshot", "%s system snapshot-expand test-scenarios/my-snapshot/snapshot.csnap --verify-only").
		AddExample("Expand and write to directory", "%s system snapshot-expand snapshot.csnap --output-dir expanded/").
		AddExample("Expand and show first object", "%s system snapshot-expand snapshot.csnap --show-object 0").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemSnapshotExpandCommandBuilder(), &cobra.Command{
		Use:  "snapshot-expand [flags] <csnap-file>",
		Args: cobra.ExactArgs(1),
		RunE: runSnapshotExpand,
	})
	helpBuilder.ApplyToCommand(cmd)
	cmd.Flags().String("output-dir", "", "Directory to write expanded objects (default: stdout)")
	cmd.Flags().Int("show-object", -1, "Show specific object by index (0-based)")
	cmd.Flags().Bool("verify-only", false, "Only verify the snapshot without expanding")
	return cmd
}

func runSnapshotExpand(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	cliCtx := cli.GetContext(cmd)
	projectRoot := "."
	profile := systemProfileSystem
	if cliCtx != nil {
		if cliCtx.ProjectRoot != emptyValue {
			projectRoot = cliCtx.ProjectRoot
		}
		if cliCtx.Profile != emptyValue {
			profile = cliCtx.Profile
		}
	}
	projectRoot = ProjectRootOrResolveDot(projectRoot)

	verifyOnly, err := cmd.Flags().GetBool("verify-only")
	if err != nil {
		return err
	}
	showObject, err := cmd.Flags().GetInt("show-object")
	if err != nil {
		return err
	}
	outputDir, err := cmd.Flags().GetString("output-dir")
	if err != nil {
		return err
	}

	var storageProvider storage.ObjectStorageProvider
	if projectRoot != emptyValue {
		if factory, ferr := storage.NewStorageFactory(ctx, projectRoot); ferr == nil && factory != nil {
			if sp := factory.GetStorage(); sp != nil {
				defer func() {
					if serr := sp.Shutdown(context.Background()); serr != nil { // Background: request-or-shutdown derived
						logging.LogSwallowedError(serr)
					}
				}()
				storageProvider = sp
			}
		}
	}

	_, err = snapshotsvc.Expand(ctx, snapshotsvc.ExpandOptions{
		CSnapFile:   args[0],
		ProjectRoot: projectRoot,
		OutputDir:   outputDir,
		ShowObject:  showObject,
		VerifyOnly:  verifyOnly,
		Logger:      logger,
		EventEmitter: func(ev snapshotsvc.ExpandEvent) {
			emitSnapshotExpandEventViaCoordinator(ctx, projectRoot, storageProvider, ev.OperationID, ev.OperationType, ev.Status, ev.EventData, ev.Err, ev.Duration, profile)
		},
	})
	return err
}
