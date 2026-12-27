package validation

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const completionFormBLI = "BLI-VAL-EVIDENCE-FORM-001"

func writeEvidenceFormConfig(t *testing.T, root, body string) {
	t.Helper()
	path := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func evidenceFormConfig(form string) string {
	return "project:\n  name: t\nvalidation:\n  per_object_timeout:\n    default_seconds: 5\n  backlog_completion_evidence: " + form + "\n"
}

func assertRejection(t *testing.T, err error, want gitevidence.RejectReason) {
	t.Helper()
	var rej *gitevidence.RejectionError
	if !errors.As(err, &rej) {
		t.Fatalf("expected *gitevidence.RejectionError %s, got %T: %v", want, err, err)
	}
	if rej.Reason != want {
		t.Fatalf("reason = %q, want %q (%v)", rej.Reason, want, err)
	}
}

func TestLoadCompletionEvidenceForm(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		config string
		want   gitevidence.Form
		reject gitevidence.RejectReason
	}{
		{name: "no config file keeps the default", want: gitevidence.DefaultForm},
		{name: "config without the key keeps the default", config: "project:\n  name: t\n", want: gitevidence.DefaultForm},
		{name: "pull_request", config: evidenceFormConfig("pull_request"), want: gitevidence.FormPullRequest},
		{name: "criteria_and_qa", config: evidenceFormConfig("criteria_and_qa"), want: gitevidence.FormCriteriaAndQA},
		{name: "unknown form fails closed", config: evidenceFormConfig("none"), reject: gitevidence.RejectUnknownForm},
		{name: "non-scalar form fails closed", config: "validation:\n  backlog_completion_evidence: [pull_request]\n", reject: gitevidence.RejectFormConfigInvalid},
		{name: "unparseable config fails closed", config: "validation: [\n", reject: gitevidence.RejectFormConfigInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if tc.config != "" {
				writeEvidenceFormConfig(t, root, tc.config)
			}
			got, err := LoadCompletionEvidenceForm(root)
			if tc.reject != "" {
				assertRejection(t, err, tc.reject)
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("LoadCompletionEvidenceForm = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// criteriaQAOptions resolves criteria statuses from statuses and verifies QA with qa (nil disables the verifier).
func criteriaQAOptions(root string, statuses map[string]string, qa func(string) error) *ValidationOptions {
	return &ValidationOptions{
		ProjectRoot:  root,
		CurrentState: objects.ObjectStatusInProgress,
		ObjectStatusLookup: func(id string) (string, error) {
			if st, ok := statuses[id]; ok {
				return st, nil
			}
			return "", fmt.Errorf("not found: %s", id)
		},
		QASuccessVerifier: qa,
	}
}

func criteriaQAItem(refs ...string) map[string]any {
	obj := map[string]any{
		objects.FieldKeyID:     completionFormBLI,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
		// A cited commit never satisfies criteria_and_qa: it is not a git repository.
		objects.FieldKeyCommitHashes: []string{"0123456789abcdef0123456789abcdef01234567"},
	}
	if len(refs) > 0 {
		obj[objects.FieldKeyCriteriaRefs] = refs
	}
	return obj
}

var criteriaQAStatuses = map[string]string{
	"CRIT-OK-1":       objects.ObjectStatusValidated,
	"CRIT-OK-2":       objects.ObjectStatusComplete,
	"CRIT-REJECTED":   objects.ObjectStatusRejected,
	"CRIT-INPROGRESS": objects.ObjectStatusInProgress,
	"CRIT-ARCHIVED":   objects.ObjectStatusArchived,
}

// criteriaQARoot returns a project root without git whose config selects the criteria_and_qa form.
func criteriaQARoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeEvidenceFormConfig(t, root, evidenceFormConfig("criteria_and_qa"))
	return root
}

func qaVerified(string) error { return nil }

func qaMissing(id string) error {
	return fmt.Errorf("QA Auditor has not issued a verified QASuccess for %s", id)
}

func TestGitMutationEvidenceMatches_CriteriaAndQAForm(t *testing.T) {
	t.Parallel()
	root := criteriaQARoot(t)

	accepted := criteriaQAItem("CRIT-OK-1", "CRIT-OK-2", "CRIT-REJECTED")
	opts := criteriaQAOptions(root, criteriaQAStatuses, qaVerified)
	matches, err := GitMutationEvidenceMatches(accepted, opts)
	if err != nil {
		t.Fatalf("expected acceptance, got %v", err)
	}
	if len(matches) != 1 || matches[0].Rule != gitevidence.RuleCriteriaAndQAVerified || matches[0].Commit != "" {
		t.Fatalf("matches = %+v, want one %s match without a commit", matches, gitevidence.RuleCriteriaAndQAVerified)
	}
	if !strings.Contains(matches[0].Detail, "2 criteria_refs") {
		t.Fatalf("detail %q should count the verified criteria", matches[0].Detail)
	}
	if err := NewGoValidator().commitHashesGitMutationEvidenceErr(accepted, opts); err != nil {
		t.Fatalf("gate should accept: %v", err)
	}

	rejections := []struct {
		name string
		obj  map[string]any
		qa   func(string) error
		want gitevidence.RejectReason
	}{
		{"no criteria_refs", criteriaQAItem(), qaVerified, gitevidence.RejectCriteriaMissing},
		{"criterion still in progress", criteriaQAItem("CRIT-OK-1", "CRIT-INPROGRESS"), qaVerified, gitevidence.RejectCriteriaUnverified},
		{"only rejected criteria", criteriaQAItem("CRIT-REJECTED"), qaVerified, gitevidence.RejectCriteriaUnverified},
		{"archived criterion is not verification", criteriaQAItem("CRIT-ARCHIVED"), qaVerified, gitevidence.RejectCriteriaUnverified},
		{"unknown criterion", criteriaQAItem("CRIT-UNKNOWN"), qaVerified, gitevidence.RejectCriteriaUnverified},
		{"no signed QA success", criteriaQAItem("CRIT-OK-1"), qaMissing, gitevidence.RejectQASuccessMissing},
		{"no QA verifier on this path", criteriaQAItem("CRIT-OK-1"), nil, gitevidence.RejectQASuccessMissing},
	}
	for _, tc := range rejections {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := criteriaQAOptions(root, criteriaQAStatuses, tc.qa)
			_, err := GitMutationEvidenceMatches(tc.obj, opts)
			assertRejection(t, err, tc.want)
			if gateErr := NewGoValidator().commitHashesGitMutationEvidenceErr(tc.obj, opts); gateErr == nil {
				t.Fatal("gate should reject")
			}
		})
	}
}

func TestGitMutationEvidenceMatches_PullRequestFormFromConfig(t *testing.T) {
	t.Parallel()
	repo := newMergedPRValRepo(t)
	repo.commitFile("pkg/named/named.go", "feat: cite the item "+completionFormBLI)
	named := repo.git("rev-parse", "HEAD")
	prMerge := repo.mergeBranch("integration/other", "pkg/c/c.go", "-m", "fix(mcp): loopback (#3151)")
	writeEvidenceFormConfig(t, repo.root, evidenceFormConfig("pull_request"))
	opts := mergedPRValOptions(repo.root)

	item := func(sha string) map[string]any {
		return map[string]any{
			objects.FieldKeyID:           completionFormBLI,
			objects.FieldKeyNotes:        "Delivered by PR #3151.",
			objects.FieldKeyCommitHashes: []string{sha},
		}
	}
	matches, err := GitMutationEvidenceMatches(item(prMerge), opts)
	if err != nil || len(matches) != 1 || matches[0].Rule != gitevidence.RuleMergePRRecordedOnItem {
		t.Fatalf("pull_request form should accept the recorded merge, got %+v, %v", matches, err)
	}
	_, err = GitMutationEvidenceMatches(item(named), opts)
	assertRejection(t, err, gitevidence.RejectNotPullRequest)
}

func TestCompletionEvidenceForm_ReportsConfiguredForm(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if form, err := CompletionEvidenceForm(&ValidationOptions{ProjectRoot: root}); err != nil || form != gitevidence.DefaultForm {
		t.Fatalf("default form = %q, %v", form, err)
	}
	writeEvidenceFormConfig(t, root, evidenceFormConfig("commit_message"))
	if form, err := CompletionEvidenceForm(&ValidationOptions{ProjectRoot: root}); err != nil || form != gitevidence.FormCommitMessage {
		t.Fatalf("configured form = %q, %v", form, err)
	}
}

func TestFormatGitMutationEvidence_NamesActiveForm(t *testing.T) {
	t.Parallel()
	root := criteriaQARoot(t)
	opts := criteriaQAOptions(root, criteriaQAStatuses, qaMissing)
	got := NewGoValidator().formatUnmetPreconditionDetailForOptions(PrecondCommitHashesGitMutationEvidence, criteriaQAItem("CRIT-OK-1"), opts)
	for _, want := range []string{"completion evidence form criteria_and_qa", "truth-sentinel", "has not issued a verified QASuccess"} {
		if !strings.Contains(got, want) {
			t.Fatalf("explanation %q lacks %q", got, want)
		}
	}
	if isGitMutationEvidencePrecondition(got) {
		t.Fatalf("an enriched explanation must not be re-enriched: %q", got)
	}
	defaultRoot := t.TempDir()
	plain := NewGoValidator().formatUnmetPreconditionDetailForOptions(PrecondCommitHashesGitMutationEvidence, criteriaQAItem(), &ValidationOptions{ProjectRoot: defaultRoot})
	if strings.Contains(plain, "completion evidence form") {
		t.Fatalf("the default form keeps the existing explanation, got %q", plain)
	}
}
