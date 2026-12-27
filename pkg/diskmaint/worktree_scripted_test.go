package diskmaint

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type gitReply struct {
	out string
	err error
}

// gitScript is a scripted gitFunc: every call must have a reply.
type gitScript struct {
	t       *testing.T
	replies map[string]gitReply
}

func newGitScript(t *testing.T) *gitScript {
	return &gitScript{t: t, replies: map[string]gitReply{}}
}

func (g *gitScript) on(dir string, reply gitReply, args ...string) {
	g.replies[dir+" | "+strings.Join(args, " ")] = reply
}

func (g *gitScript) run(_ context.Context, dir string, args ...string) (string, error) {
	key := dir + " | " + strings.Join(args, " ")
	reply, ok := g.replies[key]
	if !ok {
		g.t.Errorf("unscripted git call: %s", key)
		return "", errors.New("unscripted git call")
	}
	return reply.out, reply.err
}

// exitStatus returns a real *exec.ExitError with the given code, wrapped the
// way runGitOutput wraps git failures.
func exitStatus(t *testing.T, code int) error {
	t.Helper()
	err := managedcmd.ManagedCommand(t, t.Context(), "sh", "-c", fmt.Sprintf("exit %d", code)).Run()
	if !isExitCode(err, code) {
		t.Fatalf("sh exit %d gave %v", code, err)
	}
	return fmt.Errorf("git: %w", err)
}

var errScripted = errors.New("scripted git failure")

// scriptedWorktree is one linked worktree and the git replies that differ
// from a clean, linked, ended, ancestor-merged worktree.
type scriptedWorktree struct {
	name string
	want string // skip reason, or "removed"
	link string // zqk-task.json content; "" writes a link to ATK-<name>, "-" writes none
	skip bool   // do not create the worktree directory
	tune func(g *gitScript, repo, dir, branch string)
}

func scriptedWorktrees(t *testing.T) []scriptedWorktree {
	failExit1 := exitStatus(t, 1)
	notAncestor := func(g *gitScript, repo, _, branch string) {
		g.on(repo, gitReply{err: failExit1}, "merge-base", "--is-ancestor", "refs/heads/"+branch, "main")
	}
	return []scriptedWorktree{
		{name: "clean-merged", want: "removed"},
		{name: "squashed", want: "removed", tune: func(g *gitScript, repo, dir, branch string) {
			notAncestor(g, repo, dir, branch)
			g.on(repo, gitReply{out: "TREE1\nno conflicts"}, "merge-tree", "--write-tree", "main", "refs/heads/"+branch)
			g.on(repo, gitReply{out: "TREE1"}, "rev-parse", "main^{tree}")
		}},
		{name: "status-fails", want: SkipCheckFailed, tune: func(g *gitScript, _, dir, _ string) {
			g.on(dir, gitReply{err: errScripted}, "status", "--porcelain", "--untracked-files=all")
		}},
		{name: "bad-link", want: SkipCheckFailed, link: "{"},
		{name: "lookup-error", want: SkipCheckFailed},
		{name: "merge-base-error", want: SkipCheckFailed, tune: func(g *gitScript, repo, _, branch string) {
			g.on(repo, gitReply{err: errScripted}, "merge-base", "--is-ancestor", "refs/heads/"+branch, "main")
		}},
		{name: "merge-tree-error", want: SkipCheckFailed, tune: func(g *gitScript, repo, dir, branch string) {
			notAncestor(g, repo, dir, branch)
			g.on(repo, gitReply{err: errScripted}, "merge-tree", "--write-tree", "main", "refs/heads/"+branch)
		}},
		{name: "merge-conflict", want: SkipUnmerged, tune: func(g *gitScript, repo, dir, branch string) {
			notAncestor(g, repo, dir, branch)
			g.on(repo, gitReply{err: failExit1}, "merge-tree", "--write-tree", "main", "refs/heads/"+branch)
		}},
		{name: "squash-changes-tree", want: SkipUnmerged, tune: func(g *gitScript, repo, dir, branch string) {
			notAncestor(g, repo, dir, branch)
			g.on(repo, gitReply{out: "TREE2"}, "merge-tree", "--write-tree", "main", "refs/heads/"+branch)
		}},
		{name: "remove-fails", want: SkipRemoveFailed, tune: func(g *gitScript, repo, dir, _ string) {
			g.on(repo, gitReply{err: errScripted}, "worktree", "remove", "--", dir)
		}},
		{name: "archive-fails", want: SkipRemoveFailed, tune: func(g *gitScript, repo, _, branch string) {
			g.on(repo, gitReply{err: errScripted}, "update-ref", ArchiveRefPrefix+branch, "refs/heads/"+branch)
		}},
		{name: "branch-delete-fails", want: SkipRemoveFailed, tune: func(g *gitScript, repo, _, branch string) {
			g.on(repo, gitReply{err: errScripted}, "branch", "-D", "--", branch)
		}},
		{name: "vanished", want: SkipCheckFailed, skip: true},
		{name: "ATK-stray", want: SkipUnlinked, link: "-"},
	}
}

type scriptedRepo struct {
	repo   string
	git    *gitScript
	byPath map[string]string
}

func newScriptedRepo(t *testing.T) scriptedRepo {
	t.Helper()
	root := t.TempDir()
	s := scriptedRepo{repo: filepath.Join(root, "repo"), git: newGitScript(t), byPath: map[string]string{}}
	common := filepath.Join(s.repo, ".git")
	if err := fileutil.MkdirAll(common, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	s.byPath[s.repo] = SkipPrimaryCheckout
	list := []string{"worktree " + s.repo + "\nbranch refs/heads/main", "worktree " + filepath.Join(root, "bare.git") + "\nbare",
		"worktree " + filepath.Join(root, "pruned") + "\nbranch refs/heads/p\nprunable gitdir file points nowhere",
		"worktree " + filepath.Join(root, "detached") + "\ndetached", "worktree " + root + "\nbranch refs/heads/up"}
	s.byPath[filepath.Join(root, "bare.git")], s.byPath[filepath.Join(root, "pruned")] = SkipBareRepository, SkipMissingDir
	s.byPath[filepath.Join(root, "detached")], s.byPath[root] = SkipDetached, SkipPrimaryCheckout
	for _, wt := range scriptedWorktrees(t) {
		dir, admin, branch := filepath.Join(root, "wt", wt.name), filepath.Join(common, "worktrees", wt.name), "agent/"+wt.name
		list = append(list, "worktree "+dir+"\nbranch refs/heads/"+branch)
		s.byPath[dir] = wt.want
		if !wt.skip {
			writeAged(t, filepath.Join(dir, "file.txt"), 64, 0)
		}
		if err := fileutil.MkdirAll(admin, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if link := wt.link; link != "-" {
			if link == "" {
				link = `{"task_id":"ATK-` + wt.name + `"}`
			}
			if err := fileutil.WriteFile(filepath.Join(admin, WorktreeLinkFile), []byte(link), paths.FilePerm644); err != nil {
				t.Fatal(err)
			}
		}
		s.scriptClean(dir, admin, branch)
		if wt.tune != nil {
			wt.tune(s.git, s.repo, dir, branch)
		}
	}
	s.git.on(s.repo, gitReply{out: s.repo}, "rev-parse", "--show-toplevel")
	s.git.on(s.repo, gitReply{out: strings.Join(list, "\n\n")}, "worktree", "list", "--porcelain")
	s.git.on(s.repo, gitReply{out: "main"}, "rev-parse", "--verify", "--quiet", "main^{commit}")
	return s
}

func (s scriptedRepo) scriptClean(dir, admin, branch string) {
	s.git.on(dir, gitReply{out: admin}, "rev-parse", "--absolute-git-dir")
	s.git.on(dir, gitReply{out: filepath.Join(s.repo, ".git")}, "rev-parse", "--path-format=absolute", "--git-common-dir")
	s.git.on(dir, gitReply{}, "status", "--porcelain", "--untracked-files=all")
	s.git.on(s.repo, gitReply{}, "merge-base", "--is-ancestor", "refs/heads/"+branch, "main")
	s.git.on(s.repo, gitReply{}, "worktree", "remove", "--", dir)
	s.git.on(s.repo, gitReply{}, "update-ref", ArchiveRefPrefix+branch, "refs/heads/"+branch)
	s.git.on(s.repo, gitReply{}, "branch", "-D", "--", branch)
}

func (s scriptedRepo) request() WorktreeRequest {
	return WorktreeRequest{
		RepoRoot: s.repo, BaseRef: "main", AgentContainers: []string{filepath.Join(s.repo, "agents")},
		Probe: &fakeOpenProbe{}, git: s.git.run,
		TaskStatus: func(_ context.Context, task string) (string, bool, error) {
			if task == "ATK-lookup-error" {
				return "", false, errScripted
			}
			return "implemented", true, nil
		},
	}
}

func TestReapWorktrees_EveryFailedCheckKeepsTheWorktree(t *testing.T) {
	s := newScriptedRepo(t)
	res := ReapWorktrees(t.Context(), s.request())
	got := map[string]string{}
	for _, sk := range res.Skipped {
		got[sk.Path] = sk.Reason
	}
	for _, rm := range res.Removals {
		got[rm.Path] = "removed"
	}
	for path, want := range s.byPath {
		if got[path] != want {
			t.Errorf("%s: got %q, want %q", filepath.Base(path), got[path], want)
		}
	}
	if len(res.Removals) != 2 || res.Failures != 3 || res.Error != "" {
		t.Fatalf("removals=%d failures=%d error=%q", len(res.Removals), res.Failures, res.Error)
	}
	if !strings.Contains(res.Removals[1].Reason, "squash") && !strings.Contains(res.Removals[0].Reason, "squash") {
		t.Errorf("squash merge not detected: %+v", res.Removals)
	}
}

func TestReapWorktrees_RefusesUnusableRepositoryRoot(t *testing.T) {
	s := newScriptedRepo(t)
	req := s.request()
	req.RepoRoot = " "
	if res := ReapWorktrees(t.Context(), req); !strings.Contains(res.Error, "no repository root") {
		t.Fatalf("blank root: %+v", res)
	}
	s.git.on(s.repo, gitReply{out: filepath.Dir(s.repo)}, "rev-parse", "--show-toplevel")
	if res := ReapWorktrees(t.Context(), s.request()); !strings.Contains(res.Error, "not its root") {
		t.Fatalf("nested root: %+v", res)
	}
	s.git.on(s.repo, gitReply{out: s.repo}, "rev-parse", "--show-toplevel")
	s.git.on(s.repo, gitReply{err: errScripted}, "worktree", "list", "--porcelain")
	if res := ReapWorktrees(t.Context(), s.request()); res.Error == "" || len(res.Skipped) != 0 {
		t.Fatalf("list failure: %+v", res)
	}
}

func TestReapWorktrees_StopsWhenContextEnds(t *testing.T) {
	s := newScriptedRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := ReapWorktrees(ctx, s.request())
	if !strings.Contains(res.Error, "canceled") || len(res.Removals) != 0 {
		t.Fatalf("cancelled reap: %+v", res)
	}
}

func TestBranchMerged_BaseTreeLookupFailureIsAnError(t *testing.T) {
	g := newGitScript(t)
	g.on("/r", gitReply{err: exitStatus(t, 1)}, "merge-base", "--is-ancestor", "refs/heads/b", "main")
	g.on("/r", gitReply{out: "TREE"}, "merge-tree", "--write-tree", "main", "refs/heads/b")
	g.on("/r", gitReply{err: errScripted}, "rev-parse", "main^{tree}")
	if how, err := branchMerged(t.Context(), g.run, "/r", "b", "main"); how != "" || !errors.Is(err, errScripted) {
		t.Fatalf("branchMerged = %q, %v", how, err)
	}
}

func TestAgentWorktreeContainers_IncludesProjectWorktreesDir(t *testing.T) {
	root := t.TempDir()
	got := AgentWorktreeContainers(root)
	if len(got) != 2 || got[0] != paths.AgentWorktreeContainer(root) || got[1] != filepath.Join(root, paths.ProjectDataDir, paths.WorktreesSubdir) {
		t.Fatalf("containers = %v", got)
	}
}
