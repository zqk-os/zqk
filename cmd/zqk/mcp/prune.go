package mcp

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
)

// NewPruneCmd creates the `mcp prune` command (#1352).
func NewPruneCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpPruneCommandBuilder()
	cmd.SilenceUsage = true
	cmd.RunE = runPrune
	return cmd
}

func runPrune(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	global := flags.Bool(cmd, "global")
	dryRun := flags.Bool(cmd, "dry-run")
	format, err := parseMCPReportFormat(cmd, &flags)
	if err != nil {
		return err
	}

	opts := mcppkg.PruneOptions{
		Global: global,
		DryRun: dryRun,
	}
	if !global {
		opts.ProjectRoot = cli.ResolveProjectRoot(".")
	}

	report, err := mcppkg.PruneStaleEntries(opts)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	if format == "json" {
		b, mErr := json.MarshalIndent(report, "", "  ")
		if mErr != nil {
			return errfmt.Newf("marshal prune report").Wrap(mErr)
		}
		_, _ = io.WriteString(out, string(b)+"\n")
		return nil
	}

	renderPruneHuman(out, report)
	return nil
}

func renderPruneHuman(out io.Writer, r *mcppkg.PruneReport) {
	mode := "APPLY"
	if r.DryRun {
		mode = "DRY-RUN"
	}
	scope := "workspace"
	if r.Global {
		scope = "global"
	}
	_, _ = fmt.Fprintf(out, "MCP Prune [%s] scope=%s scanned=%d pruned=%d\n", mode, scope, r.ScannedFiles, r.PrunedCount)
	if len(r.Pruned) == 0 {
		_, _ = fmt.Fprintln(out, "  No stale ZQK-managed MCP entries found.")
		return
	}
	for _, entry := range r.Pruned {
		action := "PRUNED"
		if r.DryRun {
			action = "WOULD PRUNE"
		}
		_, _ = fmt.Fprintf(out, "  [%s] %s (%s) key=%s pinned_root=%s (%s)\n",
			action, entry.ConfigLabel, entry.ConfigPath, entry.ServerKey, entry.PinnedRoot, entry.Reason)
	}
}
