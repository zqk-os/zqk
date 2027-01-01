package secret

import (
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

func newDeleteCmd(opts Options) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSecretDeleteCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runDelete(cmd, args, opts)
	}
	return cmd
}

func runDelete(cmd *cobra.Command, args []string, opts Options) error {
	key := args[0]

	projectID, store, err := resolveScopedStore(cmd, opts)
	if err != nil {
		return err
	}

	if err := store.Delete(cmd.Context(), key); err != nil {
		return errfmt.Newf("failed to delete secret %q", key).Wrap(err)
	}

	return cli.FormatOutput(cmd, map[string]any{
		"status":     "deleted",
		"key":        key,
		"project_id": projectID,
	})
}
