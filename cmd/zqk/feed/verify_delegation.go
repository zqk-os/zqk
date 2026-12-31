package feed

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
)

// NewVerifyDelegationCmd creates zqk feed verify-delegation.
func NewVerifyDelegationCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedVerifyDelegationCommandBuilder()
	cmd.RunE = runFeedVerifyDelegation
	return cmd
}

func runFeedVerifyDelegation(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, _ *cli.Processor, root string, flags *clipkg.FlagBag) error {
		jsonOut := flags.Bool(cmd, "json")
		if err := flags.Err(); err != nil {
			return err
		}

		res, verErr := agentfeed.VerifyFeedEventIDDelegation(root, args[0])
		if jsonOut && res != nil {
			if printErr := cli.PrintJSON(cmd, res); printErr != nil {
				return printErr
			}
			return verErr
		}
		if verErr != nil {
			return verErr
		}
		cmd.Printf("Feed event %s delegation verified: %s (status=%s)\n", strings.TrimSpace(args[0]), res.Grant.ID, res.Status)
		cmd.Printf("  Delegator: %s\n", res.Grant.Delegator)
		if res.Grant.DelegateSeat != "" {
			cmd.Printf("  Seat:      %s\n", res.Grant.DelegateSeat)
		}
		if res.Grant.DelegatePersona != "" {
			cmd.Printf("  Persona:   %s\n", res.Grant.DelegatePersona)
		}
		cmd.Printf("  Allow:     %s\n", strings.Join(res.Grant.AllowedInstructionClasses, ", "))
		return nil
	})(cmd, nil)
}
