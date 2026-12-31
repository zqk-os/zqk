// Package gitevidence fail-closes backlog complete claims that cite empty or
// unrelated git SHAs (merge theater, .zqk/process-only CAS renames).
//
// TRACK: reopen false-COMPLETE OPENCORE evidence lane.
package gitevidence

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ValidateBacklogCommitHashes ensures commit_hashes are real non-merge commits that
// change product paths and mention the backlog item id in the commit message.
// Empty hashes fail. Merge commits fail (agents were citing PR merges on main).
// Paths only under .zqk/process/ fail (CAS YAML theater).
func ValidateBacklogCommitHashes(repoRoot, backlogItemID, branchRef string, hashes []string) error {
	return ValidateBacklogCommitHashesWithPlan(repoRoot, backlogItemID, "", branchRef, hashes)
}

func validateGitRefToken(label, ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return fmt.Errorf("%s cannot be empty", label)
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("%s %q must not start with '-'", label, ref)
	}
	if strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return fmt.Errorf("%s %q contains invalid whitespace or control characters", label, ref)
	}
	return nil
}

// splitRepoCommitEntry parses an optional "<repo_path>:<sha>" entry for cross-repo
// commit evidence (#2804). When no repo prefix is present (or prefix is not an
// existing directory), it falls back to defaultRepoRoot and the raw entry.
func splitRepoCommitEntry(defaultRepoRoot, rawEntry string) (string, string) {
	idx := strings.LastIndex(rawEntry, ":")
	if idx <= 0 || idx >= len(rawEntry)-1 {
		return defaultRepoRoot, rawEntry
	}
	candidateRepo := strings.TrimSpace(rawEntry[:idx])
	candidateSHA := strings.TrimSpace(rawEntry[idx+1:])
	if candidateRepo == "" || candidateSHA == "" {
		return defaultRepoRoot, rawEntry
	}
	resolvedRepo := candidateRepo
	if !filepath.IsAbs(resolvedRepo) && defaultRepoRoot != "" {
		resolvedRepo = filepath.Join(defaultRepoRoot, resolvedRepo)
	}
	if info, err := fileutil.Stat(resolvedRepo); err == nil && info.IsDir() {
		return filepath.Clean(resolvedRepo), candidateSHA
	}
	return defaultRepoRoot, rawEntry
}

// ValidateBacklogCommitHashesWithPlan ensures commit_hashes are real non-merge commits that
// change product paths and mention the backlog item id or priority plan id in the commit message.
func ValidateBacklogCommitHashesWithPlan(repoRoot, backlogItemID, planID, branchRef string, hashes []string) error {
	_, err := ValidateEvidence(Evidence{
		RepoRoot:      repoRoot,
		BacklogItemID: backlogItemID,
		PlanID:        planID,
		BranchName:    branchRef,
		CommitHashes:  hashes,
	})
	return err
}

// ValidateEvidence validates every cited commit and reports the rule each one matched.
// A non-merge commit naming the item counts as before; a mainline pull request merge or
// squash counts when its merged side changes product paths and it is tied to the item
// (see Rule). Every cited entry must be accepted.
func ValidateEvidence(ev Evidence) ([]Match, error) {
	if zqkenv.TestBypassGitevidence().Get() == "1" {
		return nil, nil
	}
	bli := strings.TrimSpace(ev.BacklogItemID)
	if bli == "" {
		return nil, fmt.Errorf("backlog item id is required for commit_hashes evidence")
	}
	plan := strings.TrimSpace(ev.PlanID)
	hashes := ev.CommitHashes
	if len(hashes) == 0 {
		return nil, fmt.Errorf("commit_hashes is empty")
	}
	root := strings.TrimSpace(ev.RepoRoot)
	if root == "" {
		return nil, fmt.Errorf("git repo root is required for commit_hashes evidence")
	}
	branchRef := strings.TrimSpace(ev.BranchName)
	planBranch := strings.TrimSpace(ev.PlanBranchName)
	for _, ref := range []string{branchRef, planBranch} {
		if ref == "" {
			continue
		}
		if err := validateGitRefToken("branch_name", ref); err != nil {
			return nil, err
		}
	}
	form, err := ParseForm(string(ev.Form))
	if err != nil {
		return nil, err
	}
	if !form.UsesGit() {
		return nil, reject("", RejectFormNotGit, "completion evidence form %s does not accept commit_hashes for %s; it is satisfied by verified criteria_refs and a signed QA success", form, bli)
	}
	in := newItemTies(bli, plan, form, []string{branchRef, planBranch}, ev.RecordedText)

	type pendingMainlineCheck struct {
		entryRoot string
		full      string
		hash      string
	}
	var last error
	var matches []Match
	var mainline []string
	var pendingMainline []pendingMainlineCheck
	for _, raw := range hashes {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			last = fmt.Errorf("commit_hashes contains an empty entry")
			continue
		}
		entryRoot, hash := splitRepoCommitEntry(root, entry)
		if err := validateGitRefToken("commit_hashes entry", hash); err != nil {
			return nil, err
		}
		m, full, err := validateOneWithFull(entryRoot, in, branchRef, hash)
		if err != nil {
			return nil, err
		}
		matches = append(matches, m)
		if m.Rule == RuleCommitNamesItem {
			pendingMainline = append(pendingMainline, pendingMainlineCheck{
				entryRoot: entryRoot,
				full:      full,
				hash:      hash,
			})
		} else if entryRoot == root {
			mainline = append(mainline, m.Commit)
		}
	}

	if err := rejectDuplicateImplementations(root, bli, branchRef, mainline); err != nil {
		return nil, err
	}
	for _, c := range pendingMainline {
		if err := requireOnDefaultOrMergedPR(c.entryRoot, in, c.full, c.hash); err != nil {
			return nil, err
		}
	}
	if last != nil {
		return nil, last
	}
	return matches, nil
}

func validateOne(repoRoot string, in itemTies, branchRef, hash string) (Match, error) {
	m, _, err := validateOneWithFull(repoRoot, in, branchRef, hash)
	return m, err
}

func validateOneWithFull(repoRoot string, in itemTies, branchRef, hash string) (Match, string, error) {
	full, err := gitOutput(repoRoot, "rev-parse", "--verify", hash+"^{commit}")
	if err != nil {
		return Match{}, "", &RejectionError{
			Commit:  hash,
			Reason:  RejectUnresolvable,
			Message: fmt.Sprintf("commit_hashes %q is not a resolvable git commit in %s (for cross-repo work, set code_location on the backlog_item or use \"<repo_path>:<sha>\" in commit_hashes): %v", hash, repoRoot, err),
			Err:     err,
		}
	}
	full = strings.TrimSpace(full)

	parentsOut, err := gitOutput(repoRoot, "rev-list", "--parents", "-n", "1", full)
	if err != nil {
		return Match{}, "", &RejectionError{Commit: short(full), Reason: RejectGitRead, Message: fmt.Sprintf("commit_hashes %q: cannot read parents: %v", hash, err), Err: err}
	}
	// "sha p1 p2..." — more than one parent ⇒ merge commit
	parents := strings.Fields(strings.TrimSpace(parentsOut))[1:]
	if len(parents) > 1 {
		m, err := validateMerge(repoRoot, in, full, hash, parents)
		return m, full, err
	}

	msg, err := gitOutput(repoRoot, "log", "-1", "--format=%B", full)
	if err != nil {
		return Match{}, "", &RejectionError{Commit: short(full), Reason: RejectGitRead, Message: fmt.Sprintf("commit_hashes %q: cannot read message: %v", hash, err), Err: err}
	}
	named := in.namedID(msg)
	if named == "" && in.plan != "" && in.form.CitesIDs() {
		if cycleToken := resolveCycleToken(repoRoot, in.plan); cycleToken != "" && strings.Contains(strings.ToLower(msg), strings.ToLower(cycleToken)) {
			named = cycleToken
		}
	}
	if named == "" {
		if pr := squashPullRequestNumber(msg); pr > 0 && in.form.TiesPullRequests() {
			m, err := validateSquash(repoRoot, in, full, hash, parents, msg, pr)
			return m, full, err
		}
		if !in.form.CitesIDs() {
			return Match{}, "", reject(short(full), RejectNotPullRequest, "commit_hashes %q is neither a mainline pull request merge nor a pull request squash \"subject (#N)\"; completion evidence form %s accepts only those for %s", short(full), in.form, in.bli)
		}
	}
	if err := requireOnBranch(repoRoot, full, branchRef); err != nil {
		return Match{}, "", err
	}
	if named == "" {
		return Match{}, "", reject(short(full), RejectMessageNotTied, "commit_hashes %q message does not mention %s (refuse unrelated SHA cites)", short(full), in.bli)
	}
	if err := requireProductChange(repoRoot, full, hash, in.bli); err != nil {
		return Match{}, "", err
	}
	return Match{Commit: short(full), Rule: RuleCommitNamesItem, Detail: "commit message names " + named}, full, nil
}

func requireOnDefaultOrMergedPR(repoRoot string, in itemTies, full, hash string) error {
	def, err := defaultBranch(repoRoot)
	if err != nil {
		return reject(short(full), RejectNotOnDefaultBranch, "commit_hashes %q: %v; cannot verify completion evidence for %s", hash, err, in.bli)
	}
	if isAncestor(repoRoot, full, def) {
		return nil
	}
	if cov := loadMainlineCoverageWithTies(repoRoot, in, nil); cov != nil && cov.covers(full) {
		return nil
	}
	return reject(short(full), RejectNotOnDefaultBranch, "commit_hashes %q is not reachable from %s or a merged PR on %s (local-only or unmerged branch commits are not completion evidence for %s)", short(full), def, def, in.bli)
}

func requireOnBranch(repoRoot, full, branchRef string) error {
	targetRef := branchRef
	if targetRef == "" {
		return nil
	}
	if def, defErr := defaultBranch(repoRoot); defErr == nil && isAncestor(repoRoot, full, def) {
		return nil
	}
	if _, err := gitOutput(repoRoot, "rev-parse", "--verify", targetRef+"^{commit}"); err != nil {
		if _, errMain := gitOutput(repoRoot, "merge-base", "--is-ancestor", full, "main"); errMain == nil {
			targetRef = "main"
		} else if _, errHead := gitOutput(repoRoot, "merge-base", "--is-ancestor", full, "HEAD"); errHead == nil {
			targetRef = "HEAD"
		}
	}
	if _, err := gitOutput(repoRoot, "merge-base", "--is-ancestor", full, targetRef); err != nil {
		return reject(short(full), RejectNotOnBranch, "commit_hashes %q is not an ancestor of branch_name %q (YAML-only promotion attempt)", short(full), branchRef)
	}
	return nil
}

func requireProductChange(repoRoot, full, hash, bliID string) error {
	names, err := gitOutput(repoRoot, "show", "--name-only", "--pretty=format:", full)
	if err != nil {
		return &RejectionError{Commit: short(full), Reason: RejectGitRead, Message: fmt.Sprintf("commit_hashes %q: cannot list files: %v", hash, err), Err: err}
	}
	if !changedFilesHaveProduct(names) {
		return reject(short(full), RejectNoProductChange, "commit_hashes %q has no product-path changes (process-only CAS is not evidence for %s)", short(full), bliID)
	}
	return nil
}

func isProductEvidencePath(p string) bool {
	p = filepath.ToSlash(p)
	if strings.HasPrefix(p, paths.ProcessDir+"/") || strings.HasPrefix(p, paths.ProcessInternalDir+"/") {
		return false
	}
	// Anything else that landed in the commit counts (code, scripts, strategy docs, README, tests).
	return true
}

func short(full string) string {
	if len(full) > 10 {
		return full[:10]
	}
	return full
}

func gitOutput(repoRoot string, args ...string) (string, error) {
	return gitOutputWithInput(repoRoot, "", args...)
}

func gitOutputWithInput(repoRoot, input string, args ...string) (string, error) {
	cmd := execwrap.Command("git", args...)
	cmd.Dir = repoRoot
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return stdout, nil
}

// ValidateBranchAncestorOfTrunk ensures the branch_name is an ancestor of the trunk branch (main).
func ValidateBranchAncestorOfTrunk(repoRoot, branchName string) error {
	if zqkenv.TestBypassGitevidence().Get() == "1" {
		return nil
	}
	branchName = strings.TrimSpace(branchName)
	if branchName == "" {
		return fmt.Errorf("branch_name is required to check ancestor of trunk")
	}
	if err := validateGitRefToken("branch_name", branchName); err != nil {
		return err
	}
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return fmt.Errorf("git repo root is required to check ancestor of trunk")
	}

	trunk, err := defaultBranch(root)
	if err != nil {
		return fmt.Errorf("plan cannot complete until its branch is an ancestor of trunk: %w", err)
	}

	// Fast check if branchName resolves
	if _, err := gitOutput(root, "rev-parse", "--verify", branchName); err != nil {
		// Just fail with a clear message
		return fmt.Errorf("plan cannot complete until its branch is an ancestor of trunk: branch_name %q is not resolvable", branchName)
	}

	if _, err := gitOutput(root, "merge-base", "--is-ancestor", branchName, trunk); err != nil {
		return fmt.Errorf("plan cannot complete until its branch is an ancestor of trunk: branch_name %q is not an ancestor of %q", branchName, trunk)
	}

	return nil
}

var cycleTokenRegex = regexp.MustCompile(`(?i)\bcycle\s+\d+\b`)

func extractCycleToken(s string) string {
	return strings.TrimSpace(cycleTokenRegex.FindString(s))
}

func resolveCycleToken(repoRoot, planID string) string {
	if repoRoot == "" || planID == "" {
		return ""
	}
	plansDir := filepath.Join(repoRoot, paths.ProcessPriorityPlansDir)
	entries, err := fileutil.ReadDir(plansDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		data, err := fileutil.ReadFile(filepath.Join(plansDir, entry.Name()))
		if err != nil {
			continue
		}
		content := string(data)
		if strings.Contains(content, planID) {
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "title:") {
					titleVal := strings.TrimPrefix(trimmed, "title:")
					titleVal = strings.Trim(strings.TrimSpace(titleVal), "'\"")
					return extractCycleToken(titleVal)
				}
			}
		}
	}
	return ""
}
