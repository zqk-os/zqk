// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	boundaryReleaseVersion = "v1.4.0"
	boundaryReleaseDate    = "December 25, 2026"
)

func writeBoundaryFile(t *testing.T, path, content string) string {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), paths.FilePerm600))
	return path
}

func TestCappedArchiveReader_LimitAndEOFBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		payload   []byte
		wantEOF   bool
		wantError string
	}{
		{
			name:      "exceeds_remaining_cap_fails_closed",
			payload:   []byte("overflow-bytes"),
			wantError: "decompressed archive exceeds",
		},
		{
			name:    "exact_limit_returns_eof_cleanly",
			payload: nil,
			wantEOF: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader := &cappedArchiveReader{
				r:         bytes.NewReader(tc.payload),
				remaining: 0,
			}
			buf := make([]byte, 8)
			n, err := reader.Read(buf)
			assert.Zero(t, n)
			if tc.wantEOF {
				assert.ErrorIs(t, err, io.EOF)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}
}

func TestDocsParity_EdgeFormattingEmptyNotesAndDirScript(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	notesPath := filepath.Join(repoRoot, "docs", "releases", boundaryReleaseVersion+".md")
	writeBoundaryFile(t, notesPath, "   \n\t  ")

	portalDir := filepath.Join(repoRoot, filepath.FromSlash(docsParityPortalScript))
	require.NoError(t, fileutil.MkdirAll(portalDir, paths.DirPerm755))

	report, err := VerifyReleaseDocsParity(DocsParityOptions{
		RepoRoot: repoRoot,
		Version:  boundaryReleaseVersion,
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	assert.False(t, report.Passed)

	checkByName := make(map[string]DocsParityCheck, len(report.Checks))
	for _, chk := range report.Checks {
		checkByName[chk.Name] = chk
	}
	assert.Equal(t, DocsParityStatusFail, checkByName[docsParityCheckReleaseNotesPresent].Status)
	assert.Contains(t, checkByName[docsParityCheckReleaseNotesPresent].Detail, "is empty")
	assert.Equal(t, DocsParityStatusWarn, checkByName[docsParityCheckDocsPortalScriptPresent].Status)
	assert.Contains(t, checkByName[docsParityCheckDocsPortalScriptPresent].Detail, "found directory")

	formatted := FormatDocsParityReport(&DocsParityReport{
		Version: boundaryReleaseVersion,
		Checks:  []DocsParityCheck{{Name: "blank_status", Status: " ", Detail: "detail"}},
	})
	assert.Contains(t, formatted, "[UNKNOWN] blank_status")

	unique := extractUniqueSemVerTokens("v1.0.0 repeated v1.0.0 and v1.1.0")
	assert.Equal(t, []string{"v1.0.0", "v1.1.0"}, unique)
}

func TestEvalParity_DirectoryAndAutoDiscoveryBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("blank_options_required_toggle", func(t *testing.T) {
		t.Parallel()
		_, included := VerifyEvalParityAndReductions(EvalParityOptions{Required: false})
		assert.False(t, included)

		chk, included := VerifyEvalParityAndReductions(EvalParityOptions{Required: true})
		assert.True(t, included)
		assert.Equal(t, PreflightStatusSkip, chk.Status)
	})

	t.Run("explicit_eval_dir_file_and_empty_dir_fail_closed", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		notADir := writeBoundaryFile(t, filepath.Join(tmp, "not-a-dir"), "x")

		chkFile, okFile := VerifyEvalParityAndReductions(EvalParityOptions{EvalDir: notADir})
		assert.True(t, okFile)
		assert.Equal(t, PreflightStatusFail, chkFile.Status)
		assert.Contains(t, chkFile.Detail, "is not a directory")

		emptyDir := filepath.Join(tmp, "empty-eval")
		require.NoError(t, fileutil.MkdirAll(emptyDir, paths.DirPerm755))
		chkEmpty, okEmpty := VerifyEvalParityAndReductions(EvalParityOptions{EvalDir: emptyDir})
		assert.True(t, okEmpty)
		assert.Equal(t, PreflightStatusFail, chkEmpty.Status)
		assert.Contains(t, chkEmpty.Detail, "contains no parity or reduction records")
	})

	t.Run("auto_discovery_ignores_non_eval_files_and_nested_dirs", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		evalDir := filepath.Join(root, paths.ProjectDataDir, evalSubdirName)
		require.NoError(t, fileutil.MkdirAll(filepath.Join(evalDir, evalParitySubdir, "ignored-subdir"), paths.DirPerm755))
		require.NoError(t, fileutil.MkdirAll(filepath.Join(evalDir, evalReductionsSubdir, "skill-a", "deep-subdir"), paths.DirPerm755))
		writeBoundaryFile(t, filepath.Join(evalDir, evalParitySubdir, "notes.txt"), "ignored")

		_, included := VerifyEvalParityAndReductions(EvalParityOptions{ProjectRoot: root})
		assert.False(t, included)
	})
}

func TestEvalParity_MalformedRecordsAndReportMatrix(t *testing.T) {
	t.Parallel()

	t.Run("malformed_and_empty_directory_records", func(t *testing.T) {
		t.Parallel()
		evalDir := filepath.Join(t.TempDir(), "eval")
		writeBoundaryFile(t, filepath.Join(evalDir, evalParitySubdir, "bad.json"), "{invalid")
		writeBoundaryFile(t, filepath.Join(evalDir, evalParitySubdir, "empty.json"), "   ")
		writeBoundaryFile(t, filepath.Join(evalDir, evalReductionsSubdir, "skill-x", "bad.json"), "{invalid")

		chk, included := VerifyEvalParityAndReductions(EvalParityOptions{EvalDir: evalDir})
		assert.True(t, included)
		assert.Equal(t, PreflightStatusFail, chk.Status)
		assert.Contains(t, chk.Detail, "invalid parity gate record")
		assert.Contains(t, chk.Detail, "invalid reduction record")
		assert.Contains(t, chk.Detail, "file is empty")
	})

	t.Run("standalone_report_error_matrix", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cases := []struct {
			name     string
			path     string
			content  string
			isDir    bool
			wantPart string
		}{
			{
				name:     "report_path_is_directory",
				path:     filepath.Join(dir, "dir-report"),
				isDir:    true,
				wantPart: "expected file, got directory",
			},
			{
				name:     "whitespace_only_report",
				path:     filepath.Join(dir, "blank.json"),
				content:  "   \n",
				wantPart: "file is empty",
			},
			{
				name:     "invalid_parity_report_schema",
				path:     filepath.Join(dir, "bad-parity-report.json"),
				content:  `{"results":"not-an-array"}`,
				wantPart: "invalid parity report",
			},
			{
				name:     "all_parity_pass_false_with_passing_item",
				path:     filepath.Join(dir, "all-pass-false.json"),
				content:  `{"all_parity_pass":false,"results":[{"object_id":"OBJ-1","parity_shown":true,"verdict":"at_least_as_good"}]}`,
				wantPart: "parity report marked all_parity_pass=false",
			},
			{
				name:     "invalid_parity_gate_record_types",
				path:     filepath.Join(dir, "bad-gate-rec.json"),
				content:  `{"kind":"skill_parity_record","parity_shown":"wrong-type"}`,
				wantPart: "invalid parity gate record",
			},
			{
				name:     "invalid_reduction_report_types",
				path:     filepath.Join(dir, "bad-reduction.json"),
				content:  `{"skill_id":"sk1","accepted":"wrong-type"}`,
				wantPart: "invalid reduction report",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				target := tc.path
				if tc.isDir {
					require.NoError(t, fileutil.MkdirAll(target, paths.DirPerm755))
				} else {
					writeBoundaryFile(t, target, tc.content)
				}
				chk, included := VerifyEvalParityAndReductions(EvalParityOptions{EvalReportPath: target})
				assert.True(t, included)
				assert.Equal(t, PreflightStatusFail, chk.Status)
				assert.Contains(t, chk.Detail, tc.wantPart)
			})
		}
	})
}

func TestEvalParity_ValidatorEdgeCasesAndDiagnosticsTruncation(t *testing.T) {
	t.Parallel()

	assert.Contains(t, validateObjectParityResult("src", eval.ObjectParityResult{}), "missing object_id")
	assert.Contains(t, validateSkillReductionResult("src", eval.SkillReductionResult{}), "missing skill_id")

	msg := validateObjectParityResult("src", eval.ObjectParityResult{
		ObjectID:    "OBJ-9",
		ParityShown: false,
		Verdict:     "worse",
		DifferingItems: []eval.ParityItemDiff{
			{ScenarioID: "s1", ItemID: "i1", Delta: -0.1},
			{ScenarioID: "s2", ItemID: "i2", Delta: -0.2},
			{ScenarioID: "s3", ItemID: "i3", Delta: -0.3},
			{ScenarioID: "s4", ItemID: "i4", Delta: -0.4},
		},
		CauseNotes: []string{"note-1", "note-2", "note-3"},
	})
	assert.Contains(t, msg, "diffs=[s1/i1(-0.10), s2/i2(-0.20), s3/i3(-0.30)]")
	assert.Contains(t, msg, "notes=[note-1; note-2]")
	assert.NotContains(t, msg, "s4/i4")
	assert.NotContains(t, msg, "note-3")

	assert.Equal(t, "file.json", relativeEvalLabel("relative/base", "/abs/path/file.json"))
}

func TestPreflight_HelperAndBoundaryCoverage(t *testing.T) {
	t.Parallel()

	t.Run("discover_blank_root_returns_explicit_overrides", func(t *testing.T) {
		t.Parallel()
		discovered := DiscoverReleaseSurfaces(ReleaseSurfaceDiscoveryOptions{
			RepoRoot:       "   ",
			DocsPortalRoot: "/custom/docs",
		})
		assert.Equal(t, "/custom/docs", discovered.DocsPortalRoot)
		assert.False(t, discovered.DocsPortalAutoDiscovered)
	})

	t.Run("format_unknown_status_and_finalize_warnings", func(t *testing.T) {
		t.Parallel()
		report := &PreflightReport{
			Version: boundaryReleaseVersion,
			Checks: []PreflightCheck{
				{Name: "warn_gate", Status: PreflightStatusWarn, Detail: "advisory"},
				{Name: "blank_gate", Status: "", Detail: "missing status"},
			},
		}
		finalizePreflightReport(report)
		assert.True(t, report.Passed)
		assert.Contains(t, report.Summary, "1 warning(s)")
		assert.Contains(t, FormatPreflightReport(report), "[UNKNOWN] blank_gate")
	})

	t.Run("empty_release_notes_and_default_checker_messages", func(t *testing.T) {
		t.Parallel()
		emptyNotes := writeBoundaryFile(t, filepath.Join(t.TempDir(), "empty.md"), "   \n")
		_, notesChk := checkReleaseNotesPresence(emptyNotes, "docs/releases/v1.4.0.md", boundaryReleaseVersion)
		assert.Equal(t, PreflightStatusFail, notesChk.Status)
		assert.Contains(t, notesChk.Detail, "is empty")

		failSkill := runSkillSealsCheck(".", func(string) (bool, string, error) { return false, " ", nil })
		assert.Contains(t, failSkill.Detail, "failed verification")
		passSkill := runSkillSealsCheck(".", func(string) (bool, string, error) { return true, " ", nil })
		assert.Equal(t, "all workspace skill seals verified", passSkill.Detail)

		dirtyGit := runCleanWorktreeCheck(".", true, func(string) (bool, string, error) { return false, "", nil })
		assert.Equal(t, "git worktree contains uncommitted changes", dirtyGit.Detail)
		cleanGit := runCleanWorktreeCheck(".", true, func(string) (bool, string, error) { return true, "", nil })
		assert.Equal(t, "git worktree is clean", cleanGit.Detail)
	})

	t.Run("default_skills_skips_files_and_dirs_without_skill_md", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		agentSkills := filepath.Join(root, ".agent", "skills")
		writeBoundaryFile(t, filepath.Join(agentSkills, "README.txt"), "not a dir")
		require.NoError(t, fileutil.MkdirAll(filepath.Join(agentSkills, "empty-skill"), paths.DirPerm755))

		ok, summary, err := defaultCheckSkills(root)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Contains(t, summary, "no workspace skill files found")
	})

	t.Run("git_status_non_repo_and_porcelain_quoted_runtime_lines", func(t *testing.T) {
		t.Parallel()
		clean, _, err := defaultCheckGitStatusWithOptions(t.TempDir(), false)
		assert.False(t, clean)
		require.Error(t, err)

		assert.False(t, isAllowedUntrackedRuntimePorcelainLine("??   "))
		assert.True(t, isAllowedUntrackedRuntimePorcelainLine(`?? ".zqk/cache.db"`))
	})
}

func TestReleaseNotesChecker_NegativeAndDirectoryBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("constructor_and_file_validation_errors", func(t *testing.T) {
		t.Parallel()
		_, err := NewReleaseNotesChecker(ReleaseNotesOptions{ReleasesDir: "  "})
		require.Error(t, err)

		dir := t.TempDir()
		checker, err := NewReleaseNotesChecker(ReleaseNotesOptions{
			ReleasesDir:               dir,
			MinCharacterCount:         0,
			RequiredSections:          nil,
			DisallowUnexpandedStubs:   true,
			DisallowInternalKernelIDs: true,
		})
		require.NoError(t, err)
		assert.Equal(t, 2000, checker.opts.MinCharacterCount)
		assert.Len(t, checker.opts.RequiredSections, 3)

		_, err = checker.VerifyFile("   ")
		require.Error(t, err)
		_, err = checker.VerifyFile(filepath.Join(dir, "missing.md"))
		require.Error(t, err)
	})

	t.Run("detects_stubs_and_track_markers", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		checker, err := NewReleaseNotesChecker(ReleaseNotesOptions{
			ReleasesDir:               dir,
			MinCharacterCount:         10,
			RequiredSections:          []string{"Highlights"},
			DisallowUnexpandedStubs:   true,
			DisallowInternalKernelIDs: true,
		})
		require.NoError(t, err)

		trackMarker := "// " + "TRACK" + ": " + "BLI-999"
		badPath := writeBoundaryFile(t, filepath.Join(dir, "v1.0.0.md"), "## Highlights\nTODO finish section\n"+trackMarker+"\n")
		res, err := checker.VerifyFile(badPath)
		require.NoError(t, err)
		assert.False(t, res.Passed)
		joined := strings.Join(res.Issues, "; ")
		assert.Contains(t, joined, "unexpanded stub markers")
		assert.Contains(t, joined, "studio TRACK markers")
	})

	t.Run("verify_all_error_and_skip_paths", func(t *testing.T) {
		t.Parallel()
		missingChecker, err := NewReleaseNotesChecker(ReleaseNotesOptions{ReleasesDir: filepath.Join(t.TempDir(), "nonexistent")})
		require.NoError(t, err)
		_, err = missingChecker.VerifyAll()
		require.Error(t, err)

		emptyDir := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(emptyDir, "subdir"), paths.DirPerm755))
		writeBoundaryFile(t, filepath.Join(emptyDir, "README.md"), "not a versioned note")
		writeBoundaryFile(t, filepath.Join(emptyDir, "v1.0.0.txt"), "not markdown")

		emptyChecker, err := NewReleaseNotesChecker(ReleaseNotesOptions{ReleasesDir: emptyDir, MinCharacterCount: 10, RequiredSections: []string{"Highlights"}})
		require.NoError(t, err)
		_, err = emptyChecker.VerifyAll()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no release note markdown files found")

		writeBoundaryFile(t, filepath.Join(emptyDir, "v1.0.0.md"), "too short")
		allRes, err := emptyChecker.VerifyAll()
		require.NoError(t, err)
		assert.False(t, allRes.AllPassed)
		assert.Equal(t, 1, allRes.FailedFiles)
	})
}

func TestReleaseNotesSynth_SortingBreakingAndGitParseBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("empty_cleaned_description_falls_back_to_raw_subject", func(t *testing.T) {
		t.Parallel()
		entry := ParseReleaseNotesCommit(ReleaseNotesCommit{
			Hash:    "abcdef1234567890",
			Subject: "feat: [BLI-123] (#42)",
		})
		assert.Equal(t, "feat: [BLI-123] (#42)", entry.Description)
		assert.Equal(t, []string{"#42"}, entry.PRNumbers)
	})

	t.Run("deterministic_sort_tiebreakers_and_breaking_multi_pr_format", func(t *testing.T) {
		t.Parallel()
		draft, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
			Version: boundaryReleaseVersion,
			Date:    boundaryReleaseDate,
			Commits: []ReleaseNotesCommit{
				{Hash: "bbbbbbbbb", Subject: "feat(cli)!: zeta capability (#20, #10)"},
				{Hash: "aaaaaaaaa", Subject: "feat(cli): alpha capability"},
				{Hash: "ccccccccc", Subject: "feat(cli): alpha capability"},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, draft)
		assert.Contains(t, draft.Markdown, "**BREAKING** **`cli`**: zeta capability (PRs #10, #20)")

		feats := findSectionEntries(draft.Sections, CategoryFeatures)
		require.Len(t, feats, 3)
		assert.Equal(t, "aaaaaaaaa", feats[0].Hash)
		assert.Equal(t, "ccccccccc", feats[1].Hash)
		assert.Equal(t, "bbbbbbbbb", feats[2].Hash)
	})

	t.Run("find_missing_section_and_empty_git_log_record_skip", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, findSectionEntries(nil, CategoryFeatures))
		parsed := parseGitLogRecords(gitFieldSeparator + gitFieldSeparator + "body-only" + gitRecordSeparator)
		assert.Empty(t, parsed)
	})
}
