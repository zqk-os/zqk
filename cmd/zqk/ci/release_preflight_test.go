// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package ci

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/releasegate"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writePreflightFixtureNotes(t *testing.T, repo, version, content string) string {
	t.Helper()
	notesDir := filepath.Join(repo, "docs", "releases")
	require.NoError(t, fileutil.MkdirAll(notesDir, paths.DirPerm755))
	notesPath := filepath.Join(notesDir, version+".md")
	require.NoError(t, fileutil.WriteFile(notesPath, []byte(content), paths.FilePerm644))
	return notesPath
}

func commitAllFixtureChanges(t *testing.T, repo, msg string) {
	t.Helper()
	for _, args := range [][]string{
		{"add", "-A"},
		{"commit", "-q", "-m", msg},
	} {
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), string(out))
	}
}

func executeReleasePreflight(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewCICmd()
	fullArgs := append([]string{"release-preflight"}, args...)
	cmd.SetArgs(fullArgs)
	stdout := bytes.NewBuffer(nil)
	stderr := bytes.NewBuffer(nil)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), stdout))
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestCICmd_ReleasePreflight_PassHumanJSONAndYAML(t *testing.T) {
	repo, _ := setupTestGitRepo(t)
	t.Setenv("ZQK_PROJECT_ROOT", repo)

	validNotes := strings.Join([]string{
		"# Release v0.11.6",
		"",
		"## Highlights",
		"- Automated release pre-flight verification CLI.",
	}, "\n")
	writePreflightFixtureNotes(t, repo, "v0.11.6", validNotes)
	commitAllFixtureChanges(t, repo, "add release notes for v0.11.6")

	// Human output
	humanOut, err := executeReleasePreflight(t, "--version", "v0.11.6")
	require.NoError(t, err)
	assert.Contains(t, humanOut, "Release Pre-Flight Report (v0.11.6)")
	assert.Contains(t, humanOut, "Status: PASS")
	assert.Contains(t, humanOut, "[PASS] release_notes_presence")
	assert.Contains(t, humanOut, "[PASS] public_docs_hygiene")
	assert.Contains(t, humanOut, "[PASS] clean_worktree")

	// JSON output
	jsonOut, err := executeReleasePreflight(t, "--version", "v0.11.6", "-f", "json")
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, "v0.11.6", report.Version)
	assert.True(t, report.Passed)
	assert.Len(t, report.Checks, 5)

	// YAML output
	yamlOut, err := executeReleasePreflight(t, "--version", "v0.11.6", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "version: v0.11.6")
	assert.Contains(t, yamlOut, "passed: true")
}

func TestCICmd_ReleasePreflight_RepoRootAndSkipGit(t *testing.T) {
	t.Parallel()

	// Non-git directory fixture using --repo-root and --skip-git
	fixtureRoot := t.TempDir()
	writePreflightFixtureNotes(t, fixtureRoot, "v0.11.6", "# Release v0.11.6\n\n- Clean release notes.\n")

	// Without --skip-git, non-git dir fails clean_worktree check
	_, err := executeReleasePreflight(t, "--version", "v0.11.6", "--repo-root", fixtureRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	// With --skip-git, passes offline
	out, err := executeReleasePreflight(t, "--version", "v0.11.6", "--repo-root", fixtureRoot, "--skip-git", "-f", "json")
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.True(t, report.Passed)
}

func TestCICmd_ReleasePreflight_MissingReleaseNotesFailsNonZero(t *testing.T) {
	t.Parallel()

	fixtureRoot := t.TempDir()
	out, err := executeReleasePreflight(t, "--version", "v0.11.6", "--repo-root", fixtureRoot, "--skip-git", "-f", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.False(t, report.Passed)

	foundMissingNotes := false
	for _, chk := range report.Checks {
		if chk.Name == "release_notes_presence" && chk.Status == releasegate.PreflightStatusFail {
			foundMissingNotes = true
		}
	}
	assert.True(t, foundMissingNotes, "expected release_notes_presence failure in report")
}

func TestCICmd_ReleasePreflight_LeakedNanosHexIDFailsNonZero(t *testing.T) {
	t.Parallel()

	fixtureRoot := t.TempDir()
	leakedNotes := strings.Join([]string{
		"# Release v0.11.6",
		"",
		"- Delivered BLI-1796443751835266000-7a25d202 in PRI-1796443736252064000-44ce9ad2.",
	}, "\n")
	writePreflightFixtureNotes(t, fixtureRoot, "v0.11.6", leakedNotes)

	out, err := executeReleasePreflight(t, "--version", "v0.11.6", "--repo-root", fixtureRoot, "--skip-git")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")
	assert.Contains(t, out, "Status: FAIL")
	assert.Contains(t, out, "[FAIL] public_docs_hygiene")
}

func TestCICmd_ReleasePreflight_InvalidVersionNegativeBoundary(t *testing.T) {
	t.Parallel()

	fixtureRoot := t.TempDir()
	invalidVersions := []string{"", "0.11.6", "v0.11", "v0.11.6-rc.1", "invalid"}

	for _, ver := range invalidVersions {
		ver := ver
		t.Run("version_"+ver, func(t *testing.T) {
			t.Parallel()
			out, err := executeReleasePreflight(t, "--version", ver, "--repo-root", fixtureRoot, "--skip-git", "-f", "json")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid release version")

			var report releasegate.PreflightReport
			require.NoError(t, json.Unmarshal([]byte(out), &report))
			assert.False(t, report.Passed)
			require.NotEmpty(t, report.Checks)
			assert.Equal(t, "version_format", report.Checks[0].Name)
			assert.Equal(t, releasegate.PreflightStatusFail, report.Checks[0].Status)
		})
	}
}

func TestCICmd_ReleasePreflight_MissingProjectRootErrors(t *testing.T) {
	worktreeRoot := filepath.Join(t.TempDir(), ".zqk", "worktrees", "isolated-seat")
	require.NoError(t, fileutil.MkdirAll(worktreeRoot, paths.DirPerm755))
	t.Setenv("ZQK_PROJECT_ROOT", worktreeRoot)

	_, err := executeReleasePreflight(t, "--version", "v0.11.6")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func writePreflightFixtureFile(t *testing.T, root, relPath, content string) string {
	t.Helper()
	absPath := filepath.Join(root, filepath.FromSlash(relPath))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(absPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(absPath, []byte(content), paths.FilePerm644))
	return absPath
}

func findPreflightCheck(t *testing.T, report *releasegate.PreflightReport, name string) releasegate.PreflightCheck {
	t.Helper()
	for _, chk := range report.Checks {
		if chk.Name == name {
			return chk
		}
	}
	t.Fatalf("expected check %q in report, got %+v", name, report.Checks)
	return releasegate.PreflightCheck{}
}

func TestCICmd_ReleasePreflight_DocsParityPassAllSurfaces(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	docsPortalRoot := t.TempDir()
	websiteRoot := t.TempDir()

	writePreflightFixtureNotes(t, repoRoot, "v0.11.6", "# Release v0.11.6\n\n- Clean public release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\nset -euo pipefail\n")
	writePreflightFixtureFile(t, repoRoot, "docs/guides/GETTING_STARTED.md", "# Getting Started\n")
	writePreflightFixtureFile(t, repoRoot, "docs/guides/README.md", "# Guides\n\n- [Getting Started](./GETTING_STARTED.md#install)\n- [External](https://docs.zqk.dev)\n")
	writePreflightFixtureFile(t, docsPortalRoot, "index.html", "<html><body><h1>ZQK Docs v0.11.6</h1></body></html>\n")
	writePreflightFixtureFile(t, websiteRoot, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.6\";\n")

	humanOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.6",
		"--repo-root", repoRoot,
		"--skip-git",
		"--check-docs-parity",
		"--docs-portal-root", docsPortalRoot,
		"--website-root", websiteRoot,
	)
	require.NoError(t, err)
	assert.Contains(t, humanOut, "Status: PASS")
	assert.Contains(t, humanOut, "[PASS] docs_parity:release_notes_present")
	assert.Contains(t, humanOut, "[PASS] docs_parity:website_version_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:docs_portal_html_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:docs_guides_relative_links")

	jsonOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.6",
		"--repo-root", repoRoot,
		"--skip-git",
		"--docs-portal-root", docsPortalRoot,
		"--website-root", websiteRoot,
		"-f", "json",
	)
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.True(t, report.Passed)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:website_version_parity").Status)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:docs_portal_html_parity").Status)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:docs_guides_relative_links").Status)
}

func TestCICmd_ReleasePreflight_DocsParityStaleWebsiteVersionFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	websiteRoot := t.TempDir()

	writePreflightFixtureNotes(t, repoRoot, "v0.11.6", "# Release v0.11.6\n\n- Clean release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
	writePreflightFixtureFile(t, websiteRoot, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.5\";\n")

	out, err := executeReleasePreflight(
		t,
		"--version", "v0.11.6",
		"--repo-root", repoRoot,
		"--skip-git",
		"--website-root", websiteRoot,
		"-f", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.False(t, report.Passed)

	webChk := findPreflightCheck(t, &report, "docs_parity:website_version_parity")
	assert.Equal(t, releasegate.PreflightStatusFail, webChk.Status)
	assert.Contains(t, webChk.Detail, "v0.11.5")
	assert.Contains(t, webChk.Detail, "v0.11.6")
}

func TestCICmd_ReleasePreflight_DocsParityBrokenGuidesRelativeLinkFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()

	writePreflightFixtureNotes(t, repoRoot, "v0.11.6", "# Release v0.11.6\n\n- Clean release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
	writePreflightFixtureFile(t, repoRoot, "docs/guides/README.md", "# Guides\n\n- [Missing Guide](./NON_EXISTENT_GUIDE.md)\n")

	out, err := executeReleasePreflight(
		t,
		"--version", "v0.11.6",
		"--repo-root", repoRoot,
		"--skip-git",
		"--check-docs-parity",
		"-f", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.False(t, report.Passed)

	linksChk := findPreflightCheck(t, &report, "docs_parity:docs_guides_relative_links")
	assert.Equal(t, releasegate.PreflightStatusFail, linksChk.Status)
	assert.Contains(t, linksChk.Detail, "NON_EXISTENT_GUIDE.md")
}

func TestCICmd_ReleasePreflight_DocsParityStaleDocsPortalHTMLFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	docsPortalRoot := t.TempDir()

	writePreflightFixtureNotes(t, repoRoot, "v0.11.6", "# Release v0.11.6\n\n- Clean release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
	writePreflightFixtureFile(t, docsPortalRoot, "index.html", "<html><body><span>v0.11.5</span></body></html>\n")

	out, err := executeReleasePreflight(
		t,
		"--version", "v0.11.6",
		"--repo-root", repoRoot,
		"--skip-git",
		"--docs-portal-root", docsPortalRoot,
		"-f", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.False(t, report.Passed)

	portalChk := findPreflightCheck(t, &report, "docs_parity:docs_portal_html_parity")
	assert.Equal(t, releasegate.PreflightStatusFail, portalChk.Status)
	assert.Contains(t, portalChk.Detail, "v0.11.5")
	assert.Contains(t, portalChk.Detail, "v0.11.6")
}

func sampleHomebrewFormulaFixture(version string) string {
	return strings.Join([]string{
		"class Zqk < Formula",
		"  desc \"ZQK Knowledge Kernel\"",
		"  version \"" + version + "\"",
		"  on_macos do",
		"    on_arm do",
		"      sha256 \"1111111111111111111111111111111111111111111111111111111111111111\"",
		"    end",
		"    on_intel do",
		"      sha256 \"2222222222222222222222222222222222222222222222222222222222222222\"",
		"    end",
		"  end",
		"  on_linux do",
		"    on_arm do",
		"      sha256 \"3333333333333333333333333333333333333333333333333333333333333333\"",
		"    end",
		"    on_intel do",
		"      sha256 \"4444444444444444444444444444444444444444444444444444444444444444\"",
		"    end",
		"  end",
		"end",
	}, "\n") + "\n"
}

func TestCICmd_ReleasePreflight_HomebrewFormulaPassHumanAndJSON(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	docsPortalRoot := t.TempDir()
	websiteRoot := t.TempDir()
	tapRoot := t.TempDir()

	writePreflightFixtureNotes(t, repoRoot, "v0.11.17", "# Release v0.11.17\n\n- Clean public release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\nset -euo pipefail\n")
	writePreflightFixtureFile(t, docsPortalRoot, "index.html", "<html><body><h1>ZQK Docs v0.11.17</h1></body></html>\n")
	writePreflightFixtureFile(t, websiteRoot, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.17\";\n")
	formulaPath := writePreflightFixtureFile(t, tapRoot, "Formula/zqk.rb", sampleHomebrewFormulaFixture("0.11.17"))

	// Human output with all 4 public release surfaces
	humanOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.17",
		"--repo-root", repoRoot,
		"--skip-git",
		"--docs-portal-root", docsPortalRoot,
		"--website-root", websiteRoot,
		"--homebrew-formula", formulaPath,
	)
	require.NoError(t, err)
	assert.Contains(t, humanOut, "Status: PASS")
	assert.Contains(t, humanOut, "[PASS] docs_parity:release_notes_present")
	assert.Contains(t, humanOut, "[PASS] docs_parity:docs_portal_html_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:website_version_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:homebrew_formula_parity")

	// JSON output with --homebrew-formula alone (verifies auto-enabling --check-docs-parity)
	jsonOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.17",
		"--repo-root", repoRoot,
		"--skip-git",
		"--homebrew-formula", formulaPath,
		"-f", "json",
	)
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.True(t, report.Passed)

	brewChk := findPreflightCheck(t, &report, "docs_parity:homebrew_formula_parity")
	assert.Equal(t, releasegate.PreflightStatusPass, brewChk.Status)
	assert.Contains(t, brewChk.Detail, "0.11.17")
}

func TestCICmd_ReleasePreflight_HomebrewFormulaStaleFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	tapRoot := t.TempDir()

	writePreflightFixtureNotes(t, repoRoot, "v0.11.17", "# Release v0.11.17\n\n- Clean release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
	formulaPath := writePreflightFixtureFile(t, tapRoot, "Formula/zqk.rb", sampleHomebrewFormulaFixture("0.11.16"))

	// Human output check
	humanOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.17",
		"--repo-root", repoRoot,
		"--skip-git",
		"--homebrew-formula", formulaPath,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")
	assert.Contains(t, humanOut, "Status: FAIL")
	assert.Contains(t, humanOut, "[FAIL] docs_parity:homebrew_formula_parity")
	assert.Contains(t, humanOut, "update-homebrew-formula.sh")

	// JSON output check
	jsonOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.17",
		"--repo-root", repoRoot,
		"--skip-git",
		"--homebrew-formula", formulaPath,
		"-f", "json",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.False(t, report.Passed)

	brewChk := findPreflightCheck(t, &report, "docs_parity:homebrew_formula_parity")
	assert.Equal(t, releasegate.PreflightStatusFail, brewChk.Status)
	assert.Contains(t, brewChk.Detail, "0.11.16")
	assert.Contains(t, brewChk.Detail, "0.11.17")
	assert.Contains(t, brewChk.Remediation, "scripts/open-core/update-homebrew-formula.sh v0.11.17")
}

func TestCICmd_ReleasePreflight_AllowUntrackedRuntimeFlag(t *testing.T) {
	repo, _ := setupTestGitRepo(t)
	t.Setenv("ZQK_PROJECT_ROOT", repo)

	notesPath := writePreflightFixtureNotes(t, repo, "v0.11.18", "# Release v0.11.18\n\n- Clean release notes.\n")
	commitAllFixtureChanges(t, repo, "add release notes for v0.11.18")

	// Seed untracked live runtime and IDE onboarding files.
	writePreflightFixtureFile(t, repo, ".zqk/runtime.json", "{}\n")
	writePreflightFixtureFile(t, repo, ".mcp.json", "{}\n")
	writePreflightFixtureFile(t, repo, ".zed/settings.json", "{}\n")
	writePreflightFixtureFile(t, repo, ".aider.conf.yml", "auto-commits: false\n")

	// 1. Default strict mode fails closed on untracked runtime files.
	strictOut, err := executeReleasePreflight(t, "--version", "v0.11.18", "-f", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "release pre-flight failed")

	var strictReport releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(strictOut), &strictReport))
	assert.False(t, strictReport.Passed)
	assert.Equal(t, releasegate.PreflightStatusFail, findPreflightCheck(t, &strictReport, "clean_worktree").Status)

	// 2. --allow-untracked-runtime passes and reports ignored runtime path count.
	liveOut, err := executeReleasePreflight(t, "--version", "v0.11.18", "--allow-untracked-runtime", "-f", "json")
	require.NoError(t, err)

	var liveReport releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(liveOut), &liveReport))
	assert.True(t, liveReport.Passed)
	wtChk := findPreflightCheck(t, &liveReport, "clean_worktree")
	assert.Equal(t, releasegate.PreflightStatusPass, wtChk.Status)
	assert.Contains(t, wtChk.Detail, "ignored 4 untracked runtime path(s)")

	// 3. Negative boundary: untracked non-runtime file fails closed.
	draftPath := writePreflightFixtureFile(t, repo, "docs/draft.md", "# Draft\n")
	draftOut, err := executeReleasePreflight(t, "--version", "v0.11.18", "--allow-untracked-runtime", "-f", "json")
	require.Error(t, err)

	var draftReport releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(draftOut), &draftReport))
	assert.False(t, draftReport.Passed)
	assert.Equal(t, releasegate.PreflightStatusFail, findPreflightCheck(t, &draftReport, "clean_worktree").Status)
	require.NoError(t, fileutil.Remove(draftPath))

	// 4. Negative boundary: modified tracked file fails closed.
	require.NoError(t, fileutil.WriteFile(notesPath, []byte("# Release v0.11.18\n\n- Uncommitted edit.\n"), paths.FilePerm644))
	modOut, err := executeReleasePreflight(t, "--version", "v0.11.18", "--allow-untracked-runtime", "-f", "json")
	require.Error(t, err)

	var modReport releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(modOut), &modReport))
	assert.False(t, modReport.Passed)
	assert.Equal(t, releasegate.PreflightStatusFail, findPreflightCheck(t, &modReport, "clean_worktree").Status)
}

func TestCICmd_ReleasePreflight_CheckAllAutoDiscoversAllSurfaces(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	repoRoot := filepath.Join(parentDir, "zqk")
	websiteRoot := filepath.Join(parentDir, "zqkos-website")
	tapRoot := filepath.Join(parentDir, "homebrew-tap")

	writePreflightFixtureNotes(t, repoRoot, "v0.11.19", "# Release v0.11.19\n\n- Clean public release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\nset -euo pipefail\n")
	writePreflightFixtureFile(t, repoRoot, "docs/index.html", "<html><body><h1>ZQK Docs v0.11.19</h1></body></html>\n")
	writePreflightFixtureFile(t, repoRoot, "docs/guides/GETTING_STARTED.md", "# Getting Started\n")
	writePreflightFixtureFile(t, repoRoot, "docs/guides/README.md", "# Guides\n\n- [Getting Started](./GETTING_STARTED.md)\n")
	writePreflightFixtureFile(t, websiteRoot, "package.json", "{\"name\":\"zqkos-website\"}\n")
	writePreflightFixtureFile(t, websiteRoot, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.19\";\n")
	writePreflightFixtureFile(t, tapRoot, "Formula/zqk.rb", sampleHomebrewFormulaFixture("0.11.19"))

	// Human output
	humanOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.19",
		"--repo-root", repoRoot,
		"--skip-git",
		"--check-all",
	)
	require.NoError(t, err)
	assert.Contains(t, humanOut, "Status: PASS")
	assert.Contains(t, humanOut, "[PASS] docs_parity:release_notes_present")
	assert.Contains(t, humanOut, "[PASS] docs_parity:docs_portal_html_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:website_version_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:homebrew_formula_parity")
	assert.Contains(t, humanOut, "[PASS] docs_parity:docs_guides_relative_links")

	// JSON output
	jsonOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.19",
		"--repo-root", repoRoot,
		"--skip-git",
		"--check-all",
		"-f", "json",
	)
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.True(t, report.Passed)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:docs_portal_html_parity").Status)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:website_version_parity").Status)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:homebrew_formula_parity").Status)
}

func TestCICmd_ReleasePreflight_CheckAllExplicitOverridesAutoDiscovery(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	repoRoot := filepath.Join(parentDir, "zqk")
	staleWebsite := filepath.Join(parentDir, "zqkos-website")
	staleTap := filepath.Join(parentDir, "homebrew-tap")
	freshWebsite := filepath.Join(parentDir, "override-website")
	freshTap := filepath.Join(parentDir, "override-tap")

	writePreflightFixtureNotes(t, repoRoot, "v0.11.19", "# Release v0.11.19\n\n- Clean release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")

	// Seed STALE sibling repos that would fail if auto-discovery were not overridden.
	writePreflightFixtureFile(t, staleWebsite, "package.json", "{\"name\":\"zqkos-website\"}\n")
	writePreflightFixtureFile(t, staleWebsite, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.18\";\n")
	writePreflightFixtureFile(t, staleTap, "Formula/zqk.rb", sampleHomebrewFormulaFixture("0.11.18"))

	// Seed FRESH explicit override surfaces.
	writePreflightFixtureFile(t, freshWebsite, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.19\";\n")
	freshFormulaPath := writePreflightFixtureFile(t, freshTap, "Formula/zqk.rb", sampleHomebrewFormulaFixture("0.11.19"))

	jsonOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.19",
		"--repo-root", repoRoot,
		"--skip-git",
		"--check-all",
		"--website-root", freshWebsite,
		"--homebrew-formula", freshFormulaPath,
		"-f", "json",
	)
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.True(t, report.Passed)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:website_version_parity").Status)
	assert.Equal(t, releasegate.PreflightStatusPass, findPreflightCheck(t, &report, "docs_parity:homebrew_formula_parity").Status)
}

func TestCICmd_ReleasePreflight_CheckAllStaleAutoDiscoveredSurfacesFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("stale_auto_discovered_website", func(t *testing.T) {
		t.Parallel()

		parentDir := t.TempDir()
		repoRoot := filepath.Join(parentDir, "zqk")
		websiteRoot := filepath.Join(parentDir, "zqkos-website")

		writePreflightFixtureNotes(t, repoRoot, "v0.11.19", "# Release v0.11.19\n\n- Clean release notes.\n")
		writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
		writePreflightFixtureFile(t, websiteRoot, "package.json", "{\"name\":\"zqkos-website\"}\n")
		writePreflightFixtureFile(t, websiteRoot, "src/App.tsx", "export const RELEASE_BADGE = \"v0.11.18\";\n")

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.11.19",
			"--repo-root", repoRoot,
			"--skip-git",
			"--check-all",
			"-f", "json",
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "release pre-flight failed")

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.False(t, report.Passed)

		webChk := findPreflightCheck(t, &report, "docs_parity:website_version_parity")
		assert.Equal(t, releasegate.PreflightStatusFail, webChk.Status)
		assert.Contains(t, webChk.Detail, "v0.11.18")
		assert.Contains(t, webChk.Detail, "v0.11.19")
	})

	t.Run("stale_auto_discovered_homebrew_formula", func(t *testing.T) {
		t.Parallel()

		parentDir := t.TempDir()
		repoRoot := filepath.Join(parentDir, "zqk")
		tapRoot := filepath.Join(parentDir, "homebrew-tap")

		writePreflightFixtureNotes(t, repoRoot, "v0.11.19", "# Release v0.11.19\n\n- Clean release notes.\n")
		writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
		writePreflightFixtureFile(t, tapRoot, "Formula/zqk.rb", sampleHomebrewFormulaFixture("0.11.18"))

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.11.19",
			"--repo-root", repoRoot,
			"--skip-git",
			"--check-all",
			"-f", "json",
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "release pre-flight failed")

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.False(t, report.Passed)

		brewChk := findPreflightCheck(t, &report, "docs_parity:homebrew_formula_parity")
		assert.Equal(t, releasegate.PreflightStatusFail, brewChk.Status)
		assert.Contains(t, brewChk.Detail, "0.11.18")
		assert.Contains(t, brewChk.Detail, "0.11.19")
	})
}

func TestCICmd_ReleasePreflight_CheckAllMissingSiblingsSkipWithDiagnostics(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	repoRoot := filepath.Join(parentDir, "zqk")

	writePreflightFixtureNotes(t, repoRoot, "v0.11.19", "# Release v0.11.19\n\n- Clean release notes.\n")
	writePreflightFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")

	jsonOut, err := executeReleasePreflight(
		t,
		"--version", "v0.11.19",
		"--repo-root", repoRoot,
		"--skip-git",
		"--check-all",
		"-f", "json",
	)
	require.NoError(t, err)

	var report releasegate.PreflightReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.True(t, report.Passed)

	webChk := findPreflightCheck(t, &report, "docs_parity:website_version_parity")
	assert.Equal(t, releasegate.DocsParityStatusSkip, webChk.Status)
	assert.Contains(t, webChk.Detail, "zqkos-website")
	assert.Contains(t, webChk.Remediation, "--website-root")

	brewChk := findPreflightCheck(t, &report, "docs_parity:homebrew_formula_parity")
	assert.Equal(t, releasegate.DocsParityStatusSkip, brewChk.Status)
	assert.Contains(t, brewChk.Detail, "zqk.rb")
	assert.Contains(t, brewChk.Remediation, "--homebrew-formula")
}

func TestCICmd_ReleasePreflight_EvalParityAutoDiscoveryPassAndFail(t *testing.T) {
	t.Parallel()

	t.Run("passing_persisted_eval_records_pass", func(t *testing.T) {
		t.Parallel()
		repoRoot := t.TempDir()
		writePreflightFixtureNotes(t, repoRoot, "v0.13.0", "# Release v0.13.0\n\n- Clean release notes.\n")

		_, err := eval.SaveParityGateRecord(repoRoot, eval.NewParityGateRecord(eval.ObjectParityResult{
			ObjectID:         "SKILL-CLI-PASS",
			ObjectKind:       "agent_skill",
			Verdict:          eval.ParityVerdictAtLeastAsGood,
			ParityShown:      true,
			OriginalPassRate: 0.90,
			KernelPassRate:   0.95,
		}))
		require.NoError(t, err)

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.13.0",
			"--repo-root", repoRoot,
			"--skip-git",
			"-f", "json",
		)
		require.NoError(t, err)

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.True(t, report.Passed)
		evalChk := findPreflightCheck(t, &report, releasegate.EvalParityCheckName)
		assert.Equal(t, releasegate.PreflightStatusPass, evalChk.Status)
	})

	t.Run("failing_persisted_parity_regression_fails_closed", func(t *testing.T) {
		t.Parallel()
		repoRoot := t.TempDir()
		writePreflightFixtureNotes(t, repoRoot, "v0.13.0", "# Release v0.13.0\n\n- Clean release notes.\n")

		_, err := eval.SaveParityGateRecord(repoRoot, eval.NewParityGateRecord(eval.ObjectParityResult{
			ObjectID:         "SKILL-CLI-FAIL",
			ObjectKind:       "agent_skill",
			Verdict:          eval.ParityVerdictWorse,
			ParityShown:      false,
			OriginalPassRate: 0.95,
			KernelPassRate:   0.50,
		}))
		require.NoError(t, err)

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.13.0",
			"--repo-root", repoRoot,
			"--skip-git",
			"-f", "json",
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "release pre-flight failed")

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.False(t, report.Passed)
		evalChk := findPreflightCheck(t, &report, releasegate.EvalParityCheckName)
		assert.Equal(t, releasegate.PreflightStatusFail, evalChk.Status)
		assert.Contains(t, evalChk.Detail, "SKILL-CLI-FAIL")
		assert.Contains(t, evalChk.Detail, "worse")
	})
}

func TestCICmd_ReleasePreflight_EvalReportAndCheckEvalParityFlags(t *testing.T) {
	t.Parallel()

	t.Run("failing_standalone_reduction_report_fails_closed", func(t *testing.T) {
		t.Parallel()
		repoRoot := t.TempDir()
		writePreflightFixtureNotes(t, repoRoot, "v0.13.0", "# Release v0.13.0\n\n- Clean release notes.\n")

		reduceReport := eval.SkillReductionResult{
			SkillID:                 "SKILL-TRIM",
			Accepted:                false,
			Recommendation:          eval.RecommendationRejectCriticalFailure,
			OriginalHeldOutPassRate: 0.95,
			CandidateHeldOutRate:    0.65,
			CandidateCriticalFails:  2,
			Reasons:                 []string{"candidate introduced 2 critical failure(s)"},
		}
		raw, err := json.MarshalIndent(reduceReport, "", "  ")
		require.NoError(t, err)
		reportPath := writePreflightFixtureFile(t, repoRoot, "reports/reduce-report.json", string(raw))

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.13.0",
			"--repo-root", repoRoot,
			"--skip-git",
			"--eval-report", reportPath,
			"-f", "json",
		)
		require.Error(t, err)

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.False(t, report.Passed)
		evalChk := findPreflightCheck(t, &report, releasegate.EvalParityCheckName)
		assert.Equal(t, releasegate.PreflightStatusFail, evalChk.Status)
		assert.Contains(t, evalChk.Detail, "SKILL-TRIM")
		assert.Contains(t, evalChk.Detail, "reject_critical_failure")
	})

	t.Run("check_eval_parity_skips_cleanly_when_absent", func(t *testing.T) {
		t.Parallel()
		repoRoot := t.TempDir()
		writePreflightFixtureNotes(t, repoRoot, "v0.13.0", "# Release v0.13.0\n\n- Clean release notes.\n")

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.13.0",
			"--repo-root", repoRoot,
			"--skip-git",
			"--check-eval-parity",
			"-f", "json",
		)
		require.NoError(t, err)

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.True(t, report.Passed)
		evalChk := findPreflightCheck(t, &report, releasegate.EvalParityCheckName)
		assert.Equal(t, releasegate.PreflightStatusSkip, evalChk.Status)
	})

	t.Run("missing_explicit_eval_dir_fails_closed", func(t *testing.T) {
		t.Parallel()
		repoRoot := t.TempDir()
		writePreflightFixtureNotes(t, repoRoot, "v0.13.0", "# Release v0.13.0\n\n- Clean release notes.\n")

		jsonOut, err := executeReleasePreflight(
			t,
			"--version", "v0.13.0",
			"--repo-root", repoRoot,
			"--skip-git",
			"--eval-dir", filepath.Join(repoRoot, "does-not-exist"),
			"-f", "json",
		)
		require.Error(t, err)

		var report releasegate.PreflightReport
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
		assert.False(t, report.Passed)
		evalChk := findPreflightCheck(t, &report, releasegate.EvalParityCheckName)
		assert.Equal(t, releasegate.PreflightStatusFail, evalChk.Status)
	})
}
