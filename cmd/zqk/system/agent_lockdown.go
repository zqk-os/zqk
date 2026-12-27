package system

import (
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func NewAgentLockdownCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("agent-lockdown").WithShort("Lock or unlock agent configuration directories").Build(), &cobra.Command{Use: "agent-lockdown"})
	cmd.Flags().Bool("unlock", false, "Unlock agent directories")
	cli.BindAsyncProgress(cmd, func(c *cobra.Command, args []string) error {
		unlock, err := c.Flags().GetBool("unlock")
		if err != nil {
			return cli.Guard(c).Err(err).Wrapf("failed to get unlock flag: %w").Return()
		}
		return runAgentLockdown(c, unlock)
	})
	return cmd
}

func runAgentLockdown(cmd *cobra.Command, unlock bool) error {
	ctx, logger, err := guardedSystemContextAndLogger(cmd)
	if err != nil {
		return err
	}
	return withSystemProjectRoot(func(projectRoot string) error {

		dirs := []string{".gemini", ".ide", ".claude"}

		for _, dir := range dirs {
			target := filepath.Join(projectRoot, dir)
			var args []string
			if unlock {
				args = []string{"-R", "nouchg", "--", target}
				logger.Info("Unlocking agent directory: " + target)
			} else {
				args = []string{"-R", "uchg", "--", target}
				logger.Info("Locking agent directory: " + target)
			}

			execCmd := execwrap.CommandContext(ctx, "chflags", args...)
			if err := execCmd.Run(); err != nil {
				logger.Warn("Failed to update flags (directory may not exist): " + target + " - " + err.Error())
			}
		}

		if unlock {
			logger.Info("Agent directories successfully unlocked.")
			cmd.Println(strutil.GlyphSuccess + " Agent directories successfully unlocked.")
		} else {
			logger.Info("Agent directories successfully locked down.")
			cmd.Println(strutil.GlyphSuccess + " Agent directories successfully locked down.")
		}

		return nil
	})
}
