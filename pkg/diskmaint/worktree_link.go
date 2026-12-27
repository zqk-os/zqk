package diskmaint

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// WorktreeLinkFile is stored in a linked worktree's private git dir
// (.git/worktrees/<name>/), so it never shows up as an untracked file and is
// deleted by git together with the worktree.
const WorktreeLinkFile = "zqk-task.json"

// WorktreeLink ties a git worktree to the agent task that owns it.
type WorktreeLink struct {
	TaskID   string    `json:"task_id"`
	Branch   string    `json:"branch,omitempty"`
	Path     string    `json:"path"`
	LinkedAt time.Time `json:"linked_at"`
	LinkedBy string    `json:"linked_by,omitempty"`
}

// gitFunc runs git in dir and returns trimmed stdout.
type gitFunc func(ctx context.Context, dir string, args ...string) (string, error)

// repoLocatingGitEnv would point git at another repository than cmd.Dir
// (git hooks export them), so they are dropped.
var repoLocatingGitEnv = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
	"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX",
}

func gitEnv() []string {
	env := os.Environ()
	out := env[:0:0]
	for _, kv := range env {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if !slices.Contains(repoLocatingGitEnv, key) {
			out = append(out, kv)
		}
	}
	return out
}

func runGitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := execwrap.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", errfmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// worktreeAdminDir returns the private git dir of a linked worktree. The
// primary checkout has none and is rejected.
func worktreeAdminDir(ctx context.Context, git gitFunc, worktree string) (string, error) {
	admin, err := git(ctx, worktree, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	common, err := git(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if filepath.Clean(admin) == filepath.Clean(common) {
		return "", errfmt.Errorf("%s is the primary checkout, not a linked worktree", worktree)
	}
	return admin, nil
}

// WriteWorktreeTaskLink records which task owns a linked worktree.
func WriteWorktreeTaskLink(ctx context.Context, worktree string, link WorktreeLink) error {
	return writeWorktreeTaskLink(ctx, runGitOutput, worktree, link)
}

func writeWorktreeTaskLink(ctx context.Context, git gitFunc, worktree string, link WorktreeLink) error {
	if strings.TrimSpace(link.TaskID) == "" {
		return errfmt.Errorf("worktree link needs a task id")
	}
	admin, err := worktreeAdminDir(ctx, git, worktree)
	if err != nil {
		return err
	}
	if link.Path == "" {
		link.Path = worktree
	}
	if link.LinkedAt.IsZero() {
		link.LinkedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(link, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(filepath.Join(admin, WorktreeLinkFile), append(data, '\n'), paths.FilePerm644)
}

// ReadWorktreeTaskLink returns the task link of a worktree; ok is false when
// the worktree has none.
func ReadWorktreeTaskLink(ctx context.Context, worktree string) (link WorktreeLink, ok bool, err error) {
	return readWorktreeTaskLink(ctx, runGitOutput, worktree)
}

func readWorktreeTaskLink(ctx context.Context, git gitFunc, worktree string) (WorktreeLink, bool, error) {
	admin, err := worktreeAdminDir(ctx, git, worktree)
	if err != nil {
		return WorktreeLink{}, false, err
	}
	data, err := fileutil.ReadFile(filepath.Join(admin, WorktreeLinkFile))
	if fileutil.IsNotExist(err) {
		return WorktreeLink{}, false, nil
	}
	if err != nil {
		return WorktreeLink{}, false, err
	}
	var link WorktreeLink
	if err := json.Unmarshal(data, &link); err != nil {
		return WorktreeLink{}, false, errfmt.Errorf("parse %s: %w", WorktreeLinkFile, err)
	}
	if strings.TrimSpace(link.TaskID) == "" {
		return WorktreeLink{}, false, errfmt.Errorf("%s has no task_id", WorktreeLinkFile)
	}
	return link, true, nil
}
