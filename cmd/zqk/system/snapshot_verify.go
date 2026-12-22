package system

import (
	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	snapshotsvc "github.com/zqk-os/zqk/pkg/systemservice/snapshot"
)

// NewSnapshotVerifyCmd creates the snapshot-verify command.
func NewSnapshotVerifyCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Verify compressed snapshot data integrity against live objects",
		"Verify that a compressed snapshot's expanded data matches the current",
		"live objects in the system. This validates that the snapshot accurately",
		"captured the system state.",
	).
		AddExample("Verify snapshot against live objects", "%s system snapshot-verify test-scenarios/my-snapshot/snapshot.csnap").
		AddExample("Verify all objects strictly", "%s system snapshot-verify snapshot.csnap --max-objects 0 --strict").
		AddExample("Verify specific fields only", "%s system snapshot-verify snapshot.csnap --fields id,kind,status").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemSnapshotVerifyCommandBuilder(), &cobra.Command{
		Use:  "snapshot-verify [flags] <csnap-file>",
		Args: cobra.ExactArgs(1),
		RunE: runSnapshotVerify,
	})
	helpBuilder.ApplyToCommand(cmd)
	cmd.Flags().StringSlice("fields", []string{}, "Specific fields to compare (default: all fields)")
	cmd.Flags().Int("max-objects", 10, "Maximum number of objects to verify (0 = all)")
	cmd.Flags().Bool("strict", false, "Fail on any mismatch (default: report all mismatches)")
	return cmd
}

func runSnapshotVerify(cmd *cobra.Command, args []string) error {
	fields, err := cmd.Flags().GetStringSlice("fields")
	if err != nil {
		return err
	}
	maxObjects, err := cmd.Flags().GetInt("max-objects")
	if err != nil {
		return err
	}
	strict, err := cmd.Flags().GetBool("strict")
	if err != nil {
		return err
	}
	storageProvider, ctx, err := setupStorageForVerification(cmd)
	if err != nil {
		return err
	}
	_, err = snapshotsvc.Verify(ctx, snapshotsvc.VerifyOptions{
		CSnapFile:  args[0],
		Fields:     fields,
		MaxObjects: maxObjects,
		Strict:     strict,
		Out:        cli.CommandOutputWriter(cmd, nil),
		Logger:     logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
		Storage:    storageProvider,
	})
	return err
}

func compareObjects(expanded, live map[string]any, fields []string) (bool, map[string]string) {
	return snapshotsvc.CompareObjects(expanded, live, fields)
}
