package resourcehygiene

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAllowlistedRootArtifactPatterns_Contract(t *testing.T) {
	t.Parallel()

	want := []string{"*.out", "*.test", "make_test.log", "dist-docs.tar.gz"}
	got := AllowlistedRootArtifactPatterns()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllowlistedRootArtifactPatterns() = %v, want %v", got, want)
	}

	opts := DefaultRootBuildArtifactOptions()
	if opts.DryRun {
		t.Fatalf("expected DefaultRootBuildArtifactOptions().DryRun == false")
	}
	if opts.MinAge != DefaultRootArtifactMinAge || opts.MinAge <= 0 {
		t.Fatalf("expected DefaultRootBuildArtifactOptions().MinAge == %v, got %v", DefaultRootArtifactMinAge, opts.MinAge)
	}
}

func TestIsAllowlistedRootArtifact_Contract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		want bool
	}{
		// Allowlisted ephemeral root artifacts
		{"coverage.out", true},
		{"cov.out", true},
		{"profile.OUT", true},
		{"pkg.test", true},
		{"zqk.test", true},
		{"make_test.log", true},
		{"dist-docs.tar.gz", true},

		// Non-allowlisted files, dotfiles, archives, and path traversal attempts
		{"", false},
		{" ", false},
		{" coverage.out ", false},
		{".", false},
		{"..", false},
		{".out", false},
		{".test", false},
		{"README.md", false},
		{"go.mod", false},
		{"Makefile", false},
		{"main.go", false},
		{"config.yaml", false},
		{"bootstrap.tar.gz", false},
		{"release.tar.gz", false},
		{"other.log", false},
		{"pkg/nested.out", false},
		{`pkg\nested.out`, false},
		{"../coverage.out", false},
		{"bin/zqk", false},
	}

	for _, tc := range cases {
		if got := IsAllowlistedRootArtifact(tc.name); got != tc.want {
			t.Errorf("IsAllowlistedRootArtifact(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCleanRootBuildArtifacts_OperationalDryRunAndLive(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	staleTime := now.Add(-2 * time.Hour)

	allowlisted := map[string]string{
		"coverage.out":     "mode: set\ncoverage payload\n",
		"cov.out":          "mode: atomic\n",
		"pkg.test":         "compiled-test-binary-bytes",
		"make_test.log":    "ok github.com/zqk-os/zqk/pkg/resourcehygiene\n",
		"dist-docs.tar.gz": "gzip-docs-bundle-payload",
	}
	var expectedBytes int64
	for name, body := range allowlisted {
		p := filepath.Join(root, name)
		if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if err := fileutil.Chtimes(p, staleTime, staleTime); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
		expectedBytes += int64(len(body))
	}

	keepFiles := []string{"README.md", "go.mod", "Makefile", "bootstrap.tar.gz"}
	for _, name := range keepFiles {
		p := filepath.Join(root, name)
		if err := fileutil.WriteFile(p, []byte("keep\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if err := fileutil.Chtimes(p, staleTime, staleTime); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
	}

	// 1. Dry-run reports exact counts & bytes without deleting.
	dryReport, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{
		DryRun: true,
		MinAge: 30 * time.Minute,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CleanRootBuildArtifacts dry-run: %v", err)
	}
	if !dryReport.DryRun {
		t.Fatalf("expected dryReport.DryRun == true")
	}
	if dryReport.MatchedCount != len(allowlisted) || dryReport.RemovedCount != 0 {
		t.Fatalf("dry-run counts = matched:%d removed:%d, want matched:%d removed:0",
			dryReport.MatchedCount, dryReport.RemovedCount, len(allowlisted))
	}
	if dryReport.BytesReclaimed != expectedBytes {
		t.Fatalf("dry-run bytes = %d, want %d", dryReport.BytesReclaimed, expectedBytes)
	}
	if len(dryReport.WouldRemove) != len(allowlisted) {
		t.Fatalf("dry-run WouldRemove = %v, want %d items", dryReport.WouldRemove, len(allowlisted))
	}
	for name := range allowlisted {
		if _, err := fileutil.Lstat(filepath.Join(root, name)); err != nil {
			t.Fatalf("dry-run unexpectedly deleted %s: %v", name, err)
		}
	}

	// 2. Live run deletes only the allowlisted stale artifacts and preserves non-allowlisted files.
	liveReport, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{
		DryRun: false,
		MinAge: 30 * time.Minute,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CleanRootBuildArtifacts live: %v", err)
	}
	if liveReport.DryRun {
		t.Fatalf("expected liveReport.DryRun == false")
	}
	if liveReport.MatchedCount != len(allowlisted) || liveReport.RemovedCount != len(allowlisted) {
		t.Fatalf("live counts = matched:%d removed:%d, want %d/%d",
			liveReport.MatchedCount, liveReport.RemovedCount, len(allowlisted), len(allowlisted))
	}
	if liveReport.BytesReclaimed != expectedBytes {
		t.Fatalf("live bytes = %d, want %d", liveReport.BytesReclaimed, expectedBytes)
	}
	for name := range allowlisted {
		if _, err := fileutil.Lstat(filepath.Join(root, name)); !fileutil.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted, stat err = %v", name, err)
		}
	}
	for _, name := range keepFiles {
		if _, err := fileutil.Lstat(filepath.Join(root, name)); err != nil {
			t.Fatalf("non-allowlisted file %s was unexpectedly removed: %v", name, err)
		}
	}
}

func TestCleanRootBuildArtifacts_HonorsMinAgeThreshold(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	stalePath := filepath.Join(root, "stale.out")
	freshPath := filepath.Join(root, "active.out")
	if err := fileutil.WriteFile(stalePath, []byte("stale-data"), paths.FilePerm600); err != nil {
		t.Fatalf("write stale.out: %v", err)
	}
	if err := fileutil.WriteFile(freshPath, []byte("active-data"), paths.FilePerm600); err != nil {
		t.Fatalf("write active.out: %v", err)
	}
	staleMTime := now.Add(-45 * time.Minute)
	freshMTime := now.Add(-5 * time.Minute)
	if err := fileutil.Chtimes(stalePath, staleMTime, staleMTime); err != nil {
		t.Fatalf("chtimes stale.out: %v", err)
	}
	if err := fileutil.Chtimes(freshPath, freshMTime, freshMTime); err != nil {
		t.Fatalf("chtimes active.out: %v", err)
	}

	// With MinAge=30m, only stale.out is removed; active.out is skipped as too_recent.
	rep, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{
		DryRun: false,
		MinAge: 30 * time.Minute,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CleanRootBuildArtifacts MinAge=30m: %v", err)
	}
	if rep.RemovedCount != 1 || len(rep.Removed) != 1 || rep.Removed[0] != "stale.out" {
		t.Fatalf("removed = %v (count %d), want [stale.out]", rep.Removed, rep.RemovedCount)
	}
	if _, err := fileutil.Lstat(freshPath); err != nil {
		t.Fatalf("fresh active.out should remain when newer than MinAge: %v", err)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0].Path != "active.out" || rep.Skipped[0].Reason != RootArtifactSkipTooRecent {
		t.Fatalf("skipped = %+v, want active.out (%s)", rep.Skipped, RootArtifactSkipTooRecent)
	}

	// Explicit MinAge=0 removes active.out immediately.
	repZero, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{
		DryRun: false,
		MinAge: 0,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("CleanRootBuildArtifacts MinAge=0: %v", err)
	}
	if repZero.RemovedCount != 1 || len(repZero.Removed) != 1 || repZero.Removed[0] != "active.out" {
		t.Fatalf("removed with MinAge=0 = %v, want [active.out]", repZero.Removed)
	}
	if _, err := fileutil.Lstat(freshPath); !fileutil.IsNotExist(err) {
		t.Fatalf("expected active.out to be removed when MinAge=0")
	}
}

func TestCleanRootBuildArtifacts_NegativeBoundarySafety(t *testing.T) {
	t.Parallel()

	// 1. Reject invalid projectRoot inputs and negative MinAge.
	regularFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(regularFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write regularFile: %v", err)
	}

	invalidCases := []struct {
		name string
		root string
		opts RootBuildArtifactOptions
	}{
		{"empty_root", "", RootBuildArtifactOptions{}},
		{"whitespace_root", "   \t ", RootBuildArtifactOptions{}},
		{"relative_root", "relative/path", RootBuildArtifactOptions{}},
		{"non_existent_root", filepath.Join(t.TempDir(), "missing"), RootBuildArtifactOptions{}},
		{"file_not_dir", regularFile, RootBuildArtifactOptions{}},
		{"negative_min_age", t.TempDir(), RootBuildArtifactOptions{MinAge: -time.Second}},
	}
	for _, tc := range invalidCases {
		if _, err := CleanRootBuildArtifacts(tc.root, tc.opts); err == nil {
			t.Errorf("case %s: expected error, got nil", tc.name)
		}
	}

	// 2. Symlinks (even pointing outside root), directories named *.out, and nested files must never be deleted.
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "secret.txt")
	if err := fileutil.WriteFile(outsideSecret, []byte("do-not-delete"), paths.FilePerm600); err != nil {
		t.Fatalf("write outsideSecret: %v", err)
	}

	evilSymlink := filepath.Join(root, "evil.out")
	if err := fileutil.Symlink(outsideSecret, evilSymlink); err != nil {
		t.Fatalf("symlink evil.out: %v", err)
	}

	dirOut := filepath.Join(root, "dir.out")
	if err := fileutil.MkdirAll(dirOut, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dir.out: %v", err)
	}
	dirOutChild := filepath.Join(dirOut, "inside.out")
	if err := fileutil.WriteFile(dirOutChild, []byte("keep"), paths.FilePerm600); err != nil {
		t.Fatalf("write dir.out/inside.out: %v", err)
	}

	nestedPkgOut := filepath.Join(root, "pkg", "nested.out")
	if err := fileutil.MkdirAll(filepath.Dir(nestedPkgOut), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pkg: %v", err)
	}
	if err := fileutil.WriteFile(nestedPkgOut, []byte("nested"), paths.FilePerm600); err != nil {
		t.Fatalf("write pkg/nested.out: %v", err)
	}

	casBlob := filepath.Join(root, paths.ProjectDataDir, "cas", "state.out")
	if err := fileutil.MkdirAll(filepath.Dir(casBlob), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk/cas: %v", err)
	}
	if err := fileutil.WriteFile(casBlob, []byte("live-cas"), paths.FilePerm600); err != nil {
		t.Fatalf("write .zqk/cas/state.out: %v", err)
	}

	binBinary := filepath.Join(root, paths.RepoBinDir, "zqk.test")
	if err := fileutil.MkdirAll(filepath.Dir(binBinary), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := fileutil.WriteFile(binBinary, []byte("active-bin"), paths.FilePerm600); err != nil {
		t.Fatalf("write bin/zqk.test: %v", err)
	}

	nonAllowlisted := filepath.Join(root, "bootstrap.tar.gz")
	if err := fileutil.WriteFile(nonAllowlisted, []byte("archive"), paths.FilePerm600); err != nil {
		t.Fatalf("write bootstrap.tar.gz: %v", err)
	}

	rep, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{DryRun: false, MinAge: 0})
	if err != nil {
		t.Fatalf("CleanRootBuildArtifacts negative boundary: %v", err)
	}
	if rep.MatchedCount != 0 || rep.RemovedCount != 0 || rep.BytesReclaimed != 0 {
		t.Fatalf("expected 0 matched/removed/bytes, got %+v", rep)
	}

	// Verify all protected targets survived untouched.
	for _, protected := range []string{evilSymlink, outsideSecret, dirOut, dirOutChild, nestedPkgOut, casBlob, binBinary, nonAllowlisted} {
		if _, err := fileutil.Lstat(protected); err != nil {
			t.Fatalf("protected path %s was unexpectedly modified/removed: %v", protected, err)
		}
	}

	// Verify skip reasons recorded for symlink and dir.out.
	reasons := make(map[string]string, len(rep.Skipped))
	for _, s := range rep.Skipped {
		reasons[s.Path] = s.Reason
	}
	if reasons["evil.out"] != RootArtifactSkipSymlink {
		t.Errorf("evil.out skip reason = %q, want %q", reasons["evil.out"], RootArtifactSkipSymlink)
	}
	if reasons["dir.out"] != RootArtifactSkipNotRegular {
		t.Errorf("dir.out skip reason = %q, want %q", reasons["dir.out"], RootArtifactSkipNotRegular)
	}
}

func TestCleanRootBuildArtifacts_NegativeBoundaryPreservesGitTrackedFiles(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.name", "test")
	runGit("config", "user.email", "test@example.com")

	trackedOut := filepath.Join(root, "tracked.out")
	if err := fileutil.WriteFile(trackedOut, []byte("tracked-fixture\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write tracked.out: %v", err)
	}
	runGit("add", "-f", "tracked.out")
	runGit("commit", "-m", "track fixture")

	untrackedOut := filepath.Join(root, "ephemeral.out")
	if err := fileutil.WriteFile(untrackedOut, []byte("ephemeral-coverage\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write ephemeral.out: %v", err)
	}

	rep, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{DryRun: false, MinAge: 0})
	if err != nil {
		t.Fatalf("CleanRootBuildArtifacts in git repo: %v", err)
	}
	if rep.RemovedCount != 1 || len(rep.Removed) != 1 || rep.Removed[0] != "ephemeral.out" {
		t.Fatalf("removed = %v, want [ephemeral.out]", rep.Removed)
	}
	if _, err := fileutil.Lstat(trackedOut); err != nil {
		t.Fatalf("git-tracked tracked.out was unexpectedly deleted: %v", err)
	}
	if _, err := fileutil.Lstat(untrackedOut); !fileutil.IsNotExist(err) {
		t.Fatalf("untracked ephemeral.out should have been deleted")
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0].Path != "tracked.out" || rep.Skipped[0].Reason != RootArtifactSkipGitTracked {
		t.Fatalf("skipped = %+v, want tracked.out (%s)", rep.Skipped, RootArtifactSkipGitTracked)
	}
}

func TestCleanRootBuildArtifacts_FailsClosedOnCorruptedGitMetadata(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Create a malformed .git file so git ls-files fails.
	if err := fileutil.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /nonexistent/invalid/gitdir\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write .git: %v", err)
	}
	artifact := filepath.Join(root, "coverage.out")
	if err := fileutil.WriteFile(artifact, []byte("keep-on-fail-closed\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write coverage.out: %v", err)
	}

	_, err := CleanRootBuildArtifacts(root, RootBuildArtifactOptions{DryRun: false, MinAge: 0})
	if err == nil || !strings.Contains(err.Error(), "fail closed") {
		t.Fatalf("expected fail-closed git error, got %v", err)
	}
	if _, statErr := fileutil.Lstat(artifact); statErr != nil {
		t.Fatalf("coverage.out must not be deleted when git index query fails: %v", statErr)
	}
}

func TestExecuteHygiene_SweepsAllowlistedRootArtifactsWithBytes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	payload := "coverage-profile-bytes\n"
	covPath := filepath.Join(root, "coverage.out")
	if err := fileutil.WriteFile(covPath, []byte(payload), paths.FilePerm600); err != nil {
		t.Fatalf("write coverage.out: %v", err)
	}
	old := time.Now().UTC().Add(-2 * time.Hour)
	if err := fileutil.Chtimes(covPath, old, old); err != nil {
		t.Fatalf("chtimes coverage.out: %v", err)
	}

	opts := HygieneOptions{
		SweepRootArtifacts: true,
		RootArtifactMinAge: 30 * time.Minute,
		DryRun:             true,
	}
	dryRep, err := ExecuteHygiene(root, opts)
	if err != nil {
		t.Fatalf("ExecuteHygiene dry-run: %v", err)
	}
	if dryRep.RootArtifactsReaped != 1 || dryRep.BytesReclaimed != int64(len(payload)) {
		t.Fatalf("dry-run report = reaped:%d bytes:%d, want 1/%d (errors=%v)",
			dryRep.RootArtifactsReaped, dryRep.BytesReclaimed, len(payload), dryRep.Errors)
	}
	if _, err := fileutil.Lstat(covPath); err != nil {
		t.Fatalf("dry-run deleted coverage.out: %v", err)
	}

	opts.DryRun = false
	liveRep, err := ExecuteHygiene(root, opts)
	if err != nil {
		t.Fatalf("ExecuteHygiene live: %v", err)
	}
	if liveRep.RootArtifactsReaped != 1 || liveRep.BytesReclaimed != int64(len(payload)) {
		t.Fatalf("live report = reaped:%d bytes:%d, want 1/%d (errors=%v)",
			liveRep.RootArtifactsReaped, liveRep.BytesReclaimed, len(payload), liveRep.Errors)
	}
	if _, err := fileutil.Lstat(covPath); !fileutil.IsNotExist(err) {
		t.Fatalf("expected coverage.out to be removed in live ExecuteHygiene")
	}
}
