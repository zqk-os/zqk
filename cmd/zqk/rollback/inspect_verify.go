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
	errNoProjectRoot       = "not a ZQK project (no project root found)"
	errInspectPointIDReq   = "point id is required"
	errRollbackInspectFmt  = "rollback inspect"
	errRollbackVerifyFmt   = "rollback verify"
	errVerifyTooManyArgs   = "rollback verify accepts at most 1 argument (point-id)"
	errVerifyAuditFailed   = "rollback verification failed: %d invalid point(s), %d corrupt line(s)"
	maxVerifyPositionalArg = 1
)

func resolveProjectRootOrError() (string, error) {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == emptyValue {
		return emptyValue, errfmt.Errorf(errNoProjectRoot)
	}
	return projectRoot, nil
}

// newInspectCmd returns the inspect subcommand from the generated builder (spec: rollback/inspect_command.yaml).
func newInspectCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewRollbackInspectCommandBuilder()
	cmd.RunE = runInspect
	return cmd
}

func runInspect(cmd *cobra.Command, args []string) error {
	projectRoot, err := resolveProjectRootOrError()
	if err != nil {
		return err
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

// newVerifyCmd returns the verify subcommand from the generated builder (spec: rollback/verify_command.yaml).
func newVerifyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewRollbackVerifyCommandBuilder()
	cmd.RunE = runVerify
	return cmd
}

func runVerify(cmd *cobra.Command, args []string) error {
	projectRoot, err := resolveProjectRootOrError()
	if err != nil {
		return err
	}
	if len(args) > maxVerifyPositionalArg {
		return errfmt.Errorf(errVerifyTooManyArgs)
	}
	pointID := emptyValue
	if len(args) == maxVerifyPositionalArg {
		pointID = strings.TrimSpace(args[0])
		if err := rollback.ValidatePointID(pointID); err != nil {
			return err
		}
	}
	report, err := rollback.Verify(projectRoot, pointID)
	if err != nil {
		return errfmt.Newf(errRollbackVerifyFmt).Wrap(err)
	}
	if fmtErr := cli.FormatOutput(cmd, report); fmtErr != nil {
		return fmtErr
	}
	if !report.Valid {
		return errfmt.Errorf(errVerifyAuditFailed, report.InvalidPoints, report.CorruptLines)
	}
	return nil
}
