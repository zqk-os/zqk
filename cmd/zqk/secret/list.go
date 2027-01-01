package secret

import (
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

func newListCmd(opts Options) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSecretListCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runList(cmd, args, opts)
	}
	return cmd
}

func runList(cmd *cobra.Command, args []string, opts Options) error {
	var prefix string
	if len(args) > 0 {
		prefix = args[0]
	}

	projectID, store, err := resolveScopedStore(cmd, opts)
	if err != nil {
		return err
	}

	keys, err := store.List(cmd.Context(), prefix)
	if err != nil {
		return errfmt.Newf("failed to list secrets").Wrap(err)
	}

	return cli.FormatOutput(cmd, map[string]any{
		"project_id": projectID,
		"prefix":     prefix,
		"keys":       keys,
		"count":      len(keys),
	})
}
