// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package ci

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/releasegate"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagVersion               = "version"
	flagRepoRoot              = "repo-root"
	flagSkipGit               = "skip-git"
	flagAllowUntrackedRuntime = "allow-untracked-runtime"
	flagCheckAll              = "check-all"
	flagCheckDocsParity       = "check-docs-parity"
	flagDocsPortalRoot        = "docs-portal-root"
	flagWebsiteRoot           = "website-root"
	flagHomebrewFormula       = "homebrew-formula"
	flagCheckEvalParity       = "check-eval-parity"
	flagEvalDir               = "eval-dir"
	flagEvalReport            = "eval-report"

	docsParityCheckPrefix       = "docs_parity:"
	docsParityWebsiteCheckName  = "website_version_parity"
	docsParityHomebrewCheckName = "homebrew_formula_parity"
	checkDocsPortalHTML         = "docs_parity:docs_portal_html_parity"
	checkDocsGuidesLinks        = "docs_parity:docs_guides_relative_links"
	docsGuidesReadmeRelPath     = "docs/guides/README.md"
	docsPortalDeployScript      = "scripts/open-core/docs-portal/deploy-docs-portal.sh"
	websiteAutoDiscoverRemedy   = "Clone zqkos-website next to this repository or pass --website-root <path> to enforce website version parity."
	homebrewAutoDiscoverRemedy  = "Clone homebrew-tap next to this repository or pass --homebrew-formula <path> to enforce Homebrew formula parity."
	htmlFileExt                 = ".html"
	preflightVerdictPass        = "PASS"
	preflightVerdictFail        = "FAIL"
	httpSchemePrefix            = "http://"
	httpsSchemePrefix           = "https://"
	mailtoSchemePrefix          = "mailto:"
	markdownAnchorPrefix        = "#"
	markdownQuerySeparator      = "?"
	preflightFailureFallback    = "blocking pre-flight checks failed"
)

var (
	preflightSemVerTokenPattern = regexp.MustCompile(`\bv\d+\.\d+\.\d+\b`)
	markdownLinkTargetPattern   = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
)

func newReleasePreflightCmd() *cobra.Command {
	cmd := bldr.NewCiReleasePreflightCommandBuilder()
	cli.BindAsyncProgress(cmd, runReleasePreflight)
	return cmd
}

func runReleasePreflight(cmd *cobra.Command, _ []string) error {
	repoRoot, _ := cmd.Flags().GetString(flagRepoRoot)
	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		resolved, err := resolveStudioRoot()
		if err != nil {
			return err
		}
		repoRoot = resolved
	}

	version, _ := cmd.Flags().GetString(flagVersion)
	trimmedVersion := strings.TrimSpace(version)
	skipGit, _ := cmd.Flags().GetBool(flagSkipGit)
	if !skipGit {
		if err := ensureGitRepoWithCommit(repoRoot, "ci release-preflight"); err != nil {
			return errfmt.Errorf("release pre-flight failed: %w", err)
		}
	}
	allowUntrackedRuntime, _ := cmd.Flags().GetBool(flagAllowUntrackedRuntime)
	checkAll, _ := cmd.Flags().GetBool(flagCheckAll)
	checkDocsParity, _ := cmd.Flags().GetBool(flagCheckDocsParity)
	docsPortalRoot, _ := cmd.Flags().GetString(flagDocsPortalRoot)
	websiteRoot, _ := cmd.Flags().GetString(flagWebsiteRoot)
	homebrewFormula, _ := cmd.Flags().GetString(flagHomebrewFormula)
	checkEvalParity, _ := cmd.Flags().GetBool(flagCheckEvalParity)
	evalDir, _ := cmd.Flags().GetString(flagEvalDir)
	evalReport, _ := cmd.Flags().GetString(flagEvalReport)
	docsPortalRoot = strings.TrimSpace(docsPortalRoot)
	websiteRoot = strings.TrimSpace(websiteRoot)
	homebrewFormula = strings.TrimSpace(homebrewFormula)
	evalDir = strings.TrimSpace(evalDir)
	evalReport = strings.TrimSpace(evalReport)

	var discovered releasegate.DiscoveredReleaseSurfaces
	if checkAll {
		checkDocsParity = true
		checkEvalParity = true
		discovered = releasegate.DiscoverReleaseSurfaces(releasegate.ReleaseSurfaceDiscoveryOptions{
			RepoRoot:            repoRoot,
			DocsPortalRoot:      docsPortalRoot,
			WebsiteRoot:         websiteRoot,
			HomebrewFormulaPath: homebrewFormula,
		})
		docsPortalRoot = discovered.DocsPortalRoot
		websiteRoot = discovered.WebsiteRoot
		homebrewFormula = discovered.HomebrewFormulaPath
	} else if docsPortalRoot != "" || websiteRoot != "" || homebrewFormula != "" {
		checkDocsParity = true
	}

	report, runErr := releasegate.RunPreflight(releasegate.PreflightOptions{
		ProjectRoot:           repoRoot,
		Version:               trimmedVersion,
		RequireCleanWorktree:  !skipGit,
		AllowUntrackedRuntime: allowUntrackedRuntime,
		EvalDir:               evalDir,
		EvalReportPath:        evalReport,
		CheckEvalParity:       checkEvalParity,
	})

	if runErr == nil && checkDocsParity && report != nil {
		if parityErr := appendDocsParityChecks(report, repoRoot, trimmedVersion, docsPortalRoot, websiteRoot, homebrewFormula, discovered); parityErr != nil {
			runErr = parityErr
		}
	}

	if report != nil {
		if writeErr := writePreflightReport(cmd, report); writeErr != nil {
			return writeErr
		}
	}

	if runErr != nil {
		return errfmt.Errorf("release pre-flight failed: %w", runErr)
	}
	if report == nil || !report.Passed {
		summary := preflightFailureFallback
		if report != nil && strings.TrimSpace(report.Summary) != "" {
			summary = report.Summary
		}
		return errfmt.Errorf("release pre-flight failed: %s", summary)
	}

	return nil
}

func appendDocsParityChecks(report *releasegate.PreflightReport, repoRoot, version, docsPortalRoot, websiteRoot, homebrewFormula string, discovered releasegate.DiscoveredReleaseSurfaces) error {
	parityReport, err := releasegate.VerifyReleaseDocsParity(releasegate.DocsParityOptions{
		RepoRoot:            repoRoot,
		Version:             version,
		WebsiteRoot:         websiteRoot,
		HomebrewFormulaPath: homebrewFormula,
	})
	if err != nil {
		return err
	}

	for _, chk := range parityReport.Checks {
		detail := chk.Detail
		remediation := chk.Remediation
		if chk.Status == releasegate.DocsParityStatusSkip {
			switch chk.Name {
			case docsParityWebsiteCheckName:
				if discovered.WebsiteNote != "" {
					detail = discovered.WebsiteNote
					remediation = websiteAutoDiscoverRemedy
				}
			case docsParityHomebrewCheckName:
				if discovered.HomebrewNote != "" {
					detail = discovered.HomebrewNote
					remediation = homebrewAutoDiscoverRemedy
				}
			}
		}
		report.Checks = append(report.Checks, releasegate.PreflightCheck{
			Name:        docsParityCheckPrefix + chk.Name,
			Status:      chk.Status,
			Detail:      detail,
			Remediation: remediation,
		})
	}

	if docsPortalRoot != "" {
		report.Checks = append(report.Checks, checkDocsPortalRootParity(docsPortalRoot, version))
	}

	report.Checks = append(report.Checks, checkDocsGuidesRelativeLinks(repoRoot))
	recomputePreflightSummary(report)
	return nil
}

func checkDocsPortalRootParity(docsPortalRoot, version string) releasegate.PreflightCheck {
	info, err := fileutil.Stat(docsPortalRoot)
	if err != nil {
		return releasegate.PreflightCheck{
			Name:        checkDocsPortalHTML,
			Status:      releasegate.PreflightStatusFail,
			Detail:      fmt.Sprintf("docs-portal root unreadable at %s: %v", docsPortalRoot, err),
			Remediation: fmt.Sprintf("Verify --docs-portal-root path and regenerate docs portal via %s.", docsPortalDeployScript),
		}
	}
	if !info.IsDir() {
		return releasegate.PreflightCheck{
			Name:        checkDocsPortalHTML,
			Status:      releasegate.PreflightStatusFail,
			Detail:      fmt.Sprintf("docs-portal root %s is not a directory", docsPortalRoot),
			Remediation: "Pass the static docs-portal checkout directory to --docs-portal-root.",
		}
	}

	htmlCount := 0
	matchedFile := ""
	staleSeen := make(map[string]struct{})
	var staleVersions []string

	walkErr := filepath.WalkDir(docsPortalRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), htmlFileExt) {
			return nil
		}
		htmlCount++
		data, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		tokens := preflightSemVerTokenPattern.FindAllString(string(data), -1)
		for _, tok := range tokens {
			if tok == version {
				if matchedFile == "" {
					if rel, relErr := filepath.Rel(docsPortalRoot, path); relErr == nil {
						matchedFile = filepath.ToSlash(rel)
					} else {
						matchedFile = d.Name()
					}
				}
				continue
			}
			if _, ok := staleSeen[tok]; !ok {
				staleSeen[tok] = struct{}{}
				staleVersions = append(staleVersions, tok)
			}
		}
		return nil
	})
	if walkErr != nil {
		return releasegate.PreflightCheck{
			Name:        checkDocsPortalHTML,
			Status:      releasegate.PreflightStatusFail,
			Detail:      fmt.Sprintf("failed scanning docs-portal HTML in %s: %v", docsPortalRoot, walkErr),
			Remediation: fmt.Sprintf("Inspect docs-portal directory permissions and regenerate via %s.", docsPortalDeployScript),
		}
	}

	if htmlCount == 0 {
		return releasegate.PreflightCheck{
			Name:        checkDocsPortalHTML,
			Status:      releasegate.PreflightStatusFail,
			Detail:      fmt.Sprintf("no %s files found under docs-portal root %s", htmlFileExt, docsPortalRoot),
			Remediation: fmt.Sprintf("Build the static docs portal with %s before cutting %s.", docsPortalDeployScript, version),
		}
	}

	if matchedFile != "" {
		return releasegate.PreflightCheck{
			Name:   checkDocsPortalHTML,
			Status: releasegate.PreflightStatusPass,
			Detail: fmt.Sprintf("docs-portal HTML (%d file(s)) matches target release %s (%s)", htmlCount, version, matchedFile),
		}
	}

	detail := fmt.Sprintf("docs-portal HTML (%d file(s)) does not reference target release %s", htmlCount, version)
	if len(staleVersions) > 0 {
		detail = fmt.Sprintf("docs-portal HTML references stale version(s) [%s] instead of target %s", strings.Join(staleVersions, ", "), version)
	}
	return releasegate.PreflightCheck{
		Name:        checkDocsPortalHTML,
		Status:      releasegate.PreflightStatusFail,
		Detail:      detail,
		Remediation: fmt.Sprintf("Regenerate and publish the docs portal via %s for %s.", docsPortalDeployScript, version),
	}
}

func checkDocsGuidesRelativeLinks(repoRoot string) releasegate.PreflightCheck {
	relPath := filepath.FromSlash(docsGuidesReadmeRelPath)
	absPath := filepath.Join(repoRoot, relPath)

	data, err := fileutil.ReadFile(absPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return releasegate.PreflightCheck{
				Name:   checkDocsGuidesLinks,
				Status: releasegate.DocsParityStatusSkip,
				Detail: fmt.Sprintf("%s not present; skipping relative link check", docsGuidesReadmeRelPath),
			}
		}
		return releasegate.PreflightCheck{
			Name:        checkDocsGuidesLinks,
			Status:      releasegate.PreflightStatusFail,
			Detail:      fmt.Sprintf("unable to read %s: %v", docsGuidesReadmeRelPath, err),
			Remediation: fmt.Sprintf("Ensure %s is readable before cutting the release.", docsGuidesReadmeRelPath),
		}
	}

	baseDir := filepath.Dir(absPath)
	matches := markdownLinkTargetPattern.FindAllStringSubmatch(string(data), -1)
	checked := 0
	var broken []string

	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		rawTarget := strings.TrimSpace(match[1])
		if isExternalOrAnchorLink(rawTarget) {
			continue
		}
		cleanTarget := stripLinkFragmentAndQuery(rawTarget)
		if cleanTarget == "" {
			continue
		}
		checked++
		resolved := filepath.Join(baseDir, filepath.FromSlash(cleanTarget))
		if _, statErr := fileutil.Stat(resolved); statErr != nil {
			broken = append(broken, cleanTarget)
		}
	}

	if len(broken) > 0 {
		return releasegate.PreflightCheck{
			Name:        checkDocsGuidesLinks,
			Status:      releasegate.PreflightStatusFail,
			Detail:      fmt.Sprintf("found %d broken relative link(s) in %s: %s", len(broken), docsGuidesReadmeRelPath, strings.Join(broken, ", ")),
			Remediation: fmt.Sprintf("Fix or remove broken relative links in %s before cutting the release.", docsGuidesReadmeRelPath),
		}
	}

	return releasegate.PreflightCheck{
		Name:   checkDocsGuidesLinks,
		Status: releasegate.PreflightStatusPass,
		Detail: fmt.Sprintf("verified %d relative link(s) in %s", checked, docsGuidesReadmeRelPath),
	}
}

func isExternalOrAnchorLink(target string) bool {
	if target == "" || strings.HasPrefix(target, markdownAnchorPrefix) {
		return true
	}
	lower := strings.ToLower(target)
	return strings.HasPrefix(lower, httpSchemePrefix) ||
		strings.HasPrefix(lower, httpsSchemePrefix) ||
		strings.HasPrefix(lower, mailtoSchemePrefix)
}

func stripLinkFragmentAndQuery(target string) string {
	if idx := strings.Index(target, markdownAnchorPrefix); idx >= 0 {
		target = target[:idx]
	}
	if idx := strings.Index(target, markdownQuerySeparator); idx >= 0 {
		target = target[:idx]
	}
	return strings.TrimSpace(target)
}

func recomputePreflightSummary(report *releasegate.PreflightReport) {
	counts := make(map[string]int, 4)
	for _, chk := range report.Checks {
		counts[chk.Status]++
	}

	failCount := counts[releasegate.PreflightStatusFail]
	report.Passed = failCount == 0
	verdict := preflightVerdictPass
	if !report.Passed {
		verdict = preflightVerdictFail
	}

	parts := []string{
		fmt.Sprintf("Release pre-flight %s (%s): %d/%d checks passed", verdict, report.Version, counts[releasegate.PreflightStatusPass], len(report.Checks)),
	}
	if failCount > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failCount))
	}
	if warnCount := counts[releasegate.PreflightStatusWarn]; warnCount > 0 {
		parts = append(parts, fmt.Sprintf("%d warning(s)", warnCount))
	}
	if skipCount := counts[releasegate.DocsParityStatusSkip]; skipCount > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipCount))
	}
	report.Summary = strings.Join(parts, ", ")
}

func writePreflightReport(cmd *cobra.Command, report *releasegate.PreflightReport) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, report)
	}
	return cli.WriteOutput(cmd, []byte(releasegate.FormatPreflightReport(report)))
}
