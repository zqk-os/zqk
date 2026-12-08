package mcp

import (
	"sort"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
)

func NewInstallCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpSvcInstallCommandBuilder()
	cmd.Flags().Bool("all", false, "Install MCP server configuration for all supported hosts including user-global configs (Cursor, Claude Code, Claude Desktop, Cline, Windsurf)")
	cmd.Flags().Bool("global", false, "Also write user-global host MCP configs (e.g. ~/.claude.json, Claude Desktop)")
	cmd.Flags().String("host", "", "Comma-separated project hosts to configure (for example: claude_code,ide,windsurf)")
	cmd.Flags().Bool("dry-run", false, "Show which detected or requested hosts would be configured without writing files")
	cmd.RunE = runInstall
	return cmd
}

func runInstall(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		projectRoot := proc.ProjectRoot()
		if projectRoot == "" {
			return errfmt.Errorf("%s must be run inside a project (no project root detected)", paths.CLIUsage("mcp", "install"))
		}

		installAll, _ := cmd.Flags().GetBool("all")
		installGlobal, _ := cmd.Flags().GetBool("global")
		hostsRaw, _ := cmd.Flags().GetString("host")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		var err error
		if installAll || installGlobal {
			if dryRun {
				cmd.Println("Would configure all supported project and user-global MCP hosts")
				return nil
			}
			err = mcp.AutoInstall(projectRoot, logger)
		} else {
			vendorIDs := resolveMCPInstallVendorIDs(projectRoot, hostsRaw)
			if dryRun {
				cmd.Printf("Would configure project MCP hosts: %v\n", vendorIDs)
				return nil
			}
			if len(vendorIDs) == 0 {
				cmd.Println("No MCP-capable hosts detected; no files changed (use --host or --all to select hosts)")
				return nil
			}
			err = mcp.AutoInstallProjectOnlyForVendors(projectRoot, vendorIDs, logger)
		}
		if err != nil {
			return err
		}

		logging.Fluent(logger).Info("ZQK MCP server configuration applied; restart IDE(s) for changes to take effect").Log()
		cmd.Println("✓ ZQK MCP server configuration applied; restart IDE(s) for changes to take effect")
		return nil
	})(cmd, nil)
}

func resolveMCPInstallVendorIDs(projectRoot, hostsRaw string) []string {
	if requested := agentonboard.NormalizeVendorFilter(hostsRaw); len(requested) > 0 {
		ids := make([]string, 0, len(requested))
		for id := range requested {
			ids = append(ids, string(id))
		}
		sort.Strings(ids)
		return ids
	}

	detected := agentonboard.DetectVendors(projectRoot)
	ids := make([]string, 0, len(detected))
	for _, host := range detected {
		ids = append(ids, string(host.ID))
	}
	sort.Strings(ids)
	return ids
}
