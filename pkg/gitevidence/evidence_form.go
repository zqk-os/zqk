package gitevidence

import (
	"fmt"
	"strings"
)

// Form is a project's accepted backlog completion evidence form (config/zqk.yaml
// validation.backlog_completion_evidence). Every form is mandatory and fail-closed:
// it only narrows or replaces which objective evidence satisfies the gate.
type Form string

const (
	// FormCommitOrPullRequest accepts every rule: a commit naming the item or plan, or a
	// mainline pull request merge or squash tied to the item. It is the default.
	FormCommitOrPullRequest Form = "commit_or_pull_request"
	// FormCommitMessage accepts only commits and mainline merges whose message names the item or plan.
	FormCommitMessage Form = "commit_message"
	// FormPullRequest accepts only mainline pull request merges and squashes tied to the item
	// without citing ids: head branch, closed recorded issue, or pull request recorded on the item.
	FormPullRequest Form = "pull_request"
	// FormCriteriaAndQA replaces git evidence for projects without a git repository: every
	// non-rejected criteria_ref is validated or complete and a signed QA success exists.
	FormCriteriaAndQA Form = "criteria_and_qa"

	// DefaultForm is the form used when the project sets none.
	DefaultForm = FormCommitOrPullRequest
)

// RuleCriteriaAndQAVerified reports acceptance under FormCriteriaAndQA, which cites no commit.
const RuleCriteriaAndQAVerified Rule = "criteria_and_qa_verified"

const (
	RejectUnknownForm        RejectReason = "unknown_evidence_form"
	RejectFormConfigInvalid  RejectReason = "evidence_form_config_invalid"
	RejectFormNotGit         RejectReason = "form_not_git"
	RejectNotPullRequest     RejectReason = "not_pull_request"
	RejectCriteriaMissing    RejectReason = "criteria_missing"
	RejectCriteriaUnverified RejectReason = "criteria_unverified"
	RejectQASuccessMissing   RejectReason = "qa_success_unverified"
)

// Forms lists every accepted form in documentation order.
func Forms() []Form {
	return []Form{FormCommitOrPullRequest, FormCommitMessage, FormPullRequest, FormCriteriaAndQA}
}

// ParseForm maps a configured value to a Form; empty selects DefaultForm and unknown values fail closed.
func ParseForm(raw string) (Form, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return DefaultForm, nil
	}
	for _, f := range Forms() {
		if string(f) == value {
			return f, nil
		}
	}
	names := make([]string, 0, len(Forms()))
	for _, f := range Forms() {
		names = append(names, string(f))
	}
	return "", &RejectionError{
		Reason:  RejectUnknownForm,
		Message: fmt.Sprintf("unknown backlog completion evidence form %q (valid: %s)", raw, strings.Join(names, ", ")),
	}
}

// UsesGit reports whether the form is satisfied by cited commits.
func (f Form) UsesGit() bool { return f != FormCriteriaAndQA }

// CitesIDs reports whether a message naming the item or plan ties a commit to the item.
func (f Form) CitesIDs() bool { return f == FormCommitOrPullRequest || f == FormCommitMessage }

// TiesPullRequests reports whether mainline pull request merges and squashes can tie without an id.
func (f Form) TiesPullRequests() bool { return f == FormCommitOrPullRequest || f == FormPullRequest }
