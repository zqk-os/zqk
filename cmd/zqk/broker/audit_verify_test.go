package broker

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newAuditFixture(t *testing.T, entries int) (string, *pkgbroker.AuditLog) {
	t.Helper()
	root := t.TempDir()
	log, err := pkgbroker.NewAuditLog(root)
	require.NoError(t, err)
	for i := 0; i < entries; i++ {
		_, err = log.Record(pkgbroker.AuditEntry{
			RequestID:  "BREQ-" + string(rune('a'+i)),
			Principal:  "agent-seat-1",
			Capability: "container.build",
			Operation:  "build",
			Decision:   pkgbroker.DecisionAllowed,
		})
		require.NoError(t, err)
	}
	return root, log
}

func runAuditVerifyJSON(t *testing.T, root string) (pkgbroker.AuditVerifyReport, string, error) {
	t.Helper()
	out, err := runBrokerCmd(t, root, "audit", "--verify", "--json")
	var report pkgbroker.AuditVerifyReport
	require.NoError(t, json.Unmarshal([]byte(out), &report), out)
	return report, out, err
}

func rewriteAuditLog(t *testing.T, path string, mutate func(lines []string) []string) {
	t.Helper()
	raw, err := fileutil.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	lines = mutate(lines)
	require.NoError(t, fileutil.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
}

func findingKinds(r pkgbroker.AuditVerifyReport) []pkgbroker.AuditFindingKind {
	kinds := make([]pkgbroker.AuditFindingKind, 0, len(r.Findings))
	for _, f := range r.Findings {
		kinds = append(kinds, f.Kind)
	}
	return kinds
}

func TestBrokerAuditVerify_ValidChain(t *testing.T) {
	root, log := newAuditFixture(t, 3)

	human, err := runBrokerCmd(t, root, "audit", "--verify")
	require.NoError(t, err)
	assert.Contains(t, human, "Broker Audit Verify: VERIFIED")
	assert.Contains(t, human, log.Path())
	assert.Contains(t, human, "Entries:         3 (journal-mirrored: 3)")

	report, _, err := runAuditVerifyJSON(t, root)
	require.NoError(t, err)
	assert.True(t, report.OK)
	assert.True(t, report.Exists)
	assert.Equal(t, 3, report.EntryCount)
	assert.Equal(t, 3, report.JournalMirrored)
	assert.Equal(t, 0, report.ErrorCount)
	assert.Empty(t, report.Findings)
	assert.NotEmpty(t, report.HeadHash)
}

func TestBrokerAuditVerify_EmptyProjectIsVerified(t *testing.T) {
	report, _, err := runAuditVerifyJSON(t, t.TempDir())
	require.NoError(t, err)
	assert.True(t, report.OK)
	assert.False(t, report.Exists)
	assert.Equal(t, 0, report.EntryCount)
}

func TestBrokerAuditVerify_TamperedEntryFailsWithDiagnostics(t *testing.T) {
	root, log := newAuditFixture(t, 3)
	rewriteAuditLog(t, log.Path(), func(lines []string) []string {
		lines[1] = strings.Replace(lines[1], `"decision":"allowed"`, `"decision":"denied_no_grant"`, 1)
		return lines
	})

	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broker audit verification failed")
	assert.Contains(t, err.Error(), "broker audit --verify --json")
	assert.False(t, report.OK)
	assert.Equal(t, 1, report.ErrorCount)
	require.Len(t, report.Findings, 1)
	f := report.Findings[0]
	assert.Equal(t, pkgbroker.AuditFindingEntryHashMismatch, f.Kind)
	assert.Equal(t, 1, f.Index)
	assert.Equal(t, 2, f.Line)
	assert.Equal(t, "BREQ-b", f.RequestID)
	assert.Contains(t, f.Detail, "content was modified")
	assert.NotEmpty(t, f.Remediation)

	human, err := runBrokerCmd(t, root, "audit", "--verify")
	require.Error(t, err)
	assert.Contains(t, human, "Broker Audit Verify: FAILED")
	assert.Contains(t, human, "[entry_hash_mismatch] index=1 line=2 request_id=BREQ-b")
	assert.Contains(t, human, "fix:")
}

func TestBrokerAuditVerify_RemovedMiddleEntryBreaksLink(t *testing.T) {
	root, log := newAuditFixture(t, 3)
	rewriteAuditLog(t, log.Path(), func(lines []string) []string {
		return []string{lines[0], lines[2]}
	})

	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	assert.False(t, report.OK)
	assert.Contains(t, findingKinds(report), pkgbroker.AuditFindingPrevHashMismatch)
	// The journal still holds the removed entry's hash: both detectors fire.
	assert.Contains(t, findingKinds(report), pkgbroker.AuditFindingMissingFromLog)
}

func TestBrokerAuditVerify_TailTruncationDetectedViaJournal(t *testing.T) {
	root, log := newAuditFixture(t, 3)
	// Dropping the tail entry keeps the in-file chain self-consistent; only the journal exposes it.
	rewriteAuditLog(t, log.Path(), func(lines []string) []string { return lines[:2] })
	require.NoError(t, log.VerifyChain(), "precondition: self-contained chain is still valid")

	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	assert.False(t, report.OK)
	assert.Equal(t, 2, report.EntryCount)
	assert.Equal(t, []pkgbroker.AuditFindingKind{pkgbroker.AuditFindingMissingFromLog}, findingKinds(report))
	assert.Contains(t, report.Findings[0].Detail, "truncated or entries removed")
	assert.Equal(t, "BREQ-c", report.Findings[0].RequestID)
}

func TestBrokerAuditVerify_DeletedLogDetectedViaJournal(t *testing.T) {
	root, log := newAuditFixture(t, 2)
	require.NoError(t, fileutil.Remove(log.Path()))

	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	assert.False(t, report.OK)
	assert.False(t, report.Exists)
	assert.Equal(t, 2, report.ErrorCount)
	for _, k := range findingKinds(report) {
		assert.Equal(t, pkgbroker.AuditFindingMissingFromLog, k)
	}
}

func TestBrokerAuditVerify_CorruptAndMissingHashLines(t *testing.T) {
	t.Run("corrupt json line", func(t *testing.T) {
		root, log := newAuditFixture(t, 3)
		rewriteAuditLog(t, log.Path(), func(lines []string) []string {
			lines[1] = `{"request_id": "BREQ-b", broken`
			return lines
		})
		report, _, err := runAuditVerifyJSON(t, root)
		require.Error(t, err)
		assert.False(t, report.OK)
		require.NotEmpty(t, report.Findings)
		assert.Equal(t, pkgbroker.AuditFindingCorruptEntry, report.Findings[0].Kind)
		assert.Equal(t, 2, report.Findings[0].Line)
		assert.Contains(t, report.Findings[0].Remediation, "trusted backup")
	})

	t.Run("entry hash stripped", func(t *testing.T) {
		root, log := newAuditFixture(t, 2)
		rewriteAuditLog(t, log.Path(), func(lines []string) []string {
			var rec map[string]any
			require.NoError(t, json.Unmarshal([]byte(lines[0]), &rec))
			rec["entry_hash"] = ""
			raw, err := json.Marshal(rec)
			require.NoError(t, err)
			lines[0] = string(raw)
			return lines
		})
		report, _, err := runAuditVerifyJSON(t, root)
		require.Error(t, err)
		assert.Contains(t, findingKinds(report), pkgbroker.AuditFindingMissingEntryHash)
	})
}

func TestBrokerAuditVerify_ForgedGenesisFailsLinkCheck(t *testing.T) {
	root, log := newAuditFixture(t, 2)
	rewriteAuditLog(t, log.Path(), func(lines []string) []string { return lines[1:] })
	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	require.NotEmpty(t, report.Findings)
	assert.Equal(t, pkgbroker.AuditFindingPrevHashMismatch, report.Findings[0].Kind)
	assert.Equal(t, 0, report.Findings[0].Index)
}

func TestBrokerAuditVerify_UnmirroredEntryIsWarningOnly(t *testing.T) {
	root, log := newAuditFixture(t, 2)
	require.NotEmpty(t, log.Path())
	// Drop the journal so entries have no mirror; the chain itself is intact.
	require.NoError(t, fileutil.Remove(guard.GuardJournalPath(root)))

	report, _, err := runAuditVerifyJSON(t, root)
	require.NoError(t, err, "unmirrored entries warn but do not fail")
	assert.True(t, report.OK)
	assert.Equal(t, 0, report.ErrorCount)
	assert.Equal(t, 2, report.WarningCount)
	assert.Equal(t, pkgbroker.AuditFindingUnmirroredEntry, report.Findings[0].Kind)

	human, err := runBrokerCmd(t, root, "audit", "--verify")
	require.NoError(t, err)
	assert.Contains(t, human, "WARNING [unmirrored_entry]")
}

func TestBrokerAuditVerify_CorruptJournalFailsClosed(t *testing.T) {
	root, log := newAuditFixture(t, 1)
	require.NotEmpty(t, log.Path())
	require.NoError(t, fileutil.WriteFile(guard.GuardJournalPath(root), []byte("{garbage\n"), 0o600))

	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	assert.Equal(t, []pkgbroker.AuditFindingKind{pkgbroker.AuditFindingJournalUnreadable}, findingKinds(report))
}

func TestBrokerAuditVerify_FindingsAreBounded(t *testing.T) {
	root, log := newAuditFixture(t, 1)
	require.NotEmpty(t, log.Path())
	// Journal references far more hashes than the log holds.
	for i := 0; i < pkgbroker.MaxAuditVerifyFindings+10; i++ {
		_, err := guard.AppendJournalEntry(root, "broker_audit", "x", map[string]any{
			"request_id": "ghost",
			"audit_hash": strings.Repeat("a", 60) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "zz",
		})
		require.NoError(t, err)
	}

	report, _, err := runAuditVerifyJSON(t, root)
	require.Error(t, err)
	assert.Len(t, report.Findings, pkgbroker.MaxAuditVerifyFindings)
	assert.True(t, report.Truncated)
	assert.Greater(t, report.ErrorCount, pkgbroker.MaxAuditVerifyFindings)

	human, err := runBrokerCmd(t, root, "audit", "--verify")
	require.Error(t, err)
	assert.Contains(t, human, "additional findings omitted")
}

func TestBrokerAuditVerify_UsageAndInitFailures(t *testing.T) {
	t.Run("missing --verify gives CLIUsage hint", func(t *testing.T) {
		_, err := runBrokerCmd(t, t.TempDir(), "audit")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pass --verify")
		assert.Contains(t, err.Error(), "broker audit --verify")
	})

	t.Run("unknown flag", func(t *testing.T) {
		_, err := runBrokerCmd(t, t.TempDir(), "audit", "--verify", "--nope")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown flag")
	})

	t.Run("unreadable log path (directory) fails closed", func(t *testing.T) {
		root := t.TempDir()
		logPath := pkgbroker.BrokerAuditLogPath(root)
		require.NoError(t, fileutil.MkdirAll(logPath, 0o755))
		report, _, err := runAuditVerifyJSON(t, root)
		require.Error(t, err)
		assert.False(t, report.OK)
		assert.Contains(t, findingKinds(report), pkgbroker.AuditFindingReadError)
	})

	t.Run("empty project root rejected by VerifyAuditChain", func(t *testing.T) {
		_, err := VerifyAuditChain("")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "audit log initialization failed")
	})
}

func TestAuditLogVerifyReport_NilReceiverFailsClosed(t *testing.T) {
	var l *pkgbroker.AuditLog
	report := l.VerifyReport()
	assert.False(t, report.OK)
	assert.Equal(t, 1, report.ErrorCount)
}

func TestAuditLogVerifyReport_ConcurrentRecordAndVerifyRaceClean(t *testing.T) {
	_, log := newAuditFixture(t, 1)

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("broker_audit_test_record", "concurrent_record_verify").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				_, err := log.Record(pkgbroker.AuditEntry{RequestID: "BREQ-conc", Principal: "p", Capability: "c", Decision: pkgbroker.DecisionAllowed})
				assert.NoError(t, err)
				assert.NotNil(t, log.VerifyReport())
			}
		})
	}
	wg.Wait()

	report := log.VerifyReport()
	// Journal appends happen outside the audit log lock, so only the chain itself is asserted here.
	for _, f := range report.Findings {
		assert.NotEqual(t, pkgbroker.AuditFindingPrevHashMismatch, f.Kind)
		assert.NotEqual(t, pkgbroker.AuditFindingEntryHashMismatch, f.Kind)
	}
	assert.Equal(t, 21, report.EntryCount)
	assert.Equal(t, log.Path(), report.Path)
}
