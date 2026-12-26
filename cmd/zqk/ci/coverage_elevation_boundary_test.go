package ci

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/releasegate"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingCIWriter struct{}

func (failingCIWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("simulated ci output write failure")
}

func setupBoundTestGitRepo(t *testing.T) string {
	t.Helper()
	repo, headSHA := setupTestGitRepo(t)
	require.NotEmpty(t, headSHA)
	t.Setenv("ZQK_PROJECT_ROOT", repo)
	return repo
}

func TestCI_SourceRepoGitCommitAndFlagBagBoundaries(t *testing.T) {
	// Missing go.mod returns false cleanly.
	assert.False(t, isZQKSourceRepo(t.TempDir()))

	// Initialized git repo with zero commits fails HEAD verification cleanly.
	emptyGitRepo := t.TempDir()
	initCmd := testkit.ManagedCommand(t, t.Context(), "git", "init", "-q")
	initCmd.Dir = emptyGitRepo
	out, err := initCmd.CombinedOutput()
	require.NoError(t, err, "git init failed: %s", string(out))
	errNoCommit := ensureGitRepoWithCommit(emptyGitRepo, "ci checkout")
	require.Error(t, errNoCommit)
	assert.Contains(t, errNoCommit.Error(), "at least one commit")

	// Non-git root fails runLocalCICheckout before flag extraction.
	nonGitDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(nonGitDir, paths.ProjectDataDir), paths.DirPerm755))
	t.Setenv("ZQK_PROJECT_ROOT", nonGitDir)
	errCheckoutNonGit := runLocalCICheckout(&cobra.Command{Use: "checkout"})
	require.Error(t, errCheckoutNonGit)
	assert.Contains(t, errCheckoutNonGit.Error(), "requires a git repository")

	// Bare command triggers FlagBag errors in runCIRun and runLocalCICheckout.
	require.Error(t, runCIRun(&cobra.Command{Use: "bare"}, nil))

	_ = setupBoundTestGitRepo(t)
	errCheckoutFlags := runLocalCICheckout(&cobra.Command{Use: "bare"})
	require.Error(t, errCheckoutFlags)
	assert.Contains(t, errCheckoutFlags.Error(), "local-ci checkout failed")

	// Minimal fake ZQK source repo reaches FlagBag error check in runCIInit.
	fakeZQK := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(fakeZQK, "go.mod"), []byte("module github.com/zqk-os/zqk\n"), paths.FilePerm644))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(fakeZQK, "cmd", "zqk"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fakeZQK, "cmd", "zqk", "main.go"), []byte("package main\n"), paths.FilePerm644))
	t.Setenv("ZQK_PROJECT_ROOT", fakeZQK)
	errInitFlags := runCIInit(&cobra.Command{Use: "bare"}, nil)
	require.Error(t, errInitFlags)
	assert.Contains(t, errInitFlags.Error(), "ci init failed")
}

func TestCIReleaseNotes_FlagOutputAndFormatErrorBoundaries(t *testing.T) {
	// Missing --repo-root flag on bare command fails resolveRepoRootFlag and runReleaseNotes.
	_, errResolve := resolveRepoRootFlag(&cobra.Command{Use: "bare"})
	require.Error(t, errResolve)
	require.Error(t, runReleaseNotes(&cobra.Command{Use: "bare"}, nil))

	repo := setupBoundTestGitRepo(t)

	// Command with only --repo-root reaches FlagBag error in runReleaseNotes.
	partialCmd := &cobra.Command{Use: "release-notes"}
	partialCmd.Flags().String(flagRepoRoot, repo, "")
	errPartial := runReleaseNotes(partialCmd, nil)
	require.Error(t, errPartial)
	assert.Contains(t, errPartial.Error(), "release notes synthesis failed")

	// Regular file blocking parent directory triggers MkdirAll error cross-OS.
	blockedParent := filepath.Join(repo, "blocked-parent")
	require.NoError(t, fileutil.WriteFile(blockedParent, []byte("file-not-dir"), paths.FilePerm644))
	mkdirCmd := NewCICmd()
	mkdirCmd.SetArgs([]string{"release-notes", "--version", "v0.12.0", "--output", filepath.Join("blocked-parent", "notes.md")})
	mkdirCmd.SetOut(&bytes.Buffer{})
	mkdirCmd.SetErr(&bytes.Buffer{})
	errMkdir := mkdirCmd.Execute()
	require.Error(t, errMkdir)
	assert.Contains(t, errMkdir.Error(), "create output directory")

	// Existing directory at target path with --force triggers WriteFileAtomic error cross-OS.
	existingDir := filepath.Join(repo, "existing-out-dir")
	require.NoError(t, fileutil.MkdirAll(existingDir, paths.DirPerm755))
	writeCmd := NewCICmd()
	writeCmd.SetArgs([]string{"release-notes", "--version", "v0.12.0", "--output", "existing-out-dir", "--force"})
	writeCmd.SetOut(&bytes.Buffer{})
	writeCmd.SetErr(&bytes.Buffer{})
	errWrite := writeCmd.Execute()
	require.Error(t, errWrite)
	assert.Contains(t, errWrite.Error(), "write")

	// Unsupported format and unmarshalable payload cover writeReleaseNotesStructured error branches.
	outCmd := &cobra.Command{Use: "release-notes"}
	outCmd.SetOut(&bytes.Buffer{})
	errBadFmt := writeReleaseNotesStructured(outCmd, cli.OutputFormat("unsupported-ci-format"), map[string]any{})
	require.Error(t, errBadFmt)
	assert.Contains(t, errBadFmt.Error(), "unsupported output format")

	errFmtFail := writeReleaseNotesStructured(outCmd, cli.FormatJSON, make(chan int))
	require.Error(t, errFmtFail)
	assert.Contains(t, errFmtFail.Error(), "failed to format release notes output")
}

func TestCIReleasePreflight_FlagWriteAndDocsParityErrorBoundaries(t *testing.T) {
	repo := setupBoundTestGitRepo(t)

	// Command with only --repo-root triggers FlagBag error in runReleasePreflight.
	partialCmd := &cobra.Command{Use: "release-preflight"}
	partialCmd.Flags().String(flagRepoRoot, repo, "")
	errPartial := runReleasePreflight(partialCmd, nil)
	require.Error(t, errPartial)
	assert.Contains(t, errPartial.Error(), "release pre-flight failed")

	// Failing output writer propagates writePreflightReport error.
	writePreflightFixtureNotes(t, repo, "v0.12.1", "# Release v0.12.1\n")
	failCmd := NewCICmd()
	failCmd.SetArgs([]string{"release-preflight", "--version", "v0.12.1", "--skip-git"})
	failCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingCIWriter{}))
	failCmd.SetOut(failingCIWriter{})
	failCmd.SetErr(failingCIWriter{})
	errWrite := failCmd.Execute()
	require.Error(t, errWrite)
	assert.Contains(t, errWrite.Error(), "simulated ci output write failure")

	// Blank repo root causes VerifyReleaseDocsParity error in appendDocsParityChecks.
	errParity := appendDocsParityChecks(
		&releasegate.PreflightReport{Version: "v0.12.1"},
		"   ",
		"v0.12.1",
		"",
		"",
		"",
		releasegate.DiscoveredReleaseSurfaces{},
	)
	require.Error(t, errParity)
	assert.Contains(t, errParity.Error(), "repository root cannot be blank")
}

func TestCIReleasePreflight_DocsPortalAndGuidesLinkBoundaries(t *testing.T) {
	t.Parallel()

	// Missing docs-portal root fails stat check.
	missingChk := checkDocsPortalRootParity(filepath.Join(t.TempDir(), "does-not-exist"), "v0.12.1")
	assert.Equal(t, releasegate.PreflightStatusFail, missingChk.Status)
	assert.Contains(t, missingChk.Detail, "unreadable")

	// Regular file passed as docs-portal root fails directory check.
	filePortal := filepath.Join(t.TempDir(), "portal.html")
	require.NoError(t, fileutil.WriteFile(filePortal, []byte("<html>v0.12.1</html>"), paths.FilePerm644))
	fileChk := checkDocsPortalRootParity(filePortal, "v0.12.1")
	assert.Equal(t, releasegate.PreflightStatusFail, fileChk.Status)
	assert.Contains(t, fileChk.Detail, "not a directory")

	// Empty directory with zero HTML files fails.
	emptyPortal := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(emptyPortal, "readme.txt"), []byte("v0.12.1"), paths.FilePerm644))
	emptyChk := checkDocsPortalRootParity(emptyPortal, "v0.12.1")
	assert.Equal(t, releasegate.PreflightStatusFail, emptyChk.Status)
	assert.Contains(t, emptyChk.Detail, "no .html files found")

	// Broken symlink to .html triggers ReadFile + WalkDir error cross-OS without chmod 000.
	symlinkPortal := t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(symlinkPortal, "missing-target.html"), filepath.Join(symlinkPortal, "broken.html")))
	symlinkChk := checkDocsPortalRootParity(symlinkPortal, "v0.12.1")
	assert.Equal(t, releasegate.PreflightStatusFail, symlinkChk.Status)
	assert.Contains(t, symlinkChk.Detail, "failed scanning docs-portal HTML")

	// docs/guides/README.md as a directory triggers non-ENOENT read failure cross-OS.
	dirRepo := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirRepo, "docs", "guides", "README.md"), paths.DirPerm755))
	dirGuideChk := checkDocsGuidesRelativeLinks(dirRepo)
	assert.Equal(t, releasegate.PreflightStatusFail, dirGuideChk.Status)
	assert.Contains(t, dirGuideChk.Detail, "unable to read")

	// Anchor, query-only, and query+fragment relative links cover helper edge paths.
	linksRepo := t.TempDir()
	guidesDir := filepath.Join(linksRepo, "docs", "guides")
	require.NoError(t, fileutil.MkdirAll(guidesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(guidesDir, "target.md"), []byte("# target\n"), paths.FilePerm644))
	readmeBody := strings.Join([]string{
		"[anchor](#top)",
		"[query-only](?tab=overview)",
		"[valid-query](target.md?ref=1#section)",
		"[external](https://example.com/docs)",
	}, "\n")
	require.NoError(t, fileutil.WriteFile(filepath.Join(guidesDir, "README.md"), []byte(readmeBody), paths.FilePerm644))
	linkChk := checkDocsGuidesRelativeLinks(linksRepo)
	assert.Equal(t, releasegate.PreflightStatusPass, linkChk.Status)
	assert.Contains(t, linkChk.Detail, "verified 1 relative link(s)")

	assert.True(t, isExternalOrAnchorLink(""))
	assert.True(t, isExternalOrAnchorLink("#anchor"))
	assert.Equal(t, "guide.md", stripLinkFragmentAndQuery("guide.md?foo=bar"))

	// Warning count formatting in recomputePreflightSummary.
	report := &releasegate.PreflightReport{
		Version: "v0.12.1",
		Checks: []releasegate.PreflightCheck{
			{Name: "p", Status: releasegate.PreflightStatusPass},
			{Name: "w", Status: releasegate.PreflightStatusWarn},
			{Name: "s", Status: releasegate.DocsParityStatusSkip},
		},
	}
	recomputePreflightSummary(report)
	assert.True(t, report.Passed)
	assert.Contains(t, report.Summary, "1 warning(s)")
	assert.Contains(t, report.Summary, "1 skipped")
}
