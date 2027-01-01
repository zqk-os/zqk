package secret

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newSetCmd(opts Options) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSecretSetCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runSet(cmd, args, opts)
	}
	return cmd
}

func runSet(cmd *cobra.Command, args []string, opts Options) error {
	key := args[0]

	var bag clipkg.FlagBag
	valueFlag := bag.String(cmd, "value")
	valueFile := bag.String(cmd, "value-file")
	if err := bag.Err(); err != nil {
		return err
	}

	valueChanged := cmd.Flags().Changed("value")
	if valueChanged && strings.TrimSpace(valueFile) != "" {
		return errfmt.Errorf("cannot specify both --value and --value-file")
	}

	val, err := readSecretInput(cmd, key, valueFlag, valueChanged, valueFile, opts)
	if err != nil {
		return err
	}
	if val == "" {
		return errfmt.Errorf("secret value must not be empty")
	}

	projectID, store, err := resolveScopedStore(cmd, opts)
	if err != nil {
		return err
	}

	if err := store.Set(cmd.Context(), key, val); err != nil {
		return errfmt.Errorf("failed to store secret %q: %s", key, secretstore.RedactString(err.Error(), val))
	}

	return cli.FormatOutput(cmd, map[string]any{
		"status":     "ok",
		"key":        key,
		"project_id": projectID,
	})
}

func readSecretInput(
	cmd *cobra.Command,
	key, valueFlag string,
	valueChanged bool,
	valueFile string,
	opts Options,
) (string, error) {
	if valueChanged {
		return strings.TrimRight(valueFlag, "\r\n"), nil
	}
	if strings.TrimSpace(valueFile) != "" {
		data, err := fileutil.ReadFile(valueFile)
		if err != nil {
			return "", errfmt.Newf("failed to read --value-file %q", valueFile).Wrap(err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	}
	if !opts.IsStdinTTY() {
		data, err := io.ReadAll(opts.Stdin)
		if err != nil {
			return "", errfmt.Newf("failed to read secret from stdin").Wrap(err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	}

	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Enter secret value for %s: ", key); err != nil {
		return "", err
	}
	val, err := opts.ReadPassword()
	_, _ = fmt.Fprintln(cmd.ErrOrStderr())
	if err != nil {
		return "", errfmt.Newf("failed to read secret from terminal").Wrap(err)
	}
	return strings.TrimRight(val, "\r\n"), nil
}
