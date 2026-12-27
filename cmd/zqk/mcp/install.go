package mcp

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func NewInstallCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpSvcInstallCommandBuilder()
	cmd.Flags().Bool("all", false, "Install MCP server configuration for all supported native-JSON hosts including user-global configs (Cursor, Claude Code, Claude Desktop, Cline, Windsurf)")
	cmd.Flags().Bool("global", false, "Also write user-global host MCP configs (e.g. ~/.claude.json, Claude Desktop)")
	cmd.Flags().String("host", "", "Comma-separated host IDs to configure (e.g. claude_code,cursor,windsurf,cline,roo_code)")
	cmd.Flags().Bool("dry-run", false, "Preview MCP configuration files that would be written without modifying disk")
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

		var flags clipkg.FlagBag
		installAll := flags.Bool(cmd, "all")
		installGlobal := flags.Bool(cmd, "global")
		hostRaw := flags.String(cmd, "host")
		dryRun := flags.Bool(cmd, "dry-run")
		if err := flags.Err(); err != nil {
			return err
		}

		var (
			res *mcp.InstallResult
			err error
		)
		if installAll || installGlobal {
			res, err = mcp.AutoInstallWithOptions(projectRoot, true, dryRun, logger)
		} else {
			vendorIDs := parseInstallHosts(hostRaw)
			if len(vendorIDs) == 0 {
				detected := agentonboard.DetectVendors(projectRoot)
				vendorIDs = make([]string, 0, len(detected))
				for _, h := range detected {
					vendorIDs = append(vendorIDs, string(h.ID))
				}
			}
			res, err = mcp.InstallProjectForVendors(projectRoot, vendorIDs, dryRun, logger)
		}
		if err != nil {
			return err
		}

		written := res.WrittenTargets()
		failed := res.FailedTargets()

		if len(written) == 0 && len(failed) == 0 {
			cmd.Printf("No supported MCP host configurations detected in %s; pass --host <vendor> (e.g. --host claude_code,cursor) or --all to configure hosts.\n", projectRoot)
			return nil
		}

		for _, t := range written {
			displayPath := displayInstallPath(projectRoot, t.Path)
			if dryRun {
				cmd.Printf("  - [dry-run] %s (%s)\n", displayPath, t.IDE)
			} else {
				cmd.Printf("  - %s (%s)\n", displayPath, t.IDE)
			}
		}
		for _, t := range failed {
			displayPath := displayInstallPath(projectRoot, t.Path)
			cmd.Printf("  ! FAILED %s (%s): %s\n", displayPath, t.IDE, t.Detail)
		}

		if len(failed) > 0 && len(written) == 0 {
			return errfmt.Errorf("failed to configure %d MCP host target(s)", len(failed))
		}

		if dryRun {
			cmd.Printf("Dry run: %d MCP configuration file(s) would be written/updated (no files modified)\n", len(written))
			return nil
		}

		msg := fmt.Sprintf(strutil.GlyphSuccess+" ZQK MCP server configuration applied (%d file(s) updated); restart IDE(s) for changes to take effect", len(written))
		logging.Fluent(logger).Info(msg).Log()
		cmd.Println(msg)
		return nil
	})(cmd, nil)
}

func parseInstallHosts(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func displayInstallPath(projectRoot, targetPath string) string {
	if projectRoot != "" {
		if rel, err := filepath.Rel(projectRoot, targetPath); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return targetPath
}
