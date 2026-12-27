package gate

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/gate"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// NewListCmd creates the 'zqk gate list' command.
func NewListCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"List approval requests",
		"Lists staged, approved, or rejected approval requests in the Knowledge Kernel CAS.",
		"",
		"Enables operators to inspect outstanding gate approval requests awaiting human review.",
	).
		AddExample("List all requests", paths.CLIUsage("gate", "list")).
		AddExample("List staged requests only", paths.CLIUsage("gate", "list", "--status", "staged"))

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List approval requests",
		Long:  "Lists staged, approved, or rejected approval requests in the Knowledge Kernel CAS.",
		RunE: func(cmd *cobra.Command, args []string) error {
			var flagsBag clipkg.FlagBag
			statusFilter := flagsBag.String(cmd, "status")
			gctx, err := openGateContext(cmd, &flagsBag)
			if err != nil {
				return err
			}

			list, err := gate.ListApprovals(gctx.proc.OperationContext(), gctx.store, statusFilter)
			if err != nil {
				return err
			}

			switch resolveGateFormat(cmd, gctx.jsonOutput) {
			case "json":
				return printGateJSON(cmd, list)
			case "yaml", "yml":
				return printGateYAML(cmd, list)
			case "markdown", "md":
				cmd.Print(gate.FormatApprovalsMarkdown(list))
				return nil
			default:
				if len(list) == 0 {
					cmd.Println("No approval requests found.")
					return nil
				}

				cmd.Print(formatApprovalsTable(list))
				return nil
			}
		},
	}

	helpBuilder.ApplyToCommand(cmd)

	cmd.Flags().String("status", "", "Filter by approval status (staged, approved, rejected)")
	cmd.Flags().Bool("json", false, "Output result in JSON format")

	return cmd
}

var approvalsTableHeaders = []string{"ID", "TYPE", "TARGET", "STATUS", "CREATED_AT"}

func formatApprovalsTable(list []*gate.ApprovalRequest) string {
	rows := make([][]string, 0, len(list))
	for _, item := range list {
		rows = append(rows, []string{item.ID, item.Type, item.Target, item.Status, item.CreatedAt})
	}
	return strutil.Table{
		Headers: approvalsTableHeaders,
		Rows:    rows,
		Widths:  []int{24, 12, 16, 10, 20},
	}.String()
}
