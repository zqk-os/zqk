package agent

import (
	stdcontext "context"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/cmd/zqk/feed"
	"github.com/zqk-os/zqk/cmd/zqk/learn"
	"github.com/zqk-os/zqk/cmd/zqk/swarm"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
)

// procSecurity extracts the security context from the processor or returns system context.
func procSecurity(proc *cli.Processor) *pkgctx.SecurityContext {
	if proc != nil {
		if sec := proc.SecurityContext(); sec != nil {
			return sec
		}
	}
	return pkgctx.NewSystemSecurityContext()
}

// procStorageTuple extracts standard context, security context, and storage provider from the processor.
func procStorageTuple(proc *cli.Processor) (stdcontext.Context, *pkgctx.SecurityContext, storage.ObjectStorageProvider) {
	if proc == nil {
		return stdcontext.Background(), pkgctx.NewSystemSecurityContext(), nil
	}
	return proc.OperationContext(), procSecurity(proc), proc.Storage()
}

// newAgentProcessor initializes a new processor and verifies project root presence.
func newAgentProcessor(cmd *cobra.Command) (*cli.Processor, error) {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return nil, err
	}
	if proc.ProjectRoot() == "" {
		return nil, errfmt.Errorf("project root is required")
	}
	return proc, nil
}

// NewAgentCmd creates the agent command group for multi-agent orchestration
func NewAgentCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentCommandBuilder(), &cobra.Command{
		Use:   "agent",
		Short: "Multi-agent orchestration and delegation",
		Long: `Provides orchestration and tooling for multiple agents to execute workstream items.
Enables task routing, context delegation to specialized sub-agents, and shared scheduler contracts.`,
	})

	cmd.AddCommand(NewOrchestrateCmd())
	cmd.AddCommand(NewStatusCmd())
	cmd.AddCommand(NewEvaluateCmd())
	cmd.AddCommand(NewSynthesizeSkillCmd())
	cmd.AddCommand(NewAgentNewCmd())
	cmd.AddCommand(NewSyncLoopCmd())
	cmd.AddCommand(NewExecuteCmd())
	cmd.AddCommand(NewLaunchCmd())
	cmd.AddCommand(NewPrepareContextCmd())
	cmd.AddCommand(NewBootCmd())
	cmd.AddCommand(NewClaimCmd())
	cmd.AddCommand(NewClaimGateCmd())
	cmd.AddCommand(NewReleaseCmd())
	cmd.AddCommand(NewRecoverCmd())
	cmd.AddCommand(NewNextCmd())
	cmd.AddCommand(NewChatResponderCmd())
	cmd.AddCommand(NewValidateCmd())
	cmd.AddCommand(NewScoreboardCmd())
	cmd.AddCommand(NewSeatWorkerCmd())
	cmd.AddCommand(NewAgentSeatCmd())
	cmd.AddCommand(NewInstallSeatWorkersCmd())
	cmd.AddCommand(NewGuidingStepCmd())
	swarmInitSubCmd := swarm.NewAgentSwarmInitCmd()
	clipkg.DeclareAliasOf(swarmInitSubCmd, "swarm init")
	cmd.AddCommand(swarmInitSubCmd)
	swarmSubCmd := swarm.NewSwarmCmd()
	clipkg.RewriteSubcommandHelpPath(swarmSubCmd, "swarm", "agent swarm")
	clipkg.MarkDeclaredAlias(swarmSubCmd, "swarm")
	cmd.AddCommand(swarmSubCmd)
	feedSubCmd := feed.NewFeedCmd()
	clipkg.RewriteSubcommandHelpPath(feedSubCmd, "feed", "agent feed")
	clipkg.MarkDeclaredAlias(feedSubCmd, "feed")
	cmd.AddCommand(feedSubCmd)
	learnSubCmd := learn.NewLearnCmd()
	clipkg.MarkDeclaredAlias(learnSubCmd, "learn")
	cmd.AddCommand(learnSubCmd)
	cmd.AddCommand(NewAgentHookCmd())
	cmd.AddCommand(NewCAPCmd())
	cmd.AddCommand(NewCertCmd())
	cmd.AddCommand(NewRosterCmd())
	cmd.AddCommand(NewUsageCmd())

	return cmd
}

// requireProcStorage returns the processor storage tuple and fails when storage is unavailable.
func requireProcStorage(proc *cli.Processor) (stdcontext.Context, *pkgctx.SecurityContext, storage.ObjectStorageProvider, error) {
	ctx, sec, sp := procStorageTuple(proc)
	if sp == nil {
		return ctx, sec, sp, errfmt.Errorf("storage unavailable")
	}
	return ctx, sec, sp, nil
}

func withProcStorage(proc *cli.Processor, fn func(stdcontext.Context, *pkgctx.SecurityContext, storage.ObjectStorageProvider) error) error {
	ctx, sec, sp, err := requireProcStorage(proc)
	if err != nil {
		return err
	}
	return fn(ctx, sec, sp)
}
