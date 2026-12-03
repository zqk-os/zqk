package agentprompt

import (
	"regexp"
	"strings"
)

// WorkClass selects cognition + exec-root policy for an ATK.
// Coding ATKs isolate to worktrees and use the test/build harness.
// DocsEval ATKs run on the main checkout for documentation or evaluation work
// and do not require code build harnesses.
//
// Explicit work_class / exec_root field and prepare-context / seat-worker /
// swarm harness all consume it (no body heuristics).
type WorkClass string

const (
	emptyWorkClass              = ""
	WorkClassCoding   WorkClass = "coding"
	WorkClassDocsEval WorkClass = "docs_eval"
	WorkClassReadOnly WorkClass = "read_only"
)

// ParseWorkClass normalizes an explicit work_class value (e.g. from a BLI or ATK object).
// Returns empty WorkClass if raw is empty or unrecognized.
func ParseWorkClass(raw string) WorkClass {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "coding", "code":
		return WorkClassCoding
	case "docs_eval", "docs-eval", "docseval":
		return WorkClassDocsEval
	case "read_only", "read-only", "readonly", "audit", "qa", "qa_audit", "verification":
		return WorkClassReadOnly
	default:
		return emptyWorkClass
	}
}

var (
	// codingImperativeVerbRegex matches imperative coding verbs that signal a mutating
	// implementation task rather than a whole-task read-only audit.
	codingImperativeVerbRegex = regexp.MustCompile(`\b(?:implement|fix|add\s+(?:\w+\s+)?tests?|refactor|create|write|build)\b`)

	// readOnlyWholeTaskMarkers match explicit whole-task read-only framing.
	// Scope constraints (e.g. "do not modify the public API", "no edits to vendor/")
	// and code identifiers (e.g. "ReadOnly") are intentionally excluded.
	readOnlyWholeTaskMarkers = []string{
		"read-only audit",
		"read only audit",
		"read-only qa",
		"read only qa",
		"read-only review",
		"read only review",
		"read-only check",
		"read only check",
		"read-only inspection",
		"read only inspection",
		"read-only verification",
		"read only verification",
		"qa audit",
		"audit only",
		"inspect only",
		"review only",
		"verification only",
		"verify only",
	}

	readOnlyLinePrefixes = []string{
		"read-only:",
		"read-only ",
		"read only:",
		"read only ",
	}
)

// ClassifyWorkClass inspects title/description/steer/delegation text for docs-eval
// or explicit whole-task read-only/audit framing.
// Default is coding (fail closed toward isolation for source ATKs).
//
// Callers with structural signals (subagent tool declarations via IsSubagentReadOnly
// or an explicit work_class field on the task object) should evaluate those first
// before falling back to text classification.
func ClassifyWorkClass(parts ...string) WorkClass {
	joined := strings.ToLower(strings.Join(parts, "\n"))
	if strings.TrimSpace(joined) == "" {
		return WorkClassCoding
	}
	for _, marker := range []string{
		"docs_eval",
		"docs/quality/cef-runs",
		"docs/quality/codebase_evaluation",
		"pip-cef-",
		"pipeline_ref=pip-cef",
		"forbid: source edits",
		"forbid: source edit",
		"modify application source",
		"l-architecture specialist",
		"w1_arch_specialist",
		"finding.schema.json",
	} {
		if strings.Contains(joined, marker) {
			return WorkClassDocsEval
		}
	}
	if hasImperativeCodingVerb(joined) {
		return WorkClassCoding
	}
	if hasWholeTaskReadOnlyFraming(joined) {
		return WorkClassReadOnly
	}
	return WorkClassCoding
}

func hasImperativeCodingVerb(lowerText string) bool {
	return codingImperativeVerbRegex.MatchString(lowerText)
}

func hasWholeTaskReadOnlyFraming(lowerText string) bool {
	for _, marker := range readOnlyWholeTaskMarkers {
		if strings.Contains(lowerText, marker) {
			return true
		}
	}
	for _, line := range strings.Split(lowerText, "\n") {
		trimmed := strings.TrimSpace(line)
		for _, prefix := range readOnlyLinePrefixes {
			if strings.HasPrefix(trimmed, prefix) {
				return true
			}
		}
	}
	return false
}

// IsDocsEval reports whether class is docs/CEF evaluation work.
func (c WorkClass) IsDocsEval() bool {
	return c == WorkClassDocsEval
}

// IsReadOnly reports whether class is read-only / audit / verification work.
func (c WorkClass) IsReadOnly() bool {
	return c == WorkClassReadOnly
}

// IsCode reports whether class is source code engineering work.
func (c WorkClass) IsCode() bool {
	return c == WorkClassCoding
}

// IsCoding is an alias for IsCode.
func (c WorkClass) IsCoding() bool {
	return c.IsCode()
}

// PromptCapabilities is the capability list injected into the worker system prompt.
// It is the work class only — not a studio skill inventory (review, cef, …).
func (c WorkClass) PromptCapabilities() []string {
	if strings.TrimSpace(string(c)) == "" {
		return []string{string(WorkClassCoding)}
	}
	return []string{string(c)}
}
