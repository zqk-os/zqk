// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestClassifyConventionalCommitAndCategoryTitle(t *testing.T) {
	t.Parallel()

	cases := []struct {
		commitType string
		wantCat    ReleaseNotesCategory
		wantTitle  string
	}{
		{"feat", CategoryFeatures, "Features"},
		{"FEAT", CategoryFeatures, "Features"},
		{"fix", CategoryFixes, "Fixes"},
		{"revert", CategoryFixes, "Fixes"},
		{"perf", CategoryPerfCI, "Performance & CI"},
		{"ci", CategoryPerfCI, "Performance & CI"},
		{"build", CategoryPerfCI, "Performance & CI"},
		{"test", CategoryPerfCI, "Performance & CI"},
		{"docs", CategoryDocsMaint, "Docs & Maintenance"},
		{"chore", CategoryDocsMaint, "Docs & Maintenance"},
		{"refactor", CategoryDocsMaint, "Docs & Maintenance"},
		{"style", CategoryDocsMaint, "Docs & Maintenance"},
		{"unknown", CategoryDocsMaint, "Docs & Maintenance"},
		{"", CategoryDocsMaint, "Docs & Maintenance"},
	}

	for _, tc := range cases {
		cat := ClassifyConventionalCommit(tc.commitType)
		assert.Equal(t, tc.wantCat, cat, "type=%q", tc.commitType)
		assert.Equal(t, tc.wantTitle, CategoryTitle(cat), "cat=%q", cat)
	}

	assert.Equal(t, "Docs & Maintenance", CategoryTitle(ReleaseNotesCategory("custom")))
}

func TestExtractPRNumbersAndBLIIDs(t *testing.T) {
	t.Parallel()

	prs := ExtractPRNumbers(
		"feat(ci): add synthesizer (#2860) and refs PR #2852, #2855",
		"Follow-up to #2852 and #900; ignore foo#123 and #0",
	)
	assert.Equal(t, []string{"#900", "#2852", "#2855", "#2860"}, prs)
	assert.Nil(t, ExtractPRNumbers("no pull request references here"))

	blis := ExtractBLIIDs(
		"[BLI-1797207355113662000-79a83850] perf(ci): shard integration suite",
		"Refs: BLI-1797213245639976000-2752885f and BLI-1797207355113662000-79a83850 and BLI-42",
	)
	assert.Equal(t, []string{
		"BLI-1797207355113662000-79a83850",
		"BLI-1797213245639976000-2752885f",
		"BLI-42",
	}, blis)
	assert.Nil(t, ExtractBLIIDs("no backlog items here"))
}

func TestParseReleaseNotesCommit(t *testing.T) {
	t.Parallel()

	t.Run("leading BLI prefix before conventional type", func(t *testing.T) {
		entry := ParseReleaseNotesCommit(ReleaseNotesCommit{
			Hash:    "d4ea77972abcdef1234567890",
			Subject: "[BLI-1797207355113662000-79a83850] perf(ci,test): 4-way CI sharding (#2860)",
		})
		assert.Equal(t, "d4ea77972", entry.ShortHash)
		assert.Equal(t, "perf", entry.Type)
		assert.Equal(t, "ci,test", entry.Scope)
		assert.Equal(t, CategoryPerfCI, entry.Category)
		assert.Equal(t, "4-way CI sharding", entry.Description)
		assert.Equal(t, []string{"#2860"}, entry.PRNumbers)
		assert.Equal(t, []string{"BLI-1797207355113662000-79a83850"}, entry.BLIIDs)
		assert.False(t, entry.Breaking)
	})

	t.Run("inline BLI and breaking bang", func(t *testing.T) {
		entry := ParseReleaseNotesCommit(ReleaseNotesCommit{
			Hash:    "287e70cd5",
			Subject: "feat(system)!: add audited CAS-vs-WAL reconciliation [BLI-1797207339887136000-f4ac9e9d] (#2857)",
		})
		assert.Equal(t, "feat", entry.Type)
		assert.Equal(t, "system", entry.Scope)
		assert.Equal(t, CategoryFeatures, entry.Category)
		assert.True(t, entry.Breaking)
		assert.Equal(t, "add audited CAS-vs-WAL reconciliation", entry.Description)
		assert.Equal(t, []string{"#2857"}, entry.PRNumbers)
		assert.Equal(t, []string{"BLI-1797207339887136000-f4ac9e9d"}, entry.BLIIDs)
	})

	t.Run("breaking change in commit body and non-conventional fallback", func(t *testing.T) {
		entry := ParseReleaseNotesCommit(ReleaseNotesCommit{
			Hash:    "abc123",
			Subject: "Update release checklist (#2855, #2856)",
			Body:    "BREAKING CHANGE: drops legacy flag\nRefs BLI-1797213245639976000-2752885f",
		})
		assert.Equal(t, "abc123", entry.ShortHash)
		assert.Empty(t, entry.Type)
		assert.Empty(t, entry.Scope)
		assert.Equal(t, CategoryDocsMaint, entry.Category)
		assert.True(t, entry.Breaking)
		assert.Equal(t, "Update release checklist", entry.Description)
		assert.Equal(t, []string{"#2855", "#2856"}, entry.PRNumbers)
		assert.Equal(t, []string{"BLI-1797213245639976000-2752885f"}, entry.BLIIDs)
	})
}

func TestSynthesizeReleaseNotes_DeterministicAndFormatted(t *testing.T) {
	t.Parallel()

	commitsA := []ReleaseNotesCommit{
		{
			Hash:    "111111111111",
			Subject: "docs(release): finalize v0.12.1 notes (#2855)",
		},
		{
			Hash:    "222222222222",
			Subject: "fix(release): pass --new-bundle-format=false to cosign (#2858)",
		},
		{
			Hash:    "333333333333",
			Subject: "[BLI-1797207355113662000-79a83850] perf(ci,test): 4-way CI sharding (#2860)",
		},
		{
			Hash:    "444444444444",
			Subject: "feat(system): add audited CAS-vs-WAL reconciliation [BLI-1797207339887136000-f4ac9e9d] (#2857)",
		},
		{
			Hash:    "555555555555",
			Subject: "feat(feed): auto-expire stale peer-ack awaits (#2859)",
		},
		{
			Hash:    "",
			Subject: "   ",
		},
	}

	// Reversed commit order must produce byte-for-byte identical Markdown!
	commitsB := make([]ReleaseNotesCommit, len(commitsA))
	for i := range commitsA {
		commitsB[i] = commitsA[len(commitsA)-1-i]
	}

	draftA, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version: "v0.13.0",
		FromRef: "v0.12.1",
		ToRef:   "HEAD",
		Date:    "December 13, 2026",
		Commits: commitsA,
	})
	require.NoError(t, err)

	draftB, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version: "v0.13.0",
		FromRef: "v0.12.1",
		ToRef:   "HEAD",
		Date:    "December 13, 2026",
		Commits: commitsB,
	})
	require.NoError(t, err)

	assert.Equal(t, draftA.Markdown, draftB.Markdown)
	assert.Equal(t, 5, draftA.CommitCount)
	assert.Equal(t, "v0.12.1..HEAD", draftA.CommitRange)
	assert.Equal(t, []string{"#2855", "#2857", "#2858", "#2859", "#2860"}, draftA.PRNumbers)
	assert.Equal(t, []string{
		"BLI-1797207339887136000-f4ac9e9d",
		"BLI-1797207355113662000-79a83850",
	}, draftA.BLIIDs)

	assert.Contains(t, draftA.Markdown, "# Release Notes: ZQK Knowledge Kernel v0.13.0 — Draft Release Notes")
	assert.Contains(t, draftA.Markdown, "**Release Version**: `v0.13.0`")
	assert.Contains(t, draftA.Markdown, "**Target Date**: December 13, 2026")
	assert.Contains(t, draftA.Markdown, "**Commit Range**: `v0.12.1..HEAD` (5 commits)")
	assert.Contains(t, draftA.Markdown, "## Highlights & Strategic Capabilities")
	assert.Contains(t, draftA.Markdown, "### Features")
	assert.Contains(t, draftA.Markdown, "### Fixes")
	assert.Contains(t, draftA.Markdown, "### Performance & CI")
	assert.Contains(t, draftA.Markdown, "### Docs & Maintenance")
	assert.Contains(t, draftA.Markdown, "## Community Issue Burndown & Bug Fixes")
	assert.Contains(t, draftA.Markdown, "## Upgrade Guide")
	assert.Contains(t, draftA.Markdown, "cosign verify-blob")
	assert.Contains(t, draftA.Markdown, `--certificate-identity "https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v0.13.0"`)
	assert.Contains(t, draftA.Markdown, `--certificate-oidc-issuer "https://token.actions.githubusercontent.com"`)
	assert.Contains(t, draftA.Markdown, `"zqk_0.13.0_checksums.txt"`)
	assert.Contains(t, draftA.Markdown, "BLI-1797207339887136000-f4ac9e9d")
	assert.Contains(t, draftA.Markdown, "**Linked PRs (5):**")
	assert.Contains(t, draftA.Markdown, "**Linked BLI Evidence (2):**")

	// Verify rendered output satisfies ReleaseNotesChecker required sections and stub/TRACK guards.
	tmpDir := t.TempDir()
	notePath := filepath.Join(tmpDir, "v0.13.0.md")
	require.NoError(t, fileutil.WriteFile(notePath, []byte(draftA.Markdown), paths.FilePerm644))
	checker, err := NewReleaseNotesChecker(ReleaseNotesOptions{
		ReleasesDir:               tmpDir,
		MinCharacterCount:         100,
		DisallowUnexpandedStubs:   true,
		DisallowInternalKernelIDs: true,
	})
	require.NoError(t, err)
	res, err := checker.VerifyFile(notePath)
	require.NoError(t, err)
	assert.True(t, res.Passed, "issues: %v", res.Issues)
}

func TestSynthesizeReleaseNotes_StripInternalIDsPassesPublicHygiene(t *testing.T) {
	t.Parallel()

	draft, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version:          "v0.13.0",
		FromRef:          "v0.12.1",
		ToRef:            "HEAD",
		Date:             "December 13, 2026",
		StripInternalIDs: true,
		Commits: []ReleaseNotesCommit{
			{
				Hash:    "abcdef123456",
				Subject: "feat(ci): add release notes synthesis BLI-1797213245639976000-2752885f (#2862)",
			},
			{
				Hash:    "fedcba654321",
				Subject: "chore: cleanup without PR",
			},
		},
	})
	require.NoError(t, err)

	// Structured draft retains BLI metadata for auditability, while Markdown scrubs it.
	assert.Equal(t, []string{"BLI-1797213245639976000-2752885f"}, draft.BLIIDs)
	assert.NotContains(t, draft.Markdown, "BLI-1797213245639976000-2752885f")
	assert.NotContains(t, draft.Markdown, "Linked BLI Evidence")
	assert.Contains(t, draft.Markdown, "(`fedcba654`)")

	hygiene := checkPublicDocsHygiene(draft.Markdown, true, "docs/releases/v0.13.0.md")
	assert.Equal(t, PreflightStatusPass, hygiene.Status, hygiene.Detail)
}

func TestScrubInternalIDs_AllKernelPrefixesAndPreservesPublicRefs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "parenthesized TDE nanos-hex",
			in:   "fix release notes generator (TDE-1796628962463654000-39b1cf28)",
			want: "fix release notes generator",
		},
		{
			name: "parenthesized comma-separated TDE and BLI",
			in:   "harden preflight gate (TDE-1796628962463654000-39b1cf28, BLI-1797207355113662000-79a83850)",
			want: "harden preflight gate",
		},
		{
			name: "bracketed comma-separated REQ and CRIT",
			in:   "validate contract [REQ-1796628962463654000-11223344, CRIT-1796628962463654000-55667788] cleanly",
			want: "validate contract cleanly",
		},
		{
			name: "inline MIL EPC TST ADR DEC POL and CHA",
			in:   "track MIL-1796628962463654000-aabbccdd EPC-1796628962463654000-11223344 TST-1796628962463654000-deadbeef ADR-1796628962463654000-cafebabe DEC-1796628962463654000-01234567 POL-1796628962463654000-89abcdef CHA-123456 done",
			want: "track done",
		},
		{
			name: "parenthesized GOAL and PRI",
			in:   "ship milestone (GOAL-1795573458004896000-ab764af3; PRI-1796442381641841000-e161da43)",
			want: "ship milestone",
		},
		{
			name: "mixed parenthesized public policy and internal TDE",
			in:   "enforce gate (POL-WORKFLOW-002, TDE-1796628962463654000-39b1cf28)",
			want: "enforce gate (POL-WORKFLOW-002)",
		},
		{
			name: "mixed parenthesized internal TDE and public ADR",
			in:   "document design (TDE-1796628962463654000-39b1cf28, ADR-001)",
			want: "document design (ADR-001)",
		},
		{
			name: "preserves non-nanos identifiers and function call parens",
			in:   "enforce POL-WORKFLOW-002 and ADR-001 via Close() on shutdown (TDE-1796628962463654000-39b1cf28)",
			want: "enforce POL-WORKFLOW-002 and ADR-001 via Close() on shutdown",
		},
		{
			name: "preserves clean text without internal IDs",
			in:   "implement POL-WORKFLOW-002, ADR-001, REQ-001, and BLI-42 with Close()",
			want: "implement POL-WORKFLOW-002, ADR-001, REQ-001, and BLI-42 with Close()",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := scrubInternalIDs(tc.in)
			assert.Equal(t, tc.want, got)
			assert.NotContains(t, got, "  ")
		})
	}
}

func TestSynthesizeReleaseNotes_StripAllKernelIDPrefixesEndToEnd(t *testing.T) {
	t.Parallel()

	draft, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version:          "v0.13.0",
		FromRef:          "v0.12.2",
		ToRef:            "HEAD",
		Date:             "December 15, 2026",
		StripInternalIDs: true,
		Commits: []ReleaseNotesCommit{
			{
				Hash:    "111111111111",
				Subject: "fix(releasegate): scrub technical debt ref (TDE-1796628962463654000-39b1cf28) (#2901)",
			},
			{
				Hash:    "222222222222",
				Subject: "feat(kernel): enforce POL-WORKFLOW-002 and ADR-001 (REQ-1796628962463654000-11223344, CRIT-1796628962463654000-55667788) (#2902)",
			},
			{
				Hash:    "333333333333",
				Subject: "perf(ci): link MIL-1796628962463654000-aabbccdd EPC-1796628962463654000-11223344 TST-1796628962463654000-deadbeef (#2903)",
			},
			{
				Hash:    "444444444444",
				Subject: "docs(arch): finalize ADR-1796628962463654000-cafebabe DEC-1796628962463654000-01234567 POL-1796628962463654000-89abcdef (#2904)",
			},
		},
	})
	require.NoError(t, err)

	leakedTokens := []string{
		"TDE-1796628962463654000-39b1cf28",
		"REQ-1796628962463654000-11223344",
		"CRIT-1796628962463654000-55667788",
		"MIL-1796628962463654000-aabbccdd",
		"EPC-1796628962463654000-11223344",
		"TST-1796628962463654000-deadbeef",
		"ADR-1796628962463654000-cafebabe",
		"DEC-1796628962463654000-01234567",
		"POL-1796628962463654000-89abcdef",
		"()",
		"[]",
	}
	for _, tok := range leakedTokens {
		assert.NotContains(t, draft.Markdown, tok)
	}

	// Non-nanos public references must remain intact.
	assert.Contains(t, draft.Markdown, "POL-WORKFLOW-002")
	assert.Contains(t, draft.Markdown, "ADR-001")

	hygiene := checkPublicDocsHygiene(draft.Markdown, true, "docs/releases/v0.13.0.md")
	assert.Equal(t, PreflightStatusPass, hygiene.Status, hygiene.Detail)
}

func TestSynthesizeReleaseNotes_EmptyCommitsAndValidation(t *testing.T) {
	t.Parallel()

	_, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version: "0.13.0",
		Commits: []ReleaseNotesCommit{},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid release version")

	_, err = SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version: "v0.13.0",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repository root cannot be blank")

	emptyDraft, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		Version: "v0.13.0",
		ToRef:   "HEAD",
		Commits: []ReleaseNotesCommit{},
	})
	require.NoError(t, err)
	assert.Equal(t, 0, emptyDraft.CommitCount)
	assert.Contains(t, emptyDraft.Markdown, "No commits were found in `HEAD` for `v0.13.0`.")
	assert.Contains(t, emptyDraft.Markdown, "No dedicated bug-fix commits recorded in this range.")
	assert.Equal(t, "", RenderReleaseNotesMarkdown(nil))
}

func TestSynthesizeReleaseNotes_GitRepoTagRangeAndAutoResolve(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), string(out))
	}

	runGit("init", "-q")
	runGit("config", "user.email", "test@zqk.dev")
	runGit("config", "user.name", "ZQK Test")

	writeAndCommit := func(filename, content, msg string) {
		t.Helper()
		require.NoError(t, fileutil.WriteFile(filepath.Join(repo, filename), []byte(content), paths.FilePerm644))
		runGit("add", filename)
		runGit("commit", "-q", "-m", msg)
	}

	// Commit before any tag
	writeAndCommit("a.txt", "1", "feat(core): initial commit (#100)")
	// Without tags, FromRef auto-resolves to empty -> uses HEAD
	draftNoTag, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		RepoRoot: repo,
		Version:  "v0.1.0",
		Date:     "December 13, 2026",
	})
	require.NoError(t, err)
	assert.Equal(t, "HEAD", draftNoTag.CommitRange)
	assert.Equal(t, 1, draftNoTag.CommitCount)

	// Tag v0.12.0 and a non-semver tag, then add commits for v0.13.0
	runGit("tag", "v0.12.0")
	runGit("tag", "nightly-2026")
	writeAndCommit("b.txt", "2", "feat(ci): add release notes synthesis [BLI-1797213245639976000-2752885f] (#2862)")
	writeAndCommit("c.txt", "3", "fix(daemon): close leaked pipe on reload (#2863)")

	draftAuto, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		RepoRoot: repo,
		Version:  "v0.13.0",
		Date:     "December 13, 2026",
	})
	require.NoError(t, err)
	assert.Equal(t, "v0.12.0", draftAuto.FromRef)
	assert.Equal(t, "v0.12.0..HEAD", draftAuto.CommitRange)
	assert.Equal(t, 2, draftAuto.CommitCount)
	assert.Equal(t, []string{"#2862", "#2863"}, draftAuto.PRNumbers)
	assert.Equal(t, []string{"BLI-1797213245639976000-2752885f"}, draftAuto.BLIIDs)

	// Invalid range fails closed
	_, err = SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		RepoRoot: repo,
		Version:  "v0.13.0",
		FromRef:  "v99.99.99",
		ToRef:    "HEAD",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read git commit range")

	// Tag matching target version is skipped when auto-resolving previous tag
	runGit("tag", "v0.13.0")
	draftSkipSameTag, err := SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		RepoRoot: repo,
		Version:  "v0.13.0",
	})
	require.NoError(t, err)
	assert.Equal(t, "v0.12.0", draftSkipSameTag.FromRef)
	assert.NotEmpty(t, draftSkipSameTag.TargetDate)

	// Non-git directory fails closed when auto-resolving tags
	_, err = SynthesizeReleaseNotes(ReleaseNotesSynthOptions{
		RepoRoot: t.TempDir(),
		Version:  "v0.13.0",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list git tags")
}
