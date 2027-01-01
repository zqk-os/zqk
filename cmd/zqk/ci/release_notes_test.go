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
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/releasegate"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func executeReleaseNotes(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewCICmd()
	fullArgs := append([]string{"release-notes"}, args...)
	cmd.SetArgs(fullArgs)
	stdout := bytes.NewBuffer(nil)
	stderr := bytes.NewBuffer(nil)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), stdout))
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	err := cmd.Execute()
	return stdout.String(), err
}

func runFixtureGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), string(out))
}

func setupReleaseNotesFixtureRepo(t *testing.T) string {
	t.Helper()
	repo, _ := setupTestGitRepo(t)
	runFixtureGit(t, repo, "tag", "v0.12.1")

	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "feat.txt"), []byte("feat"), paths.FilePerm644))
	commitAllFixtureChanges(t, repo, "feat(ci): add deterministic release notes command [BLI-1797213245639976000-2752885f] (#2862)")

	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "fix.txt"), []byte("fix"), paths.FilePerm644))
	commitAllFixtureChanges(t, repo, "fix(release): avoid duplicate tag lookup (#2863)")

	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "perf.txt"), []byte("perf"), paths.FilePerm644))
	commitAllFixtureChanges(t, repo, "[BLI-1797207355113662000-79a83850] perf(ci): speed up test sharding (#2864)")

	return repo
}

func TestCICmd_ReleaseNotes_DryRunHumanJSONAndYAML(t *testing.T) {
	repo := setupReleaseNotesFixtureRepo(t)
	t.Setenv("ZQK_PROJECT_ROOT", repo)

	defaultOutPath := filepath.Join(repo, "docs", "releases", "v0.13.0.md")

	// Human dry-run prints Markdown and does not write any file
	humanOut, err := executeReleaseNotes(t, "--version", "v0.13.0", "--date", "December 13, 2026", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, humanOut, "# Release Notes: ZQK Knowledge Kernel v0.13.0 — Draft Release Notes")
	assert.Contains(t, humanOut, "**Commit Range**: `v0.12.1..HEAD` (3 commits)")
	assert.Contains(t, humanOut, "### Features")
	assert.Contains(t, humanOut, "### Fixes")
	assert.Contains(t, humanOut, "### Performance & CI")
	assert.Contains(t, humanOut, `--certificate-identity "https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v0.13.0"`)
	assert.Contains(t, humanOut, `--certificate-oidc-issuer "https://token.actions.githubusercontent.com"`)
	assert.Contains(t, humanOut, "BLI-1797213245639976000-2752885f")
	assert.False(t, fileutil.Exists(defaultOutPath), "dry-run must not write output file")

	// JSON dry-run
	jsonOut, err := executeReleaseNotes(t, "--version", "v0.13.0", "--date", "December 13, 2026", "--dry-run", "-f", "json")
	require.NoError(t, err)

	var parsed releaseNotesCLIOutput
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &parsed))
	assert.Equal(t, "v0.13.0", parsed.Version)
	assert.Equal(t, "v0.12.1..HEAD", parsed.CommitRange)
	assert.Equal(t, 3, parsed.CommitCount)
	assert.True(t, parsed.DryRun)
	assert.False(t, parsed.Written)
	assert.Equal(t, []string{"#2862", "#2863", "#2864"}, parsed.PRNumbers)
	assert.Equal(t, []string{
		"BLI-1797207355113662000-79a83850",
		"BLI-1797213245639976000-2752885f",
	}, parsed.BLIIDs)

	// YAML dry-run
	yamlOut, err := executeReleaseNotes(t, "--version", "v0.13.0", "--date", "December 13, 2026", "--dry-run", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "version: v0.13.0")
	assert.Contains(t, yamlOut, "dry_run: true")
	assert.Contains(t, yamlOut, "written: false")
}

func TestCICmd_ReleaseNotes_WriteOutputForceAndStripInternalIDs(t *testing.T) {
	t.Parallel()

	repo := setupReleaseNotesFixtureRepo(t)
	defaultOutPath := filepath.Join(repo, "docs", "releases", "v0.13.0.md")

	// Default write creates docs/releases/v0.13.0.md
	out, err := executeReleaseNotes(t, "--repo-root", repo, "--version", "v0.13.0", "--from", "v0.12.1", "--to", "HEAD", "--date", "December 13, 2026")
	require.NoError(t, err)
	assert.Contains(t, out, "Synthesized release notes for v0.13.0 (v0.12.1..HEAD, 3 commit(s))")
	require.True(t, fileutil.Exists(defaultOutPath))

	data, err := fileutil.ReadFile(defaultOutPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "BLI-1797213245639976000-2752885f")

	// Re-running without --force fails closed
	_, err = executeReleaseNotes(t, "--repo-root", repo, "--version", "v0.13.0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")

	// Re-running with --force and --strip-internal-ids overwrites cleanly and passes preflight hygiene
	jsonOut, err := executeReleaseNotes(t, "--repo-root", repo, "--version", "v0.13.0", "--force", "--strip-internal-ids", "-f", "json")
	require.NoError(t, err)

	var parsed releaseNotesCLIOutput
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &parsed))
	assert.True(t, parsed.Written)
	assert.False(t, parsed.DryRun)
	assert.True(t, parsed.StripInternalIDs)

	scrubbed, err := fileutil.ReadFile(defaultOutPath)
	require.NoError(t, err)
	assert.NotContains(t, string(scrubbed), "BLI-1797213245639976000-2752885f")

	// Verify custom relative and absolute --output paths
	customRel := filepath.Join("tmp", "custom-v0.13.0.md")
	_, err = executeReleaseNotes(t, "--repo-root", repo, "--version", "v0.13.0", "--output", customRel)
	require.NoError(t, err)
	assert.True(t, fileutil.Exists(filepath.Join(repo, customRel)))

	customAbs := filepath.Join(t.TempDir(), "abs-v0.13.0.md")
	_, err = executeReleaseNotes(t, "--repo-root", repo, "--version", "v0.13.0", "--output", customAbs)
	require.NoError(t, err)
	assert.True(t, fileutil.Exists(customAbs))

	// Verify scrubbed file passes releasegate.RunPreflight (skipping git since it's untracked in fixture)
	report, preflightErr := releasegate.RunPreflight(releasegate.PreflightOptions{
		ProjectRoot:          repo,
		Version:              "v0.13.0",
		RequireCleanWorktree: false,
	})
	require.NoError(t, preflightErr)
	assert.True(t, report.Passed, report.Summary)
}

func TestCICmd_ReleaseNotes_ErrorPaths(t *testing.T) {
	t.Parallel()

	// Non-git directory fails closed
	nonGit := t.TempDir()
	_, err := executeReleaseNotes(t, "--repo-root", nonGit, "--version", "v0.13.0", "--dry-run")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires a git repository")

	// Invalid SemVer fails closed
	repo := setupReleaseNotesFixtureRepo(t)
	_, err = executeReleaseNotes(t, "--repo-root", repo, "--version", "not-a-version", "--dry-run")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid release version")
}
