package maintenance

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initRootArtifactRepo(t *testing.T) string {
	t.Helper()
	tmpDir := t.TempDir()

	run := func(args ...string) {
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = tmpDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\nOutput:\n%s", args, err, string(out))
		}
	}

	run("init")
	run("config", "user.name", "test")
	run("config", "user.email", "test@example.com")
	run("checkout", "-b", "main")

	readme := filepath.Join(tmpDir, "README.md")
	if err := fileutil.WriteStandardFile(readme, []byte("fixture\n")); err != nil {
		t.Fatalf("write README: %v", err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")

	return tmpDir
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := fileutil.Lstat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := fileutil.Lstat(path); err == nil {
		t.Fatalf("expected %s to be removed", path)
	} else if !fileutil.IsNotExist(err) {
		t.Fatalf("stat %s: %v", path, err)
	}
}

// CRIT-1797564637375424000-73fc6ddf: maintenance sweep removes stale root artifacts.
func TestSweepRootArtifacts_RemovesStaleUntrackedRootArtifacts(t *testing.T) {
	root := initRootArtifactRepo(t)

	stale := []string{"coverage.out", "pkg.test", "release.tar.gz"}
	for _, name := range stale {
		path := filepath.Join(root, name)
		if err := fileutil.WriteStandardFile(path, []byte("stale\n")); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	keep := filepath.Join(root, "notes.md")
	if err := fileutil.WriteStandardFile(keep, []byte("keep\n")); err != nil {
		t.Fatalf("write notes.md: %v", err)
	}

	result, err := SweepRootArtifacts(root, RootArtifactSweepOptions{})
	if err != nil {
		t.Fatalf("SweepRootArtifacts: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.RemovedCount() != 3 {
		t.Fatalf("removed count = %d, want 3; removed=%v skipped=%v", result.RemovedCount(), result.Removed, result.Skipped)
	}
	for _, name := range stale {
		mustNotExist(t, filepath.Join(root, name))
	}
	mustExist(t, keep)
}

// CRIT-1797564639324605000-b25c2923: never deletes tracked files or active bin/ symlinks.
func TestSweepRootArtifacts_PreservesTrackedFilesAndBinSymlinks(t *testing.T) {
	root := initRootArtifactRepo(t)

	run := func(args ...string) {
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\nOutput:\n%s", args, err, string(out))
		}
	}

	trackedOut := filepath.Join(root, "tracked.out")
	if err := fileutil.WriteStandardFile(trackedOut, []byte("tracked\n")); err != nil {
		t.Fatalf("write tracked.out: %v", err)
	}
	run("add", "-f", "tracked.out")
	run("commit", "-m", "track coverage artifact")

	binDir := filepath.Join(root, paths.RepoBinDir)
	if err := fileutil.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	target := filepath.Join(binDir, "zqk-real")
	if err := fileutil.WriteDurableFile(target, []byte("#!/bin/sh\necho ok\n"), fileutil.ExecutableFilePerm); err != nil {
		t.Fatalf("write bin target: %v", err)
	}
	activeLink := filepath.Join(binDir, "zqk")
	if err := fileutil.Symlink(target, activeLink); err != nil {
		t.Fatalf("symlink bin/zqk: %v", err)
	}
	binArtifact := filepath.Join(binDir, "tool.test")
	if err := fileutil.WriteStandardFile(binArtifact, []byte("bin artifact\n")); err != nil {
		t.Fatalf("write bin/tool.test: %v", err)
	}

	stale := filepath.Join(root, "scratch.out")
	if err := fileutil.WriteStandardFile(stale, []byte("scratch\n")); err != nil {
		t.Fatalf("write scratch.out: %v", err)
	}

	result, err := SweepRootArtifacts(root, RootArtifactSweepOptions{})
	if err != nil {
		t.Fatalf("SweepRootArtifacts: %v", err)
	}
	if result.RemovedCount() != 1 {
		t.Fatalf("removed count = %d, want 1; removed=%v skipped=%v", result.RemovedCount(), result.Removed, result.Skipped)
	}
	mustNotExist(t, stale)
	mustExist(t, trackedOut)
	mustExist(t, activeLink)
	mustExist(t, binArtifact)

	var sawTrackedSkip, sawBinSkip bool
	for _, skip := range result.Skipped {
		switch skip.Reason {
		case RootArtifactSkipTracked:
			if skip.Path == "tracked.out" {
				sawTrackedSkip = true
			}
		case RootArtifactSkipBinProtected:
			sawBinSkip = true
		}
	}
	if !sawTrackedSkip {
		t.Fatalf("expected tracked.out skip, got %#v", result.Skipped)
	}
	if sawBinSkip {
		// Root-only scan must not invent bin/ removals; presence is fine as long as files remain.
		t.Logf("bin skips reported: %#v", result.Skipped)
	}
}

func TestSweepRootArtifacts_DryRunDoesNotDelete(t *testing.T) {
	root := initRootArtifactRepo(t)
	path := filepath.Join(root, "preview.tar.gz")
	if err := fileutil.WriteStandardFile(path, []byte("preview\n")); err != nil {
		t.Fatalf("write preview.tar.gz: %v", err)
	}

	result, err := SweepRootArtifacts(root, RootArtifactSweepOptions{DryRun: true})
	if err != nil {
		t.Fatalf("SweepRootArtifacts dry-run: %v", err)
	}
	if !result.DryRun {
		t.Fatal("expected DryRun=true on result")
	}
	if len(result.WouldRemove) != 1 || result.WouldRemove[0] != "preview.tar.gz" {
		t.Fatalf("would_remove=%v, want [preview.tar.gz]", result.WouldRemove)
	}
	mustExist(t, path)
}

func TestSweepRootArtifacts_EmptyRootNoOp(t *testing.T) {
	result, err := SweepRootArtifacts("  ", RootArtifactSweepOptions{})
	if err != nil {
		t.Fatalf("empty root: %v", err)
	}
	if result == nil || result.RemovedCount() != 0 {
		t.Fatalf("expected empty result, got %#v", result)
	}
}

func TestIsRootArtifactName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"coverage.out", true},
		{"zqk.test", true},
		{"bundle.tar.gz", true},
		{"notes.md", false},
		{"archive.tar", false},
		{"out", false},
		{".out", true},
		{"nested/path.out", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsRootArtifactName(tc.name); got != tc.want {
			t.Errorf("IsRootArtifactName(%q)=%v want %v", tc.name, got, tc.want)
		}
	}
}
