package steer

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type steerFailClosedCase struct {
	name string
	args []string
	want string
}

func newSteerObsTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)
	return root
}

func execSteerCmdErr(args ...string) (string, error) {
	cmd := NewSteerCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return buf.String(), err
}

func execSteerCmd(t *testing.T, args ...string) string {
	t.Helper()
	out, err := execSteerCmdErr(args...)
	if err != nil {
		t.Fatalf("steer %v failed: %v\noutput:\n%s", args, err, out)
	}
	return out
}

func runSteerFailClosedCases(t *testing.T, cases []steerFailClosedCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := execSteerCmdErr(tc.args...)
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got: %v", tc.want, err)
			}
		})
	}
}

func assertContainsAll(t *testing.T, label, output string, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Errorf("expected %q in %s, got:\n%s", want, label, output)
		}
	}
}

func decodeStatusJSON(t *testing.T, raw string) SteerStatusReport {
	t.Helper()
	var report SteerStatusReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("invalid status json: %v\nraw:\n%s", err, raw)
	}
	return report
}

func decodeStatusYAML(t *testing.T, raw string) SteerStatusReport {
	t.Helper()
	var report SteerStatusReport
	if err := yaml.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("invalid status yaml: %v\nraw:\n%s", err, raw)
	}
	return report
}

func decodeHistoryJSON(t *testing.T, raw string) SteerHistoryReport {
	t.Helper()
	var report SteerHistoryReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("invalid history json: %v\nraw:\n%s", err, raw)
	}
	return report
}

func decodeHistoryYAML(t *testing.T, raw string) SteerHistoryReport {
	t.Helper()
	var report SteerHistoryReport
	if err := yaml.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("invalid history yaml: %v\nraw:\n%s", err, raw)
	}
	return report
}

func seedSteerHistoryReceipts(t *testing.T, root string) {
	t.Helper()
	now := time.Now().UTC()
	seed := []steerpkg.SteeringReceipt{
		{
			ReceiptID:     "STR-001",
			Timestamp:     now.Add(-3 * time.Hour),
			Intent:        "old broadcast steering",
			RouteMode:     steerpkg.RouteModeSteer,
			AgentID:       "human",
			FeedEventType: "steering",
			FeedRouted:    false,
		},
		{
			ReceiptID:     "STR-002",
			Timestamp:     now.Add(-45 * time.Minute),
			Intent:        "focus on security",
			RouteMode:     steerpkg.RouteModeSteer,
			AgentID:       "seat-tpm",
			ToAgentID:     "seat-worker-1",
			FeedEventType: "steering",
			FeedRouted:    true,
			FeedEventID:   "AFE-2",
		},
		{
			ReceiptID:     "STR-003",
			Timestamp:     now.Add(-20 * time.Minute),
			Intent:        "focus on reliability",
			RouteMode:     steerpkg.RouteModeSteer,
			AgentID:       "seat-tpm",
			ToAgentID:     "seat-worker-2",
			FeedEventType: "steering",
			FeedRouted:    true,
			FeedEventID:   "AFE-3",
		},
		{
			ReceiptID:     "STR-004",
			Timestamp:     now.Add(-5 * time.Minute),
			Intent:        "harden tests urgently",
			RouteMode:     steerpkg.RouteModeSteer,
			AgentID:       "seat-tpm",
			ToAgentID:     "seat-worker-1",
			FeedEventType: "steering",
			FeedRouted:    true,
			FeedEventID:   "AFE-4",
		},
	}
	for _, r := range seed {
		if _, err := steerpkg.RecordAuditReceipt(root, r); err != nil {
			t.Fatalf("seed receipt %s: %v", r.ReceiptID, err)
		}
	}
}

func assertZeroHighMediumASTViolations(t *testing.T, files []string) {
	t.Helper()
	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		if err != nil {
			t.Fatalf("ASTAuditor.AuditFile(%s) error: %v", f, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(strings.TrimSpace(v.Severity))
			if sev == "high" || sev == "medium" || sev == "error" || sev == "critical" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}

func TestSteerStatusCmd_EmptyStateAcrossFormats(t *testing.T) {
	root := newSteerObsTestRoot(t)

	// Text format
	textOut := execSteerCmd(t, "status")
	assertContainsAll(t, "status text output", textOut, []string{
		"Steering Status:",
		"Active Offsets: (none)",
		"Total Receipts: 0",
		"Latest Receipt: (none)",
		steerpkg.AuditLogPath(root),
	})

	// JSON format
	rawJSON := execSteerCmd(t, "status", "-f", "json")
	if !strings.Contains(rawJSON, `"latest_receipt": null`) {
		t.Fatalf("expected explicit latest_receipt: null in empty json output, got:\n%s", rawJSON)
	}
	report := decodeStatusJSON(t, rawJSON)
	if report.HasActiveOffsets || len(report.ActiveOffsets) != 0 || report.TotalReceipts != 0 || report.LatestReceipt != nil {
		t.Fatalf("unexpected empty status report: %+v", report)
	}
	if report.AuditLogPath != steerpkg.AuditLogPath(root) {
		t.Fatalf("expected audit_log_path=%q, got %q", steerpkg.AuditLogPath(root), report.AuditLogPath)
	}

	// YAML format (and yml alias)
	for _, fmtArg := range []string{"yaml", "yml"} {
		yamlReport := decodeStatusYAML(t, execSteerCmd(t, "status", "-f", fmtArg))
		if yamlReport.TotalReceipts != 0 || yamlReport.LatestReceipt != nil {
			t.Fatalf("unexpected %s empty report: %+v", fmtArg, yamlReport)
		}
	}
}

func TestSteerStatusCmd_ActiveOffsetsAndLatestReceiptAcrossFormats(t *testing.T) {
	root, feedPath := setupSteerFeedRoot(t, "feed-status-001")
	if feedPath == "" {
		t.Fatal("expected non-empty feed path from setupSteerFeedRoot")
	}

	// Apply first steer directive and second directed steer directive
	execSteerCmd(t, "boost speed", "--agent-id", "seat-tpm", "--no-wake")
	execSteerCmd(t,
		"prioritize security urgently",
		"--agent-id", "seat-tpm",
		"--to-agent-id", "seat-worker-1",
		"--no-wake",
	)

	// Text format
	textOut := execSteerCmd(t, "status")
	assertContainsAll(t, "status text output", textOut, []string{
		"VEC-SECURITY",
		"Total Receipts: 2",
		`"prioritize security urgently"`,
		`"seat-tpm"`,
		`"seat-worker-1"`,
		"Feed Event:",
	})

	// JSON format
	report := decodeStatusJSON(t, execSteerCmd(t, "status", "-f", "json"))
	if !report.HasActiveOffsets || report.ActiveOffsets["VEC-SECURITY"] <= 0 {
		t.Fatalf("expected active VEC-SECURITY offset, got %+v", report.ActiveOffsets)
	}
	if report.TotalReceipts != 2 {
		t.Fatalf("expected total_receipts=2, got %d", report.TotalReceipts)
	}
	if report.LatestReceipt == nil || report.LatestReceipt.Intent != "prioritize security urgently" {
		t.Fatalf("unexpected latest_receipt: %+v", report.LatestReceipt)
	}
	if report.LatestReceipt.ToAgentID != "seat-worker-1" || !report.LatestReceipt.FeedRouted {
		t.Fatalf("expected directed feed-routed receipt, got %+v", report.LatestReceipt)
	}
	if report.AuditLogPath != steerpkg.AuditLogPath(root) {
		t.Fatalf("unexpected audit_log_path: %q", report.AuditLogPath)
	}

	// YAML format
	yamlReport := decodeStatusYAML(t, execSteerCmd(t, "status", "-f", "yaml"))
	if yamlReport.TotalReceipts != 2 || yamlReport.LatestReceipt == nil || yamlReport.LatestReceipt.ReceiptID != report.LatestReceipt.ReceiptID {
		t.Fatalf("yaml/json parity mismatch: yaml=%+v json=%+v", yamlReport, report)
	}
}

func TestSteerStatusCmd_FailClosedBoundaries(t *testing.T) {
	isolateSteerTestRoot(t)
	runSteerFailClosedCases(t, []steerFailClosedCase{
		{"unsupported format xml", []string{"status", "-f", "xml"}, "unsupported --format"},
		{"unsupported format usage hint", []string{"status", "--format", "csv"}, "steer status"},
		{"unexpected positional arg", []string{"status", "extra"}, ""},
	})
}

func TestSteerHistoryCmd_EmptyLogAcrossFormats(t *testing.T) {
	newSteerObsTestRoot(t)

	// Text format
	textOut := execSteerCmd(t, "history")
	if !strings.Contains(textOut, "No matching steering receipts recorded.") {
		t.Fatalf("expected empty history banner, got:\n%s", textOut)
	}

	// JSON format
	rawJSON := execSteerCmd(t, "history", "-f", "json")
	if !strings.Contains(rawJSON, `"receipts": []`) {
		t.Fatalf("expected empty receipts array in json, got:\n%s", rawJSON)
	}
	report := decodeHistoryJSON(t, rawJSON)
	if report.Total != 0 || report.Matched != 0 || report.Returned != 0 || report.Truncated {
		t.Fatalf("unexpected empty history report: %+v", report)
	}

	// YAML format
	yamlReport := decodeHistoryYAML(t, execSteerCmd(t, "history", "-f", "yaml"))
	if yamlReport.Total != 0 || yamlReport.Returned != 0 {
		t.Fatalf("unexpected empty yaml history report: %+v", yamlReport)
	}
}

func TestSteerHistoryCmd_FilteringLimitAndFormatParity(t *testing.T) {
	root := newSteerObsTestRoot(t)
	seedSteerHistoryReceipts(t, root)

	// 1. Filter by --agent-id and --limit 2 (verify newest-first + truncated=true)
	report := decodeHistoryJSON(t, execSteerCmd(t, "history", "--agent-id", "seat-tpm", "--limit", "2", "-f", "json"))
	if report.Total != 4 || report.Matched != 3 || report.Returned != 2 || !report.Truncated {
		t.Fatalf("unexpected counts: total=%d matched=%d returned=%d truncated=%v",
			report.Total, report.Matched, report.Returned, report.Truncated)
	}
	if report.Order != steerHistoryOrderNewest || len(report.Receipts) != 2 {
		t.Fatalf("unexpected order/receipts: %+v", report)
	}
	if report.Receipts[0].ReceiptID != "STR-004" || report.Receipts[1].ReceiptID != "STR-003" {
		t.Fatalf("expected newest-first [STR-004, STR-003], got [%s, %s]",
			report.Receipts[0].ReceiptID, report.Receipts[1].ReceiptID)
	}

	// 2. Filter by --to-agent-id and --since 30m (only STR-004 matches)
	sinceReport := decodeHistoryJSON(t, execSteerCmd(t, "history", "--to-agent-id", "seat-worker-1", "--since", "30m", "-f", "json"))
	if sinceReport.Matched != 1 || sinceReport.Returned != 1 || sinceReport.Truncated {
		t.Fatalf("expected 1 match for to-agent-id+since, got %+v", sinceReport)
	}
	if sinceReport.Receipts[0].ReceiptID != "STR-004" {
		t.Fatalf("expected STR-004, got %s", sinceReport.Receipts[0].ReceiptID)
	}

	// 3. Text output with truncation notice
	textOut := execSteerCmd(t, "history", "--limit", "2")
	assertContainsAll(t, "history text output", textOut, []string{
		"Steering Audit History (2/4 returned",
		"STR-004",
		"STR-003",
		"truncated: showing 2 of 4",
	})

	// 4. YAML parity
	yamlReport := decodeHistoryYAML(t, execSteerCmd(t, "history", "--agent-id", "seat-tpm", "--limit", "2", "-f", "yaml"))
	if yamlReport.Matched != 3 || yamlReport.Returned != 2 || !yamlReport.Truncated || yamlReport.Receipts[0].ReceiptID != "STR-004" {
		t.Fatalf("yaml/json parity mismatch: %+v", yamlReport)
	}
}

func TestSteerHistoryCmd_FailClosedBoundaries(t *testing.T) {
	isolateSteerTestRoot(t)
	runSteerFailClosedCases(t, []steerFailClosedCase{
		{"limit zero", []string{"history", "--limit", "0"}, "invalid --limit"},
		{"limit negative", []string{"history", "--limit", "-3"}, "invalid --limit"},
		{"limit exceeds max", []string{"history", "--limit", "501"}, "invalid --limit"},
		{"negative since", []string{"history", "--since", "-5m"}, "invalid --since"},
		{"unsupported format", []string{"history", "-f", "csv"}, "unsupported --format"},
		{"usage hint on error", []string{"history", "--limit", "999"}, "steer history"},
		{"unexpected positional arg", []string{"history", "extra"}, ""},
	})
}

func TestSteerObservability_ASTAuditor_ZeroHighMediumViolations(t *testing.T) {
	assertZeroHighMediumASTViolations(t, []string{
		"steer.go",
		"steer_route.go",
		"steer_observability.go",
		filepath.Join("..", "..", "..", "pkg", "steer", "audit.go"),
	})
}

func TestSteerObservability_ASTAudit(t *testing.T) {
	assertZeroHighMediumASTViolations(t, []string{
		"steer_observability.go",
		"steer_observability_test.go",
	})
}
