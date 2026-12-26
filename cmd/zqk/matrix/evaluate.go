package matrix

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

// NewMatrixEvaluateCmd creates the matrix evaluate CLI command.
func NewMatrixEvaluateCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("evaluate")
	builder.WithShort("Evaluate a file's scorecard against kernel policies and auto-mint remediations")
	builder.WithLong(`Performs a deep evaluation of a source code file against canonical quality policies.
Computes the 1-5 diamond score, verifies invisible thresholds (e.g. max 1 duplicate literal across repo),
and if thresholds are violated, automatically mints kernel objects (technical_debt and backlog_item)
assigned to the fixer persona (PER-COMMUNITY-SOFTWARE-ENGINEER).`)
	builder.WithRunE(runMatrixEvaluate)

	cmd := builder.Build()
	cmd.Example = paths.RewriteCanonicalCLIInvocations(`  zqk matrix evaluate --file pkg/community/distribution.go
  zqk matrix evaluate --file pkg/community/distribution.go --dimension HCODE
  zqk matrix evaluate --file pkg/community/distribution.go --auto-mint=false
  zqk matrix evaluate --file pkg/community/distribution.go --json`)
	cmd.Flags().String("file", "", "Target relative file path to evaluate (required)")
	cmd.Flags().String("dimension", "HCODE", "Canonical dimension code (HCODE, EFFPERF, ERRHYG, CONCURR, SECOBS, DOCSIG)")
	cmd.Flags().Bool("auto-mint", true, "Automatically mint kernel technical_debt and backlog_item on policy violation")
	cmd.Flags().String("evaluator", "PER-HARDCODING-ERADICATION-CZAR", "Evaluating agent or persona identity")
	cmd.Flags().Bool("json", false, "Output evaluated scorecard in JSON format")
	cmd.Flags().StringP("format", "f", "table", "Output format: table | json | yaml")
	if err := cmd.MarkFlagRequired("file"); err != nil {
		logging.LogSwallowedError(err)
	}

	return cmd
}

type matrixEvaluateOpts struct {
	targetFile string
	dimStr     string
	autoMint   bool
	evaluator  string
	formatNorm string
}

func parseMatrixEvaluateFlags(cmd *cobra.Command) (matrixEvaluateOpts, error) {
	var flags clipkg.FlagBag
	targetFile, dimStr := readMatrixTargetAndDimension(&flags, cmd)
	autoMint := flags.Bool(cmd, "auto-mint")
	evaluator := flags.String(cmd, "evaluator")
	if err := flags.Err(); err != nil {
		return matrixEvaluateOpts{}, err
	}
	formatNorm, err := resolveMatrixOutputFormat(cmd)
	if err != nil {
		return matrixEvaluateOpts{}, err
	}
	if targetFile == "" {
		return matrixEvaluateOpts{}, errfmt.Errorf("--file must not be empty")
	}
	if dimStr != "" && !matrix.IsValidDimension(matrix.DimensionCode(dimStr)) {
		return matrixEvaluateOpts{}, errfmt.Errorf("invalid --dimension %q: valid dimensions are %s", dimStr, matrix.ValidDimensionList())
	}
	return matrixEvaluateOpts{
		targetFile: targetFile,
		dimStr:     dimStr,
		autoMint:   autoMint,
		evaluator:  evaluator,
		formatNorm: formatNorm,
	}, nil
}

func runMatrixEvaluate(cmd *cobra.Command, _ []string) error {
	ctx, projectRoot, engine, err := setupMatrixCmd(cmd, defaultMatrixRegistry())
	if err != nil {
		return err
	}

	opts, err := parseMatrixEvaluateFlags(cmd)
	if err != nil {
		return err
	}

	engine.SetRemediationHook(NewZQKRemediationHook(projectRoot))

	// 1. Force evaluation of the file through the engine
	if _, _, err = engine.EvaluateFile(ctx, opts.targetFile, true); err != nil {
		return errfmt.Errorf("evaluation failed for %s: %w", opts.targetFile, err)
	}

	// 2. Load the resulting scorecard
	sc, err := engine.LoadScorecard(opts.targetFile)
	if err != nil {
		return errfmt.Errorf("failed to load evaluated scorecard for %s: %w", opts.targetFile, err)
	}

	// If the user specified a custom dimension or evaluator, update and re-evaluate
	if opts.dimStr != "" && matrix.DimensionCode(opts.dimStr) != sc.Dimension {
		sc.Dimension = matrix.DimensionCode(opts.dimStr)
		sc.PolicyID = ""
	}
	if opts.evaluator != "" && opts.evaluator != sc.Evaluator {
		sc.Evaluator = opts.evaluator
	}

	eval, err := engine.EvaluateScorecard(ctx, sc, opts.autoMint)
	if err != nil {
		return errfmt.Errorf("policy evaluation failed: %w", err)
	}

	if saveErr := engine.SaveLedger(); saveErr != nil {
		logging.LogSwallowedError(saveErr)
	}

	return renderMatrixEvaluateOutput(cmd.OutOrStdout(), opts.targetFile, opts.formatNorm, sc, eval)
}

func renderMatrixEvaluateOutput(out io.Writer, targetFile, formatNorm string, sc *matrix.FileScorecard, eval *matrix.PolicyEvaluation) error {
	switch formatNorm {
	case "json":
		data, err := json.MarshalIndent(sc, "", "  ")
		if err != nil {
			return errfmt.Errorf("failed to format json: %w", err)
		}
		fmt.Fprintln(out, string(data))
		if !eval.Passed {
			return errfmt.Errorf("scorecard failed policy check for %s", targetFile)
		}
		return nil
	case "yaml", "yml":
		data, err := yaml.Marshal(sc)
		if err != nil {
			return errfmt.Errorf("failed to format yaml: %w", err)
		}
		fmt.Fprint(out, string(data))
		if !eval.Passed {
			return errfmt.Errorf("scorecard failed policy check for %s", targetFile)
		}
		return nil
	}

	renderMatrixEvaluateTable(out, sc, eval)
	if !eval.Passed {
		return errfmt.Errorf("file %s failed %s policy evaluation", targetFile, sc.Dimension)
	}
	return nil
}

func renderMatrixEvaluateTable(out io.Writer, sc *matrix.FileScorecard, eval *matrix.PolicyEvaluation) {
	fmt.Fprintln(out, "================================================================================")
	fmt.Fprintf(out, "  File Verification Scorecard: %s\n", sc.FilePath)
	fmt.Fprintln(out, "================================================================================")
	fmt.Fprintf(out, "Class        : %s\n", sc.FileClass)
	fmt.Fprintf(out, "Evidence SHA : %s\n", sc.ContentHash)
	fmt.Fprintf(out, "Evaluator    : %s\n", sc.Evaluator)
	fmt.Fprintf(out, "Dimension    : %s\n", sc.Dimension)
	fmt.Fprintf(out, "Policy ID    : %s\n", sc.PolicyID)
	fmt.Fprintf(out, "Score        : %s\n", sc.DiamondLabel)
	fmt.Fprintf(out, "Findings     : %d issue(s) reported\n", len(sc.Findings))

	for _, f := range sc.Findings {
		fmt.Fprintf(out, "  - [%s] line %d: %s (%s)\n", f.Severity, f.Line, f.Message, f.RuleID)
	}

	fmt.Fprintln(out, "--------------------------------------------------------------------------------")
	if eval.Passed {
		fmt.Fprintln(out, "Policy Evaluation: [PASSED] - File satisfies all invisible thresholds & rules.")
		if eval.Remediation != nil && eval.Remediation.Status == "resolved" {
			fmt.Fprintf(out, "Remediation Status: RESOLVED (Previously %s / %s)\n",
				eval.Remediation.TechnicalDebtID, eval.Remediation.BacklogItemID)
		}
		fmt.Fprintln(out, "================================================================================")
		return
	}

	fmt.Fprintln(out, "Policy Evaluation: [FAILED] - File violated policy thresholds.")
	for _, fail := range eval.ThresholdFailures {
		fmt.Fprintf(out, "  ✖ %s\n", fail)
	}

	if eval.Remediation != nil {
		fmt.Fprintln(out, "--------------------------------------------------------------------------------")
		fmt.Fprintln(out, "Automatic Kernel Remediation Objects:")
		fmt.Fprintf(out, "  Technical Debt : %s\n", eval.Remediation.TechnicalDebtID)
		fmt.Fprintf(out, "  Backlog Item   : %s\n", eval.Remediation.BacklogItemID)
		fmt.Fprintf(out, "  Assigned Fixer : %s\n", eval.Remediation.AssignedPersona)
		fmt.Fprintf(out, "  Remediation    : %s\n", eval.Remediation.Status)
	}
	fmt.Fprintln(out, "================================================================================")
}
