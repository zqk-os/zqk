package gate

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/gate"
	"github.com/zqk-os/zqk/pkg/paths"
)

// NewRejectCmd creates the 'zqk gate reject' command.
func NewRejectCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Reject a staged approval request",
		"Rejects the staged approval request, marking status rejected with reviewer, timestamp, and reason, recording to audit ledger.",
		"",
		"Prevents any mutation from proceeding under this approval request ID.",
	).
		AddExample("Reject staged request", paths.CLIUsage("gate", "reject", "APR-1730000000-abcd1234", "--reviewer", "operator-alice", "--reason", "Payload missing invariant checks"))

	cmd := &cobra.Command{
		Use:   "reject <id>",
		Short: "Reject a staged approval request",
		Long:  "Rejects the staged approval request, marking status rejected with reviewer, timestamp, and reason, recording to audit ledger.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var flagsBag clipkg.FlagBag
			reason := flagsBag.String(cmd, "reason")
			reviewer, jsonOutput, err := parseReviewerFlags(cmd, &flagsBag)
			if err != nil {
				return err
			}
			if reason == "" {
				return errfmt.Errorf("--reason is required")
			}

			proc, store, err := openGateStore(cmd)
			if err != nil {
				return err
			}

			req, err := gate.Reject(proc.OperationContext(), store, proc.ProjectRoot(), args[0], reviewer, reason)
			if err != nil {
				return err
			}

			switch resolveGateFormat(cmd, jsonOutput) {
			case "json":
				return printGateJSON(cmd, req)
			case "yaml", "yml":
				return printGateYAML(cmd, req)
			}

			cmd.Println("Approval request rejected and recorded to audit ledger.")
			cmd.Printf("  ID:          %s\n", req.ID)
			cmd.Printf("  Status:      %s\n", req.Status)
			cmd.Printf("  Reviewer:    %s\n", req.Reviewer)
			cmd.Printf("  Reviewed At: %s\n", req.ReviewedAt)
			cmd.Printf("  Reason:      %s\n", req.Reason)

			return nil
		},
	}

	helpBuilder.ApplyToCommand(cmd)

	cmd.Flags().String("reviewer", "", "Reviewer identity (required)")
	cmd.Flags().String("reason", "", "Rejection rationale (required)")
	cmd.Flags().Bool("json", false, "Output result in JSON format")

	_ = cmd.MarkFlagRequired("reviewer")
	_ = cmd.MarkFlagRequired("reason")

	return cmd
}
