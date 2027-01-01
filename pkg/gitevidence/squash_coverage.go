package gitevidence

import (
	"fmt"
	"strings"
)

const (
	// maxNamingCommitsScanned bounds the all-refs scan for commits whose message names the item.
	maxNamingCommitsScanned = 200
	// maxCoveringCandidates bounds the default-branch first-parent commits naming the item that
	// are considered as covering squash or merge evidence.
	maxCoveringCandidates = 50
	// maxContainingRefsReported bounds the refs named in a duplicate-implementation rejection.
	maxContainingRefsReported = 5
)

// coverageChecks lists, for rejection messages, how a non-ancestor commit can be shown to have landed.
const coverageChecks = `squash subject without " (#N)", "* <subject>" squash body line, git patch-id, merge second parent`

type commitInfo struct {
	full    string
	parents []string
	subject string
	body    string
}

// mainlineCoverage holds the default-branch squash and merge commits that already deliver the item,
// so pre-squash or merged-side commits of the same pull request are not reported as duplicates.
type mainlineCoverage struct {
	root       string
	candidates []commitInfo
	patchIDs   map[string]string
}

// rejectDuplicateImplementations fails when a commit naming the item (bounded scan of all refs) is
// not an ancestor of branch_name (main, then HEAD, when branch_name does not resolve) and is not
// covered by a squash or merge for the item on the default branch's first-parent history.
// accepted lists cited commits already accepted as mainline merge or squash evidence.
func rejectDuplicateImplementations(root, bli, branchRef string, accepted []string) error {
	if branchRef == "" {
		return nil
	}
	target := duplicateTarget(root, branchRef)
	var cov *mainlineCoverage
	for _, c := range namingCommits(root, bli) {
		if isAncestor(root, c, target) {
			continue
		}
		if cov == nil {
			cov = loadMainlineCoverage(root, bli, accepted)
		}
		if cov.covers(c) {
			continue
		}
		return duplicateImplementationError(root, bli, c, branchRef, target)
	}
	return nil
}

// namingCommits lists commits on branch/remote refs whose message names bli, skipping
// git-generated stash subjects ("index on ...", "WIP on ..."). It is empty when root
// is not a git repository, as with cross-repo "<repo_path>:<sha>" evidence cited from
// a non-repo project root.
func namingCommits(root, bli string) []string {
	out, err := gitOutput(root, "log", "--branches", "--remotes", "--format=%H%x00%s", "--fixed-strings", "--grep="+bli, fmt.Sprintf("--max-count=%d", maxNamingCommitsScanned))
	if err != nil {
		return nil
	}
	var shas []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sha, subject, ok := strings.Cut(line, "\x00")
		if !ok {
			shas = append(shas, line)
			continue
		}
		if isGitGeneratedStashSubject(subject) {
			continue
		}
		shas = append(shas, strings.TrimSpace(sha))
	}
	return shas
}

func isGitGeneratedStashSubject(subject string) bool {
	return strings.HasPrefix(subject, "index on ") || strings.HasPrefix(subject, "WIP on ")
}

func duplicateTarget(root, branchRef string) string {
	if refResolves(root, branchRef) {
		return branchRef
	}
	if refResolves(root, "main") {
		return "main"
	}
	return "HEAD"
}

func duplicateImplementationError(root, bli, commit, branchRef, target string) error {
	refs := "no ref"
	if out, err := gitOutput(root, "for-each-ref", "--contains", commit, "--format=%(refname) (last committer: %(committername) <%(committeremail)>)", fmt.Sprintf("--count=%d", maxContainingRefsReported), "refs/heads", "refs/remotes"); err == nil && strings.TrimSpace(out) != "" {
		var formatted []string
		for _, line := range strings.Split(out, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				formatted = append(formatted, trimmed)
			}
		}
		if len(formatted) > 0 {
			refs = strings.Join(formatted, ", ")
		}
	}
	against := target
	if target != branchRef {
		against = fmt.Sprintf("%s (branch_name %s does not resolve)", target, branchRef)
	}
	return reject(short(commit), RejectDuplicateImplementation,
		"duplicate implementation: BLI %s is also implemented in commit %s on %s, which is not an ancestor of %s and is not covered by a squash or merge for the item on the default branch's first-parent history (checked: %s)",
		bli, short(commit), refs, against, coverageChecks)
}

func loadMainlineCoverage(root, bli string, accepted []string) *mainlineCoverage {
	return loadMainlineCoverageWithTies(root, itemTies{bli: bli}, accepted)
}

func loadMainlineCoverageWithTies(root string, in itemTies, accepted []string) *mainlineCoverage {
	cov := &mainlineCoverage{root: root, patchIDs: map[string]string{}}
	shas := append([]string(nil), accepted...)
	if def, err := defaultBranch(root); err == nil {
		for _, term := range []string{in.bli, in.plan} {
			if strings.TrimSpace(term) == "" {
				continue
			}
			out, err := gitOutput(root, "log", "--format=%H", "--fixed-strings", "--grep="+term, fmt.Sprintf("--max-count=%d", maxCoveringCandidates), def)
			if err == nil {
				shas = append(shas, strings.Fields(out)...)
			}
		}
		if len(in.prs) > 0 || len(in.branches) > 0 {
			out, err := gitOutput(root, "log", "--first-parent", "--format=%H", fmt.Sprintf("--max-count=%d", maxCoveringCandidates), def)
			if err == nil {
				for _, sha := range strings.Fields(out) {
					info, infoErr := readCommitInfo(root, sha)
					if infoErr != nil {
						continue
					}
					msg := info.subject
					if info.body != "" {
						msg = info.subject + "\n" + info.body
					}
					if pr := pullRequestNumber(msg); pr > 0 && in.prs[pr] {
						shas = append(shas, info.full)
						continue
					}
					headBr := trailerHeadBranch(msg)
					if headBr == "" {
						headBr = messageHeadBranch(msg)
					}
					for _, b := range in.branches {
						if branchMatches(headBr, b) {
							shas = append(shas, info.full)
							break
						}
					}
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, sha := range shas {
		info, err := readCommitInfo(root, sha)
		if err != nil || seen[info.full] {
			continue
		}
		seen[info.full] = true
		cov.candidates = append(cov.candidates, info)
	}
	return cov
}

func readCommitInfo(root, rev string) (commitInfo, error) {
	out, err := gitOutput(root, "log", "-1", "--format=%H%x00%P%x00%B", rev)
	if err != nil {
		return commitInfo{}, err
	}
	fields := strings.SplitN(out, "\x00", 3)
	if len(fields) != 3 {
		return commitInfo{}, fmt.Errorf("unexpected commit format for %s", rev)
	}
	msg := strings.TrimSpace(strings.ReplaceAll(fields[2], "\r\n", "\n"))
	info := commitInfo{full: strings.TrimSpace(fields[0]), parents: strings.Fields(fields[1]), subject: subjectLine(msg)}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		info.body = msg[i+1:]
	}
	return info, nil
}

func (cov *mainlineCoverage) covers(sha string) bool {
	if len(cov.candidates) == 0 {
		return false
	}
	c, err := readCommitInfo(cov.root, sha)
	if err != nil {
		return false
	}
	for _, s := range cov.candidates {
		if s.full == c.full || cov.contains(s, c) {
			return true
		}
	}
	return false
}

// contains reports whether mainline commit s landed c: c is on a merge's second-parent side, or
// s is a squash whose subject, "* <subject>" body line, or patch-id identifies c.
func (cov *mainlineCoverage) contains(s, c commitInfo) bool {
	if len(s.parents) > 1 {
		return isAncestor(cov.root, c.full, s.full) && !isAncestor(cov.root, c.full, s.parents[0])
	}
	if c.subject != "" && (c.subject == stripPullRequestSuffix(s.subject) || listsSquashedSubject(s.body, c.subject)) {
		return true
	}
	id := cov.patchID(s.full)
	return id != "" && id == cov.patchID(c.full)
}

func stripPullRequestSuffix(subject string) string {
	return strings.TrimSpace(prSubjectRegex.ReplaceAllString(subject, ""))
}

// listsSquashedSubject reports whether a GitHub multi-commit squash body lists subject as "* <subject>".
func listsSquashedSubject(body, subject string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "* "+subject {
			return true
		}
	}
	return false
}

// patchID returns the cached `git patch-id --stable` of a non-merge commit, or "" when it has no diff.
func (cov *mainlineCoverage) patchID(full string) string {
	if id, ok := cov.patchIDs[full]; ok {
		return id
	}
	id := ""
	if diff, err := gitOutput(cov.root, "diff-tree", "-p", "--root", "--no-color", "--no-ext-diff", full); err == nil && strings.TrimSpace(diff) != "" {
		if out, err := gitOutputWithInput(cov.root, diff, "patch-id", "--stable"); err == nil {
			if fields := strings.Fields(out); len(fields) > 0 {
				id = fields[0]
			}
		}
	}
	cov.patchIDs[full] = id
	return id
}
