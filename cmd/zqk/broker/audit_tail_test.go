package broker

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func runAuditTailJSON(t *testing.T, root string, extra ...string) (AuditTailReport, string, error) {
	t.Helper()
	args := append([]string{"audit", "tail", "--json"}, extra...)
	out, err := runBrokerCmd(t, root, args...)
	var report AuditTailReport
	if err == nil {
		require.NoError(t, json.Unmarshal([]byte(out), &report), out)
	}
	return report, out, err
}

type richAuditFixture struct {
	root string
	log  *pkgbroker.AuditLog
	base time.Time
}

func seedRichAuditFixture(t *testing.T) richAuditFixture {
	t.Helper()
	root := t.TempDir()
	log, err := pkgbroker.NewAuditLog(root)
	require.NoError(t, err)

	base := time.Now().UTC().Truncate(time.Second)
	entries := []pkgbroker.AuditEntry{
		{
			Timestamp:  base.Add(-3 * time.Hour),
			RequestID:  "BREQ-1",
			Principal:  "agent-seat-1",
			Capability: "container.build",
			Operation:  "build",
			GrantID:    "CGR-100",
			Decision:   pkgbroker.DecisionAllowed,
			ExitCode:   0,
			DurationMS: 120,
		},
		{
			Timestamp:  base.Add(-90 * time.Minute),
			RequestID:  "BREQ-2",
			Principal:  "agent-seat-2",
			Capability: "container.run",
			Operation:  "run",
			Decision:   pkgbroker.DecisionDeniedNoGrant,
			Reason:     "no active grant",
			ExitCode:   1,
			DurationMS: 5,
		},
		{
			Timestamp:  base.Add(-30 * time.Minute),
			RequestID:  "BREQ-3",
			Principal:  "agent-seat-1",
			Capability: "container.build",
			Operation:  "build",
			GrantID:    "CGR-101",
			Decision:   pkgbroker.DecisionAllowed,
			ExitCode:   0,
			DurationMS: 210,
		},
		{
			Timestamp:  base.Add(-10 * time.Minute),
			RequestID:  "BREQ-4",
			Principal:  "agent-seat-1",
			Capability: "container.pull",
			Operation:  "pull",
			GrantID:    "CGR-102",
			Decision:   pkgbroker.DecisionAllowed,
			ExitCode:   0,
			DurationMS: 80,
		},
		{
			Timestamp:  base.Add(-2 * time.Minute),
			RequestID:  "BREQ-5",
			Principal:  "agent-seat-2",
			Capability: "container.build",
			Operation:  "build",
			GrantID:    "CGR-103",
			Decision:   pkgbroker.DecisionAllowed,
			ExitCode:   0,
			DurationMS: 95,
		},
	}
	for _, e := range entries {
		_, err = log.Record(e)
		require.NoError(t, err)
	}
	return richAuditFixture{root: root, log: log, base: base}
}

func TestBrokerAuditTail_EmptyLog(t *testing.T) {
	root := t.TempDir()

	human, err := runBrokerCmd(t, root, "audit", "tail")
	require.NoError(t, err)
	assert.Contains(t, human, "No broker audit entries found.")

	report, raw, err := runAuditTailJSON(t, root)
	require.NoError(t, err)
	assert.Equal(t, 0, report.Count)
	assert.Equal(t, 0, report.TotalMatched)
	assert.Equal(t, defaultAuditTailLimit, report.Limit)
	assert.NotNil(t, report.Entries)
	assert.Empty(t, report.Entries)
	assert.Contains(t, raw, `"entries": []`)

	yamlOut, err := runBrokerCmd(t, root, "audit", "tail", "--format", "yaml")
	require.NoError(t, err)
	var yamlReport AuditTailReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport), yamlOut)
	assert.Equal(t, 0, yamlReport.Count)
}

func TestBrokerAuditTail_NewestFirstAndBoundedLimit(t *testing.T) {
	fx := seedRichAuditFixture(t)

	report, _, err := runAuditTailJSON(t, fx.root, "--limit", "3")
	require.NoError(t, err)
	assert.Equal(t, 3, report.Count)
	assert.Equal(t, 5, report.TotalMatched)
	assert.Equal(t, 3, report.Limit)
	require.Len(t, report.Entries, 3)
	assert.Equal(t, "BREQ-5", report.Entries[0].RequestID)
	assert.Equal(t, "BREQ-4", report.Entries[1].RequestID)
	assert.Equal(t, "BREQ-3", report.Entries[2].RequestID)

	human, err := runBrokerCmd(t, fx.root, "audit", "tail", "--limit", "2")
	require.NoError(t, err)
	assert.Contains(t, human, "BREQ-5")
	assert.Contains(t, human, "BREQ-4")
	assert.NotContains(t, human, "BREQ-3")
	assert.Contains(t, human, "2 entry/entries shown (of 5 matched, limit=2)")
}

func TestBrokerAuditTail_FiltersAndFormatParity(t *testing.T) {
	fx := seedRichAuditFixture(t)

	bySubject, _, err := runAuditTailJSON(t, fx.root, "--subject", "agent-seat-1")
	require.NoError(t, err)
	require.Len(t, bySubject.Entries, 3)
	assert.Equal(t, "BREQ-4", bySubject.Entries[0].RequestID)
	assert.Equal(t, "BREQ-3", bySubject.Entries[1].RequestID)
	assert.Equal(t, "BREQ-1", bySubject.Entries[2].RequestID)

	byCap, _, err := runAuditTailJSON(t, fx.root, "--capability", "container.build")
	require.NoError(t, err)
	require.Len(t, byCap.Entries, 3)
	assert.Equal(t, "BREQ-5", byCap.Entries[0].RequestID)
	assert.Equal(t, "BREQ-3", byCap.Entries[1].RequestID)
	assert.Equal(t, "BREQ-1", byCap.Entries[2].RequestID)

	byBoth, _, err := runAuditTailJSON(t, fx.root, "--subject", "agent-seat-1", "--capability", "container.build")
	require.NoError(t, err)
	require.Len(t, byBoth.Entries, 2)
	assert.Equal(t, "BREQ-3", byBoth.Entries[0].RequestID)
	assert.Equal(t, "BREQ-1", byBoth.Entries[1].RequestID)

	// --since as Go duration (last 1h should include BREQ-5, BREQ-4, BREQ-3)
	sinceDur, _, err := runAuditTailJSON(t, fx.root, "--since", "1h")
	require.NoError(t, err)
	require.Len(t, sinceDur.Entries, 3)
	assert.Equal(t, "BREQ-5", sinceDur.Entries[0].RequestID)
	assert.Equal(t, "BREQ-4", sinceDur.Entries[1].RequestID)
	assert.Equal(t, "BREQ-3", sinceDur.Entries[2].RequestID)

	// --since as RFC3339 timestamp (at or after base - 15m => BREQ-5, BREQ-4)
	cutoff := fx.base.Add(-15 * time.Minute).UTC().Format(time.RFC3339)
	sinceRFC, _, err := runAuditTailJSON(t, fx.root, "--since", cutoff)
	require.NoError(t, err)
	require.Len(t, sinceRFC.Entries, 2)
	assert.Equal(t, "BREQ-5", sinceRFC.Entries[0].RequestID)
	assert.Equal(t, "BREQ-4", sinceRFC.Entries[1].RequestID)

	// Format parity: -f json and -f yaml match --json
	fJSONOut, err := runBrokerCmd(t, fx.root, "audit", "tail", "-f", "json", "--limit", "2")
	require.NoError(t, err)
	var fJSONReport AuditTailReport
	require.NoError(t, json.Unmarshal([]byte(fJSONOut), &fJSONReport), fJSONOut)
	assert.Equal(t, 2, fJSONReport.Count)
	assert.Equal(t, "BREQ-5", fJSONReport.Entries[0].RequestID)

	fYAMLOut, err := runBrokerCmd(t, fx.root, "audit", "tail", "-f", "yaml", "--limit", "2")
	require.NoError(t, err)
	var fYAMLReport AuditTailReport
	require.NoError(t, yaml.Unmarshal([]byte(fYAMLOut), &fYAMLReport), fYAMLOut)
	assert.Equal(t, 2, fYAMLReport.Count)
	assert.Equal(t, "BREQ-5", fYAMLReport.Entries[0].RequestID)
}

func TestBrokerAuditTail_NegativeBoundariesFailClosed(t *testing.T) {
	fx := seedRichAuditFixture(t)

	cases := []struct {
		name      string
		args      []string
		wantError string
	}{
		{"limit zero", []string{"audit", "tail", "--limit", "0"}, "invalid --limit 0"},
		{"limit negative", []string{"audit", "tail", "--limit", "-5"}, "invalid --limit -5"},
		{"limit exceeds max", []string{"audit", "tail", "--limit", "1001"}, "invalid --limit 1001"},
		{"since malformed", []string{"audit", "tail", "--since", "not-a-time"}, "invalid --since"},
		{"since zero duration", []string{"audit", "tail", "--since", "0s"}, "duration must be positive"},
		{"since negative duration", []string{"audit", "tail", "--since", "-1h"}, "duration must be positive"},
		{"unsupported format", []string{"audit", "tail", "--format", "xml"}, "unsupported output format"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runBrokerCmd(t, fx.root, tc.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}

	// Corrupt JSONL line must fail closed.
	rewriteAuditLog(t, fx.log.Path(), func(lines []string) []string {
		return append(lines, "{corrupt json line")
	})
	_, err := runBrokerCmd(t, fx.root, "audit", "tail")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query broker audit log")
}

func TestBrokerAuditTail_ConcurrentRaceSafe(t *testing.T) {
	fx := seedRichAuditFixture(t)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("broker_audit_tail_test", "concurrent_tail").StartSimple(func() {
			defer wg.Done()
			rep, err := BuildAuditTailReport(fx.root, AuditTailInput{Limit: 3, Subject: "agent-seat-1"}, time.Now().UTC())
			if err != nil {
				errs <- err
				return
			}
			if rep.Count != 3 || rep.Entries[0].RequestID != "BREQ-4" {
				errs <- assert.AnError
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestBrokerAuditTail_ASTAuditClean(t *testing.T) {
	auditor := qa.NewASTAuditor()
	for _, filename := range []string{"audit.go", "audit_tail.go", "audit_tail_test.go"} {
		violations, err := auditor.AuditFile(filename)
		require.NoError(t, err)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("%s prohibited violation [%s] %s at line %d: %s",
					filename, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
		if !strings.HasSuffix(filename, "_test.go") {
			raw, readErr := fileutil.ReadFile(filename)
			require.NoError(t, readErr)
			assert.NotContains(t, strings.ToLower(string(raw)), "'zqk broker'",
				"%s must use paths.CLIUsage instead of hardcoded CLI executable literals", filename)
		}
	}
}
