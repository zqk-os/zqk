package outboundguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const auditLogRelFile = "outbound_guard_audit.jsonl"

var auditLogMu sync.Mutex

// AuditEntry records an allow or block decision using only labels and destination class.
// Raw command arguments, destination URLs, and matched content values are never persisted.
type AuditEntry struct {
	Timestamp        string           `json:"timestamp"`
	Decision         string           `json:"decision"`
	DestinationClass DestinationClass `json:"destination_class"`
	CommandWord      string           `json:"command_word"`
	Kind             OutboundKind     `json:"kind"`
	PolicyID         string           `json:"policy_id"`
	MatchedLabels    []string         `json:"matched_labels,omitempty"`
	ReasonCode       string           `json:"reason_code,omitempty"`
}

// AuditLogPath returns the project-scoped JSONL path for outbound content guard decisions.
func AuditLogPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, auditLogRelFile)
}

// RecordAudit appends a labels-only decision entry to `.zqk/logs/outbound_guard_audit.jsonl`.
func RecordAudit(projectRoot string, entry AuditEntry) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if entry.PolicyID == "" {
		entry.PolicyID = DefaultPolicyID
	}
	if entry.CommandWord == "" {
		entry.CommandWord = "unknown"
	}

	logPath := AuditLogPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(logPath)); err != nil {
		return err
	}

	var lineBuf bytes.Buffer
	if err := json.NewEncoder(&lineBuf).Encode(entry); err != nil {
		return err
	}

	auditLogMu.Lock()
	defer auditLogMu.Unlock()

	f, err := fileutil.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, paths.FilePerm644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	_, err = f.Write(lineBuf.Bytes())
	return err
}

// FormatBlockMessage produces a safe, actionable explanation for a blocked outbound call.
// It names only matched labels, cites the policy ID, and states next steps; it never echoes matched values.
func FormatBlockMessage(res *EvaluationResult) string {
	if res == nil {
		return fmt.Sprintf(
			"Blocked outbound command (Policy: %s): outbound guard evaluation unavailable (fail-closed). Next steps: inspect the command and denylist configuration before retrying.",
			DefaultPolicyID,
		)
	}

	policyID := res.PolicyID
	if policyID == "" {
		policyID = DefaultPolicyID
	}

	labelsStr := "unclassified"
	if len(res.MatchedLabels) > 0 {
		labelsStr = strings.Join(res.MatchedLabels, ", ")
	}

	var nextSteps string
	switch res.ReasonCode {
	case ReasonDenylistInvalid, ReasonDenylistMissing:
		nextSteps = fmt.Sprintf(
			"Fix or restore %s/%s/%s so it is valid YAML with labelled rules, then retry.",
			paths.ProjectDataDir, paths.ConfigDir, DenylistFileName,
		)
	case ReasonDynamicContent:
		nextSteps = "Replace shell variables or command substitutions in the outbound payload with static text or a readable body file, then retry."
	case ReasonUnreadableFile, ReasonBinaryFile:
		nextSteps = "Provide a readable, UTF-8 text body file or inline static content so the guard can inspect it before sending."
	case ReasonUnparseableCommand:
		nextSteps = "Simplify or fix shell quoting/syntax in the command so the outbound guard can statically inspect it."
	default:
		nextSteps = fmt.Sprintf(
			"Remove or redact the sensitive content matching the reported label(s) before retrying, or declare the target under private_destinations in %s/%s/%s if it is a private destination.",
			paths.ProjectDataDir, paths.ConfigDir, DenylistFileName,
		)
	}

	return fmt.Sprintf(
		"Blocked outbound %s (%s) [Policy: %s] — matched label(s): %s. Next steps: %s",
		res.DestinationClass,
		res.CommandWord,
		policyID,
		labelsStr,
		nextSteps,
	)
}
