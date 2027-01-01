package secret

import (
	"fmt"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

func newGetCmd(opts Options) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSecretGetCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runGet(cmd, args, opts)
	}
	return cmd
}

func runGet(cmd *cobra.Command, args []string, opts Options) error {
	key := args[0]

	var bag clipkg.FlagBag
	raw := bag.Bool(cmd, "raw")
	reveal := bag.Bool(cmd, "reveal")
	if err := bag.Err(); err != nil {
		return err
	}

	projectID, store, err := resolveScopedStore(cmd, opts)
	if err != nil {
		return err
	}

	val, err := store.Get(cmd.Context(), key)
	if err != nil {
		return errfmt.Newf("failed to get secret %q", key).Wrap(err)
	}

	if raw {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), val); err != nil {
			return err
		}
		return nil
	}

	displayVal := maskSecretPreview(val)
	masked := true
	if reveal {
		displayVal = val
		masked = false
	}

	return cli.FormatOutput(cmd, map[string]any{
		"key":        key,
		"project_id": projectID,
		"value":      displayVal,
		"masked":     masked,
	})
}
