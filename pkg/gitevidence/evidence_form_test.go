package gitevidence_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/paths"
)

func fixturePlainNamed(t *testing.T, root string) gitevidence.Evidence {
	writeAndCommit(t, root, "pkg/a/a.go", "package a\n", "feat: work ["+mergedBLI+"]")
	return evidenceFor(root, head(t, root))
}

func fixtureMergeNamed(t *testing.T, root string) gitevidence.Evidence {
	branchWithProductCommit(t, root, "feat/x", "pkg/x/x.go")
	return evidenceFor(root, mergeNoFF(t, root, "feat/x", "Land feat/x for "+mergedBLI))
}

func fixtureMergeHeadBranch(t *testing.T, root string) gitevidence.Evidence {
	branchWithProductCommit(t, root, "fix/issue-12", "pkg/x/x.go")
	sha := mergeNoFF(t, root, "fix/issue-12", "Merge pull request #12 from zqk-os/fix/issue-12")
	return evidenceFor(root, deleted(t, root, "fix/issue-12", sha), withBranch("fix/issue-12"))
}

func fixtureSquashRecorded(t *testing.T, root string) gitevidence.Evidence {
	branchWithProductCommit(t, root, "feat/sq", "pkg/q/q.go")
	sha := squashOnto(t, root, "feat/sq", "feat(query): land operators (#3520)")
	return evidenceFor(root, deleted(t, root, "feat/sq", sha), withRecorded("PR #3520"))
}

func fixtureSquashNamedRecorded(t *testing.T, root string) gitevidence.Evidence {
	branchWithProductCommit(t, root, "feat/sq", "pkg/q/q.go")
	sha := squashOnto(t, root, "feat/sq", "feat(query): land operators for "+mergedBLI+" (#3521)")
	return evidenceFor(root, deleted(t, root, "feat/sq", sha), withRecorded("PR #3521"))
}

func fixtureProcessOnlyMerge(t *testing.T, root string) gitevidence.Evidence {
	run(t, root, "git", "checkout", "-q", "-b", "cas-only", "main")
	writeAndCommit(t, root, filepath.Join(paths.ProcessBacklogDir, "x.yaml"), "cas\n", "chore: cas")
	run(t, root, "git", "checkout", "-q", "main")
	return evidenceFor(root, mergeNoFF(t, root, "cas-only", "Land "+mergedBLI+" (#40)"), withRecorded("PR #40"))
}

func fixtureProcessOnlySquash(t *testing.T, root string) gitevidence.Evidence {
	writeAndCommit(t, root, filepath.Join(paths.ProcessBacklogDir, "y.yaml"), "cas\n", "chore: cas only for "+mergedBLI+" (#77)")
	return evidenceFor(root, head(t, root), withRecorded("PR #77"))
}

func fixtureSyncMergeOffMain(t *testing.T, root string) gitevidence.Evidence {
	divergeFromMain(t, root)
	return evidenceFor(root, mergeNoFF(t, root, "main", "Merge main into feat/y for "+mergedBLI))
}

var formFixtures = map[string]mergedPRFixture{
	"plain_named":           fixturePlainNamed,
	"merge_named":           fixtureMergeNamed,
	"merge_head_branch":     fixtureMergeHeadBranch,
	"squash_recorded":       fixtureSquashRecorded,
	"squash_named_recorded": fixtureSquashNamedRecorded,
	"process_only_merge":    fixtureProcessOnlyMerge,
	"process_only_squash":   fixtureProcessOnlySquash,
	"sync_merge_off_main":   fixtureSyncMergeOffMain,
}

type formExpectation struct {
	fixture    string
	wantRule   gitevidence.Rule
	wantReason gitevidence.RejectReason
}

type formCase struct {
	form gitevidence.Form
	exps []formExpectation
}

func defaultFormExpectations() []formExpectation {
	return []formExpectation{
		{"plain_named", gitevidence.RuleCommitNamesItem, ""},
		{"merge_named", gitevidence.RuleMergeNamesItem, ""},
		{"merge_head_branch", gitevidence.RuleMergeHeadBranch, ""},
		{"squash_recorded", gitevidence.RuleSquashPRRecordedOnItem, ""},
		{"squash_named_recorded", gitevidence.RuleCommitNamesItem, ""},
		{"process_only_merge", "", gitevidence.RejectMergeNoProductChange},
		{"process_only_squash", "", gitevidence.RejectNoProductChange},
		{"sync_merge_off_main", "", gitevidence.RejectMergeNotOnDefaultBranch},
	}
}

func formCases() []formCase {
	return []formCase{
		{form: "", exps: defaultFormExpectations()},
		{form: gitevidence.FormCommitOrPullRequest, exps: defaultFormExpectations()},
		{form: gitevidence.FormCommitMessage, exps: []formExpectation{
			{"plain_named", gitevidence.RuleCommitNamesItem, ""},
			{"merge_named", gitevidence.RuleMergeNamesItem, ""},
			{"merge_head_branch", "", gitevidence.RejectMergeNotTied},
			{"squash_recorded", "", gitevidence.RejectMessageNotTied},
			{"squash_named_recorded", gitevidence.RuleCommitNamesItem, ""},
			{"process_only_merge", "", gitevidence.RejectMergeNoProductChange},
			{"process_only_squash", "", gitevidence.RejectNoProductChange},
			{"sync_merge_off_main", "", gitevidence.RejectMergeNotOnDefaultBranch},
		}},
		{form: gitevidence.FormPullRequest, exps: []formExpectation{
			{"plain_named", "", gitevidence.RejectNotPullRequest},
			{"merge_named", "", gitevidence.RejectMergeNotTied},
			{"merge_head_branch", gitevidence.RuleMergeHeadBranch, ""},
			{"squash_recorded", gitevidence.RuleSquashPRRecordedOnItem, ""},
			{"squash_named_recorded", gitevidence.RuleSquashPRRecordedOnItem, ""},
			{"process_only_merge", "", gitevidence.RejectMergeNoProductChange},
			{"process_only_squash", "", gitevidence.RejectNoProductChange},
			{"sync_merge_off_main", "", gitevidence.RejectMergeNotOnDefaultBranch},
		}},
		{form: gitevidence.FormCriteriaAndQA, exps: []formExpectation{
			{"plain_named", "", gitevidence.RejectFormNotGit},
			{"merge_head_branch", "", gitevidence.RejectFormNotGit},
		}},
		{form: "bogus", exps: []formExpectation{
			{"plain_named", "", gitevidence.RejectUnknownForm},
		}},
	}
}

func withFormFixture(fixture mergedPRFixture, form gitevidence.Form) mergedPRFixture {
	return func(t *testing.T, root string) gitevidence.Evidence {
		ev := fixture(t, root)
		ev.Form = form
		return ev
	}
}

func TestValidateEvidence_EvidenceForms(t *testing.T) {
	t.Parallel()
	for _, fc := range formCases() {
		for _, exp := range fc.exps {
			t.Run(string(fc.form)+"/"+exp.fixture, func(t *testing.T) {
				t.Parallel()
				_, matches, err := validateFixture(t, withFormFixture(formFixtures[exp.fixture], fc.form))
				assertFormOutcome(t, exp, matches, err)
			})
		}
	}
}

func assertFormOutcome(t *testing.T, exp formExpectation, matches []gitevidence.Match, err error) {
	t.Helper()
	if exp.wantRule != "" {
		if err != nil {
			t.Fatalf("expected %s, got %v", exp.wantRule, err)
		}
		if len(matches) != 1 || matches[0].Rule != exp.wantRule {
			t.Fatalf("matches = %+v, want rule %s", matches, exp.wantRule)
		}
		return
	}
	var rej *gitevidence.RejectionError
	if !errors.As(err, &rej) {
		t.Fatalf("expected *RejectionError %s, got %T: %v (matches %+v)", exp.wantReason, err, err, matches)
	}
	if rej.Reason != exp.wantReason {
		t.Fatalf("reason = %q, want %q (%v)", rej.Reason, exp.wantReason, err)
	}
}

func TestParseForm(t *testing.T) {
	cases := []struct {
		raw  string
		want gitevidence.Form
	}{
		{"", gitevidence.DefaultForm},
		{"  ", gitevidence.DefaultForm},
		{"commit_message", gitevidence.FormCommitMessage},
		{" PULL_REQUEST ", gitevidence.FormPullRequest},
		{"criteria_and_qa", gitevidence.FormCriteriaAndQA},
	}
	for _, tc := range cases {
		got, err := gitevidence.ParseForm(tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("ParseForm(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	_, err := gitevidence.ParseForm("ids_optional")
	var rej *gitevidence.RejectionError
	if !errors.As(err, &rej) || rej.Reason != gitevidence.RejectUnknownForm {
		t.Fatalf("unknown form must fail closed with %s, got %v", gitevidence.RejectUnknownForm, err)
	}
	if gitevidence.DefaultForm != gitevidence.FormCommitOrPullRequest || len(gitevidence.Forms()) != 4 {
		t.Fatalf("default form must stay the current behavior, forms = %v", gitevidence.Forms())
	}
}

func TestMatchString_WithoutCommit(t *testing.T) {
	m := gitevidence.Match{Rule: gitevidence.RuleCriteriaAndQAVerified, Detail: "2 criteria_refs validated or complete"}
	if got, want := m.String(), "accepted by criteria_and_qa_verified (2 criteria_refs validated or complete)"; got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
