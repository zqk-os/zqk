package object

import (
	"context"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// completionEvidence is the project's active completion evidence form and the rules that
// accepted the item's evidence under it.
type completionEvidence struct {
	Form          gitevidence.Form
	Matches       []gitevidence.Match
	EvidenceGrade string
}

// transitionRequiresGitEvidence reports whether any lifecycle transition into dest carries
// the git mutation evidence gate.
func transitionRequiresGitEvidence(lifecycle *objects.Lifecycle, dest string) bool {
	if lifecycle == nil {
		return false
	}
	for _, tr := range lifecycle.Transitions {
		if !strings.EqualFold(tr.To, dest) {
			continue
		}
		for _, pre := range tr.Preconditions {
			if validation.IsGitMutationEvidencePrecondition(pre) {
				return true
			}
		}
	}
	return false
}

// describeCompletionEvidence returns the active form and accepted rules for a transition into dest.
// A rejection is already surfaced as an unmet precondition, so it yields no matches here, and an
// invalid form configuration is reported there too.
func describeCompletionEvidence(lifecycle *objects.Lifecycle, dest string, obj map[string]any, opts *validation.ValidationOptions) completionEvidence {
	if !transitionRequiresGitEvidence(lifecycle, dest) {
		return completionEvidence{}
	}
	var ev completionEvidence
	if form, err := validation.CompletionEvidenceForm(opts); err == nil {
		ev.Form = form
	}
	if matches, err := validation.GitMutationEvidenceMatches(obj, opts); err == nil {
		ev.Matches = matches
	}
	ev.EvidenceGrade = strings.TrimSpace(objects.GetString(obj, objects.FieldKeyEvidenceGrade))
	return ev
}

func describeCompletionEvidenceForCandidate(lifecycle *objects.Lifecycle, current map[string]any, dest string, opts *validation.ValidationOptions) completionEvidence {
	candidate := maps.Clone(current)
	if candidate == nil {
		return completionEvidence{}
	}
	koi.SetStatus(candidate, dest)
	return describeCompletionEvidence(lifecycle, dest, candidate, opts)
}

// bindQASuccessVerifier lets the criteria_and_qa completion evidence form verify the signed QA success.
func bindQASuccessVerifier(opts *validation.ValidationOptions, ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string) {
	if opts == nil || sp == nil {
		return
	}
	gate := qa.NewAuditorGateForProject(sp, projectRoot)
	opts.QASuccessVerifier = func(itemID string) error {
		return gate.VerifyQASuccess(ctx, itemID)
	}
}

func evidenceFormLabel(form gitevidence.Form) string {
	if form == gitevidence.DefaultForm {
		return string(form) + " (default)"
	}
	return string(form)
}

func writeRequirementsCompletionEvidence(b *strings.Builder, form gitevidence.Form, matches []gitevidence.Match) {
	if form != "" {
		fmt.Fprintf(b, "Completion evidence form: %s\n", evidenceFormLabel(form))
	}
	for _, m := range matches {
		fmt.Fprintf(b, "Completion evidence: %s\n", m)
	}
}

func writePromoteCompletionEvidence(w io.Writer, ev completionEvidence) {
	if ev.Form != "" {
		fmt.Fprintf(w, "  completion evidence form: %s\n", evidenceFormLabel(ev.Form))
	}
	if ev.EvidenceGrade != "" {
		fmt.Fprintf(w, "  completion evidence grade: %s\n", ev.EvidenceGrade)
	}
	for _, m := range ev.Matches {
		fmt.Fprintf(w, "  completion evidence: %s\n", m)
	}
}
