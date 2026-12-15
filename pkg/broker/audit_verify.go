package broker

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// AuditFindingKind classifies a single audit verification finding.
type AuditFindingKind string

const (
	// AuditFindingCorruptEntry means a log line is not valid audit JSON.
	AuditFindingCorruptEntry AuditFindingKind = "corrupt_entry"
	// AuditFindingMissingEntryHash means an entry has no entry_hash.
	AuditFindingMissingEntryHash AuditFindingKind = "missing_entry_hash"
	// AuditFindingPrevHashMismatch means an entry does not link to its predecessor
	// (reordered, inserted, or removed entries).
	AuditFindingPrevHashMismatch AuditFindingKind = "prev_hash_mismatch"
	// AuditFindingEntryHashMismatch means an entry's content no longer matches its hash.
	AuditFindingEntryHashMismatch AuditFindingKind = "entry_hash_mismatch"
	// AuditFindingJournalUnreadable means the guard journal could not be read for cross-checking.
	AuditFindingJournalUnreadable AuditFindingKind = "journal_unreadable"
	// AuditFindingMissingFromLog means the guard journal recorded an audit hash that the
	// audit log no longer contains (truncated or deleted entries).
	AuditFindingMissingFromLog AuditFindingKind = "journal_hash_missing_from_log"
	// AuditFindingUnmirroredEntry means an audit entry has no guard journal mirror
	// (for example a crash between the log append and the journal append).
	AuditFindingUnmirroredEntry AuditFindingKind = "unmirrored_entry"
	// AuditFindingReadError means the audit log file could not be read.
	AuditFindingReadError AuditFindingKind = "read_error"

	// AuditSeverityError findings make the chain fail verification.
	AuditSeverityError = "error"
	// AuditSeverityWarning findings are reported but do not fail verification.
	AuditSeverityWarning = "warning"

	// MaxAuditVerifyFindings bounds the number of findings retained in a report.
	MaxAuditVerifyFindings = 50

	journalFieldEventType = "event_type"
	journalFieldAuditHash = "audit_hash"
	auditNoIndex          = -1
)

// AuditVerifyFinding is one actionable diagnostic produced by AuditLog.VerifyReport.
type AuditVerifyFinding struct {
	Severity    string           `json:"severity"`
	Kind        AuditFindingKind `json:"kind"`
	Index       int              `json:"index"`
	Line        int              `json:"line,omitempty"`
	RequestID   string           `json:"request_id,omitempty"`
	Detail      string           `json:"detail"`
	Remediation string           `json:"remediation,omitempty"`
}

// AuditVerifyReport is the structured result of verifying the audit hash chain and
// cross-checking it against the mirrored guard journal.
type AuditVerifyReport struct {
	Path            string               `json:"path"`
	Exists          bool                 `json:"exists"`
	OK              bool                 `json:"ok"`
	EntryCount      int                  `json:"entry_count"`
	HeadHash        string               `json:"head_hash"`
	JournalMirrored int                  `json:"journal_mirrored"`
	ErrorCount      int                  `json:"error_count"`
	WarningCount    int                  `json:"warning_count"`
	Truncated       bool                 `json:"findings_truncated,omitempty"`
	Findings        []AuditVerifyFinding `json:"findings,omitempty"`
}

func (r *AuditVerifyReport) add(f AuditVerifyFinding) {
	if f.Severity == AuditSeverityError {
		r.ErrorCount++
	} else {
		r.WarningCount++
	}
	if len(r.Findings) >= MaxAuditVerifyFindings {
		r.Truncated = true
		return
	}
	r.Findings = append(r.Findings, f)
}

// VerifyReport walks the audit log from genesis recomputing every hash link, then
// cross-checks it with the guard journal mirror. Unlike VerifyChain it never stops
// at the first problem and returns structured, actionable findings. Fail closed: any
// error-severity finding sets OK=false.
func (l *AuditLog) VerifyReport() AuditVerifyReport {
	if l == nil {
		r := AuditVerifyReport{}
		r.add(AuditVerifyFinding{Severity: AuditSeverityError, Kind: AuditFindingReadError, Index: auditNoIndex, Detail: "broker audit log is nil"})
		return r
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	report := AuditVerifyReport{Path: l.logPath, HeadHash: storage.StreamChainGenesisHash}
	logHashes := l.verifyChainLocked(&report)
	l.crossCheckJournalLocked(&report, logHashes)
	report.OK = report.ErrorCount == 0
	return report
}

// verifyChainLocked scans the log, appends findings, and returns the set of stored
// entry hashes (in order of appearance) for journal cross-checking.
func (l *AuditLog) verifyChainLocked(report *AuditVerifyReport) []string {
	f, err := fileutil.Open(l.logPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingReadError,
			Index:       auditNoIndex,
			Detail:      fmt.Sprintf("cannot open audit log %s: %v", l.logPath, err),
			Remediation: "check file permissions and ownership of the broker audit log",
		})
		return nil
	}
	report.Exists = true

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, auditScanInitialBufLen), auditScanMaxBufLen)

	hashes := make([]string, 0)
	expectedPrev := storage.StreamChainGenesisHash
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if text == emptyValue {
			continue
		}
		var entry AuditEntry
		if err := json.Unmarshal([]byte(text), &entry); err != nil {
			report.add(AuditVerifyFinding{
				Severity:    AuditSeverityError,
				Kind:        AuditFindingCorruptEntry,
				Index:       report.EntryCount,
				Line:        line,
				Detail:      fmt.Sprintf("line %d is not a valid audit entry: %v", line, err),
				Remediation: "restore the audit log from a trusted backup; do not edit it by hand",
			})
			// A corrupt line breaks linkage for everything after it; stop chain walking.
			report.EntryCount++
			break
		}
		idx := report.EntryCount
		report.EntryCount++
		expectedPrev = l.verifyEntry(report, entry, idx, line, expectedPrev)
		if h := strings.TrimSpace(entry.EntryHash); h != emptyValue {
			hashes = append(hashes, h)
			report.HeadHash = h
		}
	}
	if closeErr := f.Close(); closeErr != nil {
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingReadError,
			Index:       auditNoIndex,
			Detail:      fmt.Sprintf("cannot close audit log %s: %v", l.logPath, closeErr),
			Remediation: "check file permissions and ownership of the broker audit log",
		})
	}
	if err := scanner.Err(); err != nil {
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingReadError,
			Index:       auditNoIndex,
			Line:        line + 1,
			Detail:      fmt.Sprintf("scan of audit log %s failed after line %d: %v", l.logPath, line, err),
			Remediation: "the log may contain an oversized or truncated line; restore from a trusted backup",
		})
	}
	return hashes
}

func (l *AuditLog) verifyEntry(report *AuditVerifyReport, entry AuditEntry, idx, line int, expectedPrev string) string {
	if entry.PrevHash != expectedPrev {
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingPrevHashMismatch,
			Index:       idx,
			Line:        line,
			RequestID:   entry.RequestID,
			Detail:      fmt.Sprintf("entry %d prev_hash=%q does not link to previous entry hash %q (entries removed, inserted, or reordered)", idx, entry.PrevHash, expectedPrev),
			Remediation: "compare the log with a trusted backup and the guard journal; investigate possible tampering",
		})
	}
	computed, err := computeAuditEntryHash(entry)
	switch {
	case err != nil:
		report.add(AuditVerifyFinding{
			Severity:  AuditSeverityError,
			Kind:      AuditFindingEntryHashMismatch,
			Index:     idx,
			Line:      line,
			RequestID: entry.RequestID,
			Detail:    fmt.Sprintf("entry %d hash could not be recomputed: %v", idx, err),
		})
	case strings.TrimSpace(entry.EntryHash) == emptyValue:
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingMissingEntryHash,
			Index:       idx,
			Line:        line,
			RequestID:   entry.RequestID,
			Detail:      fmt.Sprintf("entry %d has no entry_hash (want %q)", idx, computed),
			Remediation: "the entry was altered or written by an untrusted writer; restore from a trusted backup",
		})
	case entry.EntryHash != computed:
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingEntryHashMismatch,
			Index:       idx,
			Line:        line,
			RequestID:   entry.RequestID,
			Detail:      fmt.Sprintf("entry %d content was modified: entry_hash=%q but recomputed %q", idx, entry.EntryHash, computed),
			Remediation: "the entry content no longer matches its hash; investigate tampering and restore from a trusted backup",
		})
	}
	return entry.EntryHash
}

// crossCheckJournalLocked compares audit hashes mirrored into the guard journal with the
// hashes present in the log. Hashes recorded by the journal but absent from the log prove
// the log was truncated or had entries removed (an attack a self-contained chain cannot see).
func (l *AuditLog) crossCheckJournalLocked(report *AuditVerifyReport, logHashes []string) {
	entries, err := guard.ReadJournalEntries(l.projectRoot)
	if err != nil {
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingJournalUnreadable,
			Index:       auditNoIndex,
			Detail:      fmt.Sprintf("guard journal could not be read for cross-check: %v", err),
			Remediation: "repair or restore the guard journal, then re-run the audit verification",
		})
		return
	}

	inLog := make(map[string]struct{}, len(logHashes))
	for _, h := range logHashes {
		inLog[h] = struct{}{}
	}
	mirrored := make(map[string]struct{})
	for _, rec := range entries {
		evt, ok := rec[journalFieldEventType].(string)
		if !ok || evt != journalEventBrokerAudit {
			continue
		}
		hash, ok := rec[journalFieldAuditHash].(string)
		if !ok {
			continue
		}
		hash = strings.TrimSpace(hash)
		if hash == emptyValue {
			continue
		}
		mirrored[hash] = struct{}{}
		if _, found := inLog[hash]; found {
			report.JournalMirrored++
			continue
		}
		reqID := stringField(rec, "request_id")
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityError,
			Kind:        AuditFindingMissingFromLog,
			Index:       auditNoIndex,
			RequestID:   reqID,
			Detail:      fmt.Sprintf("guard journal recorded audit entry %q (request_id=%s) that is missing from the audit log: log truncated or entries removed", hash, reqID),
			Remediation: "restore the audit log from a trusted backup; the journal proves this entry existed",
		})
	}
	for idx, h := range logHashes {
		if _, ok := mirrored[h]; ok {
			continue
		}
		report.add(AuditVerifyFinding{
			Severity:    AuditSeverityWarning,
			Kind:        AuditFindingUnmirroredEntry,
			Index:       idx,
			Detail:      fmt.Sprintf("audit entry %d (%q) has no guard journal mirror", idx, h),
			Remediation: "likely an interrupted write; confirm the entry against broker activity",
		})
	}
}

func stringField(rec map[string]any, key string) string {
	v, ok := rec[key].(string)
	if !ok {
		return emptyValue
	}
	return v
}
