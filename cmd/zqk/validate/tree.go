package validate

import (
	"context"

	"github.com/spf13/cobra"
	workflowcmd "github.com/zqk-os/zqk/cmd/zqk/workflow"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgworkflow "github.com/zqk-os/zqk/pkg/workflow"
)

type workflowStorage interface {
	Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
	Count(ctx context.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (int, error)
	Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, data map[string]any) error
}

// TreeNode represents a node in the dependency tree.
type TreeNode = pkgworkflow.TreeNode

// DependencyTreeResolver resolves and builds the dependency tree for a priority plan.
type DependencyTreeResolver = pkgworkflow.DependencyTreeResolver

type treeEntities = pkgworkflow.TreeEntities

var (
	// NewDependencyTreeResolver creates a new resolver instance.
	NewDependencyTreeResolver = pkgworkflow.NewDependencyTreeResolver
	resolvePriorityPlan       = pkgworkflow.ResolvePriorityPlan
	assembleTree              = pkgworkflow.AssembleTree
	filterBacklogsByPlan      = pkgworkflow.FilterBacklogsByPlan
	toStringSlice             = pkgworkflow.ToStringSlice
	printTree                 = pkgworkflow.PrintTree
	countTotalDescendants     = pkgworkflow.CountTotalDescendants
)

// NewTreeCmd returns workflow tree command.
func NewTreeCmd() *cobra.Command {
	return cli.BindAsyncStorageCommand(bldr_cli_cmd_v1.NewValidateTreeCommandBuilder(), workflowcmd.RunTree)
}
