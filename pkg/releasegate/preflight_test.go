// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeTestReleaseNotes(t *testing.T, root, version, content string) string {
	t.Helper()
	notesDir := filepath.Join(root, "docs", "releases")
	if err := fileutil.MkdirAll(notesDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir releases dir: %v", err)
	}
	notesPath := filepath.Join(notesDir, version+".md")
	if err := fileutil.WriteFile(notesPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write release notes: %v", err)
	}
	return notesPath
}

func findPreflightCheck(t *testing.T, report *PreflightReport, name string) PreflightCheck {
	t.Helper()
	for _, chk := range report.Checks {
		if chk.Name == name {
			return chk
		}
	}
	t.Fatalf("expected check %q in report, got %+v", name, report.Checks)
	return PreflightCheck{}
}

func TestRunPreflight_InvalidVersionFailsClosed(t *testing.T) {
	t.Parallel()

	invalidVersions := []string{
		"",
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
			root := t.TempDir()
			report, err := RunPreflight(PreflightOptions{
				ProjectRoot: root,
				Version:     ver,
			})
			if err == nil {
				t.Fatalf("expected error for invalid version %q, got nil", ver)
			}
			if report == nil {
				t.Fatalf("expected non-nil failing report for invalid version %q", ver)
			}
			if report.Passed {
				t.Fatalf("expected report.Passed=false for invalid version %q", ver)
			}
			chk := findPreflightCheck(t, report, "version_format")
			if chk.Status != PreflightStatusFail {
				t.Fatalf("expected version_format status fail, got %q", chk.Status)
			}
			if strings.TrimSpace(chk.Remediation) == "" {
				t.Fatalf("expected non-empty remediation for invalid version %q", ver)
			}
		})
	}
}

func TestRunPreflight_BlankProjectRootFailsClosed(t *testing.T) {
	t.Parallel()

	report, err := RunPreflight(PreflightOptions{
		ProjectRoot: "   ",
		Version:     "v0.11.11",
	})
	if err == nil {
		t.Fatalf("expected error for blank project root")
	}
	if report != nil {
		t.Fatalf("expected nil report for blank project root, got %+v", report)
	}
}

func TestRunPreflight_MissingReleaseNotesTriggersFailWithRemediation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	report, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return true, "all skills valid", nil
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return true, "clean", nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected Passed=false when release notes are missing")
	}

	presence := findPreflightCheck(t, report, "release_notes_presence")
	if presence.Status != PreflightStatusFail {
		t.Fatalf("expected release_notes_presence fail, got %q", presence.Status)
	}
	if !strings.Contains(presence.Remediation, filepath.Join("docs", "releases", "v0.11.11.md")) {
		t.Fatalf("expected remediation to mention release notes path, got %q", presence.Remediation)
	}

	hygiene := findPreflightCheck(t, report, "public_docs_hygiene")
	if hygiene.Status != PreflightStatusFail {
		t.Fatalf("expected public_docs_hygiene fail when notes missing, got %q", hygiene.Status)
	}
}

func TestRunPreflight_LeakedNanosHexIDTriggersFailWithLineAndTokenDetail(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	content := strings.Join([]string{
		"# Release v0.11.11",
		"",
		"## Highlights & Strategic Capabilities",
		"- Added release pre-flight verification engine.",
		"- Internal tracking ref: BLI-1796442391147904000-b411acbf",
		"- Plan ref: PRI-1796442381641841000-e161da43",
		"- Goal ref: GOAL-1795573458004896000-ab764af3 and CHA-123456",
		"- Debt & req refs: (TDE-1796628962463654000-39b1cf28), REQ-1796628962463654000-11223344, CRIT-1796628962463654000-55667788",
		"- Roadmap & test refs: MIL-1796628962463654000-aabbccdd, EPC-1796628962463654000-11223344, TST-1796628962463654000-deadbeef",
		"- Governance refs: ADR-1796628962463654000-cafebabe, DEC-1796628962463654000-01234567, POL-1796628962463654000-89abcdef",
	}, "\n")
	writeTestReleaseNotes(t, root, "v0.11.11", content)

	report, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return true, "all skills valid", nil
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return true, "clean", nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected Passed=false when release notes contain internal kernel IDs")
	}

	hygiene := findPreflightCheck(t, report, "public_docs_hygiene")
	if hygiene.Status != PreflightStatusFail {
		t.Fatalf("expected public_docs_hygiene fail, got %q", hygiene.Status)
	}
	expectedTokens := []string{
		"line 5: BLI-1796442391147904000-b411acbf",
		"line 6: PRI-1796442381641841000-e161da43",
		"line 7: GOAL-1795573458004896000-ab764af3",
		"line 7: CHA-123456",
		"line 8: TDE-1796628962463654000-39b1cf28",
		"line 8: REQ-1796628962463654000-11223344",
		"line 8: CRIT-1796628962463654000-55667788",
		"line 9: MIL-1796628962463654000-aabbccdd",
		"line 9: EPC-1796628962463654000-11223344",
		"line 9: TST-1796628962463654000-deadbeef",
		"line 10: ADR-1796628962463654000-cafebabe",
		"line 10: DEC-1796628962463654000-01234567",
		"line 10: POL-1796628962463654000-89abcdef",
	}
	for _, want := range expectedTokens {
		if !strings.Contains(hygiene.Detail, want) {
			t.Fatalf("expected hygiene detail to contain %q, got %q", want, hygiene.Detail)
		}
	}
	if strings.TrimSpace(hygiene.Remediation) == "" {
		t.Fatalf("expected non-empty remediation for leaked kernel IDs")
	}
}

func TestRunPreflight_PublicNonNanosIdentifiersPassHygiene(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	content := strings.Join([]string{
		"# Release v0.13.0",
		"",
		"## Highlights & Strategic Capabilities",
		"- Enforced POL-WORKFLOW-002 and documented ADR-001.",
		"- Referenced public examples REQ-001, MIL-01, EPC-02, TST-10, DEC-03, and BLI-42.",
	}, "\n")
	writeTestReleaseNotes(t, root, "v0.13.0", content)

	report, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.13.0",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return true, "all skills valid", nil
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return true, "clean", nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected Passed=true for public non-nanos identifiers, got %+v", report)
	}

	hygiene := findPreflightCheck(t, report, "public_docs_hygiene")
	if hygiene.Status != PreflightStatusPass {
		t.Fatalf("expected public_docs_hygiene pass, got %q (%s)", hygiene.Status, hygiene.Detail)
	}
}

func TestRunPreflight_AllChecksPass(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.11.11", "# Release v0.11.11\n\nAll public notes are clean.\n")

	report, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return true, "verified 3 skill seals", nil
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return true, "git worktree is clean", nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected Passed=true, got false: %+v", report)
	}
	if len(report.Checks) != 5 {
		t.Fatalf("expected 5 checks, got %d", len(report.Checks))
	}
	for _, chk := range report.Checks {
		if chk.Status != PreflightStatusPass {
			t.Fatalf("expected check %q to pass, got %q (%s)", chk.Name, chk.Status, chk.Detail)
		}
	}
	if !strings.Contains(report.Summary, "5/5 checks passed") {
		t.Fatalf("expected summary to report 5/5 checks passed, got %q", report.Summary)
	}
}

func TestRunPreflight_DirtyWorktreeFailsWhenRequired(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.11.11", "# Release v0.11.11\n\nClean notes.\n")

	report, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return true, "skills ok", nil
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return false, "worktree dirty (2 modified/untracked path(s))", nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected Passed=false when worktree is dirty and RequireCleanWorktree=true")
	}

	wt := findPreflightCheck(t, report, "clean_worktree")
	if wt.Status != PreflightStatusFail {
		t.Fatalf("expected clean_worktree fail, got %q", wt.Status)
	}
	if strings.TrimSpace(wt.Remediation) == "" {
		t.Fatalf("expected non-empty remediation for dirty worktree")
	}
}

func TestRunPreflight_DefaultCheckSkillsVerifiesWorkspaceSeals(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.11.11", "# Release v0.11.11\n\nClean notes.\n")

	skillDir := filepath.Join(root, ".agent", "skills", "demo-skill")
	if err := fileutil.MkdirAll(skillDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	sealed, _ := skill.SealContent("# Demo Skill\n\nBody content.\n", "1.0.0", "test:issuer", time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := fileutil.WriteFile(skillPath, []byte(sealed), paths.FilePerm644); err != nil {
		t.Fatalf("write sealed skill: %v", err)
	}

	passReport, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: false,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !passReport.Passed {
		t.Fatalf("expected sealed workspace skill to pass, got %+v", passReport)
	}

	// Tamper with the skill body without updating its seal.
	if err := fileutil.WriteFile(skillPath, []byte(sealed+"\ntampered line\n"), paths.FilePerm644); err != nil {
		t.Fatalf("tamper skill: %v", err)
	}

	failReport, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: false,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if failReport.Passed {
		t.Fatalf("expected tampered skill seal to fail preflight")
	}
	chk := findPreflightCheck(t, failReport, "skill_seals")
	if chk.Status != PreflightStatusFail {
		t.Fatalf("expected skill_seals fail, got %q", chk.Status)
	}
	if !strings.Contains(chk.Detail, "seal hash mismatch") {
		t.Fatalf("expected seal hash mismatch detail, got %q", chk.Detail)
	}
}

func TestRunPreflight_CheckerErrorsFailClosed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.11.11", "# Release v0.11.11\n\nClean notes.\n")

	report, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.11",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return false, "", errors.New("skill store unreadable")
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return false, "", errors.New("not a git repository")
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected Passed=false when skill and git checkers return errors")
	}
	if findPreflightCheck(t, report, "skill_seals").Status != PreflightStatusFail {
		t.Fatalf("expected skill_seals to fail on error")
	}
	if findPreflightCheck(t, report, "clean_worktree").Status != PreflightStatusFail {
		t.Fatalf("expected clean_worktree to fail on error")
	}
}

func TestFormatPreflightReport_Deterministic(t *testing.T) {
	t.Parallel()

	if got := FormatPreflightReport(nil); got != "Release Pre-Flight Report: <nil>\n" {
		t.Fatalf("unexpected nil report format: %q", got)
	}

	report := &PreflightReport{
		Version: "v0.11.11",
		Passed:  false,
		Summary: "Release pre-flight FAIL (v0.11.11): 1/2 checks passed, 1 failed",
		Checks: []PreflightCheck{
			{
				Name:   "version_format",
				Status: PreflightStatusPass,
				Detail: "version v0.11.11 matches vMAJOR.MINOR.PATCH",
			},
			{
				Name:        "public_docs_hygiene",
				Status:      PreflightStatusFail,
				Detail:      "detected 1 leaked internal kernel ID(s) in docs/releases/v0.11.11.md (line 5: BLI-1796442391147904000-b411acbf)",
				Remediation: "Remove all internal nanos-hex kernel IDs from docs/releases/v0.11.11.md before publishing.",
			},
		},
	}

	want := strings.Join([]string{
		"Release Pre-Flight Report (v0.11.11)",
		"Status: FAIL",
		"Summary: Release pre-flight FAIL (v0.11.11): 1/2 checks passed, 1 failed",
		"",
		"  [PASS] version_format: version v0.11.11 matches vMAJOR.MINOR.PATCH",
		"  [FAIL] public_docs_hygiene: detected 1 leaked internal kernel ID(s) in docs/releases/v0.11.11.md (line 5: BLI-1796442391147904000-b411acbf)",
		"         Remediation: Remove all internal nanos-hex kernel IDs from docs/releases/v0.11.11.md before publishing.",
		"",
	}, "\n")

	first := FormatPreflightReport(report)
	second := FormatPreflightReport(report)
	if first != want {
		t.Fatalf("FormatPreflightReport mismatch:\ngot:\n%s\nwant:\n%s", first, want)
	}
	if first != second {
		t.Fatalf("FormatPreflightReport was non-deterministic")
	}
}

func TestRunPreflight_ConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.11.11", "# Release v0.11.11\n\nClean concurrent release notes.\n")

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("preflight-race-worker", "verify RunPreflight concurrency safety").StartSimple(func() {
			defer wg.Done()
			report, err := RunPreflight(PreflightOptions{
				ProjectRoot:          root,
				Version:              "v0.11.11",
				RequireCleanWorktree: true,
				CheckSkills: func(string) (bool, string, error) {
					return true, "ok", nil
				},
				CheckGitStatus: func(string) (bool, string, error) {
					return true, "clean", nil
				},
			})
			if err != nil {
				t.Errorf("concurrent RunPreflight error: %v", err)
				return
			}
			if !report.Passed {
				t.Errorf("expected concurrent RunPreflight to pass")
			}
			_ = FormatPreflightReport(report)
		})
	}
	wg.Wait()
}

func runTestGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd, cancel := execwrap.CommandWithTimeout(context.Background(), gitStatusTimeout, "git", append([]string{"-C", dir}, args...)...)
	defer cancel()
	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	if err != nil {
		t.Fatalf("git %s failed: %v (stdout=%q stderr=%q)", strings.Join(args, " "), err, stdout, stderr)
	}
}

func writeTestRepoFile(t *testing.T, root, relPath, content string) string {
	t.Helper()
	absPath := filepath.Join(root, filepath.FromSlash(relPath))
	if err := fileutil.MkdirAll(filepath.Dir(absPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", relPath, err)
	}
	if err := fileutil.WriteFile(absPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", relPath, err)
	}
	return absPath
}

func TestEvaluatePorcelainStatus_AllowUntrackedRuntime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		stdout                string
		allowUntrackedRuntime bool
		wantClean             bool
		wantDetailContains    []string
	}{
		{
			name:                  "empty output is clean when strict",
			stdout:                "",
			allowUntrackedRuntime: false,
			wantClean:             true,
			wantDetailContains:    []string{"git worktree is clean"},
		},
		{
			name:                  "empty output is clean when allow untracked runtime",
			stdout:                "\n",
			allowUntrackedRuntime: true,
			wantClean:             true,
			wantDetailContains:    []string{"git worktree is clean"},
		},
		{
			name:                  "default strict fails on untracked runtime files",
			stdout:                "?? .zqk/state.json\n?? .mcp.json\n",
			allowUntrackedRuntime: false,
			wantClean:             false,
			wantDetailContains:    []string{"worktree dirty", "2 modified/untracked"},
		},
		{
			name: "allow untracked runtime passes for known runtime and IDE prefixes",
			stdout: strings.Join([]string{
				"?? .zqk/runtime.db",
				"?? .mcp.json",
				"?? .aider.conf.yml",
				"?? .cursorrules",
				"?? CLAUDE.md",
				"?? .continue/config.json",
				"?? .roo/rules.md",
				"?? .zed/settings.json",
				"?? .cursor/rules/local.mdc",
				"?? .claude/settings.json",
				"?? .agents/local.md",
				"?? .agent/local.md",
			}, "\n") + "\n",
			allowUntrackedRuntime: true,
			wantClean:             true,
			wantDetailContains:    []string{"git worktree is clean", "ignored 12 untracked runtime path(s)"},
		},
		{
			name:                  "negative boundary fails on unstaged modified tracked file with leading space",
			stdout:                " M pkg/releasegate/preflight.go\n?? .zqk/state.json\n",
			allowUntrackedRuntime: true,
			wantClean:             false,
			wantDetailContains:    []string{"1 blocking", "ignored 1 untracked runtime"},
		},
		{
			name:                  "negative boundary fails on staged tracked file",
			stdout:                "M  pkg/releasegate/preflight.go\n",
			allowUntrackedRuntime: true,
			wantClean:             false,
			wantDetailContains:    []string{"worktree dirty", "1 modified/untracked"},
		},
		{
			name:                  "negative boundary fails on modified tracked runtime file",
			stdout:                " M .agents/AGENTS.md\nA  .zqk/cli/specs/ci/release_preflight_command.yaml\n",
			allowUntrackedRuntime: true,
			wantClean:             false,
			wantDetailContains:    []string{"2 modified/untracked"},
		},
		{
			name:                  "negative boundary fails on untracked non-runtime source or docs files",
			stdout:                "?? .zqk/state.json\n?? stray.go\n?? docs/draft.md\n?? .zqk-evil.go\n?? .mcp.json.bak\n",
			allowUntrackedRuntime: true,
			wantClean:             false,
			wantDetailContains:    []string{"4 blocking", "ignored 1 untracked runtime"},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clean, detail := evaluatePorcelainStatus(tc.stdout, tc.allowUntrackedRuntime)
			if clean != tc.wantClean {
				t.Fatalf("evaluatePorcelainStatus() clean=%v, want %v (detail=%q)", clean, tc.wantClean, detail)
			}
			for _, want := range tc.wantDetailContains {
				if !strings.Contains(detail, want) {
					t.Fatalf("expected detail %q to contain %q", detail, want)
				}
			}
		})
	}
}

func TestRunPreflight_AllowUntrackedRuntimeRealGitWorktree(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	runTestGitCmd(t, root, "init", "-q")
	runTestGitCmd(t, root, "config", "user.email", "release-test@example.com")
	runTestGitCmd(t, root, "config", "user.name", "Release Test")

	notesPath := writeTestReleaseNotes(t, root, "v0.11.18", "# Release v0.11.18\n\nClean release notes.\n")
	runTestGitCmd(t, root, "add", "-A")
	runTestGitCmd(t, root, "commit", "-q", "-m", "initial release notes")

	// Add untracked local ZQK runtime & IDE onboarding files.
	writeTestRepoFile(t, root, ".zqk/runtime.json", "{}\n")
	writeTestRepoFile(t, root, ".mcp.json", "{}\n")
	writeTestRepoFile(t, root, ".zed/settings.json", "{}\n")
	writeTestRepoFile(t, root, ".aider.conf.yml", "auto-commits: false\n")

	// 1. Default (AllowUntrackedRuntime: false) fails closed.
	strictReport, err := RunPreflight(PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.11.18",
		RequireCleanWorktree: true,
	})
	if err != nil {
		t.Fatalf("unexpected strict preflight error: %v", err)
	}
	if strictReport.Passed {
		t.Fatalf("expected strict preflight to fail with untracked runtime files")
	}
	if chk := findPreflightCheck(t, strictReport, "clean_worktree"); chk.Status != PreflightStatusFail {
		t.Fatalf("expected clean_worktree fail in strict mode, got %q", chk.Status)
	}

	// 2. AllowUntrackedRuntime: true passes when only runtime/IDE files are untracked.
	liveReport, err := RunPreflight(PreflightOptions{
		ProjectRoot:           root,
		Version:               "v0.11.18",
		RequireCleanWorktree:  true,
		AllowUntrackedRuntime: true,
	})
	if err != nil {
		t.Fatalf("unexpected live preflight error: %v", err)
	}
	if !liveReport.Passed {
		t.Fatalf("expected live preflight to pass with only untracked runtime files, got %+v", liveReport)
	}
	wtChk := findPreflightCheck(t, liveReport, "clean_worktree")
	if wtChk.Status != PreflightStatusPass {
		t.Fatalf("expected clean_worktree pass, got %q (%s)", wtChk.Status, wtChk.Detail)
	}
	if !strings.Contains(wtChk.Detail, "ignored 4 untracked runtime path(s)") {
		t.Fatalf("expected clean_worktree detail to report ignored runtime count, got %q", wtChk.Detail)
	}

	// 3. Negative boundary: untracked non-runtime source file fails closed.
	strayPath := writeTestRepoFile(t, root, "stray.go", "package stray\n")
	strayReport, err := RunPreflight(PreflightOptions{
		ProjectRoot:           root,
		Version:               "v0.11.18",
		RequireCleanWorktree:  true,
		AllowUntrackedRuntime: true,
	})
	if err != nil {
		t.Fatalf("unexpected stray preflight error: %v", err)
	}
	if strayReport.Passed {
		t.Fatalf("expected preflight to fail closed when untracked stray.go exists")
	}
	if chk := findPreflightCheck(t, strayReport, "clean_worktree"); chk.Status != PreflightStatusFail {
		t.Fatalf("expected clean_worktree fail for stray.go, got %q", chk.Status)
	}
	if err := fileutil.Remove(strayPath); err != nil {
		t.Fatalf("remove stray.go: %v", err)
	}

	// 4. Negative boundary: modified tracked file fails closed even with AllowUntrackedRuntime: true.
	if err := fileutil.WriteFile(notesPath, []byte("# Release v0.11.18\n\nModified tracked notes.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("modify tracked notes: %v", err)
	}
	modReport, err := RunPreflight(PreflightOptions{
		ProjectRoot:           root,
		Version:               "v0.11.18",
		RequireCleanWorktree:  true,
		AllowUntrackedRuntime: true,
	})
	if err != nil {
		t.Fatalf("unexpected modified-tracked preflight error: %v", err)
	}
	if modReport.Passed {
		t.Fatalf("expected preflight to fail closed when tracked file is modified")
	}
	if chk := findPreflightCheck(t, modReport, "clean_worktree"); chk.Status != PreflightStatusFail {
		t.Fatalf("expected clean_worktree fail for modified tracked file, got %q", chk.Status)
	}
}

func TestDiscoverReleaseSurfaces_AutoDiscoversSiblingsAndLocalDocsPortal(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	repoRoot := filepath.Join(parentDir, "zqk")
	websiteRoot := filepath.Join(parentDir, "zqkos-website")
	homebrewTapRoot := filepath.Join(parentDir, "homebrew-tap")

	writeTestRepoFile(t, repoRoot, "docs/index.html", "<html><body>v0.11.19</body></html>\n")
	writeTestRepoFile(t, websiteRoot, "package.json", "{\"name\":\"zqkos-website\"}\n")
	formulaPath := writeTestRepoFile(t, homebrewTapRoot, "Formula/zqk.rb", "class Zqk < Formula\n  version \"0.11.19\"\nend\n")

	discovered := DiscoverReleaseSurfaces(ReleaseSurfaceDiscoveryOptions{
		RepoRoot: repoRoot,
	})

	if !discovered.DocsPortalAutoDiscovered || discovered.DocsPortalRoot != filepath.Join(repoRoot, "docs") {
		t.Fatalf("expected auto-discovered docs portal %q, got %+v", filepath.Join(repoRoot, "docs"), discovered)
	}
	if !discovered.WebsiteAutoDiscovered || discovered.WebsiteRoot != websiteRoot {
		t.Fatalf("expected auto-discovered website root %q, got %+v", websiteRoot, discovered)
	}
	if discovered.WebsiteNote != "" {
		t.Fatalf("expected empty website diagnostic note when discovered, got %q", discovered.WebsiteNote)
	}
	if !discovered.HomebrewAutoDiscovered || discovered.HomebrewFormulaPath != formulaPath {
		t.Fatalf("expected auto-discovered homebrew formula %q, got %+v", formulaPath, discovered)
	}
	if discovered.HomebrewNote != "" {
		t.Fatalf("expected empty homebrew diagnostic note when discovered, got %q", discovered.HomebrewNote)
	}
}

func TestDiscoverReleaseSurfaces_ExplicitOverridesTakePrecedence(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	repoRoot := filepath.Join(parentDir, "zqk")
	websiteRoot := filepath.Join(parentDir, "zqkos-website")
	homebrewTapRoot := filepath.Join(parentDir, "homebrew-tap")
	overridePortal := filepath.Join(parentDir, "custom-docs")
	overrideWebsite := filepath.Join(parentDir, "custom-web")
	overrideFormula := filepath.Join(parentDir, "custom-tap", "Formula", "zqk.rb")

	writeTestRepoFile(t, repoRoot, "docs/index.html", "<html><body>v0.11.19</body></html>\n")
	writeTestRepoFile(t, websiteRoot, "package.json", "{\"name\":\"zqkos-website\"}\n")
	writeTestRepoFile(t, homebrewTapRoot, "Formula/zqk.rb", "class Zqk < Formula\n  version \"0.11.19\"\nend\n")

	discovered := DiscoverReleaseSurfaces(ReleaseSurfaceDiscoveryOptions{
		RepoRoot:            repoRoot,
		DocsPortalRoot:      overridePortal,
		WebsiteRoot:         overrideWebsite,
		HomebrewFormulaPath: overrideFormula,
	})

	if discovered.DocsPortalAutoDiscovered || discovered.DocsPortalRoot != overridePortal {
		t.Fatalf("expected explicit docs portal %q, got %+v", overridePortal, discovered)
	}
	if discovered.WebsiteAutoDiscovered || discovered.WebsiteRoot != overrideWebsite {
		t.Fatalf("expected explicit website root %q, got %+v", overrideWebsite, discovered)
	}
	if discovered.HomebrewAutoDiscovered || discovered.HomebrewFormulaPath != overrideFormula {
		t.Fatalf("expected explicit homebrew formula %q, got %+v", overrideFormula, discovered)
	}
}

func TestDiscoverReleaseSurfaces_MissingOrIncompleteSiblingsEmitDiagnostics(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	repoRoot := filepath.Join(parentDir, "zqk")
	if err := fileutil.MkdirAll(repoRoot, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir repo root: %v", err)
	}
	// Create ../zqkos-website WITHOUT package.json to verify negative boundary.
	incompleteWebsite := filepath.Join(parentDir, "zqkos-website")
	if err := fileutil.MkdirAll(incompleteWebsite, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir incomplete website: %v", err)
	}

	discovered := DiscoverReleaseSurfaces(ReleaseSurfaceDiscoveryOptions{
		RepoRoot: repoRoot,
	})

	if discovered.DocsPortalRoot != "" || discovered.DocsPortalAutoDiscovered {
		t.Fatalf("expected no docs portal when docs/index.html absent, got %+v", discovered)
	}
	if discovered.WebsiteRoot != "" || discovered.WebsiteAutoDiscovered {
		t.Fatalf("expected website without package.json to be skipped, got %+v", discovered)
	}
	if !strings.Contains(discovered.WebsiteNote, "package.json") {
		t.Fatalf("expected actionable website diagnostic mentioning package.json, got %q", discovered.WebsiteNote)
	}
	if discovered.HomebrewFormulaPath != "" || discovered.HomebrewAutoDiscovered {
		t.Fatalf("expected missing homebrew formula to be skipped, got %+v", discovered)
	}
	if !strings.Contains(discovered.HomebrewNote, "zqk.rb") {
		t.Fatalf("expected actionable homebrew diagnostic mentioning zqk.rb, got %q", discovered.HomebrewNote)
	}
}

func TestGitStatusTimeout_ResilientBudget(t *testing.T) {
	t.Parallel()

	if gitStatusTimeout < 30*time.Second {
		t.Fatalf("expected gitStatusTimeout >= 30s to prevent cold-cache git status kills on large repos, got %v", gitStatusTimeout)
	}
}
