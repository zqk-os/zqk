package git

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initTempGitRepo(t *testing.T) (string, *Facade) {
	t.Helper()
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@zqk.dev")
	runGit("config", "user.name", "ZQK Test")

	if err := fileutil.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("hello zqk world\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte("ignored.log\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	runGit("add", "hello.txt", ".gitignore")
	runGit("commit", "-m", "initial commit")

	return repoDir, NewFacade(repoDir)
}

func TestFacade_QueryAndInspectionHelpers(t *testing.T) {
	repoDir, f := initTempGitRepo(t)

	if f.RepoPath() != repoDir {
		t.Fatalf("RepoPath() = %q, want %q", f.RepoPath(), repoDir)
	}

	lsOut, err := f.LSFiles()
	if err != nil || !strings.Contains(string(lsOut), "hello.txt") {
		t.Fatalf("LSFiles failed: out=%q err=%v", lsOut, err)
	}

	if err := fileutil.WriteFile(filepath.Join(repoDir, "ignored.log"), []byte("noise\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write ignored.log: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("hello zqk updated\n"), paths.FilePerm600); err != nil {
		t.Fatalf("update hello.txt: %v", err)
	}

	porc, err := f.StatusPorcelain()
	if err != nil || !strings.Contains(string(porc), "hello.txt") {
		t.Fatalf("StatusPorcelain failed: out=%q err=%v", porc, err)
	}
	ign, err := f.StatusIgnoredPorcelain()
	if err != nil || !strings.Contains(string(ign), "ignored.log") {
		t.Fatalf("StatusIgnoredPorcelain failed: out=%q err=%v", ign, err)
	}
	diffOut, err := f.Diff()
	if err != nil || !strings.Contains(string(diffOut), "updated") {
		t.Fatalf("Diff failed: out=%q err=%v", diffOut, err)
	}
	showOut, err := f.Show("--stat", "HEAD")
	if err != nil || !strings.Contains(string(showOut), "initial commit") {
		t.Fatalf("Show failed: out=%q err=%v", showOut, err)
	}
	grepOut, err := f.Grep("zqk")
	if err != nil || !strings.Contains(string(grepOut), "hello.txt") {
		t.Fatalf("Grep failed: out=%q err=%v", grepOut, err)
	}

	pe, err := NewPlumbingEngine(PlumbingOptions{RepoRoot: repoDir, RefPrefix: "refs/zqk/"})
	if err != nil {
		t.Fatalf("NewPlumbingEngine failed: %v", err)
	}
	if pe.RepoRoot() != repoDir {
		t.Fatalf("RepoRoot() = %q, want %q", pe.RepoRoot(), repoDir)
	}
	if pe.RefPrefix() != "refs/zqk/" {
		t.Fatalf("RefPrefix() = %q, want refs/zqk/", pe.RefPrefix())
	}
}

func TestFacade_IsolatedIndexPlumbingAndRemoteRefSpec(t *testing.T) {
	ctx := context.Background()
	repoDir, f := initTempGitRepo(t)

	// Isolated index workflow: AddToIndex -> WriteTree -> CommitTree -> UpdateRef -> RevParseVerify -> ForEachRef -> Archive.
	if err := fileutil.WriteFile(filepath.Join(repoDir, "extra.txt"), []byte("plumbing payload\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write extra.txt: %v", err)
	}
	idxFile := filepath.Join(t.TempDir(), "custom.idx")
	if err := f.AddToIndex(ctx, idxFile, "extra.txt"); err != nil {
		t.Fatalf("AddToIndex failed: %v", err)
	}
	treeHash, err := f.WriteTree(ctx, idxFile)
	if err != nil || treeHash == "" {
		t.Fatalf("WriteTree failed: hash=%q err=%v", treeHash, err)
	}
	headHash, err := f.RevParseVerify(ctx, "HEAD")
	if err != nil || headHash == "" {
		t.Fatalf("RevParseVerify(HEAD) failed: hash=%q err=%v", headHash, err)
	}
	if _, err := f.RevParseVerify(ctx, "refs/heads/does-not-exist"); err == nil {
		t.Fatal("expected error for non-existent ref")
	}

	commitHash, err := f.CommitTree(ctx, treeHash, headHash, "plumbing commit", idxFile)
	if err != nil || commitHash == "" {
		t.Fatalf("CommitTree failed: hash=%q err=%v", commitHash, err)
	}
	customRef := "refs/zqk/test-head"
	if err := f.UpdateRef(ctx, customRef, commitHash); err != nil {
		t.Fatalf("UpdateRef failed: %v", err)
	}
	resolved, err := f.RevParseVerify(ctx, customRef)
	if err != nil || resolved != commitHash {
		t.Fatalf("RevParseVerify(%s) = %q (err=%v), want %q", customRef, resolved, err, commitHash)
	}

	refs, err := f.ForEachRef(ctx, "%(refname)", "refs/zqk/")
	if err != nil || len(refs) != 1 || refs[0] != customRef {
		t.Fatalf("ForEachRef failed: refs=%v err=%v", refs, err)
	}

	var archiveBuf bytes.Buffer
	if err := f.Archive(ctx, customRef, "extra.txt", &archiveBuf); err != nil || archiveBuf.Len() == 0 {
		t.Fatalf("Archive failed: bytes=%d err=%v", archiveBuf.Len(), err)
	}

	// Bare remote for PushRefSpec / FetchRefSpec / CloneShallow.
	bareDir := t.TempDir()
	initBare := testkit.ManagedCommand(t, t.Context(), "git", "init", "--bare")
	initBare.Dir = bareDir
	if out, err := initBare.CombinedOutput(); err != nil {
		t.Fatalf("git init --bare failed: %v\n%s", err, out)
	}
	addRemote := testkit.ManagedCommand(t, t.Context(), "git", "remote", "add", "origin", bareDir)
	addRemote.Dir = repoDir
	if out, err := addRemote.CombinedOutput(); err != nil {
		t.Fatalf("git remote add failed: %v\n%s", err, out)
	}

	if err := f.PushRefSpec(ctx, "origin", customRef+":"+customRef); err != nil {
		t.Fatalf("PushRefSpec failed: %v", err)
	}
	if err := f.FetchRefSpec(ctx, "origin", customRef+":refs/zqk/fetched"); err != nil {
		t.Fatalf("FetchRefSpec failed: %v", err)
	}

	// Shallow clone from local file:// URL.
	shallowDest := filepath.Join(t.TempDir(), "shallow")
	if err := CloneShallow(ctx, "file://"+repoDir, shallowDest); err != nil {
		t.Fatalf("CloneShallow failed: %v", err)
	}
}
