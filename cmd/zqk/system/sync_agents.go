package system

import (
	"context"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/ingestion/adapters"
	"github.com/zqk-os/zqk/pkg/logging"
)

func NewSyncAgentsCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemSyncAgentsCommandBuilder(), &cobra.Command{Use: "sync-agents"})
	cmd.Flags().String("dir", "", "Directory containing agent definitions")
	cli.AddCommonFlags(cmd)
	cli.BindAsyncProgress(cmd, func(c *cobra.Command, args []string) error {
		dir, err := c.Flags().GetString("dir")
		if err != nil {
			return cli.Guard(c).Err(err).Wrapf("failed to get dir flag: %w").Return()
		}
		return runSyncAgents(c, dir)
	})
	return cmd
}

func runSyncAgents(cmd *cobra.Command, dir string) error {
	ctx, logger, err := guardedSystemContextAndLogger(cmd)
	if err != nil {
		return err
	}

	adapter := adapters.NewGeminiAdapter(logger)
	if err := adapter.Ingest(ctx, dir); err != nil {
		return cli.Guard(cmd).Err(err).Wrapf("ingest: %w").Return()
	}
	return nil
}

func guardedSystemContextAndLogger(cmd *cobra.Command) (context.Context, logging.Logger, error) {
	_, ctx, err := getGuardedProcessorContext(cmd)
	if err != nil {
		return ctx, nil, err
	}
	return ctx, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)), nil
}
