package object

import (
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/zqk-os/zqk/pkg/gitevidence"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/validation"
)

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

// describeGitEvidence returns the accepted git evidence rules for a transition into dest.
// A rejection is already surfaced as an unmet precondition, so it yields no matches here.
func describeGitEvidence(lifecycle *objects.Lifecycle, dest string, obj map[string]any, opts *validation.ValidationOptions) []gitevidence.Match {
	if !transitionRequiresGitEvidence(lifecycle, dest) {
		return nil
	}
	matches, err := validation.GitMutationEvidenceMatches(obj, opts)
	if err != nil {
		return nil
	}
	return matches
}

func describeGitEvidenceForCandidate(lifecycle *objects.Lifecycle, current map[string]any, dest string, opts *validation.ValidationOptions) []gitevidence.Match {
	candidate := maps.Clone(current)
	if candidate == nil {
		return nil
	}
	koi.SetStatus(candidate, dest)
	return describeGitEvidence(lifecycle, dest, candidate, opts)
}

func writeRequirementsGitEvidence(b *strings.Builder, matches []gitevidence.Match) {
	for _, m := range matches {
		fmt.Fprintf(b, "Git evidence: %s\n", m)
	}
}

func writePromoteGitEvidence(w io.Writer, matches []gitevidence.Match) {
	for _, m := range matches {
		fmt.Fprintf(w, "  git evidence: %s\n", m)
	}
}
