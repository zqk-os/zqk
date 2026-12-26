package system

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kernel/verification"
	"github.com/zqk-os/zqk/pkg/objects"
	pkgverify "github.com/zqk-os/zqk/pkg/verification"
)

var computeTestCaseHash = pkgverify.ComputeTestCaseHash

// NewVerifyCompletionCmd creates a new verify-completion command
func NewVerifyCompletionCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Verify completion of an object",
		"Objectively verify the cryptographic completion hash of an object against disk state.",
		"",
		"This command verifies that the verification_hash of a test_case or backlog_item matches",
		"the actual cryptographic hash of its referenced artifacts on disk.",
	).
		AddExample("Verify a backlog item", "%s system verify-completion BLI-123")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemVerifyCompletionCommandBuilder(), &cobra.Command{
		Use:   "verify-completion <object-id>",
		Short: "Verify cryptographic completion",
		Args:  cobra.ExactArgs(1),
	})

	cmd.Flags().Bool("organizer", false, "Execute composite execution organizer for multi-criteria test verification")
	cmd.Flags().String("topology", "sequential", "Execution topology mode for organizer (sequential, concurrent, hybrid_dag)")

	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		return runVerifyCompletion(cmd, args[0])
	})

	helpBuilder.ApplyToCommand(cmd)

	return cmd
}

func runVerifyCompletion(cmd *cobra.Command, objectID string) error {
	proc, ctx, secCtx, store, err := cli.StorageServices(cmd)
	if err != nil {
		return err
	}

	report, err := pkgverify.VerifyObjectCompletion(ctx, secCtx, store, objectID)
	if err != nil {
		return err
	}

	if report.Kind == objects.KindTestCase && wave6ReadFlag(cmd.Flags().GetBool, "organizer") {
		if err := verifyTestCaseWithOrganizer(cmd, proc, report.Object, objectID); err != nil {
			return err
		}
	}

	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Successfully verified %s %s.\n", report.Kind, report.ObjectID)))
}

// ExecuteVerificationTopology executes the supplied execution organizer via verification.Engine,
// supporting sequential, concurrent, and hybrid DAG dispatch topologies with panic isolation.
func ExecuteVerificationTopology(ctx context.Context, org *verification.ExecutionOrganizer) (*verification.VerificationReport, error) {
	engine := verification.NewEngine()
	return engine.Execute(ctx, org)
}

func verifyTestCaseWithOrganizer(cmd *cobra.Command, proc *cli.Processor, obj map[string]any, objectID string) error {
	topoModeStr := wave6ReadFlag(cmd.Flags().GetString, "topology")
	var mode verification.TopologyMode
	switch topoModeStr {
	case "concurrent":
		mode = verification.TopologyConcurrent
	case "hybrid_dag":
		mode = verification.TopologyHybridDAG
	default:
		mode = verification.TopologySequential
	}

	var criteriaIDs []string
	if raw, ok := obj[objects.FieldKeyCriteriaRefs].([]string); ok {
		criteriaIDs = raw
	} else if raw, ok := obj[objects.FieldKeyCriteriaRefs].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok {
				criteriaIDs = append(criteriaIDs, s)
			}
		}
	}

	stages := make([]verification.VerificationStage, 0, len(criteriaIDs))
	for _, critID := range criteriaIDs {
		cID := critID
		stage := verification.VerificationStage{
			ID:       cID,
			Category: verification.CategoryOperationalProof,
			Verify: func(ctx context.Context) error {
				critObj, err := proc.Storage().Read(ctx, proc.SecurityContext(), cID)
				if err != nil {
					return fmt.Errorf("criteria %s not found: %w", cID, err)
				}
				if simPanic, _ := critObj["simulate_panic"].(bool); simPanic {
					panic(fmt.Sprintf("simulated verification stage panic for %s", cID))
				}
				return nil
			},
		}
		stages = append(stages, stage)
	}

	org := &verification.ExecutionOrganizer{
		TestCaseID: objectID,
		Mode:       mode,
		Stages:     stages,
	}

	report, err := ExecuteVerificationTopology(proc.OperationContext(), org)
	if err != nil {
		return errfmt.Newf("verification topology execution failed for test_case %s", objectID).Wrap(err)
	}

	if report.PanicsCaught > 0 {
		if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf("Verification Organizer isolated %d stage panic(s).\n", report.PanicsCaught))); err != nil {
			return err
		}
	}

	if !report.Passed {
		return errfmt.Errorf("composite verification failed for test_case %s in mode %s", objectID, report.Mode)
	}

	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Successfully verified composite organizer for test_case %s (mode: %s, stages: %d, panics_caught: %d, duration: %v).\n",
		objectID, report.Mode, len(report.StageResults), report.PanicsCaught, report.TotalDuration)))
}
