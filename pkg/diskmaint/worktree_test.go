package diskmaint

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func isolateGit(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := managedcmd.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := fileutil.WriteFile(filepath.Join(dir, name), []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", name)
	gitT(t, dir, "commit", "-q", "-m", "change "+name)
}

type reapFixture struct {
	repo      string
	container string
	wt        map[string]string
	ended     map[string]bool
}

func (f reapFixture) addWorktree(t *testing.T, name, dir string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	gitT(t, f.repo, "worktree", "add", "-q", "-b", "agent/"+name, path, "main")
	f.wt[name] = path
	return path
}

func (f reapFixture) taskStatus(_ context.Context, task string) (string, bool, error) {
	ended, ok := f.ended[task]
	if !ok {
		return "", false, errors.New("task not found")
	}
	if ended {
		return "implemented", true, nil
	}
	return "in_progress", false, nil
}

func (f reapFixture) request(probe OpenFileProbe, dryRun bool) WorktreeRequest {
	return WorktreeRequest{RepoRoot: f.repo, AgentContainers: []string{f.container}, TaskStatus: f.taskStatus, Probe: probe, DryRun: dryRun}
}

// newReapFixture builds a repo whose linked worktrees each fail exactly one
// removal condition, plus two that are safe to remove.
func newReapFixture(t *testing.T) reapFixture {
	t.Helper()
	isolateGit(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := reapFixture{repo: filepath.Join(base, "repo"), container: filepath.Join(base, "wts"), wt: map[string]string{}, ended: map[string]bool{}}
	if err := fileutil.MkdirAll(f.repo, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	gitT(t, f.repo, "init", "-q", "-b", "main")
	gitT(t, f.repo, "config", "user.email", "test@example.com")
	gitT(t, f.repo, "config", "user.name", "Test")
	commitFile(t, f.repo, "base.txt", "base\n")

	merged := f.addWorktree(t, "ATK-merged", f.container)
	commitFile(t, merged, "merged.txt", "m\n")
	gitT(t, f.repo, "merge", "-q", "--ff-only", "agent/ATK-merged")

	squashed := f.addWorktree(t, "squashed", base)
	commitFile(t, squashed, "squashed.txt", "s\n")
	gitT(t, f.repo, "merge", "-q", "--squash", "agent/squashed")
	gitT(t, f.repo, "commit", "-q", "-m", "squash")
	if err := writeWorktreeTaskLink(t.Context(), runGitOutput, squashed, WorktreeLink{TaskID: "ATK-sq"}); err != nil {
		t.Fatal(err)
	}

	commitFile(t, f.addWorktree(t, "ATK-unmerged", f.container), "u.txt", "u\n")
	dirty := f.addWorktree(t, "ATK-dirty", f.container)
	writeAged(t, filepath.Join(dirty, "base.txt"), 3, 0)
	writeAged(t, filepath.Join(f.addWorktree(t, "ATK-untracked", f.container), "new.txt"), 3, 0)
	f.addWorktree(t, "ATK-active", f.container)
	f.addWorktree(t, "unlinked", base)
	gitT(t, f.repo, "worktree", "lock", f.addWorktree(t, "ATK-locked", f.container))
	f.addWorktree(t, "ATK-busy", f.container)

	for _, task := range []string{"ATK-merged", "ATK-sq", "ATK-unmerged", "ATK-dirty", "ATK-untracked", "ATK-locked", "ATK-busy"} {
		f.ended[task] = true
	}
	f.ended["ATK-active"] = false
	return f
}

func TestReapWorktrees_RemovesOnlyEndedCleanMergedWorktrees(t *testing.T) {
	f := newReapFixture(t)
	probe := &fakeOpenProbe{held: []string{filepath.Join(f.wt["ATK-busy"], "base.txt")}}
	res := ReapWorktrees(t.Context(), f.request(probe, false))
	if res.Error != "" || res.Failures != 0 {
		t.Fatalf("unexpected error: %s (failures %d)", res.Error, res.Failures)
	}
	got := map[string]string{}
	for _, rm := range res.Removals {
		got[filepath.Base(rm.Path)] = rm.Task + " " + rm.Reason
	}
	if len(got) != 2 || !strings.Contains(got["ATK-merged"], "ancestor") || !strings.Contains(got["squashed"], "ATK-sq") || !strings.Contains(got["squashed"], "squash") {
		t.Fatalf("removals = %v", got)
	}
	for _, name := range []string{"ATK-merged", "squashed"} {
		if exists(t, f.wt[name]) {
			t.Errorf("%s not removed", name)
		}
		if gitT(t, f.repo, "branch", "--list", "agent/"+name) != "" {
			t.Errorf("branch agent/%s not deleted", name)
		}
		gitT(t, f.repo, "rev-parse", "--verify", ArchiveRefPrefix+"agent/"+name)
	}
	want := map[string]string{
		"repo": SkipPrimaryCheckout, "ATK-unmerged": SkipUnmerged, "ATK-dirty": SkipDirty,
		"ATK-untracked": SkipDirty, "ATK-active": SkipTaskActive, "unlinked": SkipUnlinked,
		"ATK-locked": SkipLocked, "ATK-busy": SkipOpenByProcess,
	}
	reasons := skipReasons(res)
	for name, reason := range want {
		if reasons[name] != reason {
			t.Errorf("%s: reason %q, want %q (%v)", name, reasons[name], reason, res.Skipped)
		}
		if name != "repo" && !exists(t, f.wt[name]) {
			t.Errorf("%s was removed", name)
		}
	}
	if !exists(t, filepath.Join(f.wt["ATK-untracked"], "new.txt")) || !exists(t, filepath.Join(f.repo, "base.txt")) {
		t.Fatal("untracked file or primary checkout lost")
	}
}

func TestReapWorktrees_DryRunPlansWithoutRemoving(t *testing.T) {
	f := newReapFixture(t)
	res := ReapWorktrees(t.Context(), f.request(&fakeOpenProbe{}, true))
	if len(res.Removals) != 3 || res.Bytes == 0 {
		t.Fatalf("dry-run removals = %+v", res.Removals)
	}
	for name, path := range f.wt {
		if !exists(t, path) {
			t.Errorf("dry run removed %s", name)
		}
	}
	if gitT(t, f.repo, "for-each-ref", ArchiveRefPrefix) != "" {
		t.Fatal("dry run wrote archive refs")
	}
}

func TestReapWorktrees_FailsSafe(t *testing.T) {
	f := newReapFixture(t)
	res := ReapWorktrees(t.Context(), f.request(&fakeOpenProbe{err: errors.New("lsof failed")}, false))
	if len(res.Removals) != 0 || res.Error == "" || skipReasons(res)["ATK-merged"] != SkipOpenCheckUnavailable {
		t.Fatalf("probe failure: %+v", res)
	}
	req := f.request(&fakeOpenProbe{}, false)
	req.BaseRef = "no-such-ref"
	res = ReapWorktrees(t.Context(), req)
	if len(res.Removals) != 0 || skipReasons(res)["ATK-merged"] != SkipNoBaseRef {
		t.Fatalf("missing base ref: %+v", res)
	}
	req.BaseRef, req.TaskStatus = "", nil
	res = ReapWorktrees(t.Context(), req)
	if len(res.Removals) != 0 || skipReasons(res)["ATK-merged"] != SkipCheckFailed {
		t.Fatalf("missing task lookup: %+v", res)
	}
	for name, path := range f.wt {
		if !exists(t, path) {
			t.Errorf("%s removed although a check failed", name)
		}
	}
}

func TestWorktreeTaskLink_RoundTripAndPrimaryRejected(t *testing.T) {
	f := newReapFixture(t)
	path := f.wt["unlinked"]
	if _, ok, err := ReadWorktreeTaskLink(t.Context(), path); ok || err != nil {
		t.Fatalf("unlinked worktree: ok=%v err=%v", ok, err)
	}
	if err := WriteWorktreeTaskLink(t.Context(), path, WorktreeLink{TaskID: "ATK-x", Branch: "agent/unlinked"}); err != nil {
		t.Fatal(err)
	}
	link, ok, err := ReadWorktreeTaskLink(t.Context(), path)
	if err != nil || !ok || link.TaskID != "ATK-x" || link.Path != path || link.LinkedAt.IsZero() {
		t.Fatalf("link = %+v ok=%v err=%v", link, ok, err)
	}
	if status := gitT(t, path, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Fatalf("link record shows up in status: %q", status)
	}
	if err := WriteWorktreeTaskLink(t.Context(), f.repo, WorktreeLink{TaskID: "ATK-x"}); err == nil {
		t.Fatal("linking the primary checkout must fail")
	}
	if err := WriteWorktreeTaskLink(t.Context(), path, WorktreeLink{}); err == nil {
		t.Fatal("empty task id must fail")
	}
}

func TestParseWorktreeList(t *testing.T) {
	out := "worktree /r\nHEAD 1\nbranch refs/heads/main\n\nworktree /r/a\nHEAD 2\ndetached\n\nworktree /r/b\nHEAD 3\nbranch refs/heads/x\nlocked reason\nprunable gone\n"
	got := parseWorktreeList(out)
	if len(got) != 3 || got[0].branch != "main" || !got[1].detached || !got[2].locked || !got[2].prunable || got[2].branch != "x" {
		t.Fatalf("parsed %+v", got)
	}
}
