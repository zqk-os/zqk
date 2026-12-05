// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DocsParityStatusPass indicates a documentation parity check succeeded.
	DocsParityStatusPass = "pass"
	// DocsParityStatusWarn indicates a documentation parity check produced a non-blocking warning.
	DocsParityStatusWarn = "warn"
	// DocsParityStatusFail indicates a documentation parity check failed and blocks release.
	DocsParityStatusFail = "fail"
	// DocsParityStatusSkip indicates an optional documentation parity check was skipped.
	DocsParityStatusSkip = "skip"

	docsParityCheckReleaseNotesPresent       = "release_notes_present"
	docsParityCheckReleaseNotesNoInternalIDs = "release_notes_no_internal_ids"
	docsParityCheckDocsPortalScriptPresent   = "docs_portal_script_present"
	docsParityCheckWebsiteVersionParity      = "website_version_parity"
	docsParityCheckHomebrewFormulaParity     = "homebrew_formula_parity"

	docsParityTotalChecks          = 5
	docsParityHomebrewMinChecksums = 4

	docsParityVerdictPass          = "PASS"
	docsParityVerdictFail          = "FAIL"
	docsParityStatusUnknown        = "UNKNOWN"
	docsParityReleaseDirRel        = "docs/releases"
	docsParityPortalScript         = "scripts/open-core/docs-portal/deploy-docs-portal.sh"
	docsParityHomebrewUpdateScript = "scripts/open-core/update-homebrew-formula.sh"
	docsParityDefaultWebFile       = "src/App.tsx"
)

var (
	docsParityVersionPattern       = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	docsParitySemVerTokenRegex     = regexp.MustCompile(`\bv\d+\.\d+\.\d+\b`)
	docsParityInternalIDPattern    = regexp.MustCompile(`\b(?:PRI|BLI|REQ|CRIT|TDE|ATK)-\d+-[0-9a-f]+\b`)
	docsParityHomebrewVersionRegex = regexp.MustCompile(`(?m)^\s*version\s+"([^"]+)"`)
	docsParityHomebrewSHA256Regex  = regexp.MustCompile(`(?m)^\s*sha256\s+"([0-9a-fA-F]{64})"`)
)

// DocsParityOptions configures release documentation, docs-portal, website, and Homebrew parity verification.
type DocsParityOptions struct {
	RepoRoot            string
	Version             string
	WebsiteRoot         string
	WebsiteVersionFile  string
	HomebrewFormulaPath string
}

// DocsParityCheck records the outcome of a single documentation parity verification gate.
type DocsParityCheck struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
}

// DocsParityReport aggregates all release documentation and website parity check outcomes.
type DocsParityReport struct {
	Version   string            `json:"version"`
	Passed    bool              `json:"passed"`
	PassCount int               `json:"pass_count"`
	WarnCount int               `json:"warn_count"`
	FailCount int               `json:"fail_count"`
	SkipCount int               `json:"skip_count"`
	Checks    []DocsParityCheck `json:"checks"`
	Summary   string            `json:"summary"`
}

// VerifyReleaseDocsParity verifies release notes presence, public hygiene, docs-portal script
// availability, and optional website version parity before cutting a release tag.
func VerifyReleaseDocsParity(opts DocsParityOptions) (*DocsParityReport, error) {
	if err := strutil.ErrorOnBlank(opts.RepoRoot, "repository root cannot be blank"); err != nil {
		return nil, err
	}

	version := strings.TrimSpace(opts.Version)
	if !docsParityVersionPattern.MatchString(version) {
		return nil, fmt.Errorf("invalid release version %q: must match vMAJOR.MINOR.PATCH", version)
	}

	report := &DocsParityReport{
		Version: version,
		Checks:  make([]DocsParityCheck, 0, docsParityTotalChecks),
	}

	// 1. Release notes presence and version reference.
	relNotesPath := filepath.Join(filepath.FromSlash(docsParityReleaseDirRel), version+".md")
	absNotesPath := filepath.Join(opts.RepoRoot, relNotesPath)
	notesContent, hasNotesContent, notesCheck := checkDocsParityReleaseNotesPresent(absNotesPath, relNotesPath, version)
	report.Checks = append(report.Checks, notesCheck)

	// 2. Release notes zero internal kernel IDs.
	report.Checks = append(report.Checks, checkDocsParityNoInternalIDs(notesContent, hasNotesContent, relNotesPath))

	// 3. Docs-portal deployment script availability.
	portalScriptRel := filepath.FromSlash(docsParityPortalScript)
	portalScriptAbs := filepath.Join(opts.RepoRoot, portalScriptRel)
	report.Checks = append(report.Checks, checkDocsPortalScriptPresent(portalScriptAbs, portalScriptRel))

	// 4. Optional website version parity.
	report.Checks = append(report.Checks, checkWebsiteVersionParity(opts.WebsiteRoot, opts.WebsiteVersionFile, version))

	// 5. Optional Homebrew Tap formula version and checksum parity.
	report.Checks = append(report.Checks, checkHomebrewFormulaParity(opts.HomebrewFormulaPath, version))

	finalizeDocsParityReport(report)
	return report, nil
}

// FormatDocsParityReport renders a deterministic, human-readable documentation parity report.
func FormatDocsParityReport(report *DocsParityReport) string {
	if report == nil {
		return "Release Docs Parity Report: <nil>\n"
	}

	verdict := docsParityVerdictPass
	if !report.Passed {
		verdict = docsParityVerdictFail
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Release Docs Parity Report (%s)\n", report.Version)
	fmt.Fprintf(&b, "Status: %s\n", verdict)
	fmt.Fprintf(&b, "Summary: %s\n", report.Summary)

	if len(report.Checks) > 0 {
		b.WriteString("\n")
		for _, chk := range report.Checks {
			tag := strings.ToUpper(strings.TrimSpace(chk.Status))
			if tag == "" {
				tag = docsParityStatusUnknown
			}
			fmt.Fprintf(&b, "  [%s] %s: %s\n", tag, chk.Name, chk.Detail)
			if strings.TrimSpace(chk.Remediation) != "" {
				fmt.Fprintf(&b, "         Remediation: %s\n", chk.Remediation)
			}
		}
	}

	return b.String()
}

func checkDocsParityReleaseNotesPresent(absPath, relPath, version string) (string, bool, DocsParityCheck) {
	data, err := fileutil.ReadFile(absPath)
	if err != nil {
		return "", false, DocsParityCheck{
			Name:        docsParityCheckReleaseNotesPresent,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("release notes missing or unreadable at %s: %v", relPath, err),
			Remediation: fmt.Sprintf("Create non-empty release notes at %s referencing %s before cutting the release.", relPath, version),
		}
	}

	content := string(data)
	if strings.TrimSpace(content) == "" {
		return "", false, DocsParityCheck{
			Name:        docsParityCheckReleaseNotesPresent,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("release notes file %s is empty", relPath),
			Remediation: fmt.Sprintf("Populate %s with release highlights referencing %s before cutting the release.", relPath, version),
		}
	}

	if !containsSemVerToken(content, version) {
		return content, true, DocsParityCheck{
			Name:        docsParityCheckReleaseNotesPresent,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("release notes file %s does not reference target version %s", relPath, version),
			Remediation: fmt.Sprintf("Add an explicit heading or reference to %s in %s.", version, relPath),
		}
	}

	return content, true, DocsParityCheck{
		Name:   docsParityCheckReleaseNotesPresent,
		Status: DocsParityStatusPass,
		Detail: fmt.Sprintf("found %s (%d bytes) referencing %s", relPath, len(data), version),
	}
}

func checkDocsParityNoInternalIDs(content string, hasContent bool, relPath string) DocsParityCheck {
	if !hasContent {
		return DocsParityCheck{
			Name:        docsParityCheckReleaseNotesNoInternalIDs,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("cannot scan %s for internal kernel IDs because release notes are missing or empty", relPath),
			Remediation: fmt.Sprintf("Create %s without internal nanos-hex kernel IDs.", relPath),
		}
	}

	var findings []string
	lines := strings.Split(content, "\n")
	for idx, line := range lines {
		matches := docsParityInternalIDPattern.FindAllString(line, -1)
		for _, token := range matches {
			findings = append(findings, fmt.Sprintf("line %d: %s", idx+1, token))
		}
	}

	if len(findings) > 0 {
		return DocsParityCheck{
			Name:        docsParityCheckReleaseNotesNoInternalIDs,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("detected %d leaked internal kernel ID(s) in %s (%s)", len(findings), relPath, strings.Join(findings, ", ")),
			Remediation: fmt.Sprintf("Remove all internal nanos-hex kernel IDs from %s before publishing.", relPath),
		}
	}

	return DocsParityCheck{
		Name:   docsParityCheckReleaseNotesNoInternalIDs,
		Status: DocsParityStatusPass,
		Detail: fmt.Sprintf("zero internal kernel IDs found in %s", relPath),
	}
}

func checkDocsPortalScriptPresent(absPath, relPath string) DocsParityCheck {
	info, err := fileutil.Stat(absPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return DocsParityCheck{
				Name:        docsParityCheckDocsPortalScriptPresent,
				Status:      DocsParityStatusWarn,
				Detail:      fmt.Sprintf("docs-portal deployment script not found at %s", relPath),
				Remediation: fmt.Sprintf("Ensure %s is present to regenerate and deploy docs.zqk.dev on release.", relPath),
			}
		}
		return DocsParityCheck{
			Name:        docsParityCheckDocsPortalScriptPresent,
			Status:      DocsParityStatusWarn,
			Detail:      fmt.Sprintf("unable to stat docs-portal script at %s: %v", relPath, err),
			Remediation: fmt.Sprintf("Verify filesystem permissions for %s.", relPath),
		}
	}

	if info.IsDir() {
		return DocsParityCheck{
			Name:        docsParityCheckDocsPortalScriptPresent,
			Status:      DocsParityStatusWarn,
			Detail:      fmt.Sprintf("expected docs-portal script file at %s, found directory", relPath),
			Remediation: fmt.Sprintf("Replace directory %s with the executable docs-portal deploy script.", relPath),
		}
	}

	return DocsParityCheck{
		Name:   docsParityCheckDocsPortalScriptPresent,
		Status: DocsParityStatusPass,
		Detail: fmt.Sprintf("found docs-portal deployment script at %s", relPath),
	}
}

func checkWebsiteVersionParity(websiteRoot, websiteVersionFile, version string) DocsParityCheck {
	trimmedRoot := strings.TrimSpace(websiteRoot)
	if trimmedRoot == "" {
		return DocsParityCheck{
			Name:   docsParityCheckWebsiteVersionParity,
			Status: DocsParityStatusSkip,
			Detail: "website root not configured; skipping website version parity check",
		}
	}

	relFile := strings.TrimSpace(websiteVersionFile)
	if relFile == "" {
		relFile = filepath.FromSlash(docsParityDefaultWebFile)
	}
	absFile := filepath.Join(trimmedRoot, relFile)

	data, err := fileutil.ReadFile(absFile)
	if err != nil {
		return DocsParityCheck{
			Name:        docsParityCheckWebsiteVersionParity,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("website version file missing or unreadable at %s: %v", relFile, err),
			Remediation: fmt.Sprintf("Verify WebsiteRoot and ensure %s exists and references %s.", relFile, version),
		}
	}

	content := string(data)
	foundVersions := extractUniqueSemVerTokens(content)
	for _, v := range foundVersions {
		if v == version {
			return DocsParityCheck{
				Name:   docsParityCheckWebsiteVersionParity,
				Status: DocsParityStatusPass,
				Detail: fmt.Sprintf("website file %s matches target release %s", relFile, version),
			}
		}
	}

	detail := fmt.Sprintf("website file %s does not reference target release %s", relFile, version)
	if len(foundVersions) > 0 {
		detail = fmt.Sprintf("website file %s references stale version(s) [%s] instead of target %s", relFile, strings.Join(foundVersions, ", "), version)
	}

	return DocsParityCheck{
		Name:        docsParityCheckWebsiteVersionParity,
		Status:      DocsParityStatusFail,
		Detail:      detail,
		Remediation: fmt.Sprintf("Update %s in website root to reference %s before cutting the release tag.", relFile, version),
	}
}

func checkHomebrewFormulaParity(formulaPath, version string) DocsParityCheck {
	trimmedPath := strings.TrimSpace(formulaPath)
	if trimmedPath == "" {
		return DocsParityCheck{
			Name:   docsParityCheckHomebrewFormulaParity,
			Status: DocsParityStatusSkip,
			Detail: "homebrew formula parity skipped (no HomebrewFormulaPath configured)",
		}
	}

	remediation := fmt.Sprintf("Run %s %s <checksums_file>", docsParityHomebrewUpdateScript, version)

	data, err := fileutil.ReadFile(trimmedPath)
	if err != nil {
		return DocsParityCheck{
			Name:        docsParityCheckHomebrewFormulaParity,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("homebrew formula missing or unreadable at %s: %v", trimmedPath, err),
			Remediation: remediation,
		}
	}

	content := string(data)
	expected := strings.TrimPrefix(version, "v")

	verMatch := docsParityHomebrewVersionRegex.FindStringSubmatch(content)
	if len(verMatch) < 2 {
		return DocsParityCheck{
			Name:        docsParityCheckHomebrewFormulaParity,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("homebrew formula %s is missing a version declaration (expected %q)", trimmedPath, expected),
			Remediation: remediation,
		}
	}

	foundVersion := verMatch[1]
	if foundVersion != expected {
		return DocsParityCheck{
			Name:        docsParityCheckHomebrewFormulaParity,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("homebrew formula %s declares version %q, expected %q", trimmedPath, foundVersion, expected),
			Remediation: remediation,
		}
	}

	shaMatches := docsParityHomebrewSHA256Regex.FindAllStringSubmatch(content, -1)
	if len(shaMatches) < docsParityHomebrewMinChecksums {
		return DocsParityCheck{
			Name:        docsParityCheckHomebrewFormulaParity,
			Status:      DocsParityStatusFail,
			Detail:      fmt.Sprintf("homebrew formula %s has %d valid 64-hex sha256 checksum(s), expected at least %d (darwin_arm64, darwin_amd64, linux_arm64, linux_amd64)", trimmedPath, len(shaMatches), docsParityHomebrewMinChecksums),
			Remediation: remediation,
		}
	}

	return DocsParityCheck{
		Name:   docsParityCheckHomebrewFormulaParity,
		Status: DocsParityStatusPass,
		Detail: fmt.Sprintf("homebrew formula %s matches version %s with %d valid sha256 checksums", trimmedPath, expected, len(shaMatches)),
	}
}

func finalizeDocsParityReport(report *DocsParityReport) {
	report.PassCount = 0
	report.WarnCount = 0
	report.FailCount = 0
	report.SkipCount = 0

	for _, chk := range report.Checks {
		switch chk.Status {
		case DocsParityStatusPass:
			report.PassCount++
		case DocsParityStatusWarn:
			report.WarnCount++
		case DocsParityStatusFail:
			report.FailCount++
		case DocsParityStatusSkip:
			report.SkipCount++
		}
	}

	report.Passed = report.FailCount == 0

	verdict := docsParityVerdictPass
	if !report.Passed {
		verdict = docsParityVerdictFail
	}

	summary := fmt.Sprintf("Release docs parity %s (%s): %d/%d passed", verdict, report.Version, report.PassCount, len(report.Checks))
	if report.FailCount > 0 {
		summary += fmt.Sprintf(", %d failed", report.FailCount)
	}
	if report.WarnCount > 0 {
		summary += fmt.Sprintf(", %d warning(s)", report.WarnCount)
	}
	if report.SkipCount > 0 {
		summary += fmt.Sprintf(", %d skipped", report.SkipCount)
	}
	report.Summary = summary
}

func containsSemVerToken(content, version string) bool {
	for _, token := range docsParitySemVerTokenRegex.FindAllString(content, -1) {
		if token == version {
			return true
		}
	}
	return false
}

func extractUniqueSemVerTokens(content string) []string {
	matches := docsParitySemVerTokenRegex.FindAllString(content, -1)
	seen := make(map[string]struct{}, len(matches))
	unique := make([]string, 0, len(matches))
	for _, token := range matches {
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		unique = append(unique, token)
	}
	return unique
}
