package validate

import (
	"context"

	"github.com/spf13/cobra"
	workflowcmd "github.com/zqk-os/zqk/cmd/zqk/workflow"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	pkgworkflow "github.com/zqk-os/zqk/pkg/workflow"
)

var (
	checkGitClean     = pkgworkflow.CheckGitClean
	checkBranchNaming = pkgworkflow.CheckBranchNaming
	checkBranchBase   = pkgworkflow.CheckBranchBase
)

// NewCheckCmd returns the workflow check command.
func NewCheckCmd() *cobra.Command {
	return cli.BuildWorkflowCheckCommand("workflow", workflowcmd.RunCheck)
}

func checkPriorityPlanAdherence(ctx context.Context, secCtx *pkgctx.SecurityContext, sp workflowStorage, activeItemID string) (string, bool) {
	return pkgworkflow.CheckPriorityPlanAdherence(ctx, secCtx, sp, activeItemID)
}
