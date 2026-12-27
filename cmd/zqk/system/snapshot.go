package system

import (
	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/strutil"
	snapshotsvc "github.com/zqk-os/zqk/pkg/systemservice/snapshot"
)

// NewSnapshotCmd creates the telemetry snapshot command.
func NewSnapshotCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Capture a sanitized telemetry snapshot for partner support",
		"Capture a sanitized telemetry snapshot of the system state, explicitly redacting .env files and sensitive keys, for secure transmission to engineering.",
		"",
		"This command is explicitly designed for the Beta Curriculum's Sales & Feedback loop.",
	).
		AddExample("Capture snapshot with reason", "%s system snapshot --reason \"Partner X encountered graph timeout\"").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemSnapshotCommandBuilder(), &cobra.Command{
		Use:  "snapshot",
		RunE: runSnapshot,
	})
	helpBuilder.ApplyToCommand(cmd)
	cli.AddCommonFlags(cmd)
	cmd.Flags().String("reason", "", "The reason for the snapshot (required)")
	return cmd
}

func runSnapshot(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		reason, err := cmd.Flags().GetString("reason")
		if err != nil {
			return err
		}
		res, err := snapshotsvc.Capture(snapshotsvc.CaptureOptions{
			ProjectRoot: proc.ProjectRoot(),
			Reason:      reason,
		})
		if err != nil {
			return err
		}
		cmd.Printf("\n"+strutil.GlyphSuccess+" System state snapshotted to %s\n", res.RelativePath)
		cmd.Printf(strutil.GlyphSuccess + " Ready for transmission to core.\n")
		return nil
	})(cmd, args)
}
