// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeDocsParityFixtureFile(t *testing.T, root, relPath, content string) string {
	t.Helper()
	absPath := filepath.Join(root, filepath.FromSlash(relPath))
	if err := fileutil.MkdirAll(filepath.Dir(absPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(absPath), err)
	}
	if err := fileutil.WriteFile(absPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", absPath, err)
	}
	return absPath
}

func findDocsParityCheck(t *testing.T, report *DocsParityReport, name string) DocsParityCheck {
	t.Helper()
	for _, chk := range report.Checks {
		if chk.Name == name {
			return chk
		}
	}
	t.Fatalf("expected check %q in report, got %+v", name, report.Checks)
	return DocsParityCheck{}
}

func TestVerifyReleaseDocsParity_InvalidVersionReturnsError(t *testing.T) {
	t.Parallel()

	invalidVersions := []string{
		"",
		"   ",
		"0.11.6",
		"v0.11",
		"v0.11.6-beta.1",
		"../v0.11.6",
		"v1.2.3.4",
	}

	for _, ver := range invalidVersions {
		ver := ver
		t.Run("version_"+ver, func(t *testing.T) {
			t.Parallel()
			report, err := VerifyReleaseDocsParity(DocsParityOptions{
				RepoRoot: t.TempDir(),
				Version:  ver,
			})
			if err == nil {
				t.Fatalf("expected error for invalid version %q, got nil", ver)
			}
			if report != nil {
				t.Fatalf("expected nil report for invalid version %q, got %+v", ver, report)
			}
		})
	}
}

func TestVerifyReleaseDocsParity_BlankRepoRootReturnsError(t *testing.T) {
	t.Parallel()

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: "   ",
		Version:  "v0.11.6",
	})
	if err == nil {
		t.Fatalf("expected error for blank repo root, got nil")
	}
	if report != nil {
		t.Fatalf("expected nil report for blank repo root, got %+v", report)
	}
}

func TestVerifyReleaseDocsParity_CleanRepoWithoutWebsiteRootSkipsWebsiteCheck(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", "# Release v0.11.6\n\nAll public release notes are clean.\n")
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\nset -euo pipefail\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: repoRoot,
		Version:  "v0.11.6",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected report.Passed=true, got false: %+v", report)
	}
	if report.PassCount != 3 || report.WarnCount != 0 || report.FailCount != 0 || report.SkipCount != 1 {
		t.Fatalf("unexpected counts: pass=%d warn=%d fail=%d skip=%d", report.PassCount, report.WarnCount, report.FailCount, report.SkipCount)
	}

	webChk := findDocsParityCheck(t, report, docsParityCheckWebsiteVersionParity)
	if webChk.Status != DocsParityStatusSkip {
		t.Fatalf("expected website_version_parity status skip, got %q", webChk.Status)
	}
}

func TestVerifyReleaseDocsParity_MissingDocsPortalScriptWarnsNonBlocking(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", "# Release v0.11.6\n\nClean release notes.\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: repoRoot,
		Version:  "v0.11.6",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected report.Passed=true when only non-blocking warning is present, got false")
	}
	if report.PassCount != 2 || report.WarnCount != 1 || report.FailCount != 0 || report.SkipCount != 1 {
		t.Fatalf("unexpected counts: pass=%d warn=%d fail=%d skip=%d", report.PassCount, report.WarnCount, report.FailCount, report.SkipCount)
	}

	portalChk := findDocsParityCheck(t, report, docsParityCheckDocsPortalScriptPresent)
	if portalChk.Status != DocsParityStatusWarn {
		t.Fatalf("expected docs_portal_script_present status warn, got %q", portalChk.Status)
	}
	if strings.TrimSpace(portalChk.Remediation) == "" {
		t.Fatalf("expected non-empty remediation for missing docs-portal script")
	}
}

func TestVerifyReleaseDocsParity_FullFixturePassesAllChecksAndFormatsCleanly(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	websiteRoot := t.TempDir()

	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", strings.Join([]string{
		"# ZQK v0.11.6 Release Notes",
		"",
		"## Highlights",
		"- Added release documentation parity verification.",
	}, "\n"))
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\necho deploy\n")
	writeDocsParityFixtureFile(t, websiteRoot, "src/App.tsx", "export const LATEST_RELEASE = \"v0.11.6\";\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot:    repoRoot,
		Version:     "v0.11.6",
		WebsiteRoot: websiteRoot,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected report.Passed=true, got false: %+v", report)
	}
	if report.PassCount != 4 || report.WarnCount != 0 || report.FailCount != 0 || report.SkipCount != 0 {
		t.Fatalf("expected 4/0/0/0 counts, got pass=%d warn=%d fail=%d skip=%d", report.PassCount, report.WarnCount, report.FailCount, report.SkipCount)
	}

	formatted := FormatDocsParityReport(report)
	wantSubstrings := []string{
		"Release Docs Parity Report (v0.11.6)",
		"Status: PASS",
		"[PASS] release_notes_present:",
		"[PASS] release_notes_no_internal_ids:",
		"[PASS] docs_portal_script_present:",
		"[PASS] website_version_parity:",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(formatted, want) {
			t.Fatalf("expected formatted report to contain %q, got:\n%s", want, formatted)
		}
	}

	// Deterministic formatting check.
	if second := FormatDocsParityReport(report); second != formatted {
		t.Fatalf("expected FormatDocsParityReport to be deterministic")
	}

	if nilOut := FormatDocsParityReport(nil); !strings.Contains(nilOut, "<nil>") {
		t.Fatalf("expected nil report formatting to mention <nil>, got %q", nilOut)
	}
}

func TestVerifyReleaseDocsParity_CustomWebsiteVersionFile(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	websiteRoot := t.TempDir()

	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", "# Release v0.11.6\n")
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
	writeDocsParityFixtureFile(t, websiteRoot, "src/version.ts", "export const VERSION = 'v0.11.6';\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot:           repoRoot,
		Version:            "v0.11.6",
		WebsiteRoot:        websiteRoot,
		WebsiteVersionFile: "src/version.ts",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed || report.PassCount != 4 {
		t.Fatalf("expected all 4 checks to pass with custom website version file, got %+v", report)
	}
}

func TestVerifyReleaseDocsParity_MissingReleaseNotesFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: repoRoot,
		Version:  "v0.11.6",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected report.Passed=false when release notes are missing")
	}
	if report.FailCount != 2 {
		t.Fatalf("expected 2 failures (notes present + hygiene), got %d", report.FailCount)
	}

	notesChk := findDocsParityCheck(t, report, docsParityCheckReleaseNotesPresent)
	if notesChk.Status != DocsParityStatusFail {
		t.Fatalf("expected release_notes_present fail, got %q", notesChk.Status)
	}
	if strings.TrimSpace(notesChk.Remediation) == "" {
		t.Fatalf("expected actionable remediation for missing release notes")
	}

	hygieneChk := findDocsParityCheck(t, report, docsParityCheckReleaseNotesNoInternalIDs)
	if hygieneChk.Status != DocsParityStatusFail {
		t.Fatalf("expected release_notes_no_internal_ids fail when notes missing, got %q", hygieneChk.Status)
	}
}

func TestVerifyReleaseDocsParity_ReleaseNotesMissingVersionRefFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", "# Release Notes\n\nNo version header here.\n")
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: repoRoot,
		Version:  "v0.11.6",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected report.Passed=false when release notes omit target version")
	}

	notesChk := findDocsParityCheck(t, report, docsParityCheckReleaseNotesPresent)
	if notesChk.Status != DocsParityStatusFail {
		t.Fatalf("expected release_notes_present fail, got %q", notesChk.Status)
	}
	if !strings.Contains(notesChk.Remediation, "v0.11.6") {
		t.Fatalf("expected remediation to mention v0.11.6, got %q", notesChk.Remediation)
	}

	hygieneChk := findDocsParityCheck(t, report, docsParityCheckReleaseNotesNoInternalIDs)
	if hygieneChk.Status != DocsParityStatusPass {
		t.Fatalf("expected hygiene check to still scan non-empty notes and pass, got %q", hygieneChk.Status)
	}
}

func TestVerifyReleaseDocsParity_LeakedInternalIDsFailClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	notes := strings.Join([]string{
		"# Release v0.11.6",
		"",
		"## Highlights",
		"- Implemented parity gate for BLI-1796448078877569000-63fac9dc",
		"- Tracked in PRI-1796448034824646000-619a7771 and REQ-1796448034824646000-deadbeef",
		"- Verified via CRIT-1796448034824646000-cafebabe, TDE-1796448034824646000-1234abcd, ATK-1796448034824646000-00ff11ee",
	}, "\n")
	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", notes)
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: repoRoot,
		Version:  "v0.11.6",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected report.Passed=false when internal nanos-hex IDs leak into release notes")
	}

	hygieneChk := findDocsParityCheck(t, report, docsParityCheckReleaseNotesNoInternalIDs)
	if hygieneChk.Status != DocsParityStatusFail {
		t.Fatalf("expected release_notes_no_internal_ids fail, got %q", hygieneChk.Status)
	}
	wantTokens := []string{
		"line 4: BLI-1796448078877569000-63fac9dc",
		"line 5: PRI-1796448034824646000-619a7771",
		"line 5: REQ-1796448034824646000-deadbeef",
		"line 6: CRIT-1796448034824646000-cafebabe",
		"line 6: TDE-1796448034824646000-1234abcd",
		"line 6: ATK-1796448034824646000-00ff11ee",
	}
	for _, want := range wantTokens {
		if !strings.Contains(hygieneChk.Detail, want) {
			t.Fatalf("expected hygiene detail to contain %q, got %q", want, hygieneChk.Detail)
		}
	}
	if strings.TrimSpace(hygieneChk.Remediation) == "" {
		t.Fatalf("expected actionable remediation for leaked internal IDs")
	}
}

func TestVerifyReleaseDocsParity_StaleWebsiteVersionFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	websiteRoot := t.TempDir()

	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", "# Release v0.11.6\n\nClean notes.\n")
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")
	writeDocsParityFixtureFile(t, websiteRoot, "src/App.tsx", "const releaseBadge = \"v0.11.5\";\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot:    repoRoot,
		Version:     "v0.11.6",
		WebsiteRoot: websiteRoot,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected report.Passed=false when website still shows stale v0.11.5")
	}
	if report.FailCount != 1 {
		t.Fatalf("expected 1 failure, got %d", report.FailCount)
	}

	webChk := findDocsParityCheck(t, report, docsParityCheckWebsiteVersionParity)
	if webChk.Status != DocsParityStatusFail {
		t.Fatalf("expected website_version_parity fail, got %q", webChk.Status)
	}
	if !strings.Contains(webChk.Detail, "v0.11.5") || !strings.Contains(webChk.Detail, "v0.11.6") {
		t.Fatalf("expected stale version detail mentioning v0.11.5 and v0.11.6, got %q", webChk.Detail)
	}
	if !strings.Contains(webChk.Remediation, "v0.11.6") {
		t.Fatalf("expected remediation mentioning v0.11.6, got %q", webChk.Remediation)
	}

	formatted := FormatDocsParityReport(report)
	if !strings.Contains(formatted, "Status: FAIL") || !strings.Contains(formatted, "Remediation:") {
		t.Fatalf("expected formatted failure report with remediation, got:\n%s", formatted)
	}
}

func TestVerifyReleaseDocsParity_MissingWebsiteFileFailsClosed(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	websiteRoot := t.TempDir()

	writeDocsParityFixtureFile(t, repoRoot, "docs/releases/v0.11.6.md", "# Release v0.11.6\n\nClean notes.\n")
	writeDocsParityFixtureFile(t, repoRoot, "scripts/open-core/docs-portal/deploy-docs-portal.sh", "#!/usr/bin/env bash\n")

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot:    repoRoot,
		Version:     "v0.11.6",
		WebsiteRoot: websiteRoot,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected report.Passed=false when website version file is missing")
	}

	webChk := findDocsParityCheck(t, report, docsParityCheckWebsiteVersionParity)
	if webChk.Status != DocsParityStatusFail {
		t.Fatalf("expected website_version_parity fail, got %q", webChk.Status)
	}
	if strings.TrimSpace(webChk.Remediation) == "" {
		t.Fatalf("expected actionable remediation for missing website file")
	}
}
