package diskmaint

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

// Reasons a worktree is kept.
const (
	SkipPrimaryCheckout = "primary_checkout"
	SkipBareRepository  = "bare_repository"
	SkipMissingDir      = "missing_directory"
	SkipLocked          = "locked"
	SkipDetached        = "detached_head"
	SkipUnlinked        = "no_task_link"
	SkipTaskActive      = "task_not_ended"
	SkipDirty           = "dirty"
	SkipUnmerged        = "unmerged"
	SkipCheckFailed     = "check_failed"
	SkipNoBaseRef       = "no_base_ref"
	SkipRemoveFailed    = "remove_failed"
)

// ArchiveRefPrefix keeps a removed worktree's branch tip reachable.
const ArchiveRefPrefix = "refs/archive/"

// TaskStatusFunc reports a task's status and whether the task has ended.
type TaskStatusFunc func(ctx context.Context, taskID string) (status string, ended bool, err error)

// WorktreeRequest describes one worktree reap.
type WorktreeRequest struct {
	// RepoRoot is the primary checkout.
	RepoRoot string
	// BaseRef is the trunk branches must be merged into; "" tries origin/main,
	// main, then master.
	BaseRef string
	// AgentContainers hold <task-id> worktree directories; a worktree there
	// without a link record belongs to the task named by its directory.
	AgentContainers []string
	TaskStatus      TaskStatusFunc
	Probe           OpenFileProbe
	DryRun          bool

	git gitFunc
}

type worktreeEntry struct {
	path     string
	branch   string
	bare     bool
	detached bool
	locked   bool
	prunable bool
}

type worktreeCandidate struct {
	entry worktreeEntry
	task  string
	how   string
	bytes int64
}

// ReapWorktrees removes linked worktrees whose task has ended and that are
// clean (untracked files included), unlocked, not in use, and whose branch is
// merged into the base ref, by ancestry or as a squash merge. Everything else,
// and the primary checkout, is reported and kept. Removal never forces: it
// uses `git worktree remove`, archives the branch tip under refs/archive/ and
// then deletes the branch.
func ReapWorktrees(ctx context.Context, req WorktreeRequest) CategoryResult {
	res := CategoryResult{Category: CategoryWorktrees, Target: req.RepoRoot, DryRun: req.DryRun}
	if req.git == nil {
		req.git = runGitOutput
	}
	if err := requireCheckoutRoot(ctx, req.git, req.RepoRoot); err != nil {
		res.Error = err.Error()
		return res
	}
	out, err := req.git(ctx, req.RepoRoot, "worktree", "list", "--porcelain")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	entries := parseWorktreeList(out)
	base, baseErr := resolveBaseRef(ctx, req.git, req.RepoRoot, req.BaseRef)
	if baseErr != nil {
		res.Error = baseErr.Error()
	}
	var candidates []worktreeCandidate
	for i, e := range entries {
		if ctx.Err() != nil {
			res.Error = ctx.Err().Error()
			return res
		}
		reason, detail := primaryOrBare(i, e, req.RepoRoot)
		if reason == "" && baseErr != nil {
			reason, detail = SkipNoBaseRef, baseErr.Error()
		}
		var c worktreeCandidate
		if reason == "" {
			c, reason, detail = assessWorktree(ctx, req, base, e)
		}
		if reason != "" {
			res.skip(e.path, reason, detail)
			continue
		}
		candidates = append(candidates, c)
	}
	removeWorktrees(ctx, &res, req, candidates)
	return res
}

// requireCheckoutRoot refuses a RepoRoot that is not itself the top of a git
// checkout, so a directory inside some other repository is never reaped.
func requireCheckoutRoot(ctx context.Context, git gitFunc, repoRoot string) error {
	if strings.TrimSpace(repoRoot) == "" {
		return errfmt.Errorf("no repository root given; keeping all worktrees")
	}
	top, err := git(ctx, repoRoot, "rev-parse", "--show-toplevel")
	if err != nil {
		return errfmt.Errorf("%s is not a git checkout; keeping all worktrees: %w", repoRoot, err)
	}
	if !samePath(top, repoRoot) {
		return errfmt.Errorf("%s is inside the checkout %s, not its root; keeping all worktrees", repoRoot, top)
	}
	return nil
}

// AgentWorktreeContainers are the directories holding <task-id> agent worktrees.
func AgentWorktreeContainers(projectRoot string) []string {
	return []string{
		paths.AgentWorktreeContainer(projectRoot),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.WorktreesSubdir),
	}
}

func primaryOrBare(index int, e worktreeEntry, repoRoot string) (reason, detail string) {
	switch {
	case e.bare:
		return SkipBareRepository, ""
	case index == 0 || samePath(e.path, repoRoot):
		return SkipPrimaryCheckout, ""
	}
	if err := paths.MustNotDestroyProjectRoot(repoRoot, e.path); err != nil {
		return SkipPrimaryCheckout, err.Error()
	}
	return "", ""
}

func removeWorktrees(ctx context.Context, res *CategoryResult, req WorktreeRequest, candidates []worktreeCandidate) {
	if len(candidates) == 0 {
		return
	}
	targets := make([]string, len(candidates))
	for i, c := range candidates {
		targets[i] = c.entry.path
	}
	open, ok := probeOpen(ctx, res, req.Probe, targets)
	if !ok {
		return
	}
	for _, c := range candidates {
		if open.Holds(c.entry.path) {
			res.skip(c.entry.path, SkipOpenByProcess, "task "+c.task)
			continue
		}
		if !req.DryRun {
			if err := removeOneWorktree(ctx, req.git, req.RepoRoot, c.entry); err != nil {
				res.Failures++
				res.skip(c.entry.path, SkipRemoveFailed, err.Error())
				continue
			}
		}
		res.addRemoval(Removal{Path: c.entry.path, Bytes: c.bytes, Reason: "task ended; clean; merged (" + c.how + ")", Task: c.task, Branch: c.entry.branch})
	}
}

func removeOneWorktree(ctx context.Context, git gitFunc, repoRoot string, e worktreeEntry) error {
	if _, err := git(ctx, repoRoot, "worktree", "remove", "--", e.path); err != nil {
		return err
	}
	ref := "refs/heads/" + e.branch
	if _, err := git(ctx, repoRoot, "update-ref", ArchiveRefPrefix+e.branch, ref); err != nil {
		return errfmt.Errorf("worktree removed but branch %s kept: archive failed: %w", e.branch, err)
	}
	if _, err := git(ctx, repoRoot, "branch", "-D", "--", e.branch); err != nil {
		return errfmt.Errorf("worktree removed but branch %s kept: %w", e.branch, err)
	}
	return nil
}

func assessWorktree(ctx context.Context, req WorktreeRequest, base string, e worktreeEntry) (worktreeCandidate, string, string) {
	switch {
	case e.prunable:
		return worktreeCandidate{}, SkipMissingDir, ""
	case e.locked:
		return worktreeCandidate{}, SkipLocked, ""
	case e.detached || e.branch == "":
		return worktreeCandidate{}, SkipDetached, ""
	}
	task, reason, detail := worktreeTask(ctx, req, e.path)
	if reason != "" {
		return worktreeCandidate{}, reason, detail
	}
	if reason, detail = taskEnded(ctx, req.TaskStatus, task); reason != "" {
		return worktreeCandidate{}, reason, detail
	}
	status, err := req.git(ctx, e.path, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return worktreeCandidate{}, SkipCheckFailed, err.Error()
	}
	if status != "" {
		return worktreeCandidate{}, SkipDirty, firstLine(status)
	}
	how, err := branchMerged(ctx, req.git, req.RepoRoot, e.branch, base)
	if err != nil {
		return worktreeCandidate{}, SkipCheckFailed, err.Error()
	}
	if how == "" {
		return worktreeCandidate{}, SkipUnmerged, "branch " + e.branch + " is not merged into " + base
	}
	size, err := treeSize(e.path)
	if err != nil {
		return worktreeCandidate{}, SkipCheckFailed, err.Error()
	}
	return worktreeCandidate{entry: e, task: task, how: how, bytes: size}, "", ""
}

func worktreeTask(ctx context.Context, req WorktreeRequest, path string) (task, reason, detail string) {
	link, ok, err := readWorktreeTaskLink(ctx, req.git, path)
	if err != nil {
		return "", SkipCheckFailed, err.Error()
	}
	if ok {
		return link.TaskID, "", ""
	}
	if inferred := inferAgentTask(path, req.AgentContainers); inferred != "" {
		return inferred, "", ""
	}
	return "", SkipUnlinked, "link it with `" + paths.CLIUsage("system", "link-worktree", "<path>", "--task", "<ID>") + "`"
}

func taskEnded(ctx context.Context, lookup TaskStatusFunc, task string) (reason, detail string) {
	if lookup == nil {
		return SkipCheckFailed, "no task status lookup configured"
	}
	status, ended, err := lookup(ctx, task)
	if err != nil {
		return SkipCheckFailed, "task " + task + ": " + err.Error()
	}
	if !ended {
		return SkipTaskActive, "task " + task + " is " + status
	}
	return "", ""
}

// inferAgentTask returns the task id of an ATK-* worktree directly inside an
// agent worktree container.
func inferAgentTask(path string, containers []string) string {
	name := filepath.Base(path)
	if !strings.HasPrefix(name, "ATK-") {
		return ""
	}
	parent := filepath.Dir(path)
	for _, c := range containers {
		if c != "" && samePath(parent, c) {
			return name
		}
	}
	return ""
}

// branchMerged reports how branch is contained in base: "ancestor",
// "squash" (merging it into base changes nothing), or "" when it is not.
func branchMerged(ctx context.Context, git gitFunc, repo, branch, base string) (string, error) {
	ref := "refs/heads/" + branch
	_, err := git(ctx, repo, "merge-base", "--is-ancestor", ref, base)
	if err == nil {
		return "ancestor", nil
	}
	if !isExitCode(err, 1) {
		return "", err
	}
	merged, err := git(ctx, repo, "merge-tree", "--write-tree", base, ref)
	if isExitCode(err, 1) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	baseTree, err := git(ctx, repo, "rev-parse", base+"^{tree}")
	if err != nil {
		return "", err
	}
	if firstLine(merged) == baseTree {
		return "squash", nil
	}
	return "", nil
}

func resolveBaseRef(ctx context.Context, git gitFunc, repo, configured string) (string, error) {
	candidates := []string{"origin/main", "main", "master"}
	if configured != "" {
		candidates = []string{configured}
	}
	for _, ref := range candidates {
		if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
			return ref, nil
		}
	}
	return "", errfmt.Errorf("no base ref found (tried %s); keeping all worktrees", strings.Join(candidates, ", "))
}

func parseWorktreeList(out string) []worktreeEntry {
	var entries []worktreeEntry
	for _, block := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n\n") {
		var e worktreeEntry
		for _, line := range strings.Split(block, "\n") {
			key, val := splitWorktreeField(strings.TrimSpace(line))
			switch key {
			case "worktree":
				e.path = val
			case "branch":
				e.branch = strings.TrimPrefix(val, "refs/heads/")
			case "bare":
				e.bare = true
			case "detached":
				e.detached = true
			case "locked":
				e.locked = true
			case "prunable":
				e.prunable = true
			}
		}
		if e.path != "" {
			entries = append(entries, e)
		}
	}
	return entries
}

func treeSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func isExitCode(err error, code int) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == code
}

func samePath(a, b string) bool {
	return canonicalPath(a) == canonicalPath(b)
}

func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// splitWorktreeField splits a `git worktree list --porcelain` line into its
// attribute name and value.
func splitWorktreeField(line string) (key, val string) {
	if i := strings.IndexByte(line, ' '); i >= 0 {
		return line[:i], line[i+1:]
	}
	return line, ""
}
