package agent

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

// NewAgentSeatCmd creates the `zqk agent seat` command group for binding and
// inspecting the current session's seat identity (#3827).
func NewAgentSeatCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentSeatCommandBuilder()
	cmd.AddCommand(newAgentSeatBindCmd())
	cmd.AddCommand(newAgentSeatWhoamiCmd())
	return cmd
}

func newAgentSeatBindCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentSeatBindCommandBuilder()
	if err := cmd.MarkFlagRequired("agent-id"); err != nil {
		panic(err)
	}
	cmd.RunE = cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		agentID := flags.String(cmd, "agent-id")
		personaRef := flags.String(cmd, "persona-ref")
		hostSessionID := flags.String(cmd, "session-id")
		if err := flags.Err(); err != nil {
			return err
		}
		binding, err := zqksession.BindSessionSeat(proc.ProjectRoot(), agentID, personaRef, hostSessionID)
		if err != nil {
			return errfmt.Newf("agent seat bind").Wrap(err)
		}
		if cli.GetFormat(cmd) == cli.FormatJSON || cli.GetFormat(cmd) == cli.FormatYAML {
			return cli.FormatOutput(cmd, binding)
		}
		msg := fmt.Sprintf("Bound session to seat %s", binding.AgentID)
		if binding.PersonaRef != "" {
			msg += fmt.Sprintf(" (persona=%s)", binding.PersonaRef)
		}
		if binding.TerminalKey != "" {
			msg += fmt.Sprintf(" [terminal=%s]", binding.TerminalKey)
		} else if binding.ProcessGroup > 0 {
			msg += fmt.Sprintf(" [pgrp=%d]", binding.ProcessGroup)
		}
		return cli.WriteOutput(cmd, []byte(msg+"\n"))
	})
	return cmd
}

func newAgentSeatWhoamiCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentSeatWhoamiCommandBuilder()
	cmd.RunE = cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		agentID := flags.String(cmd, "agent-id")
		hostSessionID := flags.String(cmd, "session-id")
		if err := flags.Err(); err != nil {
			return err
		}
		res := zqksession.ResolveSessionSeat(proc.ProjectRoot(), agentID, hostSessionID)
		if res.AgentID == "" && !res.Ambiguous {
			res.AgentID = resolveContinuationSeatID(proc.ProjectRoot(), "")
			if res.Source == "" {
				res.Source = "default"
			}
		}
		if cli.GetFormat(cmd) == cli.FormatJSON || cli.GetFormat(cmd) == cli.FormatYAML {
			return cli.FormatOutput(cmd, res)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Seat Identity\n")
		fmt.Fprintf(&b, "  agent_id:    %s\n", res.AgentID)
		if res.PersonaRef != "" {
			fmt.Fprintf(&b, "  persona_ref: %s\n", res.PersonaRef)
		}
		fmt.Fprintf(&b, "  source:      %s\n", res.Source)
		if res.TerminalKey != "" {
			fmt.Fprintf(&b, "  terminal:    %s\n", res.TerminalKey)
		}
		if res.ProcessGroup > 0 {
			fmt.Fprintf(&b, "  pgrp:        %d\n", res.ProcessGroup)
		}
		if res.Ambiguous {
			fmt.Fprintf(&b, "  ambiguous:   true (%s)\n", res.AmbiguityReason)
		}
		return cli.WriteOutput(cmd, []byte(b.String()))
	})
	return cmd
}
