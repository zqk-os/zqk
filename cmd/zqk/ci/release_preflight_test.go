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
