package feed

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
)

// NewFeedCmd creates the feed command group (steer / emit-status / proof-of-life / ack / pending / tail / doctor / bridge / bridge-ingest / serve / watch / wake).
func NewFeedCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedCommandBuilder()
	// Override parent requires_session=false when mounted under `agent feed`.
	// Individual subcommands with explicit ADR-documented overrides (e.g. `feed wake`)
	// still keep their leaf annotation.
	cli.RequireSession(cmd, true)
	cmd.AddCommand(NewSteerCmd())
	cmd.AddCommand(NewEmitStatusCmd())
	cmd.AddCommand(NewProofOfLifeCmd())
	cmd.AddCommand(NewAckCmd())
	cmd.AddCommand(NewPendingCmd())
	cmd.AddCommand(NewTailCmd())
	cmd.AddCommand(NewDoctorCmd())
	cmd.AddCommand(NewBridgeCmd())
	cmd.AddCommand(NewBridgeIngestCmd())
	cmd.AddCommand(NewBridgeSecretCmd())
	cmd.AddCommand(NewServeCmd())
	cmd.AddCommand(NewWatchCmd())
	cmd.AddCommand(NewWakeCmd())
	cmd.AddCommand(NewVerifyDelegationCmd())
	cmd.AddCommand(NewWaitCmd())
	return cmd
}
