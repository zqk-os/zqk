package qa

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
)

// Change-scoped AST auditing.
//
// The structural auditor flags patterns per file. Auditing a whole file means a
// backlog item that touches a legacy file inherits every pre-existing finding in
// it and can never earn a QASuccess. Change scoping compares the delivered file
// against its content immediately before the item's earliest commit and keeps
// only findings that are new relative to that baseline.
//
// Fail-closed: whenever the baseline cannot be established (no commit evidence,
// malformed hashes, git unavailable, unknown revision), findings are returned
// unchanged and the whole file is audited as before.

const (
	changeScopeGitTimeout  = 10 * time.Second
	changeScopeGitCommand  = "git"
	changeScopeFingerprint = "|"
)

var (
	commitHashPattern  = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	fingerprintDigitRe = regexp.MustCompile(`[0-9]+`)
)

// changeBaselineReader resolves the oldest commit and baseline file content.
// It is an interface so tests can exercise scoping without a git repository.
type changeBaselineReader interface {
	// OldestCommit returns the topologically oldest commit among hashes.
	OldestCommit(ctx context.Context, hashes []string) (string, bool)
	// FileAtParent returns relPath's content at commit^ and whether the file existed there.
	// ok is false when the parent revision itself cannot be resolved.
	FileAtParent(ctx context.Context, commit, relPath string) (content []byte, existed bool, ok bool)
}

type gitChangeBaselineReader struct {
	root string
}

func (g gitChangeBaselineReader) run(ctx context.Context, args ...string) (string, bool) {
	full := append([]string{"-C", g.root}, args...)
	stdout, _, timedOut, err := execwrap.RunWithTimeout(ctx, changeScopeGitTimeout, changeScopeGitCommand, full...)
	if err != nil || timedOut {
		return "", false
	}
	return stdout, true
}

func (g gitChangeBaselineReader) OldestCommit(ctx context.Context, hashes []string) (string, bool) {
	args := append([]string{"rev-list", "--no-walk", "--topo-order"}, hashes...)
	out, ok := g.run(ctx, args...)
	if !ok {
		return "", false
	}
	lines := strings.Fields(out)
	if len(lines) == 0 {
		return "", false
	}
	return lines[len(lines)-1], true
}

func (g gitChangeBaselineReader) FileAtParent(ctx context.Context, commit, relPath string) ([]byte, bool, bool) {
	parent := commit + "^"
	if _, ok := g.run(ctx, "rev-parse", "--verify", "--quiet", parent+"^{commit}"); !ok {
		return nil, false, false
	}
	out, ok := g.run(ctx, "show", parent+":"+filepath.ToSlash(relPath))
	if !ok {
		// Parent resolves but the path is absent: the file is new in this change.
		return nil, false, true
	}
	return []byte(out), true, true
}

// validCommitHashes returns the hashes when every entry is a well-formed hex SHA.
func validCommitHashes(hashes []string) ([]string, bool) {
	if len(hashes) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(hashes))
	for _, h := range hashes {
		h = strings.TrimSpace(h)
		if !commitHashPattern.MatchString(h) {
			return nil, false
		}
		out = append(out, h)
	}
	return out, true
}

// violationFingerprint identifies a finding independent of its line position and
// of embedded counts (e.g. "too long (329 lines)"), so a pre-existing finding that
// merely shifted or grew is still matched to its baseline counterpart.
func violationFingerprint(v Violation) string {
	return v.Type + changeScopeFingerprint + fingerprintDigitRe.ReplaceAllString(v.Message, "#")
}

// subtractBaseline returns findings in current that have no matching baseline
// finding, matching as a multiset so duplicated patterns are counted.
func subtractBaseline(current, baseline []Violation) []Violation {
	remaining := make(map[string]int, len(baseline))
	for _, v := range baseline {
		remaining[violationFingerprint(v)]++
	}
	var introduced []Violation
	for _, v := range current {
		fp := violationFingerprint(v)
		if remaining[fp] > 0 {
			remaining[fp]--
			continue
		}
		introduced = append(introduced, v)
	}
	return introduced
}

// relativeToRoot maps an artifact path to a repository-relative path.
func relativeToRoot(root, path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return filepath.Clean(path), true
	}
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return rel, true
}

// changeScoper narrows findings to those introduced by a set of commits.
type changeScoper struct {
	auditor *ASTAuditor
	reader  changeBaselineReader
	root    string
	oldest  string
}

// newChangeScoper returns a scoper, or nil when commit evidence cannot anchor a baseline.
func newChangeScoper(ctx context.Context, auditor *ASTAuditor, reader changeBaselineReader, root string, commitHashes []string) *changeScoper {
	hashes, ok := validCommitHashes(commitHashes)
	if !ok || reader == nil || auditor == nil {
		return nil
	}
	oldest, ok := reader.OldestCommit(ctx, hashes)
	if !ok {
		return nil
	}
	return &changeScoper{auditor: auditor, reader: reader, root: root, oldest: oldest}
}

// Scope returns findings for path that are new relative to the baseline. A nil
// scoper, or any failure to establish the baseline, returns findings unchanged.
func (c *changeScoper) Scope(ctx context.Context, path string, findings []Violation) []Violation {
	if c == nil || len(findings) == 0 {
		return findings
	}
	rel, ok := relativeToRoot(c.root, path)
	if !ok {
		return findings
	}
	content, existed, ok := c.reader.FileAtParent(ctx, c.oldest, rel)
	if !ok || !existed {
		return findings
	}
	baseline, err := c.auditor.AuditSource(path, content)
	if err != nil {
		return findings
	}
	return subtractBaseline(findings, baseline)
}
