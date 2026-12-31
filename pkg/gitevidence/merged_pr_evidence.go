package gitevidence

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Rule names the acceptance rule a cited commit satisfied.
type Rule string

const (
	// RuleCommitNamesItem: non-merge commit reachable from branch_name whose message names the item, plan, or plan cycle token.
	RuleCommitNamesItem Rule = "commit_names_item"
	// RuleMergeNamesItem: mainline merge whose message names the item or its priority_plan_ref.
	RuleMergeNamesItem Rule = "merge_names_item"
	// RuleMergeHeadBranch: mainline merge whose merged head was the item or plan branch_name.
	RuleMergeHeadBranch Rule = "merge_head_branch"
	// RuleMergeClosesRecordedIssue: mainline merge whose message closes a GitHub issue recorded on the item.
	RuleMergeClosesRecordedIssue Rule = "merge_closes_recorded_issue"
	// RuleMergePRRecordedOnItem: mainline merge of a pull request number the item records as its delivery.
	RuleMergePRRecordedOnItem Rule = "merge_pr_recorded_on_item"
	// RuleSquashHeadBranch: mainline squash "(#N)" whose pull request head was the item or plan branch_name.
	RuleSquashHeadBranch Rule = "squash_head_branch"
	// RuleSquashPRRecordedOnItem: mainline squash "(#N)" of a pull request number the item records as its delivery.
	RuleSquashPRRecordedOnItem Rule = "squash_pr_recorded_on_item"
)

// RejectReason classifies why a cited commit is not evidence for the item.
type RejectReason string

const (
	RejectUnresolvable             RejectReason = "unresolvable_commit"
	RejectGitRead                  RejectReason = "git_read_failed"
	RejectNotOnBranch              RejectReason = "not_on_branch"
	RejectNotOnDefaultBranch       RejectReason = "not_on_default_branch"
	RejectMessageNotTied           RejectReason = "message_not_tied"
	RejectNoProductChange          RejectReason = "no_product_change"
	RejectMergeNotOnDefaultBranch  RejectReason = "merge_not_on_default_branch"
	RejectMergeNoProductChange     RejectReason = "merge_no_product_change"
	RejectMergeNotTied             RejectReason = "merge_not_tied"
	RejectSquashNotOnDefaultBranch RejectReason = "squash_not_on_default_branch"
	RejectSquashNotTied            RejectReason = "squash_not_tied"
	// RejectDuplicateImplementation: another commit naming the item is neither on branch_name nor
	// covered by a mainline squash or merge for the item (see rejectDuplicateImplementations).
	RejectDuplicateImplementation RejectReason = "duplicate_implementation"
)

// RejectionError is the typed rejection returned for a cited commit.
type RejectionError struct {
	Commit  string
	Reason  RejectReason
	Message string
	Err     error
}

func (e *RejectionError) Error() string { return e.Message }

func (e *RejectionError) Unwrap() error { return e.Err }

func reject(commit string, reason RejectReason, format string, args ...any) error {
	return &RejectionError{Commit: commit, Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// Evidence is the item-side input for git mutation evidence validation.
type Evidence struct {
	RepoRoot       string
	BacklogItemID  string
	PlanID         string
	BranchName     string
	PlanBranchName string
	// RecordedText holds the item's free-text fields searched for GitHub issue ("#N")
	// and pull request ("PR #N", "pull request #N", ".../pull/N") records.
	RecordedText []string
	CommitHashes []string
	// Form selects which rules may accept a cited commit; empty selects DefaultForm.
	Form Form
}

// Match reports which rule accepted a cited commit.
type Match struct {
	Commit string `json:"commit" yaml:"commit"`
	Rule   Rule   `json:"rule" yaml:"rule"`
	Detail string `json:"detail,omitempty" yaml:"detail,omitempty"`
}

func (m Match) String() string {
	accepted := "accepted by " + string(m.Rule)
	if m.Commit != "" {
		accepted = m.Commit + " " + accepted
	}
	if m.Detail == "" {
		return accepted
	}
	return fmt.Sprintf("%s (%s)", accepted, m.Detail)
}

type itemTies struct {
	bli      string
	plan     string
	form     Form
	branches []string
	issues   map[int]bool
	prs      map[int]bool
}

func newItemTies(bli, plan string, form Form, branches []string, recorded []string) itemTies {
	in := itemTies{bli: bli, plan: plan, form: form, issues: map[int]bool{}, prs: map[int]bool{}}
	seen := map[string]bool{}
	for _, b := range branches {
		if b != "" && !seen[b] {
			seen[b] = true
			in.branches = append(in.branches, b)
		}
	}
	for _, n := range RecordedIssueNumbers(recorded) {
		in.issues[n] = true
	}
	for _, n := range RecordedPullRequestNumbers(recorded) {
		in.prs[n] = true
	}
	return in
}

// namedID returns the item or plan id the message names, or "" when none is named or the form ignores ids.
func (in itemTies) namedID(msg string) string {
	if !in.form.CitesIDs() {
		return ""
	}
	if in.bli != "" && strings.Contains(msg, in.bli) {
		return in.bli
	}
	if in.plan != "" && strings.Contains(msg, in.plan) {
		return in.plan
	}
	return ""
}

var (
	issueRecordRegex  = regexp.MustCompile(`#(\d+)\b|/issues/(\d+)\b`)
	prRecordRegex     = regexp.MustCompile(`(?i)\b(?:PR|pull request)\s*#(\d+)\b|/pull/(\d+)\b`)
	closingIssueRegex = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\b:?\s+(?:[\w.-]+/[\w.-]+)?#(\d+)\b`)
	prSubjectRegex    = regexp.MustCompile(`\(#(\d+)\)\s*$`)
	ghMergeRegex      = regexp.MustCompile(`^Merge pull request #(\d+) from [^/\s]+/(\S+)`)
	gitMergeRegex     = regexp.MustCompile(`^Merge (?:remote-tracking )?branch '([^']+)'`)
	headTrailerRegex  = regexp.MustCompile(`(?i)^head-branch:\s*(\S+)\s*$`)
)

// RecordedIssueNumbers extracts GitHub issue numbers recorded in item text ("#N" or ".../issues/N").
func RecordedIssueNumbers(texts []string) []int {
	return extractNumbers(issueRecordRegex, texts)
}

// RecordedPullRequestNumbers extracts explicitly marked pull request numbers ("PR #N",
// "pull request #N", ".../pull/N"); a bare "#N" is an issue record, not a pull request record.
func RecordedPullRequestNumbers(texts []string) []int {
	return extractNumbers(prRecordRegex, texts)
}

func extractNumbers(re *regexp.Regexp, texts []string) []int {
	seen := map[int]bool{}
	var out []int
	for _, text := range texts {
		for _, groups := range re.FindAllStringSubmatch(text, -1) {
			for _, g := range groups[1:] {
				n, err := strconv.Atoi(g)
				if err != nil || seen[n] {
					continue
				}
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Ints(out)
	return out
}

func subjectLine(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if i := strings.IndexByte(trimmed, '\n'); i >= 0 {
		trimmed = trimmed[:i]
	}
	return strings.TrimSpace(trimmed)
}

// squashPullRequestNumber returns N from a "... (#N)" subject (GitHub squash and merge-queue titles).
func squashPullRequestNumber(msg string) int {
	if m := prSubjectRegex.FindStringSubmatch(subjectLine(msg)); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

// pullRequestNumber returns N from a "... (#N)" subject or a GitHub "Merge pull request #N" subject.
func pullRequestNumber(msg string) int {
	subject := subjectLine(msg)
	for _, re := range []*regexp.Regexp{ghMergeRegex, prSubjectRegex} {
		if m := re.FindStringSubmatch(subject); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				return n
			}
		}
	}
	return 0
}

// messageHeadBranch reads the merged branch from a default git or GitHub merge subject.
func messageHeadBranch(msg string) string {
	subject := subjectLine(msg)
	if m := ghMergeRegex.FindStringSubmatch(subject); m != nil {
		return m[2]
	}
	if m := gitMergeRegex.FindStringSubmatch(subject); m != nil {
		return m[1]
	}
	return ""
}

// trailerHeadBranch reads a "Head-Branch: <name>" trailer from the final message paragraph.
func trailerHeadBranch(msg string) string {
	paragraphs := strings.Split(strings.TrimSpace(strings.ReplaceAll(msg, "\r\n", "\n")), "\n\n")
	if len(paragraphs) < 2 {
		return ""
	}
	for _, line := range strings.Split(paragraphs[len(paragraphs)-1], "\n") {
		if m := headTrailerRegex.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			return m[1]
		}
	}
	return ""
}

func branchMatches(name, branch string) bool {
	return name != "" && (name == branch || name == "origin/"+branch)
}

func closedRecordedIssue(in itemTies, msg string) int {
	for _, m := range closingIssueRegex.FindAllStringSubmatch(msg, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && in.issues[n] {
			return n
		}
	}
	return 0
}

func hasOriginRemote(repoRoot string) bool {
	out, err := gitOutput(repoRoot, "remote")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "origin" {
			return true
		}
	}
	return false
}

// defaultBranch resolves origin/HEAD, then origin/main or origin/master.
// When an origin remote is configured it fails closed rather than falling back
// to local main/master; in local-only repositories (no origin remote) it falls
// back to main, then master.
func defaultBranch(repoRoot string) (string, error) {
	if out, err := gitOutput(repoRoot, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(out); ref != "" && refResolves(repoRoot, ref) {
			return strings.TrimPrefix(ref, "refs/remotes/"), nil
		}
	}
	for _, name := range []string{"origin/main", "origin/master"} {
		if refResolves(repoRoot, "refs/remotes/"+name) {
			return name, nil
		}
	}
	if hasOriginRemote(repoRoot) {
		return "", fmt.Errorf("no default remote branch resolves (origin/HEAD, origin/main, origin/master)")
	}
	for _, name := range []string{"main", "master", "HEAD"} {
		if refResolves(repoRoot, name) {
			return name, nil
		}
	}
	return "", fmt.Errorf("no default branch resolves (origin/HEAD, origin/main, origin/master, main, master, HEAD)")
}

func refResolves(repoRoot, ref string) bool {
	_, err := gitOutput(repoRoot, "rev-parse", "--verify", "-q", ref+"^{commit}")
	return err == nil
}

func isAncestor(repoRoot, ancestor, descendant string) bool {
	_, err := gitOutput(repoRoot, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// onFirstParentHistory reports whether full is on the first-parent (mainline) history of branch,
// so merges of main into a feature branch never count even after that branch lands.
func onFirstParentHistory(repoRoot, branch, full string) (bool, error) {
	if !isAncestor(repoRoot, full, branch) {
		return false, nil
	}
	out, err := gitOutput(repoRoot, "rev-list", "--first-parent", branch)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == full {
			return true, nil
		}
	}
	return false, nil
}

func changedFilesHaveProduct(names string) bool {
	for _, line := range strings.Split(names, "\n") {
		if p := strings.TrimSpace(line); p != "" && isProductEvidencePath(p) {
			return true
		}
	}
	return false
}

func requireMainline(repoRoot, full, hash string, reason RejectReason, what, bliID string) (string, error) {
	def, err := defaultBranch(repoRoot)
	if err != nil {
		return "", reject(short(full), reason, "commit_hashes %q: %v; cannot accept %s as evidence for %s", hash, err, what, bliID)
	}
	on, err := onFirstParentHistory(repoRoot, def, full)
	if err != nil {
		return "", &RejectionError{Commit: short(full), Reason: RejectGitRead, Message: fmt.Sprintf("commit_hashes %q: cannot read first-parent history of %s: %v", hash, def, err), Err: err}
	}
	if !on {
		return "", reject(short(full), reason, "commit_hashes %q is a %s that is not on the first-parent history of the default branch %s; cite a mainline pull request merge or a non-merge commit that implements %s", short(full), what, def, bliID)
	}
	return def, nil
}

func validateMerge(repoRoot string, in itemTies, full, hash string, parents []string) (Match, error) {
	if _, err := requireMainline(repoRoot, full, hash, RejectMergeNotOnDefaultBranch, "merge commit", in.bli); err != nil {
		return Match{}, err
	}
	names, err := gitOutput(repoRoot, "log", "--no-merges", "--format=", "--name-only", full+"^1.."+full)
	if err != nil {
		return Match{}, &RejectionError{Commit: short(full), Reason: RejectGitRead, Message: fmt.Sprintf("commit_hashes %q: cannot list merged-side files: %v", hash, err), Err: err}
	}
	if !changedFilesHaveProduct(names) {
		return Match{}, reject(short(full), RejectMergeNoProductChange, "commit_hashes %q is a merge whose merged side has no non-merge product-path changes (process-only CAS is not evidence for %s)", short(full), in.bli)
	}
	msg, err := gitOutput(repoRoot, "log", "-1", "--format=%B", full)
	if err != nil {
		return Match{}, &RejectionError{Commit: short(full), Reason: RejectGitRead, Message: fmt.Sprintf("commit_hashes %q: cannot read message: %v", hash, err), Err: err}
	}
	if m, ok := tieMerge(repoRoot, in, full, parents, msg); ok {
		return m, nil
	}
	return Match{}, reject(short(full), RejectMergeNotTied, "commit_hashes %q is a merge not tied to %s: %s", short(full), in.bli, mergeTiesMissing(in))
}

// mergeTiesMissing lists the ties the active form checked and the merge lacked.
func mergeTiesMissing(in itemTies) string {
	const prTies = "its merged head is not the item or plan branch_name, it closes no GitHub issue recorded on the item, and the item records no pull request it merged"
	switch in.form {
	case FormCommitMessage:
		return fmt.Sprintf("its message names neither %s nor its priority_plan_ref (completion evidence form %s)", in.bli, in.form)
	case FormPullRequest:
		return fmt.Sprintf("%s (completion evidence form %s ignores id mentions)", prTies, in.form)
	default:
		return fmt.Sprintf("its message names neither %s nor its priority_plan_ref, %s", in.bli, prTies)
	}
}

func tieMerge(repoRoot string, in itemTies, full string, parents []string, msg string) (Match, bool) {
	commit := short(full)
	if id := in.namedID(msg); id != "" {
		return Match{Commit: commit, Rule: RuleMergeNamesItem, Detail: "merge message names " + id}, true
	}
	if !in.form.TiesPullRequests() {
		return Match{}, false
	}
	if branch, source := mergedHeadBranch(repoRoot, in, full, parents, msg); branch != "" {
		return Match{Commit: commit, Rule: RuleMergeHeadBranch, Detail: fmt.Sprintf("merged head %s matches branch_name (%s)", branch, source)}, true
	}
	if n := closedRecordedIssue(in, msg); n > 0 {
		return Match{Commit: commit, Rule: RuleMergeClosesRecordedIssue, Detail: fmt.Sprintf("merge message closes #%d recorded on the item", n)}, true
	}
	if n := pullRequestNumber(msg); n > 0 && in.prs[n] {
		return Match{Commit: commit, Rule: RuleMergePRRecordedOnItem, Detail: fmt.Sprintf("pull request #%d recorded on the item", n)}, true
	}
	return Match{}, false
}

// mergedHeadBranch returns the item/plan branch the merge brought in and how that was established
// from local data only: the merge subject, a Head-Branch trailer, or a surviving local or
// origin ref that contains a merged parent but not the merge itself.
func mergedHeadBranch(repoRoot string, in itemTies, full string, parents []string, msg string) (string, string) {
	fromMessage, fromTrailer := messageHeadBranch(msg), trailerHeadBranch(msg)
	for _, branch := range in.branches {
		if branchMatches(fromMessage, branch) {
			return branch, "merge message"
		}
		if branchMatches(fromTrailer, branch) {
			return branch, "Head-Branch trailer"
		}
		for _, ref := range branchRefs(branch) {
			if !refResolves(repoRoot, ref) || isAncestor(repoRoot, full, ref) {
				continue
			}
			for _, p := range parents[1:] {
				if isAncestor(repoRoot, p, ref) {
					return branch, ref
				}
			}
		}
	}
	return "", ""
}

func branchRefs(branch string) []string {
	return []string{"refs/heads/" + branch, "refs/remotes/origin/" + branch}
}

func validateSquash(repoRoot string, in itemTies, full, hash string, parents []string, msg string, pr int) (Match, error) {
	if _, err := requireMainline(repoRoot, full, hash, RejectSquashNotOnDefaultBranch, fmt.Sprintf("pull request squash (#%d)", pr), in.bli); err != nil {
		return Match{}, err
	}
	if err := requireProductChange(repoRoot, full, hash, in.bli); err != nil {
		return Match{}, err
	}
	commit := short(full)
	if branch, source := squashHeadBranch(repoRoot, in, full, parents, msg); branch != "" {
		return Match{Commit: commit, Rule: RuleSquashHeadBranch, Detail: fmt.Sprintf("pull request #%d head %s matches branch_name (%s)", pr, branch, source)}, nil
	}
	if in.prs[pr] {
		return Match{Commit: commit, Rule: RuleSquashPRRecordedOnItem, Detail: fmt.Sprintf("pull request #%d recorded on the item", pr)}, nil
	}
	return Match{}, reject(commit, RejectSquashNotTied, "commit_hashes %q message does not mention %s and pull request #%d is not tied to it (no Head-Branch trailer or surviving branch matching branch_name, and the item does not record PR #%d)", commit, in.bli, pr, pr)
}

// squashHeadBranch establishes the squashed pull request head from local data only: a Head-Branch
// trailer, or a surviving item/plan branch whose tip contains the squash parent and has the same tree.
func squashHeadBranch(repoRoot string, in itemTies, full string, parents []string, msg string) (string, string) {
	fromTrailer := trailerHeadBranch(msg)
	for _, branch := range in.branches {
		if branchMatches(fromTrailer, branch) {
			return branch, "Head-Branch trailer"
		}
	}
	if len(parents) == 0 {
		return "", ""
	}
	tree, err := gitOutput(repoRoot, "rev-parse", full+"^{tree}")
	if err != nil {
		return "", ""
	}
	for _, branch := range in.branches {
		for _, ref := range branchRefs(branch) {
			if !refResolves(repoRoot, ref) || !isAncestor(repoRoot, parents[0], ref) {
				continue
			}
			if refTree, err := gitOutput(repoRoot, "rev-parse", ref+"^{tree}"); err == nil && strings.TrimSpace(refTree) == strings.TrimSpace(tree) {
				return branch, ref + " tree matches"
			}
		}
	}
	return "", ""
}
