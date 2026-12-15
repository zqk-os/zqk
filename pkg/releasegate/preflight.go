// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// PreflightStatusPass indicates a pre-flight check succeeded.
	PreflightStatusPass = "pass"
	// PreflightStatusWarn indicates a pre-flight check produced a non-blocking warning.
	PreflightStatusWarn = "warn"
	// PreflightStatusFail indicates a pre-flight check failed and blocks release.
	PreflightStatusFail = "fail"
	// PreflightStatusSkip indicates an optional pre-flight check was skipped.
	PreflightStatusSkip = "skip"

	gitStatusTimeout         = 30 * time.Second
	untrackedPorcelainPrefix = "?? "

	defaultSiblingWebsiteDirName = "zqkos-website"
	defaultWebsiteManifestFile   = "package.json"
	defaultSiblingHomebrewTapDir = "homebrew-tap"
	defaultHomebrewFormulaSubdir = "Formula"
	defaultHomebrewFormulaFile   = "zqk.rb"
	defaultDocsDirName           = "docs"
	defaultDocsIndexFile         = "index.html"
	internalKernelIDPatternRaw   = `\b(?:(?:BLI|PRI|GOAL|TDE|REQ|CRIT|MIL|EPC|TST|ADR|DEC|POL)-\d{15,}-[a-f0-9]{8}|CHA-\d{6,})\b`
)

var (
	preflightVersionPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	internalKernelIDPattern = regexp.MustCompile(internalKernelIDPatternRaw)

	allowedUntrackedRuntimeDirs = []string{
		paths.ProjectDataDir,
		".continue",
		".roo",
		".zed",
		".cursor",
		".claude",
		".agents",
		".agent",
	}
	allowedUntrackedRuntimeFiles = []string{
		".mcp.json",
		".aider.conf.yml",
		".cursorrules",
		"CLAUDE.md",
	}
)

// PreflightOptions configures the release pre-flight verification engine.
type PreflightOptions struct {
	ProjectRoot           string
	Version               string
	RequireCleanWorktree  bool
	AllowUntrackedRuntime bool
	// EvalDir overrides auto-discovery of persisted eval records (default: <ProjectRoot>/.zqk/eval).
	EvalDir string
	// EvalReportPath optionally points to a standalone JSON/YAML report emitted by `zqk eval parity` or `zqk eval reduce`.
	EvalReportPath string
	// CheckEvalParity explicitly opts into eval parity/reduce verification (emits skip if no eval artifacts exist).
	CheckEvalParity bool
	CheckGitStatus  func(root string) (clean bool, summary string, err error)
	CheckSkills     func(root string) (ok bool, summary string, err error)
}

// PreflightCheck records the outcome of a single pre-flight verification gate.
type PreflightCheck struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
}

// PreflightReport aggregates all release pre-flight check outcomes.
type PreflightReport struct {
	Version string           `json:"version"`
	Passed  bool             `json:"passed"`
	Checks  []PreflightCheck `json:"checks"`
	Summary string           `json:"summary"`
}

// ReleaseSurfaceDiscoveryOptions configures auto-discovery of sibling release parity surfaces
// relative to a repository root. Explicit paths always take precedence over auto-discovery.
type ReleaseSurfaceDiscoveryOptions struct {
	RepoRoot            string
	DocsPortalRoot      string
	WebsiteRoot         string
	HomebrewFormulaPath string
}

// DiscoveredReleaseSurfaces holds resolved paths and discovery metadata for release parity surfaces.
type DiscoveredReleaseSurfaces struct {
	DocsPortalRoot           string
	DocsPortalAutoDiscovered bool

	WebsiteRoot           string
	WebsiteAutoDiscovered bool
	WebsiteNote           string

	HomebrewFormulaPath    string
	HomebrewAutoDiscovered bool
	HomebrewNote           string
}

// DiscoverReleaseSurfaces resolves release parity surface paths relative to RepoRoot.
// Explicit DocsPortalRoot, WebsiteRoot, and HomebrewFormulaPath values always override auto-discovery.
// When omitted:
//   - DocsPortalRoot checks <repo>/docs/index.html and uses <repo>/docs if present.
//   - WebsiteRoot checks ../zqkos-website (requiring package.json to be present).
//   - HomebrewFormulaPath checks ../homebrew-tap/Formula/zqk.rb (requiring a regular file).
func DiscoverReleaseSurfaces(opts ReleaseSurfaceDiscoveryOptions) DiscoveredReleaseSurfaces {
	res := DiscoveredReleaseSurfaces{
		DocsPortalRoot:      strings.TrimSpace(opts.DocsPortalRoot),
		WebsiteRoot:         strings.TrimSpace(opts.WebsiteRoot),
		HomebrewFormulaPath: strings.TrimSpace(opts.HomebrewFormulaPath),
	}

	repoRoot := strings.TrimSpace(opts.RepoRoot)
	if repoRoot == "" {
		return res
	}

	absRepoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		absRepoRoot = repoRoot
	}
	parentDir := filepath.Dir(absRepoRoot)

	if res.DocsPortalRoot == "" {
		docsDir := filepath.Join(absRepoRoot, defaultDocsDirName)
		docsIndex := filepath.Join(docsDir, defaultDocsIndexFile)
		if info, statErr := fileutil.Stat(docsIndex); statErr == nil && !info.IsDir() {
			res.DocsPortalRoot = docsDir
			res.DocsPortalAutoDiscovered = true
		}
	}

	if res.WebsiteRoot == "" {
		websiteCandidate := filepath.Join(parentDir, defaultSiblingWebsiteDirName)
		manifestPath := filepath.Join(websiteCandidate, defaultWebsiteManifestFile)
		dirInfo, dirErr := fileutil.Stat(websiteCandidate)
		pkgInfo, pkgErr := fileutil.Stat(manifestPath)
		if dirErr == nil && dirInfo.IsDir() && pkgErr == nil && !pkgInfo.IsDir() {
			res.WebsiteRoot = websiteCandidate
			res.WebsiteAutoDiscovered = true
		} else {
			res.WebsiteNote = fmt.Sprintf("auto-discovery did not find sibling website repo at %s (expected directory containing %s); skipping website version parity check", websiteCandidate, defaultWebsiteManifestFile)
		}
	}

	if res.HomebrewFormulaPath == "" {
		formulaCandidate := filepath.Join(parentDir, defaultSiblingHomebrewTapDir, defaultHomebrewFormulaSubdir, defaultHomebrewFormulaFile)
		if info, statErr := fileutil.Stat(formulaCandidate); statErr == nil && !info.IsDir() {
			res.HomebrewFormulaPath = formulaCandidate
			res.HomebrewAutoDiscovered = true
		} else {
			res.HomebrewNote = fmt.Sprintf("auto-discovery did not find local Homebrew formula at %s; skipping homebrew formula parity check", formulaCandidate)
		}
	}

	return res
}

// RunPreflight executes all release pre-flight verification gates for a target release version.
// Invalid version formats fail closed immediately with a non-nil error and a failing report.
func RunPreflight(opts PreflightOptions) (*PreflightReport, error) {
	if err := strutil.ErrorOnBlank(opts.ProjectRoot, "project root cannot be blank"); err != nil {
		return nil, err
	}

	version := strings.TrimSpace(opts.Version)
	report := &PreflightReport{
		Version: version,
		Checks:  make([]PreflightCheck, 0, 5),
	}

	// 1. Version Format (fail closed if invalid)
	if !preflightVersionPattern.MatchString(version) {
		report.Checks = append(report.Checks, PreflightCheck{
			Name:        "version_format",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("version %q does not match vMAJOR.MINOR.PATCH", version),
			Remediation: "Provide a semantic release version tag formatted as vMAJOR.MINOR.PATCH (for example, v0.11.6).",
		})
		finalizePreflightReport(report)
		return report, fmt.Errorf("invalid release version %q: must match vMAJOR.MINOR.PATCH", version)
	}
	report.Checks = append(report.Checks, PreflightCheck{
		Name:   "version_format",
		Status: PreflightStatusPass,
		Detail: fmt.Sprintf("version %s matches vMAJOR.MINOR.PATCH", version),
	})

	// 2. Release Notes Presence
	relNotesPath := filepath.Join("docs", "releases", version+".md")
	absNotesPath := filepath.Join(opts.ProjectRoot, relNotesPath)
	notesContent, notesCheck := checkReleaseNotesPresence(absNotesPath, relNotesPath, version)
	report.Checks = append(report.Checks, notesCheck)

	// 3. Public Docs Hygiene (Zero Internal Nanos-Hex IDs)
	report.Checks = append(report.Checks, checkPublicDocsHygiene(notesContent, notesCheck.Status == PreflightStatusPass, relNotesPath))

	// 4. Skill Seals Check
	skillChecker := opts.CheckSkills
	if skillChecker == nil {
		skillChecker = defaultCheckSkills
	}
	report.Checks = append(report.Checks, runSkillSealsCheck(opts.ProjectRoot, skillChecker))

	// 5. Clean Worktree Check
	gitChecker := opts.CheckGitStatus
	if gitChecker == nil {
		allowUntrackedRuntime := opts.AllowUntrackedRuntime
		gitChecker = func(root string) (bool, string, error) {
			return defaultCheckGitStatusWithOptions(root, allowUntrackedRuntime)
		}
	}
	report.Checks = append(report.Checks, runCleanWorktreeCheck(opts.ProjectRoot, opts.RequireCleanWorktree, gitChecker))

	// 6. Eval Parity & Skill Reduction Gate (auto-discovered when .zqk/eval artifacts exist, or explicitly opted in)
	if evalChk, includeEval := VerifyEvalParityAndReductions(EvalParityOptions{
		ProjectRoot:    opts.ProjectRoot,
		EvalDir:        opts.EvalDir,
		EvalReportPath: opts.EvalReportPath,
		Required:       opts.CheckEvalParity,
	}); includeEval {
		report.Checks = append(report.Checks, evalChk)
	}

	finalizePreflightReport(report)
	return report, nil
}

// FormatPreflightReport renders a deterministic, human-readable terminal report.
func FormatPreflightReport(r *PreflightReport) string {
	if r == nil {
		return "Release Pre-Flight Report: <nil>\n"
	}

	verdict := "PASS"
	if !r.Passed {
		verdict = "FAIL"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Release Pre-Flight Report (%s)\n", r.Version)
	fmt.Fprintf(&b, "Status: %s\n", verdict)
	fmt.Fprintf(&b, "Summary: %s\n", r.Summary)

	if len(r.Checks) > 0 {
		b.WriteString("\n")
		for _, chk := range r.Checks {
			tag := strings.ToUpper(chk.Status)
			if tag == "" {
				tag = "UNKNOWN"
			}
			fmt.Fprintf(&b, "  [%s] %s: %s\n", tag, chk.Name, chk.Detail)
			if strings.TrimSpace(chk.Remediation) != "" {
				fmt.Fprintf(&b, "         Remediation: %s\n", chk.Remediation)
			}
		}
	}

	return b.String()
}

func checkReleaseNotesPresence(absPath, relPath, version string) (string, PreflightCheck) {
	data, err := fileutil.ReadFile(absPath)
	if err != nil {
		return "", PreflightCheck{
			Name:        "release_notes_presence",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("release notes missing or unreadable at %s: %v", relPath, err),
			Remediation: fmt.Sprintf("Create non-empty release notes at %s before releasing %s.", relPath, version),
		}
	}

	content := string(data)
	if strings.TrimSpace(content) == "" {
		return "", PreflightCheck{
			Name:        "release_notes_presence",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("release notes file %s is empty", relPath),
			Remediation: fmt.Sprintf("Populate %s with release highlights and upgrade notes before releasing %s.", relPath, version),
		}
	}

	return content, PreflightCheck{
		Name:   "release_notes_presence",
		Status: PreflightStatusPass,
		Detail: fmt.Sprintf("found %s (%d bytes)", relPath, len(data)),
	}
}

func checkPublicDocsHygiene(content string, notesPresent bool, relPath string) PreflightCheck {
	if !notesPresent {
		return PreflightCheck{
			Name:        "public_docs_hygiene",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("cannot scan %s for leaked kernel IDs because release notes are missing or empty", relPath),
			Remediation: fmt.Sprintf("Create %s without internal nanos-hex kernel IDs.", relPath),
		}
	}

	var findings []string
	lines := strings.Split(content, "\n")
	for idx, line := range lines {
		matches := internalKernelIDPattern.FindAllString(line, -1)
		for _, token := range matches {
			findings = append(findings, fmt.Sprintf("line %d: %s", idx+1, token))
		}
	}

	if len(findings) > 0 {
		return PreflightCheck{
			Name:        "public_docs_hygiene",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("detected %d leaked internal kernel ID(s) in %s (%s)", len(findings), relPath, strings.Join(findings, ", ")),
			Remediation: fmt.Sprintf("Remove all internal nanos-hex kernel IDs from %s before publishing.", relPath),
		}
	}

	return PreflightCheck{
		Name:   "public_docs_hygiene",
		Status: PreflightStatusPass,
		Detail: fmt.Sprintf("zero internal kernel IDs found in %s", relPath),
	}
}

func runSkillSealsCheck(root string, checker func(string) (bool, string, error)) PreflightCheck {
	ok, summary, err := checker(root)
	if err != nil {
		return PreflightCheck{
			Name:        "skill_seals",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("skill seal verification error: %v", err),
			Remediation: fmt.Sprintf("Inspect workspace skills and verify seals with %s.", paths.CLIUsage("system", "verify-skills")),
		}
	}
	if !ok {
		detail := strings.TrimSpace(summary)
		if detail == "" {
			detail = "one or more workspace skill seals failed verification"
		}
		return PreflightCheck{
			Name:        "skill_seals",
			Status:      PreflightStatusFail,
			Detail:      detail,
			Remediation: fmt.Sprintf("Re-seal modified skills with %s before releasing.", paths.CLIUsage("system", "seal-skills")),
		}
	}

	detail := strings.TrimSpace(summary)
	if detail == "" {
		detail = "all workspace skill seals verified"
	}
	return PreflightCheck{
		Name:   "skill_seals",
		Status: PreflightStatusPass,
		Detail: detail,
	}
}

func runCleanWorktreeCheck(root string, required bool, checker func(string) (bool, string, error)) PreflightCheck {
	if !required {
		return PreflightCheck{
			Name:   "clean_worktree",
			Status: PreflightStatusPass,
			Detail: "clean worktree check skipped (not required)",
		}
	}

	clean, summary, err := checker(root)
	if err != nil {
		return PreflightCheck{
			Name:        "clean_worktree",
			Status:      PreflightStatusFail,
			Detail:      fmt.Sprintf("git status check failed: %v", err),
			Remediation: "Ensure the project root is a valid git repository and retry.",
		}
	}
	if !clean {
		detail := strings.TrimSpace(summary)
		if detail == "" {
			detail = "git worktree contains uncommitted changes"
		}
		return PreflightCheck{
			Name:        "clean_worktree",
			Status:      PreflightStatusFail,
			Detail:      detail,
			Remediation: "Commit, stash, or discard uncommitted changes before cutting a release.",
		}
	}

	detail := strings.TrimSpace(summary)
	if detail == "" {
		detail = "git worktree is clean"
	}
	return PreflightCheck{
		Name:   "clean_worktree",
		Status: PreflightStatusPass,
		Detail: detail,
	}
}

func finalizePreflightReport(report *PreflightReport) {
	passCount := 0
	warnCount := 0
	failCount := 0
	skipCount := 0
	for _, chk := range report.Checks {
		switch chk.Status {
		case PreflightStatusPass:
			passCount++
		case PreflightStatusWarn:
			warnCount++
		case PreflightStatusFail:
			failCount++
		case PreflightStatusSkip:
			skipCount++
		}
	}

	report.Passed = failCount == 0
	verdict := "PASS"
	if !report.Passed {
		verdict = "FAIL"
	}

	summary := fmt.Sprintf("Release pre-flight %s (%s): %d/%d checks passed", verdict, report.Version, passCount, len(report.Checks))
	if failCount > 0 {
		summary += fmt.Sprintf(", %d failed", failCount)
	}
	if warnCount > 0 {
		summary += fmt.Sprintf(", %d warning(s)", warnCount)
	}
	if skipCount > 0 {
		summary += fmt.Sprintf(", %d skipped", skipCount)
	}
	report.Summary = summary
}

func defaultCheckSkills(root string) (bool, string, error) {
	skillRoots := []string{
		filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir),
		filepath.Join(root, ".agent", "skills"),
		filepath.Join(root, "skills"),
	}

	verified := 0
	var failures []string

	for _, dir := range skillRoots {
		entries, err := fileutil.ReadDir(dir)
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return false, "", fmt.Errorf("read skill directory %s: %w", dir, err)
		}

		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
			data, err := fileutil.ReadFile(skillPath)
			if err != nil {
				if fileutil.IsNotExist(err) {
					continue
				}
				return false, "", fmt.Errorf("read skill file %s: %w", skillPath, err)
			}

			res := skill.VerifySeal(string(data))
			if !res.Valid {
				rel, relErr := filepath.Rel(root, skillPath)
				if relErr != nil {
					rel = skillPath
				}
				failures = append(failures, fmt.Sprintf("%s (%s)", rel, res.Error))
				continue
			}
			verified++
		}
	}

	if len(failures) > 0 {
		return false, fmt.Sprintf("%d invalid skill seal(s): %s", len(failures), strings.Join(failures, "; ")), nil
	}
	if verified == 0 {
		return true, "no workspace skill files found to verify", nil
	}
	return true, fmt.Sprintf("verified %d workspace skill seal(s)", verified), nil
}

func defaultCheckGitStatus(root string) (bool, string, error) {
	return defaultCheckGitStatusWithOptions(root, false)
}

func defaultCheckGitStatusWithOptions(root string, allowUntrackedRuntime bool) (bool, string, error) {
	cmd, cancel := execwrap.CommandWithTimeout(context.Background(), gitStatusTimeout, "git", "-C", root, "status", "--porcelain")
	defer cancel()

	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return false, "", errors.New(msg)
	}

	clean, summary := evaluatePorcelainStatus(stdout, allowUntrackedRuntime)
	return clean, summary, nil
}

func evaluatePorcelainStatus(stdout string, allowUntrackedRuntime bool) (bool, string) {
	rawLines := strings.Split(stdout, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, rawLine := range rawLines {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}

	if len(lines) == 0 {
		return true, "git worktree is clean"
	}
	if !allowUntrackedRuntime {
		return false, fmt.Sprintf("worktree dirty (%d modified/untracked path(s))", len(lines))
	}

	ignoredRuntime := 0
	blocking := 0
	for _, line := range lines {
		if isAllowedUntrackedRuntimePorcelainLine(line) {
			ignoredRuntime++
			continue
		}
		blocking++
	}

	if blocking > 0 {
		if ignoredRuntime > 0 {
			return false, fmt.Sprintf("worktree dirty (%d blocking modified/untracked path(s); ignored %d untracked runtime path(s))", blocking, ignoredRuntime)
		}
		return false, fmt.Sprintf("worktree dirty (%d modified/untracked path(s))", blocking)
	}

	return true, fmt.Sprintf("git worktree is clean (ignored %d untracked runtime path(s))", ignoredRuntime)
}

func isAllowedUntrackedRuntimePorcelainLine(line string) bool {
	if !strings.HasPrefix(line, untrackedPorcelainPrefix) {
		return false
	}

	rawPath := strings.TrimSpace(strings.TrimPrefix(line, untrackedPorcelainPrefix))
	if rawPath == "" {
		return false
	}
	if len(rawPath) >= 2 && rawPath[0] == '"' && rawPath[len(rawPath)-1] == '"' {
		if unquoted, err := strconv.Unquote(rawPath); err == nil {
			rawPath = unquoted
		}
	}

	normPath := filepath.ToSlash(rawPath)
	for _, allowedFile := range allowedUntrackedRuntimeFiles {
		if normPath == allowedFile {
			return true
		}
	}
	for _, allowedDir := range allowedUntrackedRuntimeDirs {
		if normPath == allowedDir || strings.HasPrefix(normPath, allowedDir+"/") {
			return true
		}
	}

	return false
}
