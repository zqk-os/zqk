package object

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func gitEvidenceTestLifecycle() *objects.Lifecycle {
	return &objects.Lifecycle{Transitions: []objects.Transition{
		{From: "planned", To: "in_progress"},
		{From: "in_progress", To: "complete", Preconditions: []string{validation.PrecondCommitHashesGitMutationEvidence}},
	}}
}

func TestTransitionRequiresGitEvidence(t *testing.T) {
	lc := gitEvidenceTestLifecycle()
	if !transitionRequiresGitEvidence(lc, "complete") {
		t.Fatal("complete carries the git mutation evidence gate")
	}
	if transitionRequiresGitEvidence(lc, "in_progress") {
		t.Fatal("in_progress does not carry the git mutation evidence gate")
	}
	if transitionRequiresGitEvidence(nil, "complete") {
		t.Fatal("nil lifecycle requires nothing")
	}
}

func TestRequirementsTable_ReportsMatchedGitEvidenceRule(t *testing.T) {
	match := gitevidence.Match{Commit: "1a4e28f412", Rule: gitevidence.RuleMergeClosesRecordedIssue, Detail: "merge message closes #3118 recorded on the item"}
	for _, ready := range []bool{true, false} {
		cmd, buf := requirementsOutputCommand()
		report := &ObjectRequirementsReport{ID: "BLI-1", Kind: "backlog_item", CurrentStatus: "in_progress", Target: "complete", Ready: ready, GitEvidence: []gitevidence.Match{match}}
		if !ready {
			report.Missing = []MissingRequirement{{Field: "criteria_refs", Kind: reqKindRef, Reason: "missing criteria"}}
		}
		if err := outputRequirementsTable(cmd, report); err != nil {
			t.Fatal(err)
		}
		want := "Git evidence: 1a4e28f412 accepted by merge_closes_recorded_issue (merge message closes #3118 recorded on the item)"
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("ready=%v table lacks %q:\n%s", ready, want, buf.String())
		}
	}
}

func TestWritePromoteGitEvidence(t *testing.T) {
	var b strings.Builder
	writePromoteGitEvidence(&b, []gitevidence.Match{{Commit: "64126f4dc8", Rule: gitevidence.RuleSquashPRRecordedOnItem, Detail: "pull request #3520 recorded on the item"}})
	if want := "  git evidence: 64126f4dc8 accepted by squash_pr_recorded_on_item (pull request #3520 recorded on the item)\n"; b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
	b.Reset()
	writePromoteGitEvidence(&b, nil)
	if b.String() != "" {
		t.Fatalf("no matches must print nothing, got %q", b.String())
	}
}

func TestDescribeGitEvidence_ReportsMergeClosingRecordedIssue(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@zqk.local")
	git("config", "user.name", "ZQK Test")
	write("README.md")
	git("add", "-A")
	git("commit", "-q", "-m", "docs: init")
	git("checkout", "-q", "-b", "integration/other")
	write("pkg/a/a.go")
	git("add", "-A")
	git("commit", "-q", "-m", "fix: delivery without ids")
	git("checkout", "-q", "main")
	git("merge", "-q", "--no-ff", "-m", "fix(auth): follow-up (#3150)\n\nFixes #3118", "integration/other")
	sha := git("rev-parse", "HEAD")

	obj := map[string]any{
		objects.FieldKeyID:           "BLI-CLI-GIT-EVIDENCE-001",
		objects.FieldKeyTitle:        "Fix onboarding (GitHub #3118)",
		objects.FieldKeyCommitHashes: []string{sha},
	}
	opts := &validation.ValidationOptions{ProjectRoot: root, CurrentState: "in_progress"}
	lc := gitEvidenceTestLifecycle()

	matches := describeGitEvidence(lc, "complete", obj, opts)
	if len(matches) != 1 || matches[0].Rule != gitevidence.RuleMergeClosesRecordedIssue {
		t.Fatalf("matches = %+v, want merge_closes_recorded_issue", matches)
	}
	if got := describeGitEvidence(lc, "in_progress", obj, opts); got != nil {
		t.Fatalf("transition without the gate must not report evidence, got %+v", got)
	}
	obj[objects.FieldKeyTitle] = "Fix onboarding"
	if got := describeGitEvidence(lc, "complete", obj, opts); got != nil {
		t.Fatalf("rejected evidence must not be reported as matched, got %+v", got)
	}
}
