package rollback

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/rollback"
)

const (
	errNoProjectRoot      = "not a ZQK project (no project root found)"
	errInspectPointIDReq  = "point id is required"
	errRollbackInspectFmt = "rollback inspect"
)

// newInspectCmd returns the inspect subcommand from the generated builder (spec: rollback/inspect_command.yaml).
func newInspectCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewRollbackInspectCommandBuilder()
	cmd.RunE = runInspect
	return cmd
}

func runInspect(cmd *cobra.Command, args []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == emptyValue {
		return errfmt.Errorf(errNoProjectRoot)
	}
	if len(args) == 0 {
		return errfmt.Errorf(errInspectPointIDReq)
	}
	pointID := strings.TrimSpace(args[0])
	if err := rollback.ValidatePointID(pointID); err != nil {
		return err
	}
	report, err := rollback.Inspect(projectRoot, pointID)
	if err != nil {
		return errfmt.Newf(errRollbackInspectFmt).Wrap(err)
	}
	return cli.FormatOutput(cmd, report)
}
