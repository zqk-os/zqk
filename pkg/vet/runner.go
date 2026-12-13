package vet

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// RunOptions configures the execution of vet suites.
type RunOptions struct {
	Suites   []string
	Files    []string
	FailFast bool
}

// Runner coordinates execution of verification checks.
type Runner struct {
	Root        string
	Config      *GatesConfig
	RootCommand any // optional *cobra.Command to enable full command-spec parity analysis
}

// NewRunner creates a new Runner for the given repo root and config.
func NewRunner(root string, cfg *GatesConfig) *Runner {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	return &Runner{
		Root:   root,
		Config: cfg,
	}
}

// Run executes the requested suites and aggregates results.
func (r *Runner) Run(opts RunOptions) (*Report, error) {
	if r == nil {
		return nil, fmt.Errorf("vet runner is nil")
	}
	if r.Config == nil {
		r.Config = DefaultConfig()
	}
	start := time.Now()
	report := &Report{
		Passed:       true,
		SuiteResults: make(map[string]SuiteResult),
	}

	suitesToRun := r.normalizeSuites(opts.Suites)

	for _, suite := range suitesToRun {
		sStart := time.Now()
		var findings []Finding
		var err error

		switch suite {
		case "hygiene":
			findings, err = r.runHygiene(opts.Files)
		case "tree", "tree_police":
			findings, err = CheckTreePolice(r.Root, r.Config)
			suite = "tree_police"
		case "payload":
			findings, err = CheckPayload(r.Root, r.Config)
		case "docs", "doc_scrutiny":
			findings, err = CheckDocumentationQuality(r.Root, r.Config)
			suite = "docs"
		case "config_sync":
			findings, err = CheckConfigSync(r.Root, r.Config, r.RootCommand)
		default:
			return nil, fmt.Errorf("unknown vet suite: %s", suite)
		}

		if err != nil {
			return nil, fmt.Errorf("suite %s failed: %w", suite, err)
		}

		suitePassed := true
		for _, f := range findings {
			if f.Severity == SeverityError {
				suitePassed = false
				report.TotalErrors++
			} else if f.Severity == SeverityWarn {
				report.TotalWarns++
			}
		}

		if !suitePassed {
			report.Passed = false
		}

		report.SuiteResults[suite] = SuiteResult{
			Suite:    suite,
			Passed:   suitePassed,
			Duration: time.Since(sStart),
			Findings: findings,
		}

		if opts.FailFast && !suitePassed {
			break
		}
	}

	report.Duration = time.Since(start)
	return report, nil
}

func (r *Runner) runHygiene(files []string) ([]Finding, error) {
	var findings []Finding

	if r.Config.Hygiene.CheckPaths || r.Config.Hygiene.CheckPerms {
		pathPermFindings, err := CheckPathsAndPerms(r.Root, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, pathPermFindings...)
	}

	if r.Config.Hygiene.CheckSecurityGuards {
		secFindings, err := CheckSecurityGuards(r.Root, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, secFindings...)
	}

	if r.Config.Hygiene.CheckCLINames {
		cliFindings, err := CheckCLINames(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, cliFindings...)
	}

	if r.Config.Hygiene.CheckSubprocessHygiene {
		subprocFindings, err := CheckTestSubprocessHygiene(r.Root, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, subprocFindings...)
	}

	if r.Config.Hygiene.CheckFileutilHygiene {
		fileutilFindings, err := CheckTestFileutilHygiene(r.Root, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, fileutilFindings...)
	}

	if r.Config.Hygiene.CheckCommandSpecs {
		specFindings, err := CheckCommandSpecs(r.Root, r.Config, r.RootCommand)
		if err != nil {
			return nil, err
		}
		findings = append(findings, specFindings...)
	}

	if r.Config.Hygiene.CheckCLIBuilders {
		builderFindings, err := CheckCLIBuilders(r.Root, r.Config, r.RootCommand)
		if err != nil {
			return nil, err
		}
		findings = append(findings, builderFindings...)
	}

	if r.Config.Hygiene.CheckRawGoroutines {
		goroutineFindings, err := CheckRawGoroutines(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, goroutineFindings...)
	}

	if r.Config.Hygiene.CheckReferenceIntegrity {
		refFindings, err := CheckReferenceIntegrity(r.Root, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, refFindings...)
	}

	if r.Config.Hygiene.CheckMagicBuffers {
		bufFindings, err := CheckMagicBuffers(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, bufFindings...)
	}

	if r.Config.Hygiene.CheckAllocSizeOverflow {
		allocFindings, err := CheckAllocSizeOverflow(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, allocFindings...)
	}

	if r.Config.Hygiene.CheckVendorNeutralCore {
		vendorFindings, err := CheckVendorNeutralCore(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, vendorFindings...)
	}

	if r.Config.Hygiene.CheckDups {
		dupFindings, err := CheckDuplication(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, dupFindings...)
	}

	if r.Config.Hygiene.CheckFormatting {
		formattingFindings, err := CheckGoFormatting(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, formattingFindings...)
	}

	if r.Config.Hygiene.CheckImperativeBlankValidation {
		blankFindings, err := CheckImperativeBlankValidation(r.Root, files, r.Config)
		if err != nil {
			return nil, err
		}
		findings = append(findings, blankFindings...)
	}

	return findings, nil
}

func (r *Runner) normalizeSuites(suites []string) []string {
	if len(suites) == 0 {
		return []string{"hygiene", "tree_police", "payload", "config_sync"}
	}
	var res []string
	for _, s := range suites {
		s = strings.TrimSpace(strings.ToLower(s))
		if s == "all" {
			return []string{"hygiene", "tree_police", "payload", "config_sync"}
		}
		res = append(res, s)
	}
	return res
}

// PrintReport writes a human-readable summary of the report to w in deterministic suite order.
func (r *Runner) PrintReport(w io.Writer, report *Report) {
	if w == nil || report == nil {
		return
	}
	fmt.Fprintln(w, "=== ZQK Verification Engine (zqk-vet) ===")
	suiteNames := make([]string, 0, len(report.SuiteResults))
	for suiteName := range report.SuiteResults {
		suiteNames = append(suiteNames, suiteName)
	}
	sort.Strings(suiteNames)
	for _, suiteName := range suiteNames {
		res := report.SuiteResults[suiteName]
		status := "PASS"
		if !res.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(w, "[%s] Suite %-12s (%v, %d findings)\n", status, suiteName, res.Duration.Round(time.Millisecond), len(res.Findings))
		for _, f := range res.Findings {
			fmt.Fprintf(w, "  %s\n", f.String())
		}
	}
	fmt.Fprintln(w, "----------------------------------------")
	if report.Passed {
		fmt.Fprintf(w, "RESULT: PASS (0 errors, %d warnings, took %v)\n", report.TotalWarns, report.Duration.Round(time.Millisecond))
	} else {
		fmt.Fprintf(w, "RESULT: FAIL (%d errors, %d warnings, took %v)\n", report.TotalErrors, report.TotalWarns, report.Duration.Round(time.Millisecond))
	}
}
