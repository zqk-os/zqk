package agentprompt

import (
	"regexp"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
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
	emptyWorkClass                  = ""
	WorkClassCoding       WorkClass = "coding"
	WorkClassDocsEval     WorkClass = "docs_eval"
	WorkClassReadOnly     WorkClass = "read_only"
	WorkClassProcessAdmin WorkClass = "process_admin"
	WorkClassPlanning     WorkClass = "planning"
)

// ParseWorkClass normalizes an explicit work_class value (e.g. from a BLI or ATK object).
// Returns empty WorkClass if raw is empty or unrecognized.
func ParseWorkClass(raw string) WorkClass {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "coding", "code":
		return WorkClassCoding
	case "docs_eval", "docs-eval", "docseval", "document", "docs", "writing", "writer":
		return WorkClassDocsEval
	case "read_only", "read-only", "readonly", "audit", "qa", "qa_audit", "verification", "review":
		return WorkClassReadOnly
	case "process_admin", "process-admin", "processadmin", "tpm", "orchestration":
		return WorkClassProcessAdmin
	case "planning", "plan", "planner", "architecture", "design":
		return WorkClassPlanning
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
		"documentation only",
		"docs only",
		"answer only",
		"research only",
		"do not edit any file",
		"do not edit files",
		"don't edit any file",
		"don't edit files",
		"do not modify any file",
		"do not modify files",
		"don't modify any file",
		"don't modify files",
		"do not make any edits",
		"do not make any changes",
		"no file edits",
		"do not run tests",
		"don't run tests",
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

// IsProcessAdmin reports whether class is TPM process-administration work
// (planning, grooming, kernel object administration via CLI, and peer orchestration;
// no direct application source code edits).
func (c WorkClass) IsProcessAdmin() bool {
	return c == WorkClassProcessAdmin
}

// IsPlanning reports whether class is planning, roadmap, or architectural design work
// (non-code-editing; produces plans, proposals, or specs rather than code changes).
func (c WorkClass) IsPlanning() bool {
	return c == WorkClassPlanning
}

// IsNonCode reports whether class is any non-code-change work class
// (document/eval, read-only/review, planning, or TPM process-admin).
func (c WorkClass) IsNonCode() bool {
	return c.IsDocsEval() || c.IsReadOnly() || c.IsProcessAdmin() || c.IsPlanning()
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

// ClassifyPersonaWorkClass derives a WorkClass override from a persona reference
// and optional loaded persona object. It returns an explicit WorkClass when
// declared on personaObj["work_class"], WorkClassProcessAdmin for TPM / program
// manager personas, WorkClassReadOnly for read-only personas (e.g. QA auditor,
// reviewer, security linter, or personas declaring read-only tools/capabilities),
// or empty WorkClass when the persona does not constrain work class.
func ClassifyPersonaWorkClass(personaRef string, personaObj map[string]any) WorkClass {
	if personaObj != nil {
		if rawWC, ok := personaObj["work_class"].(string); ok {
			if parsed := ParseWorkClass(rawWC); parsed != "" {
				return parsed
			}
		}
	}
	if IsPersonaProcessAdmin(personaRef, personaObj) {
		return WorkClassProcessAdmin
	}
	if IsPersonaReadOnly(personaRef, personaObj) {
		return WorkClassReadOnly
	}
	if IsPersonaDocsWriter(personaRef, personaObj) {
		return WorkClassDocsEval
	}
	if IsPersonaPlanner(personaRef, personaObj) {
		return WorkClassPlanning
	}
	return emptyWorkClass
}

var (
	docsWriterRoleTokens = map[string]bool{
		"writer": true, "author": true, "editor": true, "document": true,
		"documentation": true, "docs": true, "copywriter": true, "scribe": true,
	}
	plannerRoleTokens = map[string]bool{
		"planner": true, "planning": true, "strategist": true, "architect": true,
	}
)

func personaMatchesRoleTokens(personaRef string, personaObj map[string]any, roleTokens map[string]bool) bool {
	if strings.TrimSpace(personaRef) == "" && len(personaObj) == 0 {
		return false
	}
	candidates := []string{personaRef}
	if personaObj != nil {
		candidates = append(candidates,
			objects.GetString(personaObj, objects.FieldKeyID),
			objects.GetString(personaObj, objects.FieldKeyRole),
			objects.GetString(personaObj, objects.FieldKeyTitle),
		)
	}
	for _, cand := range candidates {
		tokens := splitNormalizedTokens(cand)
		for _, tok := range tokens {
			switch tok {
			case "engineer", "craftsman", "developer", "implementer", "coder", "builder":
				return false
			}
		}
		for _, tok := range tokens {
			if roleTokens[tok] {
				return true
			}
		}
	}
	return false
}

// IsPersonaDocsWriter reports whether a persona represents a document, technical writing,
// or editorial role whose output is documentation rather than code edits (Issue #2757).
func IsPersonaDocsWriter(personaRef string, personaObj map[string]any) bool {
	return personaMatchesRoleTokens(personaRef, personaObj, docsWriterRoleTokens)
}

// IsPersonaPlanner reports whether a persona represents a planning, strategy, or
// non-coding architectural role (Issue #2757).
func IsPersonaPlanner(personaRef string, personaObj map[string]any) bool {
	return personaMatchesRoleTokens(personaRef, personaObj, plannerRoleTokens)
}

// IsPersonaProcessAdmin reports whether a persona reference or loaded persona object
// represents a Technical Program Manager (TPM) operating at process-admin altitude
// (POL-AGENT-TPM-PROCESS-ADMIN-001): authorized to mint, update, and promote kernel
// planning objects via CLI and orchestrate peers, while prohibited from editing
// application source code.
func IsPersonaProcessAdmin(personaRef string, personaObj map[string]any) bool {
	if strings.TrimSpace(personaRef) == "" && len(personaObj) == 0 {
		return false
	}
	if personaObj != nil {
		if rawWC, ok := personaObj["work_class"].(string); ok {
			if parsed := ParseWorkClass(rawWC); parsed != "" {
				return parsed.IsProcessAdmin()
			}
		}
	}
	candidates := []string{personaRef}
	if personaObj != nil {
		candidates = append(candidates,
			objects.GetString(personaObj, objects.FieldKeyID),
			objects.GetString(personaObj, objects.FieldKeyRole),
			objects.GetString(personaObj, objects.FieldKeyTitle),
		)
	}
	for _, cand := range candidates {
		tokens := splitNormalizedTokens(cand)
		for i, tok := range tokens {
			if tok == "tpm" {
				return true
			}
			if tok == "program" && i+1 < len(tokens) && tokens[i+1] == "manager" {
				return true
			}
		}
	}
	return false
}

// IsPersonaReadOnly reports whether a persona reference or loaded persona object
// represents a read-only / non-mutating persona (such as QA auditor, reviewer,
// security linter, or any persona declaring read-only work_class/tools/capabilities).
//
// Resolution order:
//  1. Explicit personaObj fields: `work_class`, `read_only`, `tools`,
//     `disallowedTools`/`disallowed_tools`, and `capabilities`.
//  2. Role / ID / Title / personaRef token classification: explicit coding/mutating
//     role tokens (engineer, craftsman, developer, implementer, coder, builder)
//     and process-admin role tokens (tpm, "program manager") return false;
//     read-only role tokens (qa, auditor, audit, reviewer, linter, inspector,
//     verifier, observer, explore, explorer, compressor, readonly, "read only")
//     return true.
func IsPersonaReadOnly(personaRef string, personaObj map[string]any) bool {
	if strings.TrimSpace(personaRef) == "" && len(personaObj) == 0 {
		return false
	}

	if personaObj != nil {
		if rawWC, ok := personaObj["work_class"].(string); ok {
			if parsed := ParseWorkClass(rawWC); parsed != "" {
				return parsed.IsReadOnly()
			}
		}
		if ro, ok := personaObj["read_only"].(bool); ok {
			return ro
		}
		if rawTools, exists := personaObj["tools"]; exists {
			if tools := parseToolField(rawTools); len(tools) > 0 {
				return !HasMutatingTools(tools)
			}
		}
		for _, key := range []string{"disallowedTools", "disallowed_tools"} {
			if rawDisallowed, exists := personaObj[key]; exists {
				if disallowed := parseToolField(rawDisallowed); len(disallowed) > 0 && hasBothEditAndWrite(disallowed) {
					return true
				}
			}
		}
		if rawCaps, exists := personaObj["capabilities"]; exists {
			if ro, decided := classifyPersonaCapabilities(rawCaps); decided {
				return ro
			}
		}
	}

	if IsPersonaProcessAdmin(personaRef, personaObj) {
		return false
	}

	candidates := []string{personaRef}
	if personaObj != nil {
		candidates = append(candidates,
			objects.GetString(personaObj, objects.FieldKeyID),
			objects.GetString(personaObj, objects.FieldKeyRole),
			objects.GetString(personaObj, objects.FieldKeyTitle),
		)
	}

	tokenGroups := make([][]string, 0, len(candidates))
	for _, cand := range candidates {
		tokens := splitNormalizedTokens(cand)
		if len(tokens) == 0 {
			continue
		}
		for _, tok := range tokens {
			switch tok {
			case "engineer", "craftsman", "developer", "implementer", "coder", "builder":
				return false
			}
		}
		tokenGroups = append(tokenGroups, tokens)
	}

	for _, tokens := range tokenGroups {
		for i, tok := range tokens {
			switch tok {
			case "qa", "auditor", "audit", "reviewer", "linter",
				"inspector", "verifier", "observer", "explore", "explorer",
				"compressor", "readonly":
				return true
			case "read":
				if i+1 < len(tokens) && tokens[i+1] == "only" {
					return true
				}
			}
		}
	}
	return false
}

func classifyPersonaCapabilities(raw any) (readOnly bool, decided bool) {
	caps := parseToolField(raw)
	if len(caps) == 0 {
		return false, false
	}
	hasReadOnly := false
	for _, c := range caps {
		switch strings.ToLower(strings.TrimSpace(c)) {
		case "coding", "code", "edit", "write", "implement", "implementation", "mutate", "mutation":
			return false, true
		case "read_only", "read-only", "readonly", "audit", "qa", "qa_audit", "verification", "verify", "review", "lint":
			hasReadOnly = true
		}
	}
	if hasReadOnly {
		return true, true
	}
	return false, false
}

func splitNormalizedTokens(raw string) []string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return nil
	}
	return strings.FieldsFunc(lower, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
}
