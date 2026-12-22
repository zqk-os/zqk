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
			switch f.Severity {
			case SeverityError:
				suitePassed = false
				report.TotalErrors++
			case SeverityWarn:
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
	cache := NewRepoScanCache(r.Root)
	return r.runHygieneWithCache(files, cache)
}

func (r *Runner) runHygieneWithCache(files []string, cache *RepoScanCache) ([]Finding, error) {
	h := r.Config.Hygiene
	checks := []struct {
		enabled bool
		run     func() ([]Finding, error)
	}{
		{h.CheckPaths || h.CheckPerms, func() ([]Finding, error) { return checkPathsAndPermsWithCache(r.Root, r.Config, cache) }},
		{h.CheckSecurityGuards, func() ([]Finding, error) { return checkSecurityGuardsWithCache(r.Root, r.Config, cache) }},
		{h.CheckCLINames, func() ([]Finding, error) { return checkCLINamesWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckSubprocessHygiene, func() ([]Finding, error) { return checkTestSubprocessHygieneWithCache(r.Root, r.Config, cache) }},
		{h.CheckFileutilHygiene, func() ([]Finding, error) { return checkTestFileutilHygieneWithCache(r.Root, r.Config, cache) }},
		{h.CheckCommandSpecs, func() ([]Finding, error) { return checkCommandSpecsWithCache(r.Root, r.Config, r.RootCommand, cache) }},
		{h.CheckCLIBuilders, func() ([]Finding, error) { return checkCLIBuildersWithCache(r.Root, r.Config, r.RootCommand, cache) }},
		{h.CheckRawGoroutines, func() ([]Finding, error) { return checkRawGoroutinesWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckReferenceIntegrity, func() ([]Finding, error) { return CheckReferenceIntegrity(r.Root, r.Config) }},
		{h.CheckMagicBuffers, func() ([]Finding, error) { return checkMagicBuffersWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckAllocSizeOverflow, func() ([]Finding, error) { return checkAllocSizeOverflowWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckVendorNeutralCore, func() ([]Finding, error) { return checkVendorNeutralCoreWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckDups, func() ([]Finding, error) { return checkDuplicationWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckFormatting, func() ([]Finding, error) { return checkGoFormattingWithCache(r.Root, files, r.Config, cache) }},
		{h.CheckImperativeBlankValidation, func() ([]Finding, error) {
			return checkImperativeBlankValidationWithCache(r.Root, files, r.Config, cache)
		}},
	}

	var findings []Finding
	for _, check := range checks {
		if !check.enabled {
			continue
		}
		checkFindings, err := check.run()
		if err != nil {
			return nil, err
		}
		findings = append(findings, checkFindings...)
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
