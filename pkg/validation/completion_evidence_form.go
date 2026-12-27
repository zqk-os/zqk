package validation

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CompletionEvidenceConfigKey is the config/zqk.yaml key selecting the backlog completion evidence form.
const CompletionEvidenceConfigKey = "validation.backlog_completion_evidence"

// LoadCompletionEvidenceForm reads the backlog completion evidence form from the project's committed
// config/zqk.yaml. A missing file or key selects gitevidence.DefaultForm; an unreadable file,
// malformed YAML, or unknown form fails closed. It is deliberately not overridable from the environment.
func LoadCompletionEvidenceForm(projectRoot string) (gitevidence.Form, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return gitevidence.DefaultForm, nil
	}
	path := filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	data, err := fileutil.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return gitevidence.DefaultForm, nil
	}
	if err != nil {
		return "", formConfigInvalid(path, err)
	}
	var cfg struct {
		Validation struct {
			BacklogCompletionEvidence string `yaml:"backlog_completion_evidence"`
		} `yaml:"validation"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return "", formConfigInvalid(path, err)
	}
	return gitevidence.ParseForm(cfg.Validation.BacklogCompletionEvidence)
}

func formConfigInvalid(path string, err error) error {
	return &gitevidence.RejectionError{
		Reason:  gitevidence.RejectFormConfigInvalid,
		Message: fmt.Sprintf("cannot read %s from %s: %v", CompletionEvidenceConfigKey, path, err),
		Err:     err,
	}
}

// CompletionEvidenceForm returns the completion evidence form configured for the validation project root.
func CompletionEvidenceForm(options *ValidationOptions) (gitevidence.Form, error) {
	return LoadCompletionEvidenceForm(resolveValidationProjectRoot(options))
}

// criteriaAndQAMatches satisfies the criteria_and_qa form: at least one criteria_ref is validated or
// complete, no other non-rejected criteria_ref is unverified (archived is not verification), and a
// signed QA success exists. commit_hashes are never consulted.
func criteriaAndQAMatches(obj map[string]any, options *ValidationOptions) ([]gitevidence.Match, error) {
	id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
	refs := stringSliceField(obj[objects.FieldKeyCriteriaRefs])
	if id == "" || len(refs) == 0 {
		return nil, criteriaQAReject(gitevidence.RejectCriteriaMissing, "completion evidence form %s requires at least one criteria_ref on %s", gitevidence.FormCriteriaAndQA, id)
	}
	verified, err := countVerifiedCriteria(id, refs, options)
	if err != nil {
		return nil, err
	}
	if options == nil || options.QASuccessVerifier == nil {
		return nil, criteriaQAReject(gitevidence.RejectQASuccessMissing, "completion evidence form %s cannot verify a signed QA success for %s on this path; use '%s object promote' or '%s object requirements'", gitevidence.FormCriteriaAndQA, id, brand.ExecutableName(), brand.ExecutableName())
	}
	if qaErr := options.QASuccessVerifier(id); qaErr != nil {
		return nil, &gitevidence.RejectionError{
			Reason:  gitevidence.RejectQASuccessMissing,
			Message: fmt.Sprintf("completion evidence form %s requires a signed QA success for %s (%s): %v", gitevidence.FormCriteriaAndQA, id, paths.CLIUsage("system", "truth-sentinel", "--once", "--ids", id), qaErr),
			Err:     qaErr,
		}
	}
	return []gitevidence.Match{{
		Rule:   gitevidence.RuleCriteriaAndQAVerified,
		Detail: fmt.Sprintf("%d criteria_refs validated or complete and a signed QA success verified", verified),
	}}, nil
}

func countVerifiedCriteria(id string, refs []string, options *ValidationOptions) (int, error) {
	if options == nil || options.ObjectStatusLookup == nil {
		return 0, criteriaQAReject(gitevidence.RejectCriteriaUnverified, "completion evidence form %s cannot resolve criteria_refs status for %s", gitevidence.FormCriteriaAndQA, id)
	}
	verified := 0
	for _, ref := range refs {
		status, err := options.ObjectStatusLookup(ref)
		if err != nil {
			return 0, criteriaQAReject(gitevidence.RejectCriteriaUnverified, "criteria_ref %s of %s cannot be resolved: %v", ref, id, err)
		}
		switch strings.ToLower(strings.TrimSpace(status)) {
		case objects.ObjectStatusValidated, objects.ObjectStatusComplete, objects.ObjectStatusCompleted:
			verified++
		case objects.ObjectStatusRejected:
		default:
			return 0, criteriaQAReject(gitevidence.RejectCriteriaUnverified, "criteria_ref %s of %s is %q, not validated or complete", ref, id, status)
		}
	}
	if verified == 0 {
		return 0, criteriaQAReject(gitevidence.RejectCriteriaUnverified, "no criteria_ref of %s is validated or complete (rejected criteria are not evidence)", id)
	}
	return verified, nil
}

func criteriaQAReject(reason gitevidence.RejectReason, format string, args ...any) error {
	return &gitevidence.RejectionError{Reason: reason, Message: fmt.Sprintf(format, args...)}
}
