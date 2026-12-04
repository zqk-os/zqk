package scheduler

import "strings"

const (
	// KeyFailureReasonClass is the structured audit metadata key for job failure classification.
	KeyFailureReasonClass = "failure_reason_class"

	// FailureReasonNone indicates no active failure (job succeeded or has no recorded failure).
	FailureReasonNone = "none"
	// FailureReasonWarningsOnly indicates a command exited with code 3 (non-blocking warnings only).
	FailureReasonWarningsOnly = "warnings_only"
	// FailureReasonCapRefused indicates a CAP, governor, budget, or policy refusal.
	FailureReasonCapRefused = "cap_refused"
	// FailureReasonUnknownFlag indicates an unknown or invalid CLI flag error.
	FailureReasonUnknownFlag = "unknown_flag"
	// FailureReasonTimeout indicates a context deadline or execution timeout.
	FailureReasonTimeout = "timeout"
	// FailureReasonCommandError indicates a general non-zero command execution error.
	FailureReasonCommandError = "command_error"
)

var (
	warningsOnlyIndicators = []string{
		"exit status 3",
		"exit code 3",
		"non-blocking warning",
		"warnings only",
		"warnings_only",
	}

	unknownFlagIndicators = []string{
		"unknown flag",
		"unknown shorthand flag",
		"flag provided but not defined",
		"invalid flag",
		"unknown_flag",
	}

	capRefusedIndicators = []string{
		"cap refused",
		"cap_refused",
		"cap exceeded",
		"budget exceeded",
		"glossary cap",
		"hard cap",
		"policy refusal",
		"rate limit",
		"admission deferred",
		"refused by cap",
		"governor refused",
		"governor denied",
		"governor blocked",
	}

	timeoutIndicators = []string{
		"deadline exceeded",
		"timed out",
		"timeout",
		"max_runtime",
		"stuck_job_drain",
		"stuck job",
	}
)

// ClassifyFailureReason maps a scheduler job error or stderr excerpt into a structured reason class.
// Returns FailureReasonNone when errMsg is empty.
func ClassifyFailureReason(errMsg string) string {
	trimmed := strings.TrimSpace(errMsg)
	if trimmed == "" {
		return FailureReasonNone
	}
	lower := strings.ToLower(trimmed)

	if containsAnyIndicator(lower, warningsOnlyIndicators) {
		return FailureReasonWarningsOnly
	}
	if containsAnyIndicator(lower, unknownFlagIndicators) {
		return FailureReasonUnknownFlag
	}
	if containsAnyIndicator(lower, capRefusedIndicators) {
		return FailureReasonCapRefused
	}
	if containsAnyIndicator(lower, timeoutIndicators) {
		return FailureReasonTimeout
	}
	return FailureReasonCommandError
}

func containsAnyIndicator(text string, indicators []string) bool {
	for _, ind := range indicators {
		if strings.Contains(text, ind) {
			return true
		}
	}
	return false
}
