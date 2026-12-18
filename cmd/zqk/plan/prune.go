package plan

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/gitconstants"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	skipReasonDirty    = "dirty"
	skipReasonUnmerged = "unmerged"
	skipReasonPrimary  = "primary"
	skipReasonDetached = "detached"
	actionWouldPrune   = "would_prune"
	actionPruned       = "pruned"
)

// PlanPruneOptions configures safe pruning of merged agent worktrees.
type PlanPruneOptions struct {
	RepoDir string
	BaseRef string
	DryRun  bool
}

// PlanPruneCandidate describes a worktree eligible (or already selected) for prune.
type PlanPruneCandidate struct {
	Path   string `json:"path" yaml:"path"`
	Branch string `json:"branch" yaml:"branch"`
	Head   string `json:"head,omitempty" yaml:"head,omitempty"`
	Reason string `json:"reason,omitempty" yaml:"reason,omitempty"`
}

// PlanPruneSkipped describes a worktree that was intentionally not pruned.
type PlanPruneSkipped struct {
	Path   string `json:"path" yaml:"path"`
	Branch string `json:"branch,omitempty" yaml:"branch,omitempty"`
	Reason string `json:"reason" yaml:"reason"`
}

// PlanPruneResult summarizes dry-run or applied prune outcomes.
type PlanPruneResult struct {
	BaseRef    string               `json:"base_ref" yaml:"base_ref"`
	DryRun     bool                 `json:"dry_run" yaml:"dry_run"`
	WouldPrune []PlanPruneCandidate `json:"would_prune,omitempty" yaml:"would_prune,omitempty"`
	Pruned     []PlanPruneCandidate `json:"pruned,omitempty" yaml:"pruned,omitempty"`
	Skipped    []PlanPruneSkipped   `json:"skipped,omitempty" yaml:"skipped,omitempty"`
	Commands   []string             `json:"commands,omitempty" yaml:"commands,omitempty"`
}

type listedWorktree struct {
	Path   string
	Branch string
	Head   string
}

// NewPruneCmd creates the `zqk plan prune` subcommand.
func NewPruneCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewPlanPruneCommandBuilder()
	cmd.RunE = runPlanPrune
	return cmd
}

func runPlanPrune(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	baseRef := flags.String(cmd, "base")
	dryRun := flags.Bool(cmd, "dry-run")
	if err := flags.Err(); err != nil {
		return errfmt.Newf("read plan prune flags").Wrap(err)
	}
	repoDir := paths.ResolveProjectRoot(".")
	if repoDir == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return errfmt.Newf("resolve working directory").Wrap(err)
		}
		repoDir = cwd
	}
	res, err := PrunePlanWorktrees(cmd.Context(), PlanPruneOptions{
		RepoDir: repoDir,
		BaseRef: baseRef,
		DryRun:  dryRun,
	})
	if err != nil {
		return err
	}
	if format := cli.GetFormat(cmd); format != "" {
		return cli.FormatOutput(cmd, res)
	}
	return cli.WriteOutput(cmd, []byte(formatPlanPruneText(res)))
}

// PrunePlanWorktrees lists linked agent worktrees and removes those whose HEAD
// is an ancestor of the base ref and whose working tree is clean. Dirty and
// unmerged worktrees are never pruned (CRIT dirty/unmerged guards).
func PrunePlanWorktrees(ctx context.Context, opts PlanPruneOptions) (*PlanPruneResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	repoDir := strings.TrimSpace(opts.RepoDir)
	if repoDir == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return nil, errfmt.Newf("resolve repository directory").Wrap(err)
		}
		repoDir = cwd
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, errfmt.Newf("resolve absolute repository path").Wrap(err)
	}
	if evalRepo, evalErr := filepath.EvalSymlinks(absRepo); evalErr == nil {
		absRepo = evalRepo
	}
	repoDir = absRepo

	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		detected, detErr := detectTrunkBaseRef(ctx, repoDir)
		if detErr != nil {
			return nil, detErr
		}
		baseRef = detected
	}
	if err := validateBaseRef(baseRef); err != nil {
		return nil, err
	}
	if _, err := resolveGitCommit(ctx, repoDir, baseRef); err != nil {
		return nil, errfmt.Errorf("base ref %q could not be resolved: %v", baseRef, err)
	}

	res := &PlanPruneResult{
		BaseRef:  baseRef,
		DryRun:   opts.DryRun,
		Commands: []string{},
	}

	worktrees, err := listLinkedAgentWorktrees(ctx, repoDir)
	if err != nil {
		return nil, err
	}

	for _, wt := range worktrees {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cand, skip, evaluateErr := evaluateWorktreeForPrune(ctx, repoDir, baseRef, wt)
		if evaluateErr != nil {
			return nil, evaluateErr
		}
		if skip != nil {
			res.Skipped = append(res.Skipped, *skip)
			continue
		}
		removeCmd := fmt.Sprintf("git worktree remove %s", cand.Path)
		res.Commands = append(res.Commands, removeCmd)
		if opts.DryRun {
			cand.Reason = actionWouldPrune
			res.WouldPrune = append(res.WouldPrune, *cand)
			continue
		}
		if out, remErr := runGit(ctx, repoDir, gitconstants.SubcmdWorktree, gitconstants.ActionRemove, gitconstants.FlagDoubleDash, cand.Path); remErr != nil {
			return nil, errfmt.Errorf("failed to remove worktree %s: %v (%s)", cand.Path, remErr, strings.TrimSpace(out))
		}
		cand.Reason = actionPruned
		res.Pruned = append(res.Pruned, *cand)
	}

	if !opts.DryRun && len(res.Pruned) > 0 {
		pruneCmd := "git worktree prune"
		res.Commands = append(res.Commands, pruneCmd)
		if out, pruneErr := runGit(ctx, repoDir, gitconstants.SubcmdWorktree, gitconstants.ActionPrune); pruneErr != nil {
			// Administrative metadata cleanup is best-effort after successful removes.
			res.Commands = append(res.Commands, fmt.Sprintf("# worktree prune warning: %v (%s)", pruneErr, strings.TrimSpace(out)))
		}
	}

	return res, nil
}

func evaluateWorktreeForPrune(ctx context.Context, repoDir, baseRef string, wt listedWorktree) (*PlanPruneCandidate, *PlanPruneSkipped, error) {
	absPath, err := filepath.Abs(wt.Path)
	if err != nil {
		return nil, nil, errfmt.Newf("resolve worktree path").Wrap(err)
	}
	if eval, evalErr := filepath.EvalSymlinks(absPath); evalErr == nil {
		absPath = eval
	}
	repoClean := repoDir
	if evalRepo, evalErr := filepath.EvalSymlinks(repoDir); evalErr == nil {
		repoClean = evalRepo
	}
	if filepath.Clean(absPath) == filepath.Clean(repoClean) {
		return nil, &PlanPruneSkipped{Path: absPath, Branch: wt.Branch, Reason: skipReasonPrimary}, nil
	}
	if !paths.IsAgentWorktreePath(absPath) {
		return nil, &PlanPruneSkipped{Path: absPath, Branch: wt.Branch, Reason: skipReasonPrimary}, nil
	}

	branch := strings.TrimSpace(wt.Branch)
	if branch == "" {
		return nil, &PlanPruneSkipped{Path: absPath, Reason: skipReasonDetached}, nil
	}

	dirty, dirtyErr := worktreeIsDirty(ctx, absPath)
	if dirtyErr != nil {
		return nil, nil, dirtyErr
	}
	if dirty {
		return nil, &PlanPruneSkipped{Path: absPath, Branch: branch, Reason: skipReasonDirty}, nil
	}

	head := strings.TrimSpace(wt.Head)
	if head == "" {
		resolved, resErr := resolveGitCommit(ctx, absPath, gitconstants.FlagHead)
		if resErr != nil {
			return nil, nil, errfmt.Errorf("resolve HEAD for worktree %s: %v", absPath, resErr)
		}
		head = resolved
	}

	merged, mergeErr := commitIsAncestor(ctx, repoDir, head, baseRef)
	if mergeErr != nil {
		return nil, nil, mergeErr
	}
	if !merged {
		return nil, &PlanPruneSkipped{Path: absPath, Branch: branch, Reason: skipReasonUnmerged}, nil
	}

	return &PlanPruneCandidate{
		Path:   absPath,
		Branch: branch,
		Head:   head,
	}, nil, nil
}

func listLinkedAgentWorktrees(ctx context.Context, repoDir string) ([]listedWorktree, error) {
	out, err := runGit(ctx, repoDir, gitconstants.SubcmdWorktree, gitconstants.ActionList, gitconstants.FlagPorcelain)
	if err != nil {
		return nil, errfmt.Errorf("git worktree list failed: %v (%s)", err, strings.TrimSpace(out))
	}

	var (
		entries     []listedWorktree
		current     listedWorktree
		haveCurrent bool
	)
	flush := func() {
		if !haveCurrent || strings.TrimSpace(current.Path) == "" {
			current = listedWorktree{}
			haveCurrent = false
			return
		}
		entries = append(entries, current)
		current = listedWorktree{}
		haveCurrent = false
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			current.Path = strings.TrimPrefix(line, "worktree ")
			haveCurrent = true
		case strings.HasPrefix(line, "HEAD "):
			current.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			current.Branch = strings.TrimPrefix(ref, gitconstants.RefPrefixHeads)
		case line == "detached":
			current.Branch = ""
		}
	}
	flush()
	return entries, nil
}

func worktreeIsDirty(ctx context.Context, worktreePath string) (bool, error) {
	out, err := runGit(ctx, worktreePath, gitconstants.SubcmdStatus, gitconstants.FlagPorcelain)
	if err != nil {
		return false, errfmt.Errorf("git status in %s failed: %v (%s)", worktreePath, err, strings.TrimSpace(out))
	}
	return strings.TrimSpace(out) != "", nil
}

func commitIsAncestor(ctx context.Context, repoDir, commit, baseRef string) (bool, error) {
	if !isSafeGitRefArg(commit) || !isSafeGitRefArg(baseRef) {
		return false, errfmt.Errorf("unsafe git ref for ancestry check")
	}
	_, err := runGit(ctx, repoDir, gitconstants.SubcmdMergeBase, gitconstants.FlagIsAncestor, commit, baseRef)
	if err == nil {
		return true, nil
	}
	var exitCoder interface{ ExitCode() int }
	if errors.As(err, &exitCoder) && exitCoder.ExitCode() == 1 {
		return false, nil
	}
	return false, errfmt.Errorf("merge-base --is-ancestor %s %s failed: %v", commit, baseRef, err)
}

func isSafeGitRefArg(arg string) bool {
	return arg != "" && !strings.HasPrefix(arg, "-") && !strings.ContainsAny(arg, "\x00\r\n")
}

func formatPlanPruneText(res *PlanPruneResult) string {
	var b strings.Builder
	if res.DryRun {
		fmt.Fprintf(&b, "[dry-run] Plan worktree prune (base %s)\n", res.BaseRef)
		for _, c := range res.WouldPrune {
			fmt.Fprintf(&b, "[dry-run] Would prune worktree %s (branch %s)\n", c.Path, c.Branch)
		}
		for _, s := range res.Skipped {
			fmt.Fprintf(&b, "[dry-run] Skipping worktree %s: %s\n", s.Path, s.Reason)
		}
		fmt.Fprintf(&b, "[dry-run] %d worktree(s) would be pruned; %d skipped.\n", len(res.WouldPrune), len(res.Skipped))
		return b.String()
	}
	fmt.Fprintf(&b, "Plan worktree prune complete (base %s)\n", res.BaseRef)
	for _, c := range res.Pruned {
		fmt.Fprintf(&b, "Pruned worktree %s (branch %s)\n", c.Path, c.Branch)
	}
	for _, s := range res.Skipped {
		fmt.Fprintf(&b, "Skipped worktree %s: %s\n", s.Path, s.Reason)
	}
	fmt.Fprintf(&b, "%d worktree(s) pruned; %d skipped.\n", len(res.Pruned), len(res.Skipped))
	return b.String()
}
