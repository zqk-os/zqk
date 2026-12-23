package scheduler

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
)

// NewPrintIDEPasteApplescriptCmd wires RunE for the spec-generated builder;
// YAML: .zqk/cli/specs/scheduler/print_ide_paste_applescript_command.yaml (run_e: runPrintIDEPasteApplescript).
//
// Prints the AppleScript used by `zqk scheduler convergence measure --format agent-prompt --paste-ide`.
// Respects ZQK_CURSOR_PASTE_PREFIX_STEPS; default tokens: cmd_shift_e,escape,option_cmd_e,option_cmd_e.
// For shell: zqk scheduler print-ide-paste-applescript | osascript -
func NewPrintIDEPasteApplescriptCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSchedulerPrintIdePasteApplescriptCommandBuilder()
	cmd.RunE = runPrintIDEPasteApplescript
	return cmd
}

func runPrintIDEPasteApplescript(cmd *cobra.Command, _ []string) error {
	s, err := buildAppleScriptIDEPaste()
	if err != nil {
		return err
	}
	return cli.WriteOutput(cmd, []byte(s))
}
