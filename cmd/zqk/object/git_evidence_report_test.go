package object

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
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

func writeTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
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

func TestRequirementsTable_ReportsFormAndMatchedRule(t *testing.T) {
	match := gitevidence.Match{Commit: "1a4e28f412", Rule: gitevidence.RuleMergeClosesRecordedIssue, Detail: "merge message closes #3118 recorded on the item"}
	for _, ready := range []bool{true, false} {
		cmd, buf := requirementsOutputCommand()
		report := &ObjectRequirementsReport{ID: "BLI-1", Kind: "backlog_item", CurrentStatus: "in_progress", Target: "complete", Ready: ready,
			EvidenceForm: gitevidence.DefaultForm, GitEvidence: []gitevidence.Match{match}}
		if !ready {
			report.Missing = []MissingRequirement{{Field: "criteria_refs", Kind: reqKindRef, Reason: "missing criteria"}}
		}
		if err := outputRequirementsTable(cmd, report); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"Completion evidence form: commit_or_pull_request (default)",
			"Completion evidence: 1a4e28f412 accepted by merge_closes_recorded_issue (merge message closes #3118 recorded on the item)",
		} {
			if !strings.Contains(buf.String(), want) {
				t.Fatalf("ready=%v table lacks %q:\n%s", ready, want, buf.String())
			}
		}
	}
}

func TestWritePromoteCompletionEvidence(t *testing.T) {
	var b strings.Builder
	writePromoteCompletionEvidence(&b, completionEvidence{
		Form:    gitevidence.FormPullRequest,
		Matches: []gitevidence.Match{{Commit: "64126f4dc8", Rule: gitevidence.RuleSquashPRRecordedOnItem, Detail: "pull request #3520 recorded on the item"}},
	})
	want := "  completion evidence form: pull_request\n  completion evidence: 64126f4dc8 accepted by squash_pr_recorded_on_item (pull request #3520 recorded on the item)\n"
	if b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
	b.Reset()
	writePromoteCompletionEvidence(&b, completionEvidence{})
	if b.String() != "" {
		t.Fatalf("a transition without the gate must print nothing, got %q", b.String())
	}
}

func TestDescribeCompletionEvidence_ReportsMergeClosingRecordedIssue(t *testing.T) {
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
	commitFile := func(rel, msg string) {
		t.Helper()
		writeTestFile(t, root, rel, "package x\n")
		git("add", "-A")
		git("commit", "-q", "-m", msg)
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@zqk.local")
	git("config", "user.name", "ZQK Test")
	commitFile("README.md", "docs: init")
	git("checkout", "-q", "-b", "integration/other")
	commitFile("pkg/a/a.go", "fix: delivery without ids")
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

	ev := describeCompletionEvidence(lc, "complete", obj, opts)
	if ev.Form != gitevidence.DefaultForm || len(ev.Matches) != 1 || ev.Matches[0].Rule != gitevidence.RuleMergeClosesRecordedIssue {
		t.Fatalf("evidence = %+v, want default form with merge_closes_recorded_issue", ev)
	}
	if got := describeCompletionEvidence(lc, "in_progress", obj, opts); got.Form != "" || got.Matches != nil {
		t.Fatalf("transition without the gate must not report evidence, got %+v", got)
	}
	obj[objects.FieldKeyTitle] = "Fix onboarding"
	if got := describeCompletionEvidence(lc, "complete", obj, opts); got.Matches != nil || got.Form != gitevidence.DefaultForm {
		t.Fatalf("rejected evidence must report the form but no match, got %+v", got)
	}
}

func TestDescribeCompletionEvidence_CriteriaAndQAFormWithoutGit(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName), "validation:\n  backlog_completion_evidence: criteria_and_qa\n")
	obj := map[string]any{
		objects.FieldKeyID:           "BLI-CLI-CRITERIA-QA-001",
		objects.FieldKeyCriteriaRefs: []string{"CRIT-CLI-1"},
	}
	qaErr := fmt.Errorf("no QASuccess")
	opts := &validation.ValidationOptions{
		ProjectRoot:        root,
		CurrentState:       "in_progress",
		ObjectStatusLookup: func(string) (string, error) { return objects.ObjectStatusValidated, nil },
		QASuccessVerifier:  func(string) error { return qaErr },
	}
	lc := gitEvidenceTestLifecycle()
	if got := describeCompletionEvidence(lc, "complete", obj, opts); got.Form != gitevidence.FormCriteriaAndQA || got.Matches != nil {
		t.Fatalf("missing QA success must report the form without a match, got %+v", got)
	}
	qaErr = nil
	got := describeCompletionEvidence(lc, "complete", obj, opts)
	if len(got.Matches) != 1 || got.Matches[0].Rule != gitevidence.RuleCriteriaAndQAVerified {
		t.Fatalf("verified criteria and QA success must be accepted, got %+v", got)
	}
	var b strings.Builder
	writePromoteCompletionEvidence(&b, got)
	if !strings.Contains(b.String(), "completion evidence: accepted by criteria_and_qa_verified (1 criteria_refs") {
		t.Fatalf("promote output lacks the criteria_and_qa rule: %q", b.String())
	}
}

func TestBindQASuccessVerifier(t *testing.T) {
	opts := &validation.ValidationOptions{}
	bindQASuccessVerifier(opts, t.Context(), nil, "")
	if opts.QASuccessVerifier != nil {
		t.Fatal("no storage must leave the verifier unset so criteria_and_qa fails closed")
	}
	bindQASuccessVerifier(nil, t.Context(), nil, "")
}
