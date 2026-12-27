package qa

import "github.com/zqk-os/zqk/pkg/strutil"

const (
	ErrMsgServiceReplayFailed        = "AuditorService: replay failed"
	ErrMsgDiskFallbackDisallowed     = "AuditorGate: disk keystore fallback disallowed in strict mode"
	LogFmtAuditorStart               = "🛡️ [QA-AUDITOR] Auditing %s:%s...\n"
	LogFmtAuditorReadFailed          = strutil.GlyphFailureEmoji + " [QA-AUDITOR] Failed to read %s: %v\n"
	LogFmtAuditorMissingArtifacts    = "Warning: artifacts field missing or not a slice in object %s\n"
	LogFmtAuditorScanAST             = "🔍 [QA-AUDITOR] Scanning AST for %s...\n"
	LogFmtAuditorScanFailed          = strutil.GlyphWarning + " [QA-AUDITOR] AST scan failed for %s: %v\n"
	LogFmtAuditorASTViolation        = "Structural Integrity Violation: %d AST violations detected."
	LogFmtAuditorASTDisparity        = strutil.GlyphWarning + " [QA-AUDITOR] AST Disparity in %s: %s\n"
	LogFmtAuditorGuidance            = "💡 [GUIDANCE] %s\n"
	LogFmtAuditorEmitHITLFailed      = strutil.GlyphFailureEmoji + " [QA-AUDITOR] Failed to emit HITL interrupt: %v\n"
	LogFmtAuditorMissingTitle        = "Warning: title field missing or not a string in object %s\n"
	LogFmtAuditorMissingDesc         = "Warning: description field missing or not a string in object %s\n"
	LogFmtAuditorSmokeAndMirrors     = "Detected 'smoke-and-mirrors' or unimplemented TODOs in object definition."
	LogFmtAuditorContentDisparity    = strutil.GlyphWarning + " [QA-AUDITOR] Content Disparity in %s: %s\n"
	LogFmtAuditorSignFailed          = strutil.GlyphFailureEmoji + " [QA-AUDITOR] Failed to sign report for %s: %v\n"
	LogFmtAuditorBuildSuccessFailed  = strutil.GlyphFailureEmoji + " [QA-AUDITOR] Failed to build QASuccess for %s: %v\n"
	LogFmtAuditorCreateSuccessFailed = strutil.GlyphFailureEmoji + " [QA-AUDITOR] Failed to create QASuccess for %s: %v\n"
	LogFmtAuditorSuccess             = strutil.GlyphSuccessEmoji + " [QA-AUDITOR] Audit passed and QASuccess issued for %s\n"
	ReasonMissingArtifacts           = "Missing required deliverable artifacts"
	ReasonMissingCriteria            = "Missing required verification criteria"
	ReasonMissingTestProof           = "Missing verified passing test case proof"
	maxASTDisparityMessageRunes      = 240
	astDisparityEllipsis             = "..."
	astDisparitySeparator            = " — "
	astDisparityMoreFmt              = " (+%d more)"
)
