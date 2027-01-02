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
		case suiteQAAST:
			findings, err = checkQAASTWithConfig(r.Root, r.Config, opts.Files)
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

const hygieneFileChunkSize = 256

func (r *Runner) runHygiene(files []string) ([]Finding, error) {
	cache := NewRepoScanCache(r.Root)
	return r.runHygieneWithCache(files, cache)
}

func (r *Runner) runHygieneWithCache(files []string, cache *RepoScanCache) ([]Finding, error) {
	if cache != nil {
		repoFiles, err := cachedCollectGoFiles(r.Root, r.Config.Hygiene.GoScanDirs, cache)
		if err != nil {
			return nil, err
		}
		if len(repoFiles) > hygieneFileChunkSize {
			return r.runHygieneChunkedWithCache(repoFiles, files, cache)
		}
	}
	return r.runHygieneSequentialWithCache(files, cache)
}

func (r *Runner) runHygieneSequentialWithCache(files []string, cache *RepoScanCache) ([]Finding, error) {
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

const hygieneCheckSlotCount = 15

func (r *Runner) runHygieneChunkedWithCache(repoFiles, explicitFiles []string, cache *RepoScanCache) ([]Finding, error) {
	h := r.Config.Hygiene
	var slots [hygieneCheckSlotCount][]Finding

	// Run non-chunked checks first so cmd/zqk files parsed by CLI builder/spec
	// checks remain warm in the cache and are reused by the chunked Go pass.
	if h.CheckSecurityGuards {
		pyFindings, err := checkPythonChmodPerms(r.Root, cache)
		if err != nil {
			return nil, err
		}
		slots[1] = append(slots[1], pyFindings...)
	}
	if h.CheckCommandSpecs {
		specFindings, err := checkCommandSpecsWithCache(r.Root, r.Config, r.RootCommand, cache)
		if err != nil {
			return nil, err
		}
		slots[5] = specFindings
	}
	if h.CheckCLIBuilders {
		builderFindings, err := checkCLIBuildersWithCache(r.Root, r.Config, r.RootCommand, cache)
		if err != nil {
			return nil, err
		}
		slots[6] = builderFindings
	}
	if h.CheckReferenceIntegrity {
		refFindings, err := CheckReferenceIntegrity(r.Root, r.Config)
		if err != nil {
			return nil, err
		}
		slots[8] = refFindings
	}

	var dupAcc *dupAuditAccumulator
	if h.CheckDups {
		dupAcc = newDupAuditAccumulator(r.Root, r.Config)
	}

	if len(explicitFiles) == 0 {
		if err := r.runHygieneGoChunks(repoFiles, true, true, dupAcc, &slots, cache, nil); err != nil {
			return nil, err
		}
	} else {
		keep := make(map[string]struct{}, len(explicitFiles))
		for _, f := range explicitFiles {
			keep[cache.resolvePath(f).key] = struct{}{}
		}
		if err := r.runHygieneGoChunks(repoFiles, true, false, nil, &slots, cache, keep); err != nil {
			return nil, err
		}
		if err := r.runHygieneGoChunks(explicitFiles, false, true, dupAcc, &slots, cache, nil); err != nil {
			return nil, err
		}
	}

	if dupAcc != nil {
		slots[12] = dupAcc.finalize()
	}

	var findings []Finding
	for i := range slots {
		findings = append(findings, slots[i]...)
	}
	return findings, nil
}

func (r *Runner) runHygieneGoChunks(
	files []string,
	runRepoScoped bool,
	runFileScoped bool,
	dupAcc *dupAuditAccumulator,
	slots *[hygieneCheckSlotCount][]Finding,
	cache *RepoScanCache,
	keepFromEviction map[string]struct{},
) error {
	h := r.Config.Hygiene
	for start := 0; start < len(files); start += hygieneFileChunkSize {
		end := start + hygieneFileChunkSize
		if end > len(files) {
			end = len(files)
		}
		chunk := files[start:end]

		if runRepoScoped {
			if err := r.runRepoScopedHygieneChunk(chunk, h, slots, cache); err != nil {
				return err
			}
		}
		if runFileScoped {
			if err := r.runFileScopedHygieneChunk(chunk, h, dupAcc, slots, cache); err != nil {
				return err
			}
		}

		evictChunkFromCache(cache, chunk, keepFromEviction)
	}
	return nil
}

func (r *Runner) runRepoScopedHygieneChunk(chunk []string, h HygieneConfig, slots *[hygieneCheckSlotCount][]Finding, cache *RepoScanCache) error {
	if h.CheckPaths || h.CheckPerms {
		f, err := checkPathsAndPermsFilesWithCache(r.Root, chunk, r.Config, cache)
		if err != nil {
			return err
		}
		slots[0] = append(slots[0], f...)
	}
	if h.CheckSecurityGuards {
		f, err := checkGoSecurityGuardsFilesWithCache(r.Root, chunk, r.Config, cache)
		if err != nil {
			return err
		}
		slots[1] = append(slots[1], f...)
	}
	if h.CheckSubprocessHygiene {
		f, err := checkTestSubprocessHygieneFilesWithCache(r.Root, chunk, r.Config, cache)
		if err != nil {
			return err
		}
		slots[3] = append(slots[3], f...)
	}
	if h.CheckFileutilHygiene {
		f, err := checkTestFileutilHygieneFilesWithCache(r.Root, chunk, r.Config, cache)
		if err != nil {
			return err
		}
		slots[4] = append(slots[4], f...)
	}
	return nil
}

func (r *Runner) runFileScopedHygieneChunk(chunk []string, h HygieneConfig, dupAcc *dupAuditAccumulator, slots *[hygieneCheckSlotCount][]Finding, cache *RepoScanCache) error {
	fileChecks := []struct {
		slot    int
		enabled bool
		run     func() ([]Finding, error)
	}{
		{2, h.CheckCLINames, func() ([]Finding, error) { return checkCLINamesWithCache(r.Root, chunk, r.Config, cache) }},
		{7, h.CheckRawGoroutines, func() ([]Finding, error) { return checkRawGoroutinesWithCache(r.Root, chunk, r.Config, cache) }},
		{9, h.CheckMagicBuffers, func() ([]Finding, error) { return checkMagicBuffersWithCache(r.Root, chunk, r.Config, cache) }},
		{10, h.CheckAllocSizeOverflow, func() ([]Finding, error) { return checkAllocSizeOverflowWithCache(r.Root, chunk, r.Config, cache) }},
		{11, h.CheckVendorNeutralCore, func() ([]Finding, error) { return checkVendorNeutralCoreWithCache(r.Root, chunk, r.Config, cache) }},
		{13, h.CheckFormatting, func() ([]Finding, error) { return checkGoFormattingWithCache(r.Root, chunk, r.Config, cache) }},
		{14, h.CheckImperativeBlankValidation, func() ([]Finding, error) {
			return checkImperativeBlankValidationWithCache(r.Root, chunk, r.Config, cache)
		}},
	}
	for _, check := range fileChecks {
		if !check.enabled {
			continue
		}
		f, err := check.run()
		if err != nil {
			return err
		}
		slots[check.slot] = append(slots[check.slot], f...)
	}
	if dupAcc != nil {
		if err := dupAcc.auditFiles(chunk, cache); err != nil {
			return err
		}
	}
	return nil
}

func evictChunkFromCache(cache *RepoScanCache, chunk []string, keep map[string]struct{}) {
	if cache == nil || len(chunk) == 0 {
		return
	}
	if len(keep) == 0 {
		cache.evictPaths(chunk)
		return
	}
	toEvict := make([]string, 0, len(chunk))
	for _, p := range chunk {
		if _, protected := keep[cache.resolvePath(p).key]; !protected {
			toEvict = append(toEvict, p)
		}
	}
	cache.evictPaths(toEvict)
}

func (r *Runner) normalizeSuites(suites []string) []string {
	if len(suites) == 0 {
		return []string{"hygiene", "tree_police", "payload", "config_sync"}
	}
	var res []string
	for _, s := range suites {
		s = strings.TrimSpace(strings.ToLower(s))
		switch s {
		case "all":
			return []string{"hygiene", "tree_police", "payload", "docs", "config_sync", "qa_ast"}
		case "default":
			res = append(res, "hygiene", "tree_police", "payload", "config_sync")
		default:
			res = append(res, s)
		}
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
