package daemon

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

func newTopCmd() *cobra.Command {
	return newTopCmdWithInspector(nil)
}

func newTopCmdWithInspector(inspector overseer.ProcessInspector) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonTopCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot, _, statuses, err := resolveDaemonStatuses(cmd, args)
		if err != nil {
			return err
		}

		currentBin := overseer.CurrentBinaryFingerprint()
		for i := range statuses {
			overseer.EnrichDaemonStatus(projectRoot, &statuses[i], currentBin)
		}

		snap, err := overseer.CollectResourceSnapshot(cmd.Context(), statuses, inspector)
		if err != nil {
			return errfmt.Newf("collect daemon resource telemetry").Wrap(err)
		}

		return cli.FormatOutput(cmd, snap)
	}
	cli.AddCommonFlags(cmd)
	return cmd
}
