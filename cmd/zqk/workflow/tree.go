package workflow

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgworkflow "github.com/zqk-os/zqk/pkg/workflow"
)

// TreeNode represents a node in the dependency tree.
type TreeNode = pkgworkflow.TreeNode

// DependencyTreeResolver resolves and builds the dependency tree for a priority plan.
type DependencyTreeResolver = pkgworkflow.DependencyTreeResolver

var (
	resolvePriorityPlan   = pkgworkflow.ResolvePriorityPlan
	filterBacklogsByPlan  = pkgworkflow.FilterBacklogsByPlan
	resolvePlanGoals      = pkgworkflow.ResolvePlanGoals
	mapBacklogsToGoals    = pkgworkflow.MapBacklogsToGoals
	printTree             = pkgworkflow.PrintTree
	countTotalDescendants = pkgworkflow.CountTotalDescendants
)

// NewDependencyTreeResolver creates a new resolver instance.
func NewDependencyTreeResolver(sp pkgworkflow.TreeStorage) *DependencyTreeResolver {
	return pkgworkflow.NewDependencyTreeResolver(sp)
}

// NewTreeCmd returns workflow tree command.
func NewTreeCmd() *cobra.Command {
	return cli.BindAsyncStorageCommand(bldr_cli_cmd_v1.NewValidateTreeCommandBuilder(), RunTree)
}

// RunTree executes the dependency tree resolution and output formatting for a priority plan.
func RunTree(cmd *cobra.Command, args []string) error {
	return runTree(cmd, args)
}

func runTree(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx := proc.OperationContext()
		sp := proc.Storage()

		var flags clipkg.FlagBag
		priFlag := flags.String(cmd, "priority-plan")
		depth := flags.Int(cmd, "depth")
		if err := flags.Err(); err != nil {
			return err
		}

		planID, err := resolvePriorityPlan(ctx, sp, strings.TrimSpace(priFlag))
		if err != nil {
			return err
		}

		resolver := NewDependencyTreeResolver(sp)
		rootNode, err := resolver.Resolve(ctx, planID)
		if err != nil {
			return err
		}

		format := proc.Format()
		if format == cli.FormatJSON || format == cli.FormatJSONL || format == cli.FormatYAML {
			return cli.FormatOutput(cmd, rootNode)
		}

		var builder strings.Builder
		printTree(&builder, rootNode, "", true, 0, depth)
		return cli.WriteOutput(cmd, []byte(builder.String()))
	})(cmd, args)
}
