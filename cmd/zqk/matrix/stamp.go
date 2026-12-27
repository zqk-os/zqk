package matrix

import (
	"fmt"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

// NewMatrixStampCmd creates the matrix stamp CLI command.
func NewMatrixStampCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("stamp")
	builder.WithShort("Programmatically record a verified check result for a file in the matrix")
	builder.WithLong(`Programmatically updates the verification matrix ledger for a specific file.
Enforces content-addressed evidence verification: the target file's current SHA-256 hash must
match the provided or computed evidence hash, preventing manual tampering or stale check approvals.`)
	builder.WithRunE(runMatrixStamp)

	cmd := builder.Build()
	cmd.Example = paths.RewriteCanonicalCLIInvocations(`  zqk matrix stamp --file pkg/community/distribution.go --dimension HCODE --status passed
  zqk matrix stamp --file pkg/core/runner.go --check anti-hardcoding-czar --status passed --evaluator PER-HARDCODING-ERADICATION-CZAR
  zqk matrix stamp --file pkg/storage/store.go --dimension EFFPERF --status passed --score 5`)
	cmd.Flags().String("file", "", "Target relative file path to stamp (required)")
	cmd.Flags().String("dimension", "", "Canonical dimension code (HCODE, EFFPERF, ERRHYG, CONCURR, SECOBS, DOCSIG)")
	cmd.Flags().String("check", "", "Check ID (defaults to dimension code if omitted)")
	cmd.Flags().String("status", "passed", "Check status (passed, failed, pending)")
	cmd.Flags().String("hash", "", "Expected SHA-256 hash to verify against file content")
	cmd.Flags().Int("score", 0, "Diamond score (1 to 5 diamonds; 0 for automatic)")
	cmd.Flags().String("evaluator", "PER-HARDCODING-ERADICATION-CZAR", "Evaluator identity or persona ID")
	cmd.Flags().String("agent", "PER-HARDCODING-ERADICATION-CZAR", "Evaluating agent or persona identifier (alias for --evaluator)")
	cmd.Flags().String("feedback", "", "Evaluation notes or rationale")
	if err := cmd.MarkFlagRequired("file"); err != nil {
		logging.LogSwallowedError(err)
	}

	return cmd
}

func runMatrixStamp(cmd *cobra.Command, _ []string) error {
	ctx, _, engine, err := setupMatrixCmd(cmd, nil)
	if err != nil {
		return err
	}

	var flags clipkg.FlagBag
	targetFile, dimStr := readMatrixTargetAndDimension(&flags, cmd)
	checkID := flags.StringTrimmed(cmd, "check")
	statusStr := flags.StringTrimmed(cmd, "status")
	expectedHash := flags.String(cmd, "hash")
	scoreVal := flags.Int(cmd, "score")
	evaluator := flags.String(cmd, "evaluator")
	if cmd.Flags().Changed("agent") && !cmd.Flags().Changed("evaluator") {
		evaluator = flags.String(cmd, "agent")
	}
	feedback := flags.String(cmd, "feedback")
	if err := flags.Err(); err != nil {
		return err
	}
	if targetFile == "" {
		return errfmt.Errorf("--file must not be empty")
	}
	if scoreVal < 0 || scoreVal > 5 {
		return errfmt.Errorf("--score must be between 0 and 5, got %d", scoreVal)
	}

	if dimStr == "" && checkID == "" {
		return errfmt.Errorf("either --dimension or --check must be specified")
	}
	if dimStr != "" && !matrix.IsValidDimension(matrix.DimensionCode(dimStr)) {
		return errfmt.Errorf("invalid --dimension %q: valid dimensions are %s", dimStr, matrix.ValidDimensionList())
	}
	if !matrix.IsValidCheckStatus(matrix.CheckStatus(statusStr)) {
		return errfmt.Errorf("invalid --status %q: valid statuses are %s", statusStr, matrix.ValidCheckStatusList())
	}

	req := matrix.StampRequest{
		Path:         targetFile,
		CheckID:      checkID,
		Dimension:    matrix.DimensionCode(dimStr),
		Status:       matrix.CheckStatus(statusStr),
		ContentHash:  expectedHash,
		DiamondScore: matrix.DiamondScore(scoreVal),
		Evaluator:    evaluator,
		Feedback:     feedback,
	}

	result, err := engine.StampFileCheck(ctx, req)
	if err != nil {
		return errfmt.Errorf("programmatic matrix stamp failed: %w", err)
	}

	if err := persistLedger(cmd, engine); err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, strutil.GlyphSuccess+" Stamped %s [%s] -> %s (%s)\n", targetFile, result.CheckID, result.Status, result.DiamondScore)
	fmt.Fprintf(out, "  Evaluator : %s\n", result.Evaluator)
	fmt.Fprintf(out, "  Timestamp : %s\n", result.EvaluatedAt.Format("2006-01-02T15:04:05Z"))
	if result.Feedback != "" {
		fmt.Fprintf(out, "  Feedback  : %s\n", result.Feedback)
	}

	return nil
}
