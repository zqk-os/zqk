package broker

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func auditFindingKinds(report AuditVerifyReport) map[AuditFindingKind]int {
	kinds := make(map[AuditFindingKind]int)
	for _, f := range report.Findings {
		kinds[f.Kind]++
	}
	return kinds
}

func writeAuditLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create audit directory: %v", err)
	}
	content := strings.Join(lines, "\n")
	if len(lines) > 0 {
		content += "\n"
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write audit log: %v", err)
	}
}

func marshalAuditEntry(t *testing.T, entry AuditEntry) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal audit entry: %v", err)
	}
	return string(raw)
}

func TestReleaseCoverageAuditVerifyReportValidAndMissing(t *testing.T) {
	var nilLog *AuditLog
	nilReport := nilLog.VerifyReport()
	if nilReport.OK || nilReport.ErrorCount != 1 {
		t.Fatalf("nil audit log report = %+v, want one error", nilReport)
	}
	if auditFindingKinds(nilReport)[AuditFindingReadError] != 1 {
		t.Fatalf("nil audit log findings = %+v, want read_error", nilReport.Findings)
	}

	root := t.TempDir()
	log, err := NewAuditLog(root)
	if err != nil {
		t.Fatalf("NewAuditLog: %v", err)
	}
	missing := log.VerifyReport()
	if !missing.OK {
		t.Fatalf("missing audit log should verify cleanly: %+v", missing)
	}
	if missing.Exists {
		t.Fatal("missing audit log reported as existing")
	}

	first, err := log.Record(AuditEntry{RequestID: "req-1", Principal: "agent-a", Capability: "read", Decision: "allow"})
	if err != nil {
		t.Fatalf("record first entry: %v", err)
	}
	second, err := log.Record(AuditEntry{RequestID: "req-2", Principal: "agent-b", Capability: "write", Decision: "deny"})
	if err != nil {
		t.Fatalf("record second entry: %v", err)
	}
	if second.PrevHash != first.EntryHash {
		t.Fatalf("second prev_hash = %q, want first entry hash %q", second.PrevHash, first.EntryHash)
	}

	report := log.VerifyReport()
	if !report.OK {
		t.Fatalf("valid chain failed verification: %+v", report)
	}
	if !report.Exists || report.EntryCount != 2 {
		t.Fatalf("valid chain exists=%v entries=%d, want true and 2", report.Exists, report.EntryCount)
	}
	if report.HeadHash != second.EntryHash {
		t.Fatalf("head hash = %q, want %q", report.HeadHash, second.EntryHash)
	}
	if report.JournalMirrored != 2 {
		t.Fatalf("journal mirrored = %d, want 2", report.JournalMirrored)
	}
	if report.ErrorCount != 0 || len(report.Findings) != 0 {
		t.Fatalf("valid chain produced findings: %+v", report.Findings)
	}
}

func TestReleaseCoverageAuditVerifyReportDetectsTampering(t *testing.T) {
	root := t.TempDir()
	log, err := NewAuditLog(root)
	if err != nil {
		t.Fatalf("NewAuditLog: %v", err)
	}
	first, err := log.Record(AuditEntry{RequestID: "req-1", Principal: "agent-a", Capability: "read", Decision: "allow"})
	if err != nil {
		t.Fatalf("record first: %v", err)
	}
	second, err := log.Record(AuditEntry{RequestID: "req-2", Principal: "agent-a", Capability: "write", Decision: "allow"})
	if err != nil {
		t.Fatalf("record second: %v", err)
	}

	changed := second
	changed.Decision = "deny"
	missingHash := second
	missingHash.EntryHash = ""
	brokenLink := second
	brokenLink.PrevHash = "not-the-previous-hash"

	writeAuditLines(t, log.Path(), []string{
		"",
		marshalAuditEntry(t, first),
		marshalAuditEntry(t, changed),
	})
	modified := log.VerifyReport()
	if modified.OK {
		t.Fatal("modified entry content passed verification")
	}
	if auditFindingKinds(modified)[AuditFindingEntryHashMismatch] == 0 {
		t.Fatalf("modified entry findings = %+v, want entry_hash_mismatch", modified.Findings)
	}

	writeAuditLines(t, log.Path(), []string{
		marshalAuditEntry(t, first),
		marshalAuditEntry(t, missingHash),
	})
	noHash := log.VerifyReport()
	if noHash.OK || auditFindingKinds(noHash)[AuditFindingMissingEntryHash] == 0 {
		t.Fatalf("missing entry hash findings = %+v", noHash.Findings)
	}

	writeAuditLines(t, log.Path(), []string{
		marshalAuditEntry(t, first),
		marshalAuditEntry(t, brokenLink),
	})
	unlinked := log.VerifyReport()
	if unlinked.OK || auditFindingKinds(unlinked)[AuditFindingPrevHashMismatch] == 0 {
		t.Fatalf("broken link findings = %+v", unlinked.Findings)
	}

	writeAuditLines(t, log.Path(), []string{
		marshalAuditEntry(t, first),
		"{not json",
		marshalAuditEntry(t, second),
	})
	corrupt := log.VerifyReport()
	if corrupt.OK || auditFindingKinds(corrupt)[AuditFindingCorruptEntry] == 0 {
		t.Fatalf("corrupt line findings = %+v", corrupt.Findings)
	}
	if corrupt.EntryCount != 2 {
		t.Fatalf("corrupt scan entry count = %d, want 2 because scanning stops at the corrupt line", corrupt.EntryCount)
	}

	writeAuditLines(t, log.Path(), []string{marshalAuditEntry(t, first)})
	truncated := log.VerifyReport()
	if truncated.OK || auditFindingKinds(truncated)[AuditFindingMissingFromLog] == 0 {
		t.Fatalf("truncated log findings = %+v, want journal hash missing from log", truncated.Findings)
	}
}

func TestReleaseCoverageAuditVerifyReportUnmirroredAndTruncatedFindings(t *testing.T) {
	root := t.TempDir()
	log, err := NewAuditLog(root)
	if err != nil {
		t.Fatalf("NewAuditLog: %v", err)
	}

	entry := AuditEntry{
		RequestID:  "manual",
		Principal:  "agent",
		Capability: "read",
		Decision:   "allow",
		PrevHash:   "genesis-placeholder",
	}
	hash, err := computeAuditEntryHash(entry)
	if err != nil {
		t.Fatalf("compute hash: %v", err)
	}
	entry.EntryHash = hash
	writeAuditLines(t, log.Path(), []string{marshalAuditEntry(t, entry)})
	report := log.VerifyReport()
	kinds := auditFindingKinds(report)
	if kinds[AuditFindingUnmirroredEntry] != 1 {
		t.Fatalf("unmirrored findings = %+v", report.Findings)
	}
	if kinds[AuditFindingPrevHashMismatch] != 1 {
		t.Fatalf("expected genesis link mismatch, findings = %+v", report.Findings)
	}

	lines := make([]string, 0, MaxAuditVerifyFindings+5)
	for i := 0; i < MaxAuditVerifyFindings+5; i++ {
		lines = append(lines, fmt.Sprintf("corrupt-%d", i))
	}
	writeAuditLines(t, log.Path(), lines[:1])
	bounded := &AuditVerifyReport{}
	for i := 0; i < MaxAuditVerifyFindings+3; i++ {
		bounded.add(AuditVerifyFinding{Severity: AuditSeverityWarning, Kind: AuditFindingUnmirroredEntry, Index: i, Detail: "warning"})
	}
	if len(bounded.Findings) != MaxAuditVerifyFindings {
		t.Fatalf("retained findings = %d, want %d", len(bounded.Findings), MaxAuditVerifyFindings)
	}
	if !bounded.Truncated {
		t.Fatal("findings beyond the limit should mark the report truncated")
	}
	if bounded.WarningCount != MaxAuditVerifyFindings+3 {
		t.Fatalf("warning count = %d, want %d", bounded.WarningCount, MaxAuditVerifyFindings+3)
	}

	if got := stringField(map[string]any{"request_id": "req-9"}, "request_id"); got != "req-9" {
		t.Fatalf("stringField = %q", got)
	}
	if got := stringField(map[string]any{"request_id": 9}, "request_id"); got != "" {
		t.Fatalf("non-string field = %q, want empty", got)
	}
}
