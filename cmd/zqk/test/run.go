package test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/testrunner"
)

// NewRunCmd creates the `zqk test run` command.
func NewRunCmd() *cobra.Command {
	cmd := bldr.NewTestRunCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			return executeTestRunCmd(cmd, args, proc)
		})(cmd, args)
	}
	return cmd
}

type testRunCounters struct {
	run     int
	planned int
	passed  int
	failed  int
}

func executeTestRunCmd(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	reconnect := cli.DisconnectTimeoutMonitor()
	defer reconnect()
	clipkg.ResetTimeout()

	all, opts, err := parseTestRunOptions(cmd)
	if err != nil {
		return err
	}

	sp := proc.Storage()
	ctx := cmd.Context()
	secCtx := proc.SecurityContext()

	testCaseIDs, emptyMsg, err := resolveTargetTestCases(ctx, sp, secCtx, args, all, opts.DryRun, opts.CriteriaFilter)
	if err != nil {
		return err
	}
	if len(testCaseIDs) == 0 {
		return cli.WriteOutput(cmd, []byte(emptyMsg))
	}

	var counts testRunCounters
	out := cmd.OutOrStdout()
	for _, tcID := range testCaseIDs {
		if opts.DryRun {
			fmt.Fprintf(out, "\n▶ Execution Plan (dry-run): %s\n", tcID)
		} else {
			fmt.Fprintf(out, "\n▶ Executing Test Case: %s\n", tcID)
		}

		result, runErr := testrunner.RunTestCase(ctx, sp, proc.ProjectRoot(), tcID, opts)
		if runErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), strutil.GlyphFailureEmoji+" Error running %s: %v\n", tcID, runErr)
			counts.failed++
			continue
		}

		if opts.DryRun {
			counts.planned++
			renderDryRunResult(out, tcID, result, opts.CriteriaFilter)
			continue
		}

		counts.run++
		recordTestRunHealth(proc.ProjectRoot(), tcID, result)
		if result.Status == "passed" {
			counts.passed++
		} else {
			counts.failed++
		}
		renderTestRunResult(out, tcID, result, opts)
	}

	renderTestRunSummary(out, opts.DryRun, counts)
	if counts.failed > 0 {
		return errfmt.Errorf("%d test case(s) failed", counts.failed)
	}
	return nil
}

func parseTestRunOptions(cmd *cobra.Command) (bool, testrunner.RunOptions, error) {
	all, err := cmd.Flags().GetBool("all")
	if err != nil {
		return false, testrunner.RunOptions{}, errfmt.Newf("read --all flag").Wrap(err)
	}
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return false, testrunner.RunOptions{}, errfmt.Newf("read --dry-run flag").Wrap(err)
	}
	verbose, err := cmd.Flags().GetBool("verbose")
	if err != nil {
		return false, testrunner.RunOptions{}, errfmt.Newf("read --verbose flag").Wrap(err)
	}
	timeoutStr, err := cmd.Flags().GetString("timeout")
	if err != nil {
		return false, testrunner.RunOptions{}, errfmt.Newf("read --timeout flag").Wrap(err)
	}
	rawCriteria, err := cmd.Flags().GetStringArray("criteria")
	if err != nil {
		return false, testrunner.RunOptions{}, errfmt.Newf("read --criteria flag").Wrap(err)
	}
	batch, err := cmd.Flags().GetBool("batch")
	if err != nil {
		return false, testrunner.RunOptions{}, errfmt.Newf("read --batch flag").Wrap(err)
	}

	var timeout time.Duration
	if timeoutStr != "" {
		timeout, err = time.ParseDuration(timeoutStr)
		if err != nil {
			return false, testrunner.RunOptions{}, errfmt.Newf("invalid timeout duration: %s", timeoutStr).Wrap(err)
		}
	}

	return all, testrunner.RunOptions{
		Verbose:        verbose,
		DryRun:         dryRun,
		Timeout:        timeout,
		CriteriaFilter: parseCriteriaFilterValues(rawCriteria),
		Batch:          batch,
		NoBatch:        !batch,
	}, nil
}

func resolveTargetTestCases(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	args []string,
	all, dryRun bool,
	criteriaFilter []string,
) ([]string, string, error) {
	if len(args) > 0 {
		return args, "", nil
	}
	if !all && !dryRun {
		return nil, "", errfmt.Errorf("specify one or more test_case IDs or pass --all")
	}
	listRes, err := sp.List(ctx, secCtx, nil, storage.ListFilter{
		Kind: objects.KindTestCase,
	})
	if err != nil {
		return nil, "", errfmt.Newf("failed to list test cases").Wrap(err)
	}
	var ids []string
	for _, tc := range listRes.Objects {
		id, _ := tc[objects.FieldKeyID].(string)
		st, _ := tc[objects.FieldKeyStatus].(string)
		if id == "" || !isRunnableTestCaseStatus(st) {
			continue
		}
		if len(criteriaFilter) > 0 && !testCaseMatchesCriteriaFilter(tc, criteriaFilter) {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		if len(criteriaFilter) > 0 {
			return nil, strutil.GlyphInfo + "  No active test cases matched the specified --criteria filter.\n", nil
		}
		return nil, strutil.GlyphInfo + "  No active test cases found to run.\n", nil
	}
	return ids, "", nil
}

func renderDryRunResult(out io.Writer, tcID string, result *testrunner.TestRunResult, criteriaFilter []string) {
	if len(criteriaFilter) > 0 && result.TotalCriteria == 0 {
		fmt.Fprintf(out, "  "+strutil.GlyphWarning+"  Test case %s has no criteria matching --criteria filter (%s)\n", tcID, strings.Join(criteriaFilter, ", "))
	}
	seenBatchCmds := make(map[string]bool)
	for _, cr := range result.CriteriaResults {
		if cr.Batched {
			if !seenBatchCmds[cr.Command] {
				seenBatchCmds[cr.Command] = true
				fmt.Fprintf(out, "  • [PLAN] (batch) %s\n", cr.Command)
			}
			fmt.Fprintf(out, "      ↳ %s\n", cr.CriterionID)
		} else {
			fmt.Fprintf(out, "  • [PLAN] %s: %s\n", cr.CriterionID, cr.Command)
		}
	}
	fmt.Fprintf(out, "  📋 Status: PLANNED | Criteria: %d planned (dry-run; no commands executed)\n",
		result.TotalCriteria,
	)
}

func renderTestRunResult(out io.Writer, tcID string, result *testrunner.TestRunResult, opts testrunner.RunOptions) {
	if len(opts.CriteriaFilter) > 0 && result.TotalCriteria == 0 {
		fmt.Fprintf(out, "  "+strutil.GlyphWarning+"  Test case %s has no criteria matching --criteria filter (%s)\n", tcID, strings.Join(opts.CriteriaFilter, ", "))
	}
	for _, cr := range result.CriteriaResults {
		gradeSuffix := ""
		if cr.EvidenceGrade != "" {
			gradeSuffix = fmt.Sprintf(" [evidence: %s]", cr.EvidenceGrade)
		}
		if cr.Passed {
			fmt.Fprintf(out, "  "+strutil.GlyphSuccess+" "+strutil.GlyphPassASCII+" %s: %s (%v)%s\n", cr.CriterionID, cr.Command, cr.Duration.Round(time.Millisecond), gradeSuffix)
		} else {
			fmt.Fprintf(out, "  "+strutil.GlyphFailure+" "+strutil.GlyphFailASCII+" %s: %s (exit code %d, %v)%s\n", cr.CriterionID, cr.Command, cr.ExitCode, cr.Duration.Round(time.Millisecond), gradeSuffix)
			if cr.Error != "" {
				fmt.Fprintf(out, "    Error: %s\n", strings.TrimSpace(cr.Error))
			}
			if cr.Stderr != "" {
				fmt.Fprintf(out, "    Stderr: %s\n", strings.TrimSpace(cr.Stderr))
			}
			if cr.Stdout != "" && opts.Verbose {
				fmt.Fprintf(out, "    Stdout: %s\n", strings.TrimSpace(cr.Stdout))
			}
		}
	}

	tcStatusBadge := "PENDING"
	if result.TestCaseCompleted {
		tcStatusBadge = "COMPLETE"
	}
	if result.FallbackTriggered {
		fmt.Fprintf(out, "  "+strutil.GlyphWarning+"  Batch execution failed (exit code %d); re-ran each criterion in isolated single-criterion mode.\n", result.FallbackExitCode)
	}
	tcGradeSuffix := ""
	if result.EvidenceGrade != "" {
		tcGradeSuffix = fmt.Sprintf(" | Evidence: %s", result.EvidenceGrade)
	}
	fmt.Fprintf(out, "  ⚡ Status: %s | Criteria: %d/%d passed | Test Case: [%s]%s\n",
		strings.ToUpper(result.Status), result.PassedCriteria, result.TotalCriteria, tcStatusBadge, tcGradeSuffix,
	)
	if result.RequirementCompleted {
		fmt.Fprintf(out, "  ⚡ Shockwave Ripple: Requirement satisfied and transitioned to [COMPLETE]\n")
	}
}

func renderTestRunSummary(out io.Writer, dryRun bool, counts testRunCounters) {
	if dryRun {
		if counts.failed > 0 {
			fmt.Fprintf(out, "\nTest Execution Plan (dry-run): %d test case(s) planned (0 executed), %d failed to resolve\n",
				counts.planned, counts.failed,
			)
		} else {
			fmt.Fprintf(out, "\nTest Execution Plan (dry-run): %d test case(s) planned (0 executed)\n",
				counts.planned,
			)
		}
		return
	}
	fmt.Fprintf(out, "\nTest Execution Summary: %d test case(s) run, %d passed, %d failed\n",
		counts.run, counts.passed, counts.failed,
	)
}

const statusMetricsCaptured = "metrics_captured"

func isRunnableTestCaseStatus(st string) bool {
	switch st {
	case objects.ObjectStatusActive, objects.ObjectStatusDraft, statusMetricsCaptured, objects.ObjectStatusOriginated, objects.ObjectStatusProposed:
		return true
	default:
		return false
	}
}

// parseCriteriaFilterValues splits comma-separated criteria IDs across one or more --criteria
// flag entries, trimming whitespace and deduplicating case-insensitively while preserving order.
func parseCriteriaFilterValues(raw []string) []string {
	return strutil.SplitCommaFilterValues(raw, true)
}

func testCaseMatchesCriteriaFilter(tc map[string]any, criteriaFilter []string) bool {
	if len(criteriaFilter) == 0 {
		return true
	}
	critRefs := lifecycle.StringRefsFromAny(tc[objects.FieldKeyCriteriaRefs])
	if len(critRefs) == 0 {
		return false
	}
	want := make(map[string]struct{}, len(criteriaFilter))
	for _, f := range criteriaFilter {
		want[strings.ToUpper(strings.TrimSpace(f))] = struct{}{}
	}
	for _, ref := range critRefs {
		if _, ok := want[strings.ToUpper(strings.TrimSpace(ref))]; ok {
			return true
		}
	}
	return false
}
