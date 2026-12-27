package eval

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	remediationResolutionDays = 14
	remediationDebtType       = "maintainability"
	remediationDefaultImpact  = "high"
	remediationTag            = "auto-minted-remediation"
	remediationEvalTag        = "eval-failure"
)

// ErrRemediationNotRecorded reports that auto_mint was requested but no remediation record was persisted.
var ErrRemediationNotRecorded = errors.New("remediation not recorded")

// RemediationSink persists a remediation record for a failed evaluation and returns the
// identifier of the record it wrote. Implementations must only return identifiers that exist.
type RemediationSink interface {
	MintRemediation(ctx context.Context, tmpl *EvalTemplate, result *EvalResult) (string, error)
}

var validRemediationImpacts = map[string]bool{"low": true, "medium": true, "high": true, "critical": true}

func (e *Engine) recordRemediation(ctx context.Context, tmpl *EvalTemplate, result *EvalResult) {
	if e.sink == nil {
		result.RemediationError = fmt.Sprintf("%v: no kernel remediation sink is configured, so no technical_debt was written", ErrRemediationNotRecorded)
		return
	}
	id, err := e.sink.MintRemediation(ctx, tmpl, result)
	if err != nil {
		result.RemediationError = err.Error()
		return
	}
	if strings.TrimSpace(id) == "" {
		result.RemediationError = fmt.Sprintf("%v: remediation sink returned an empty identifier", ErrRemediationNotRecorded)
		return
	}
	result.Remediations = append(result.Remediations, id)
}

// BuildRemediationTechnicalDebt returns the technical_debt payload describing a failed evaluation.
func BuildRemediationTechnicalDebt(tmpl *EvalTemplate, result *EvalResult, now time.Time) map[string]any {
	templateID := ""
	priority := ""
	if tmpl != nil {
		templateID = tmpl.TemplateID
		priority = strings.ToLower(strings.TrimSpace(tmpl.Remediation.Priority))
	}
	if !validRemediationImpacts[priority] {
		priority = remediationDefaultImpact
	}
	target := ""
	var desc strings.Builder
	if result != nil {
		target = result.Target
		fmt.Fprintf(&desc, "Evaluation failed for template %s on target %s with composite score %0.2f. Violations:\n",
			templateID, target, result.CompositeScore)
		for _, v := range result.Violations {
			fmt.Fprintf(&desc, "- [%s] %s (%s)\n", v.Severity, v.Message, v.Rule)
		}
	}

	obj := map[string]any{
		objects.FieldKeyKind:                 objects.KindTechnicalDebt,
		objects.FieldKeyStatus:               objects.ObjectStatusOriginated,
		objects.FieldKeyTitle:                fmt.Sprintf("Remediate eval template %s failures on %s", templateID, target),
		objects.FieldKeyDescription:          desc.String(),
		objects.FieldKeyDebtType:             remediationDebtType,
		objects.FieldKeyImpactAssessment:     priority,
		objects.FieldKeyTargetResolutionDate: now.UTC().AddDate(0, 0, remediationResolutionDays).Format(time.DateOnly),
		objects.FieldKeyTags:                 []string{remediationEvalTag, remediationTag, templateID},
		objects.FieldKeyMitigationPlan:       fmt.Sprintf("Fix the listed violations, then re-run eval template %s against %s.", templateID, target),
	}
	if strings.TrimSpace(target) != "" {
		obj[objects.FieldKeyFilePath] = target
	}
	return obj
}
