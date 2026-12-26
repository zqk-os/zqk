package validate

import (
	"fmt"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/verification"
)

var (
	computeTestCaseHash = verification.ComputeTestCaseHash
	extractArtifactRefs = verification.ExtractArtifactRefs
)

func verifyTestCase(cmd *cobra.Command, _ *cli.Processor, obj map[string]any, objectID string) error {
	if err := verification.VerifyTestCaseCompletion(obj, objectID); err != nil {
		return err
	}
	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Successfully verified test_case %s.\n", objectID)))
}

func verifyBacklogItem(cmd *cobra.Command, proc *cli.Processor, obj map[string]any, objectID string) error {
	if err := verification.VerifyBacklogItemCompletion(proc.OperationContext(), proc.SecurityContext(), proc.Storage(), obj, objectID); err != nil {
		return err
	}
	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Successfully verified backlog_item %s.\n", objectID)))
}

// NewVerifyCompletionCmd creates a new verify-completion command.
func NewVerifyCompletionCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Verify completion of an object",
		"Objectively verify the cryptographic completion hash of an object against disk state.",
		"",
		"This command verifies that the verification_hash of a test_case or backlog_item matches",
		"the actual cryptographic hash of its referenced artifacts on disk.",
	).
		AddExample("Verify a backlog item", "%s validate completion BLI-123")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemValidateCompletionCommandBuilder(), &cobra.Command{
		Use:   "completion <object-id>",
		Short: "Verify cryptographic completion",
		Args:  cobra.ExactArgs(1),
	})

	helpBuilder.ApplyToCommand(cmd)
	cli.BindAsyncProgress(cmd, runVerifyCompletionArgs)

	return cmd
}

func runVerifyCompletionArgs(cmd *cobra.Command, args []string) error {
	return runVerifyCompletion(cmd, args[0])
}

func runVerifyCompletion(cmd *cobra.Command, objectID string) error {
	_, ctx, secCtx, store, err := cli.StorageServices(cmd)
	if err != nil {
		return err
	}

	report, err := verification.VerifyObjectCompletion(ctx, secCtx, store, objectID)
	if err != nil {
		return err
	}

	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Successfully verified %s %s.\n", report.Kind, report.ObjectID)))
}
