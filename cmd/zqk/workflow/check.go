package workflow

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgworkflow "github.com/zqk-os/zqk/pkg/workflow"
)

// NewCheckCmd returns the workflow check command.
func NewCheckCmd() *cobra.Command {
	return cli.BuildWorkflowCheckCommand("check", runCheck)
}

// RunCheck executes the workflow adherence check against the active workspace and priority plan.
func RunCheck(cmd *cobra.Command, args []string) error {
	return runCheck(cmd, args)
}

func runCheck(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		violations, score := pkgworkflow.EvaluateWorkflowAdherence(
			proc.OperationContext(),
			proc.SecurityContext(),
			proc.Storage(),
			proc.ProjectRoot(),
		)
		return cli.WriteOutput(cmd, []byte(pkgworkflow.FormatCheckReport(score, violations)))
	})(cmd, args)
}
