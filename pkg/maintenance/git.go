package maintenance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func isSafeGitArg(arg string) bool {
	return arg != "" && !strings.HasPrefix(arg, "-") && !strings.ContainsAny(arg, "\x00\r\n")
}

// PruneOptions configures stale branch pruning behavior.
type PruneOptions struct {
	InactiveDuration time.Duration
	TargetBranches   []string
	DryRun           bool
}

// PruneCandidate describes a branch selected for pruning.
type PruneCandidate struct {
	Branch    string
	Reason    string
	HasLocal  bool
	HasOrigin bool
}

// PruneSkippedWorktree describes a branch skipped because it is checked out in a worktree.
type PruneSkippedWorktree struct {
	Branch       string
	WorktreePath string
}

// PruneResult summarizes the outcome of a branch pruning sweep.
type PruneResult struct {
	Deleted         []PruneCandidate
	WouldDelete     []PruneCandidate
	SkippedWorktree []PruneSkippedWorktree
	RemoteWarnings  []string
	DryRun          bool
}

type prState int

const (
	prStateNone prState = iota
	prStateOpen
	prStateMerged
	prStateClosedUnmerged
)

type branchEntry struct {
	name         string
	hasLocal     bool
	hasOrigin    bool
	upstreamGone bool
	refForCommit string
}

// GitMaintenanceService provides native Git repository cleanup operations.
type GitMaintenanceService struct {
	dir string
}

// NewGitMaintenanceService creates a new GitMaintenanceService.
func NewGitMaintenanceService(dir string) *GitMaintenanceService {
	return &GitMaintenanceService{
		dir: dir,
	}
}

// PruneStaleBranches deletes stale merged branches safely without closing PRs,
// without deleting branches with open or closed-unmerged PRs, and without
// aborting when unrelated secondary git remotes are unreachable.
func (s *GitMaintenanceService) PruneStaleBranches(ctx context.Context, inactiveDuration time.Duration, targetBranches []string) (int, error) {
	res, err := s.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: inactiveDuration,
		TargetBranches:   targetBranches,
	})
	if err != nil {
		return 0, err
	}
	return len(res.Deleted), nil
}

// PruneStaleBranchesWithOptions evaluates and optionally prunes stale merged branches.
//
// Safety invariants:
//   - Fetches origin --prune as required; secondary remotes are fetched best-effort with warnings.
//   - Never closes PRs (no gh pr close).
//   - Never deletes branches with OPEN or CLOSED (unmerged) PRs regardless of age.
//   - Fails closed when remotes exist and gh CLI is unavailable or PR lookup fails.
//   - Skips current branch, protected branches (main, master, integration/*, release/*),
//     and branches checked out in any git worktree.
//   - Handles squash-merged local branches whose upstream is [gone] and whose PR is MERGED.
//   - Supports DryRun mode to report candidates without mutating git state.
func (s *GitMaintenanceService) PruneStaleBranchesWithOptions(ctx context.Context, opts PruneOptions) (*PruneResult, error) {
	if s == nil {
		return nil, fmt.Errorf("git maintenance service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	logger := logging.GetLoggerFromContext(ctx)
	logging.FluentEvent(logger).Info("Starting safe Git branch pruning sweep").Log()

	result := &PruneResult{
		DryRun: opts.DryRun,
	}

	// 1. Fetch origin (required) and secondary remotes (best-effort).
	remotes, remoteWarnings, err := s.fetchRemotes(ctx, logger)
	if err != nil {
		return nil, err
	}
	result.RemoteWarnings = remoteWarnings

	hasRemotes := len(remotes) > 0
	if hasRemotes {
		if _, err := exec.LookPath("gh"); err != nil {
			return nil, fmt.Errorf("gh CLI is unavailable; refusing to prune branches without PR state verification: %w", err)
		}
	}

	// Phase 1: Evaluate all candidates before performing any mutations (atomic fail-closed).
	candidates, err := s.evaluatePruneCandidates(ctx, opts, hasRemotes, logger, result)
	if err != nil {
		return nil, err
	}

	// Phase 2: Dry-run reporting or execution.
	if opts.DryRun {
		result.WouldDelete = candidates
		for _, cand := range candidates {
			logging.FluentEvent(logger).Info(fmt.Sprintf("[dry-run] Would delete branch %s (%s)", cand.Branch, cand.Reason)).Log()
		}
		logging.FluentEvent(logger).Info(fmt.Sprintf("Git branch pruning dry-run complete. Candidates: %d", len(candidates))).Log()
		return result, nil
	}

	s.deletePruneCandidates(ctx, logger, result, candidates)
	logging.FluentEvent(logger).Info(fmt.Sprintf("Git branch pruning complete. Deleted count: %d", len(result.Deleted))).Log()
	return result, nil
}

func (s *GitMaintenanceService) evaluatePruneCandidates(
	ctx context.Context,
	opts PruneOptions,
	hasRemotes bool,
	logger *logging.EventLogger,
	result *PruneResult,
) ([]PruneCandidate, error) {
	mergedCutoff := time.Now().Add(-opts.InactiveDuration)

	branches := s.collectBranches(ctx)
	currentBranch := s.getCurrentBranch(ctx)
	worktreeBranches := s.getWorktreeBranches(ctx)
	gitMergedLocal, gitMergedOrigin := s.getGitMergedBranches(ctx, opts.TargetBranches)

	var candidates []PruneCandidate
	for _, entry := range branches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !isSafeGitArg(entry.name) || s.isProtected(entry.name) || entry.name == currentBranch {
			continue
		}
		if wtPath, inWT := worktreeBranches[entry.name]; inWT {
			logging.FluentEvent(logger).Info(fmt.Sprintf("Skipping branch %s: checked out in worktree %s", entry.name, wtPath)).Log()
			result.SkippedWorktree = append(result.SkippedWorktree, PruneSkippedWorktree{
				Branch:       entry.name,
				WorktreePath: wtPath,
			})
			continue
		}

		commitTimeUnix, err := s.getBranchCommitTime(ctx, entry.refForCommit)
		if err != nil {
			continue
		}
		commitTime := time.Unix(commitTimeUnix, 0)

		shouldDelete, reason, err := s.shouldPruneBranch(ctx, entry, opts, hasRemotes, mergedCutoff, commitTime, gitMergedLocal, gitMergedOrigin, logger)
		if err != nil {
			return nil, err
		}
		if shouldDelete {
			candidates = append(candidates, PruneCandidate{
				Branch:    entry.name,
				Reason:    reason,
				HasLocal:  entry.hasLocal,
				HasOrigin: entry.hasOrigin,
			})
		}
	}
	return candidates, nil
}

func (s *GitMaintenanceService) shouldPruneBranch(
	ctx context.Context,
	entry *branchEntry,
	opts PruneOptions,
	hasRemotes bool,
	mergedCutoff time.Time,
	commitTime time.Time,
	gitMergedLocal map[string]bool,
	gitMergedOrigin map[string]bool,
	logger *logging.EventLogger,
) (bool, string, error) {
	if !hasRemotes {
		// Offline local-only repo (no remotes configured): only prune strictly ancestor-merged local branches.
		if entry.hasLocal && gitMergedLocal[entry.name] && !s.hasUniqueDiffsAgainst(ctx, entry.name, opts.TargetBranches) && commitTime.Before(mergedCutoff) {
			return true, "strictly merged with no unique diffs", nil
		}
		return false, "", nil
	}

	state, err := s.lookupBranchPRState(ctx, entry.name)
	if err != nil {
		return false, "", fmt.Errorf("cannot verify PR state for branch %q (failing closed): %w", entry.name, err)
	}
	switch state {
	case prStateOpen:
		logging.FluentEvent(logger).Debug(fmt.Sprintf("Skipping branch %s: has OPEN PR", entry.name)).Log()
		return false, "", nil
	case prStateClosedUnmerged:
		logging.FluentEvent(logger).Debug(fmt.Sprintf("Skipping branch %s: has CLOSED (unmerged) PR", entry.name)).Log()
		return false, "", nil
	case prStateMerged:
		if entry.hasLocal && entry.upstreamGone {
			return true, "merged PR with gone upstream", nil
		}
		if commitTime.Before(mergedCutoff) {
			return true, fmt.Sprintf("merged PR and inactive for >%s", opts.InactiveDuration), nil
		}
	case prStateNone:
		localMerged := !entry.hasLocal || (gitMergedLocal[entry.name] && !s.hasUniqueDiffsAgainst(ctx, entry.name, opts.TargetBranches))
		originMerged := !entry.hasOrigin || (gitMergedOrigin[entry.name] && !s.hasUniqueDiffsAgainst(ctx, "origin/"+entry.name, opts.TargetBranches))
		if localMerged && originMerged && commitTime.Before(mergedCutoff) {
			return true, "strictly merged with no unique diffs", nil
		}
	}
	return false, "", nil
}

func (s *GitMaintenanceService) deletePruneCandidates(
	ctx context.Context,
	logger *logging.EventLogger,
	result *PruneResult,
	candidates []PruneCandidate,
) {
	for _, cand := range candidates {
		logging.FluentEvent(logger).Info(fmt.Sprintf("Deleting branch %s (%s)", cand.Branch, cand.Reason)).Log()
		deletedAny := false

		if cand.HasOrigin {
			if err := s.runGit(ctx, "push", "origin", "--delete", "--", cand.Branch); err != nil {
				logging.FluentEvent(logger).Warn(fmt.Sprintf("Remote delete failed for %s: %v", cand.Branch, err)).Log()
			} else {
				deletedAny = true
			}
		}

		if cand.HasLocal {
			// The Quarantine Protocol: Soft-delete local branches to refs/archive/
			// before removing the branch ref.
			archiveRef := "refs/archive/" + cand.Branch
			if err := s.runGit(ctx, "update-ref", archiveRef, cand.Branch); err != nil {
				logging.FluentEvent(logger).Warn(fmt.Sprintf("Quarantine archive ref update failed for %s (%s): %v", cand.Branch, archiveRef, err)).Log()
			}

			if err := s.runGit(ctx, "branch", "-D", "--", cand.Branch); err != nil {
				logging.FluentEvent(logger).Warn(fmt.Sprintf("Local delete failed for %s: %v", cand.Branch, err)).Log()
			} else {
				deletedAny = true
			}
		}

		if deletedAny {
			result.Deleted = append(result.Deleted, cand)
		}
	}
}

func (s *GitMaintenanceService) fetchRemotes(ctx context.Context, logger *logging.EventLogger) ([]string, []string, error) {
	out, err := s.runGitOutput(ctx, "remote")
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list git remotes: %w", err)
	}

	var remotes []string
	hasOrigin := false
	for _, line := range strings.Split(out, "\n") {
		r := strings.TrimSpace(line)
		if r == "" {
			continue
		}
		remotes = append(remotes, r)
		if r == "origin" {
			hasOrigin = true
		}
	}

	if hasOrigin {
		if err := s.runGit(ctx, "fetch", "origin", "--prune"); err != nil {
			return nil, nil, fmt.Errorf("failed to fetch from origin: %w", err)
		}
	}

	var warnings []string
	for _, r := range remotes {
		if r == "origin" || !isSafeGitArg(r) {
			continue
		}
		if err := s.runGit(ctx, "fetch", r, "--prune"); err != nil {
			msg := fmt.Sprintf("secondary remote %q unreachable during fetch --prune (continuing): %v", r, err)
			warnings = append(warnings, msg)
			logging.FluentEvent(logger).Warn(msg).Log()
		}
	}

	return remotes, warnings, nil
}

func (s *GitMaintenanceService) collectBranches(ctx context.Context) []*branchEntry {
	byName := make(map[string]*branchEntry)
	var order []string

	getOrCreate := func(name string) *branchEntry {
		if e, ok := byName[name]; ok {
			return e
		}
		e := &branchEntry{name: name}
		byName[name] = e
		order = append(order, name)
		return e
	}

	// Local branches with upstream tracking state.
	if out, err := s.runGitOutput(ctx, "for-each-ref", "--format=%(refname:short)\t%(upstream:track)", "refs/heads"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			name := strings.TrimSpace(parts[0])
			if name == "" {
				continue
			}
			e := getOrCreate(name)
			e.hasLocal = true
			e.refForCommit = name
			if len(parts) == 2 && strings.TrimSpace(parts[1]) == "[gone]" {
				e.upstreamGone = true
			}
		}
	}

	// Origin remote-tracking branches only (never delete branches on non-origin remotes).
	if out, err := s.runGitOutput(ctx, "for-each-ref", "--format=%(refname:short)", "refs/remotes/origin"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			ref := strings.TrimSpace(line)
			if ref == "" || ref == "origin" || ref == "origin/HEAD" {
				continue
			}
			if !strings.HasPrefix(ref, "origin/") {
				continue
			}
			name := strings.TrimPrefix(ref, "origin/")
			if name == "" || name == "HEAD" {
				continue
			}
			e := getOrCreate(name)
			e.hasOrigin = true
			if e.refForCommit == "" {
				e.refForCommit = ref
			}
		}
	}

	entries := make([]*branchEntry, 0, len(order))
	for _, name := range order {
		entries = append(entries, byName[name])
	}
	return entries
}

func (s *GitMaintenanceService) getCurrentBranch(ctx context.Context) string {
	out, err := s.runGitOutput(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	b := strings.TrimSpace(out)
	if b == "HEAD" {
		return ""
	}
	return b
}

func (s *GitMaintenanceService) getWorktreeBranches(ctx context.Context) map[string]string {
	result := make(map[string]string)
	out, err := s.runGitOutput(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return result
	}
	var currentWT string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			currentWT = ""
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			currentWT = strings.TrimPrefix(line, "worktree ")
		} else if strings.HasPrefix(line, "branch refs/heads/") {
			b := strings.TrimPrefix(line, "branch refs/heads/")
			if b != "" && currentWT != "" {
				result[b] = currentWT
			}
		}
	}
	return result
}

func (s *GitMaintenanceService) getGitMergedBranches(ctx context.Context, targetBranches []string) (map[string]bool, map[string]bool) {
	localMerged := make(map[string]bool)
	originMerged := make(map[string]bool)

	for _, target := range targetBranches {
		if !isSafeGitArg(target) {
			continue
		}
		if out, err := s.runGitOutput(ctx, "branch", "--merged", target, "--format=%(refname:short)"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				b := strings.TrimSpace(line)
				if b != "" {
					localMerged[b] = true
				}
			}
		}
		if out, err := s.runGitOutput(ctx, "branch", "-r", "--merged", target, "--format=%(refname:short)"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				b := strings.TrimSpace(line)
				if strings.HasPrefix(b, "origin/") && b != "origin/HEAD" {
					originMerged[strings.TrimPrefix(b, "origin/")] = true
				}
			}
		}
	}

	return localMerged, originMerged
}

func (s *GitMaintenanceService) lookupBranchPRState(ctx context.Context, branch string) (prState, error) {
	if !isSafeGitArg(branch) {
		return prStateNone, fmt.Errorf("unsafe branch name: %q", branch)
	}
	cmd := execwrap.CommandContext(ctx, "gh", "pr", "list", "--head", branch, "--state", "all", "--json", "state,headRefName", "--limit", "100")
	cmd.Dir = s.dir
	stdout, stderr := execwrap.CaptureOutput(cmd)
	if err := cmd.Run(); err != nil {
		return prStateNone, fmt.Errorf("gh pr list --head %s failed: %w (%s)", branch, err, strings.TrimSpace(stderr.String()))
	}

	var prs []struct {
		HeadRefName string `json:"headRefName"`
		State       string `json:"state"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &prs); err != nil {
		return prStateNone, fmt.Errorf("invalid gh pr list JSON for %s: %w", branch, err)
	}

	var hasOpen, hasMerged, hasClosed bool
	for _, pr := range prs {
		if pr.HeadRefName != "" && pr.HeadRefName != branch {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(pr.State)) {
		case "OPEN":
			hasOpen = true
		case "MERGED":
			hasMerged = true
		case "CLOSED":
			hasClosed = true
		}
	}

	if hasOpen {
		return prStateOpen, nil
	}
	if hasMerged {
		return prStateMerged, nil
	}
	if hasClosed {
		return prStateClosedUnmerged, nil
	}
	return prStateNone, nil
}

func (s *GitMaintenanceService) isProtected(branch string) bool {
	if branch == "main" || branch == "master" {
		return true
	}
	if strings.HasPrefix(branch, "integration/") || strings.HasPrefix(branch, "release/") {
		return true
	}
	return false
}

func (s *GitMaintenanceService) getAllBranches(ctx context.Context) []string {
	var branches []string
	// Get remote branches
	out, err := s.runGitOutput(ctx, "branch", "-r")
	if err == nil {
		for _, b := range strings.Split(out, "\n") {
			b = strings.TrimSpace(b)
			if b != "" && !strings.Contains(b, "->") {
				branches = append(branches, b)
			}
		}
	}
	// Get local branches
	out, err = s.runGitOutput(ctx, "branch", "--format=%(refname:short)")
	if err == nil {
		for _, b := range strings.Split(out, "\n") {
			b = strings.TrimSpace(b)
			if b != "" {
				branches = append(branches, b)
			}
		}
	}
	return branches
}

func (s *GitMaintenanceService) hasUniqueDiffs(ctx context.Context, branch string) bool {
	return s.hasUniqueDiffsAgainst(ctx, branch, nil)
}

func (s *GitMaintenanceService) hasUniqueDiffsAgainst(ctx context.Context, branch string, extraTargets []string) bool {
	if !isSafeGitArg(branch) {
		return true
	}
	seen := make(map[string]bool)
	var targets []string
	addTarget := func(t string) {
		if t != "" && isSafeGitArg(t) && !seen[t] {
			seen[t] = true
			targets = append(targets, t)
		}
	}
	addTarget("main")
	for _, t := range extraTargets {
		addTarget(t)
	}
	// Also check integration branches just in case
	if out, err := s.runGitOutput(ctx, "branch", "--list", "integration/*"); err != nil {
		logging.LogSwallowedError(err)
	} else {
		for _, b := range strings.Split(out, "\n") {
			b = strings.TrimSpace(strings.TrimPrefix(b, "* "))
			addTarget(b)
		}
	}

	for _, target := range targets {
		cherryOut, err := s.runGitOutput(ctx, "cherry", target, branch)
		if err != nil {
			continue
		}

		hasUnique := false
		lines := strings.Split(strings.TrimSpace(cherryOut), "\n")
		if len(lines) == 1 && lines[0] == "" {
			// No commits strictly on this branch vs target
			return false
		}

		for _, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "+") {
				hasUnique = true
				break
			}
		}

		// If against this target, there are NO unique commits (+)
		if !hasUnique {
			return false
		}
	}
	return true
}

func (s *GitMaintenanceService) getBranchCommitTime(ctx context.Context, branch string) (int64, error) {
	if !isSafeGitArg(branch) {
		return 0, fmt.Errorf("unsafe git branch argument: %q", branch)
	}
	out, err := s.runGitOutput(ctx, "log", "-1", "--format=%at", branch, "--")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

func (s *GitMaintenanceService) getMergedBranches(ctx context.Context, targetBranches []string, logger *logging.EventLogger, cutoff time.Time) map[string]bool {
	merged := make(map[string]bool)

	// Strict git history only; PR merge state is verified per-branch in lookupBranchPRState.
	for _, target := range targetBranches {
		if !isSafeGitArg(target) {
			continue
		}
		out, err := s.runGitOutput(ctx, "branch", "-a", "--merged", target)
		if err == nil {
			for _, line := range strings.Split(out, "\n") {
				b := strings.TrimSpace(strings.TrimPrefix(line, "*"))
				if b != "" && !strings.Contains(b, "->") {
					merged[b] = true
				}
			}
		}
	}

	return merged
}

func (s *GitMaintenanceService) runGit(ctx context.Context, args ...string) error {
	cmd := execwrap.CommandContext(ctx, "git", args...)
	cmd.Dir = s.dir
	return cmd.Run()
}

func (s *GitMaintenanceService) runGitOutput(ctx context.Context, args ...string) (string, error) {
	cmd := execwrap.CommandContext(ctx, "git", args...)
	cmd.Dir = s.dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (s *GitMaintenanceService) cleanupWorktree(ctx context.Context, branch string, logger *logging.EventLogger) {
	if s.isProtected(branch) {
		return
	}
	out, err := s.runGitOutput(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return
	}
	var currentWT string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			currentWT = ""
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			currentWT = strings.TrimPrefix(line, "worktree ")
		} else if strings.HasPrefix(line, "branch refs/heads/") {
			b := strings.TrimPrefix(line, "branch refs/heads/")
			if b == branch && currentWT != "" && isSafeGitArg(currentWT) {
				logging.FluentEvent(logger).Info(fmt.Sprintf("Removing worktree for branch %s: %s", branch, currentWT)).Log()
				if err := s.runGit(ctx, "worktree", "remove", "-f", "--", currentWT); err != nil {
					logging.FluentEvent(logger).Warn(fmt.Sprintf("Failed to remove worktree %s: %v", currentWT, err)).Log()
				}
				if err := s.runGit(ctx, "worktree", "prune"); err != nil {
					logging.FluentEvent(logger).Warn(fmt.Sprintf("Failed to prune worktrees: %v", err)).Log()
				}
			}
		}
	}
}

// CleanupWorktreeAndBranchForID cleans up any git worktrees and branches associated with the given ID (e.g. task/backlog item).
func (s *GitMaintenanceService) CleanupWorktreeAndBranchForID(ctx context.Context, id string) error {
	if s == nil {
		return fmt.Errorf("git maintenance service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	logger := logging.GetLoggerFromContext(ctx)
	lowerID := strings.ToLower(strings.TrimSpace(id))
	if lowerID == "" {
		return fmt.Errorf("cleanup id must not be empty")
	}

	branchNames := resolveCleanupBranchPatterns(lowerID)

	if err := s.cleanupWorktreesForID(ctx, lowerID, branchNames, logger); err != nil {
		return err
	}
	s.cleanupLocalBranchesForID(ctx, lowerID, branchNames, logger)
	return nil
}

func resolveCleanupBranchPatterns(lowerID string) []string {
	var branchNames []string
	if strings.HasPrefix(lowerID, "tsk-") || strings.HasPrefix(lowerID, "bli-") || strings.HasPrefix(lowerID, "hot-") {
		prefix := strings.Split(lowerID, "-")[0]
		branchNames = append(branchNames, fmt.Sprintf("%s/%s", prefix, lowerID))
	} else {
		branchNames = append(branchNames, fmt.Sprintf("task/tsk-%s", lowerID))
	}
	branchNames = append(branchNames, "subagent-"+lowerID, "agent/"+lowerID)
	return branchNames
}

func matchesCleanupBranch(candidate, lowerID string, patterns []string) bool {
	for _, targetName := range patterns {
		if candidate == targetName {
			return true
		}
	}
	return strings.Contains(strings.ToLower(candidate), lowerID)
}

func (s *GitMaintenanceService) cleanupWorktreesForID(
	ctx context.Context,
	lowerID string,
	branchNames []string,
	logger *logging.EventLogger,
) error {
	out, err := s.runGitOutput(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}

	var currentWT string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			currentWT = ""
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			currentWT = strings.TrimPrefix(line, "worktree ")
		} else if strings.HasPrefix(line, "branch refs/heads/") {
			currentWTBranch := strings.TrimPrefix(line, "branch refs/heads/")
			if s.isProtected(currentWTBranch) {
				continue
			}
			matches := matchesCleanupBranch(currentWTBranch, lowerID, branchNames) || strings.Contains(strings.ToLower(currentWT), lowerID)
			if matches && currentWT != "" && isSafeGitArg(currentWT) {
				s.removeMatchedWorktree(ctx, currentWT, currentWTBranch, logger)
			}
		}
	}
	return nil
}

func (s *GitMaintenanceService) removeMatchedWorktree(
	ctx context.Context,
	currentWT string,
	currentWTBranch string,
	logger *logging.EventLogger,
) {
	logging.FluentEvent(logger).Info(fmt.Sprintf("CleanupWorktreeAndBranchForID: Removing worktree %s for branch %s", currentWT, currentWTBranch)).Log()
	if err := s.runGit(ctx, "worktree", "remove", "-f", "--", currentWT); err != nil {
		logging.FluentEvent(logger).Warn(fmt.Sprintf("CleanupWorktreeAndBranchForID: failed to remove worktree %s: %v", currentWT, err)).Log()
	}
	// Also run git worktree prune to clean up administrative files immediately
	if err := s.runGit(ctx, "worktree", "prune"); err != nil {
		logging.FluentEvent(logger).Warn(fmt.Sprintf("CleanupWorktreeAndBranchForID: failed to prune worktrees: %v", err)).Log()
	}

	// Physical Worktree Directory cleanup (force unmount/delete) to prevent file descriptor leaks
	worktreeAdminDir := filepath.Join(s.dir, ".git", "worktrees", filepath.Base(currentWT))
	if err := paths.MustNotDestroyProjectRoot(s.dir, worktreeAdminDir); err != nil {
		logging.FluentEvent(logger).Warn("Skipping worktree admin dir cleanup due to hazard check").Path(worktreeAdminDir).WithError(err).Log()
	} else if err := fileutil.RemoveAll(worktreeAdminDir); err != nil {
		logging.FluentEvent(logger).Warn("Failed to remove worktree admin dir").Path(worktreeAdminDir).WithError(err).Log()
	}

	if err := paths.MustNotDestroyProjectRoot(s.dir, currentWT); err != nil {
		logging.FluentEvent(logger).Warn("Skipping worktree cleanup due to hazard check").Path(currentWT).WithError(err).Log()
	} else if err := fileutil.RemoveAll(currentWT); err != nil {
		logging.FluentEvent(logger).Warn("Failed to remove worktree directory").Path(currentWT).WithError(err).Log()
	}
}

func (s *GitMaintenanceService) cleanupLocalBranchesForID(
	ctx context.Context,
	lowerID string,
	branchNames []string,
	logger *logging.EventLogger,
) {
	localBranchesOut, err := s.runGitOutput(ctx, "branch", "--format=%(refname:short)")
	if err != nil {
		return
	}
	for _, b := range strings.Split(localBranchesOut, "\n") {
		b = strings.TrimSpace(b)
		if b == "" || !matchesCleanupBranch(b, lowerID, branchNames) {
			continue
		}
		if s.isProtected(b) || !isSafeGitArg(b) {
			continue
		}
		logging.FluentEvent(logger).Info(fmt.Sprintf("CleanupWorktreeAndBranchForID: Deleting local branch %s", b)).Log()
		if err := s.runGit(ctx, "branch", "-D", "--", b); err != nil {
			logging.FluentEvent(logger).Warn(fmt.Sprintf("CleanupWorktreeAndBranchForID: failed to delete local branch %s: %v", b, err)).Log()
		}

		// Force close/unmount file handles by removing the physical ref file safely under .git/refs/heads
		headsRoot := filepath.Join(s.dir, ".git", "refs", "heads")
		if refFile, err := safepath.JoinUnderRoot(headsRoot, b); err == nil {
			if rmErr := fileutil.Remove(refFile); rmErr != nil && !fileutil.IsNotExist(rmErr) {
				logging.FluentEvent(logger).Warn("Failed to remove physical branch ref file").Path(refFile).WithError(rmErr).Log()
			}
		}
	}
}

// PruneQuarantinedRefs lists all refs/archive/*, checks their last commit times,
// and deletes any refs that are older than ageThreshold.
func (s *GitMaintenanceService) PruneQuarantinedRefs(ctx context.Context, ageThreshold time.Duration) (int, error) {
	if s == nil {
		return 0, fmt.Errorf("git maintenance service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	logger := logging.GetLoggerFromContext(ctx)
	logging.FluentEvent(logger).Info("Starting quarantined refs/archive/ pruning sweep").Log()

	out, err := s.runGitOutput(ctx, "for-each-ref", "--format=%(refname)", "refs/archive/")
	if err != nil {
		return 0, fmt.Errorf("failed to list archived refs: %w", err)
	}

	cutoff := time.Now().Add(-ageThreshold)
	prunedCount := 0

	for _, ref := range strings.Split(out, "\n") {
		if err := ctx.Err(); err != nil {
			logging.FluentEvent(logger).Info(fmt.Sprintf("Quarantined refs pruning stopped early (%v). Pruned count: %d", err, prunedCount)).Log()
			return prunedCount, err
		}
		ref = strings.TrimSpace(ref)
		if ref == "" || !strings.HasPrefix(ref, "refs/archive/") || !isSafeGitArg(ref) {
			continue
		}

		commitTimeUnix, err := s.getBranchCommitTime(ctx, ref)
		if err != nil {
			logging.FluentEvent(logger).Debug(fmt.Sprintf("Failed to get commit time for archived ref %s: %v", ref, err)).Log()
			continue
		}

		commitTime := time.Unix(commitTimeUnix, 0)
		if commitTime.Before(cutoff) {
			logging.FluentEvent(logger).Info(fmt.Sprintf("Pruning quarantined ref %s (inactive since %s)", ref, commitTime.Format(time.RFC3339))).Log()
			if err := s.runGit(ctx, "update-ref", "-d", ref); err != nil {
				logging.FluentEvent(logger).Warn(fmt.Sprintf("Failed to delete archived ref %s: %v", ref, err)).Log()
			} else {
				prunedCount++
			}
		}
	}

	logging.FluentEvent(logger).Info(fmt.Sprintf("Quarantined refs pruning complete. Pruned count: %d", prunedCount)).Log()
	return prunedCount, nil
}
