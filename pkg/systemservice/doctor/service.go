package doctor

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// Run executes check parsing, optional auditor key migration, evaluation, and optional --fix remediations.
func Run(ctx context.Context, opts RunOptions, deps Deps) (RunResult, error) {
	if strings.TrimSpace(opts.ProjectRoot) == "" {
		return RunResult{}, errfmt.Errorf("project root is empty")
	}
	selectedChecks, err := ParseChecks(opts.RawChecks)
	if err != nil {
		return RunResult{}, err
	}
	ctx = concurrency.ContextOrBackground(ctx)
	resolvedDeps := ResolveDeps(deps)

	var preRemediations []string
	var remediationErrors []string
	if opts.MigrateAuditorKey {
		summary, merr := resolvedDeps.MigrateAuditorKey(ctx, opts.ProjectRoot)
		if merr != nil {
			errMsg := fmt.Sprintf("hygiene: auditor key migration failed: %v", merr)
			preRemediations = append(preRemediations, errMsg)
			remediationErrors = append(remediationErrors, errMsg)
		} else if trimmed := strings.TrimSpace(summary); trimmed != "" {
			preRemediations = append(preRemediations, trimmed)
		}
	}

	report := EvaluateReport(ctx, opts.ProjectRoot, resolvedDeps, selectedChecks)
	if opts.Fix {
		applied, fixErrs := ApplyRemediations(ctx, opts.ProjectRoot, report, resolvedDeps)
		remediationErrors = append(remediationErrors, fixErrs...)
		if len(applied) > 0 {
			report = EvaluateReport(ctx, opts.ProjectRoot, resolvedDeps, selectedChecks)
			report.Remediations = append(preRemediations, applied...)
		} else if len(preRemediations) > 0 {
			report.Remediations = preRemediations
		}
	} else if len(preRemediations) > 0 {
		report.Remediations = preRemediations
	}

	return RunResult{
		Report:            report,
		RemediationErrors: remediationErrors,
	}, nil
}

// EvaluateReport runs selectedChecks and computes summary counts and overall status.
func EvaluateReport(ctx context.Context, projectRoot string, deps Deps, selectedChecks []string) *Report {
	ctx = concurrency.ContextOrBackground(ctx)
	deps = ResolveDeps(deps)
	if len(selectedChecks) == 0 {
		selectedChecks = CanonicalChecks()
	}

	checkFns := map[string]CheckFunc{
		CheckDaemons:   deps.CheckDaemons,
		CheckMCP:       deps.CheckMCP,
		CheckSkills:    deps.CheckSkills,
		CheckAlignment: deps.CheckAlignment,
		CheckHygiene:   deps.CheckHygiene,
		CheckDisk:      deps.CheckDisk,
		CheckBroker:    deps.CheckBroker,
		CheckFeed:      deps.CheckFeed,
		CheckDocs:      deps.CheckDocs,
	}

	checks := make([]Check, 0, len(selectedChecks))
	for _, name := range selectedChecks {
		if fn, ok := checkFns[name]; ok && fn != nil {
			checks = append(checks, fn(ctx, projectRoot))
		}
	}

	report := &Report{
		ProjectRoot: projectRoot,
		Checks:      checks,
	}
	for _, chk := range checks {
		switch chk.Status {
		case StatusPass:
			report.Passed++
		case StatusWarn:
			report.Warned++
		case StatusFail:
			report.Failed++
		case StatusUnknown:
			report.Unknown++
		default:
			report.Failed++
		}
	}

	switch {
	case report.Failed > 0:
		report.OverallStatus = StatusFail
	case report.Unknown > 0:
		report.OverallStatus = StatusUnknown
	case report.Warned > 0:
		report.OverallStatus = StatusWarn
	default:
		report.OverallStatus = StatusPass
	}
	return report
}

// ApplyRemediations executes project-local remediations for warned/failed checks only.
// Checks in StatusUnknown are never remediated automatically.
func ApplyRemediations(ctx context.Context, projectRoot string, report *Report, deps Deps) ([]string, []string) {
	if report == nil || strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	ctx = concurrency.ContextOrBackground(ctx)
	deps = ResolveDeps(deps)

	needsFix := make(map[string]bool, len(report.Checks))
	for _, chk := range report.Checks {
		if chk.Status == StatusWarn || chk.Status == StatusFail {
			needsFix[chk.Name] = true
		}
	}

	type remediationStep struct {
		name string
		fn   RemediationFunc
	}
	steps := []remediationStep{
		{name: CheckHygiene, fn: deps.RemediateHygiene},
		{name: CheckAlignment, fn: deps.RemediateAlignment},
		{name: CheckDaemons, fn: deps.RemediateDaemons},
		{name: CheckDocs, fn: deps.RemediateDocs},
	}

	var applied []string
	var errs []string
	for _, step := range steps {
		if !needsFix[step.name] || step.fn == nil {
			continue
		}
		summary, err := step.fn(ctx, projectRoot)
		if err != nil {
			errMsg := fmt.Sprintf("%s: remediation failed: %v", step.name, err)
			applied = append(applied, errMsg)
			errs = append(errs, errMsg)
			continue
		}
		summary = strings.TrimSpace(summary)
		if summary == "" {
			summary = fmt.Sprintf("%s: remediated", step.name)
		}
		applied = append(applied, summary)
	}
	return applied, errs
}

// EvaluateExitError converts remediation errors, failures, and strict-mode warnings/unknowns into a CLI error.
func EvaluateExitError(report *Report, strict bool, remediationErrors []string) error {
	if len(remediationErrors) > 0 {
		return errfmt.Errorf("system doctor --fix encountered %d remediation error(s): %s", len(remediationErrors), strings.Join(remediationErrors, "; "))
	}
	if report == nil {
		return errfmt.Errorf("system doctor produced no report")
	}
	if report.Failed > 0 {
		return errfmt.Errorf("system doctor failed (%d failed, %d warned)", report.Failed, report.Warned)
	}
	if strict && (report.Warned > 0 || report.Unknown > 0) {
		switch {
		case report.Warned > 0 && report.Unknown > 0:
			return errfmt.Errorf("system doctor strict mode failed (%d warning(s), %d unknown)", report.Warned, report.Unknown)
		case report.Unknown > 0:
			return errfmt.Errorf("system doctor strict mode failed (%d unknown check(s))", report.Unknown)
		default:
			return errfmt.Errorf("system doctor strict mode failed (%d warning(s))", report.Warned)
		}
	}
	return nil
}

// FormatReportTable renders report as an operator-readable table.
func FormatReportTable(report *Report) string {
	if report == nil {
		return "System Doctor Diagnostics (UNKNOWN)\n=================================\n\nSummary: 0 passed, 0 warned, 0 failed\n"
	}
	var buf bytes.Buffer
	writeFmt(&buf, "System Doctor Diagnostics (%s)\n", strings.ToUpper(report.OverallStatus))
	buf.WriteString("=================================\n")

	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "CHECK\tSTATUS\tDETAIL\tREMEDIATION"); err != nil {
		logging.LogSwallowedError(err)
		return buf.String()
	}
	for _, chk := range report.Checks {
		remediation := chk.Remediation
		if remediation == "" {
			remediation = "-"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", chk.Name, strings.ToUpper(chk.Status), chk.Detail, remediation); err != nil {
			logging.LogSwallowedError(err)
			return buf.String()
		}
	}
	if err := tw.Flush(); err != nil {
		logging.LogSwallowedError(err)
		return buf.String()
	}

	if len(report.Remediations) > 0 {
		buf.WriteString("\nRemediations Applied:\n")
		for _, item := range report.Remediations {
			writeFmt(&buf, "  - %s\n", item)
		}
	}
	if report.Unknown > 0 {
		writeFmt(&buf, "\nSummary: %d passed, %d warned, %d failed, %d unknown\n", report.Passed, report.Warned, report.Failed, report.Unknown)
	} else {
		writeFmt(&buf, "\nSummary: %d passed, %d warned, %d failed\n", report.Passed, report.Warned, report.Failed)
	}
	return buf.String()
}

func writeFmt(buf *bytes.Buffer, format string, args ...any) {
	if _, err := fmt.Fprintf(buf, format, args...); err != nil {
		logging.LogSwallowedError(err)
	}
}
