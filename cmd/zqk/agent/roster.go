package agent

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// NewRosterCmd creates the `agent roster` command group for persona roster operations.
func NewRosterCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentRosterCommandBuilder()
	cmd.AddCommand(NewRosterExportCmd())
	return cmd
}

// NewRosterExportCmd creates the `agent roster export` subcommand.
func NewRosterExportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentRosterExportCommandBuilder()
	cmd.RunE = cli.WithProcessor(runRosterExport)
	return cmd
}

func runRosterExport(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return errfmt.Errorf("project root is required")
	}

	var flags clipkg.FlagBag
	vendorRaw := flags.String(cmd, "vendor")
	force := flags.Bool(cmd, "force")
	dryRun := flags.Bool(cmd, "dry-run")
	if err := flags.Err(); err != nil {
		return err
	}

	ctx, sec, sp := procStorageTuple(proc)
	res, err := agentonboard.ExportHostAgents(ctx, agentonboard.ExportAgentsOptions{
		ProjectRoot:     proc.ProjectRoot(),
		Vendor:          agentonboard.VendorID(strings.TrimSpace(vendorRaw)),
		Storage:         sp,
		SecurityContext: sec,
		DryRun:          dryRun,
		Force:           force,
	})
	if err != nil {
		return err
	}

	payload := map[string]any{
		"vendor":              string(res.Vendor),
		"persona_count":       res.PersonaCount,
		"written":             res.Written,
		"skipped":             res.Skipped,
		"pruned":              res.Pruned,
		"skill_packs_written": res.SkillPacksWritten,
		"unexported_skills":   res.UnexportedSkills,
		"warnings":            res.Warnings,
		"dry_run":             dryRun,
		"force":               force,
	}
	return cli.FormatOutput(cmd, payload)
}
