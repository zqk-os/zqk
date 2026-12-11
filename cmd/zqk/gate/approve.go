package gate

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/gate"
	"github.com/zqk-os/zqk/pkg/guard"
)

// NewApproveCmd creates the 'zqk gate approve' command.
// It authenticates the approver via an external ECDSA private key bound to an account
// holding an approver role, instead of accepting an arbitrary free-string --reviewer.
func NewApproveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGateApproveCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		approvalID := strings.TrimSpace(args[0])

		var flagsBag clipkg.FlagBag
		keyPath := flagsBag.String(cmd, "key")
		jsonOutput := flagsBag.Bool(cmd, "json")
		if flagsBag.Err() != nil {
			return flagsBag.Err()
		}

		proc, store, err := openGateStore(cmd)
		if err != nil {
			return err
		}

		// Disparity override approval (DSP-*): sign with external approver key.
		if strings.HasPrefix(approvalID, "DSP-") {
			token, err := guard.ApproveDisparity(proc.OperationContext(), store, proc.ProjectRoot(), approvalID, keyPath)
			if err != nil {
				return err
			}
			switch resolveGateFormat(cmd, jsonOutput) {
			case "json":
				return printGateJSON(cmd, token)
			case "yaml", "yml":
				return printGateYAML(cmd, token)
			}
			cmd.Println("Disparity override signed and recorded.")
			cmd.Printf("  Disparity ID: %s\n", token.DisparityID)
			cmd.Printf("  Attestation:  %s\n", token.Disparity.AttestationID)
			cmd.Printf("  Approved By:  %s\n", token.ApproverAccountID)
			cmd.Printf("  Approved At:  %s\n", token.ApprovedAt)
			return nil
		}

		// Standard staged mutation approval (APR-*): authenticate approver key + role first.
		approver, err := guard.AuthenticateApprover(proc.OperationContext(), store, proc.ProjectRoot(), keyPath)
		if err != nil {
			return err
		}

		req, err := gate.Approve(proc.OperationContext(), store, proc.ProjectRoot(), approvalID, approver.AccountID)
		if err != nil {
			return err
		}

		switch resolveGateFormat(cmd, jsonOutput) {
		case "json":
			return printGateJSON(cmd, req)
		case "yaml", "yml":
			return printGateYAML(cmd, req)
		}

		cmd.Println("Approval successfully granted and recorded to audit ledger.")
		cmd.Printf("  ID:           %s\n", req.ID)
		cmd.Printf("  Status:       %s\n", req.Status)
		cmd.Printf("  Reviewer:     %s\n", req.Reviewer)
		cmd.Printf("  Reviewed At:  %s\n", req.ReviewedAt)
		cmd.Printf("  Payload Hash: %s\n", req.PayloadHash)

		return nil
	}

	return cmd
}
