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

func TestSteerStatusCmd_EmptyStateAcrossFormats(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)

	// Text format
	cmd := NewSteerCmd()
	var textBuf bytes.Buffer
	cmd.SetOut(&textBuf)
	cmd.SetErr(&textBuf)
	cmd.SetArgs([]string{"status"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer status text failed: %v", err)
	}
	textOut := textBuf.String()
	for _, want := range []string{"Steering Status:", "Active Offsets: (none)", "Total Receipts: 0", "Latest Receipt: (none)", steerpkg.AuditLogPath(root)} {
		if !strings.Contains(textOut, want) {
			t.Errorf("expected %q in status text output, got:\n%s", want, textOut)
		}
	}

	// JSON format
	cmdJSON := NewSteerCmd()
	var jsonBuf bytes.Buffer
	cmdJSON.SetOut(&jsonBuf)
	cmdJSON.SetErr(&jsonBuf)
	cmdJSON.SetArgs([]string{"status", "-f", "json"})
	if err := cmdJSON.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer status json failed: %v", err)
	}
	rawJSON := jsonBuf.String()
	if !strings.Contains(rawJSON, `"latest_receipt": null`) {
		t.Fatalf("expected explicit latest_receipt: null in empty json output, got:\n%s", rawJSON)
	}
	var report SteerStatusReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid status json: %v\nraw:\n%s", err, rawJSON)
	}
	if report.HasActiveOffsets || len(report.ActiveOffsets) != 0 || report.TotalReceipts != 0 || report.LatestReceipt != nil {
		t.Fatalf("unexpected empty status report: %+v", report)
	}
	if report.AuditLogPath != steerpkg.AuditLogPath(root) {
		t.Fatalf("expected audit_log_path=%q, got %q", steerpkg.AuditLogPath(root), report.AuditLogPath)
	}

	// YAML format (and yml alias)
	for _, fmtArg := range []string{"yaml", "yml"} {
		cmdYAML := NewSteerCmd()
		var yamlBuf bytes.Buffer
		cmdYAML.SetOut(&yamlBuf)
		cmdYAML.SetErr(&yamlBuf)
		cmdYAML.SetArgs([]string{"status", "-f", fmtArg})
		if err := cmdYAML.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("steer status %s failed: %v", fmtArg, err)
		}
		var yamlReport SteerStatusReport
		if err := yaml.Unmarshal(yamlBuf.Bytes(), &yamlReport); err != nil {
			t.Fatalf("invalid status %s: %v\nraw:\n%s", fmtArg, err, yamlBuf.String())
		}
		if yamlReport.TotalReceipts != 0 || yamlReport.LatestReceipt != nil {
			t.Fatalf("unexpected yaml empty report: %+v", yamlReport)
		}
	}
}

func TestSteerStatusCmd_ActiveOffsetsAndLatestReceiptAcrossFormats(t *testing.T) {
	root, _ := setupSteerFeedRoot(t, "feed-status-001")

	// Apply first steer directive
	cmd1 := NewSteerCmd()
	var buf1 bytes.Buffer
	cmd1.SetOut(&buf1)
	cmd1.SetErr(&buf1)
	cmd1.SetArgs([]string{"boost speed", "--agent-id", "seat-tpm", "--no-wake"})
	if err := cmd1.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("first steer failed: %v", err)
	}

	// Apply second directed steer directive
	cmd2 := NewSteerCmd()
	var buf2 bytes.Buffer
	cmd2.SetOut(&buf2)
	cmd2.SetErr(&buf2)
	cmd2.SetArgs([]string{
		"prioritize security urgently",
		"--agent-id", "seat-tpm",
		"--to-agent-id", "seat-worker-1",
		"--no-wake",
	})
	if err := cmd2.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("second steer failed: %v", err)
	}

	// Text format
	cmdText := NewSteerCmd()
	var textBuf bytes.Buffer
	cmdText.SetOut(&textBuf)
	cmdText.SetErr(&textBuf)
	cmdText.SetArgs([]string{"status"})
	if err := cmdText.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer status text failed: %v", err)
	}
	textOut := textBuf.String()
	for _, want := range []string{
		"VEC-SECURITY",
		"Total Receipts: 2",
		`"prioritize security urgently"`,
		`"seat-tpm"`,
		`"seat-worker-1"`,
		"Feed Event:",
	} {
		if !strings.Contains(textOut, want) {
			t.Errorf("expected %q in status text output, got:\n%s", want, textOut)
		}
	}

	// JSON format
	cmdJSON := NewSteerCmd()
	var jsonBuf bytes.Buffer
	cmdJSON.SetOut(&jsonBuf)
	cmdJSON.SetErr(&jsonBuf)
	cmdJSON.SetArgs([]string{"status", "-f", "json"})
	if err := cmdJSON.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer status json failed: %v", err)
	}
	var report SteerStatusReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid status json: %v\nraw:\n%s", err, jsonBuf.String())
	}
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
	cmdYAML := NewSteerCmd()
	var yamlBuf bytes.Buffer
	cmdYAML.SetOut(&yamlBuf)
	cmdYAML.SetErr(&yamlBuf)
	cmdYAML.SetArgs([]string{"status", "-f", "yaml"})
	if err := cmdYAML.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer status yaml failed: %v", err)
	}
	var yamlReport SteerStatusReport
	if err := yaml.Unmarshal(yamlBuf.Bytes(), &yamlReport); err != nil {
		t.Fatalf("invalid status yaml: %v\nraw:\n%s", err, yamlBuf.String())
	}
	if yamlReport.TotalReceipts != 2 || yamlReport.LatestReceipt == nil || yamlReport.LatestReceipt.ReceiptID != report.LatestReceipt.ReceiptID {
		t.Fatalf("yaml/json parity mismatch: yaml=%+v json=%+v", yamlReport, report)
	}
}

func TestSteerStatusCmd_FailClosedBoundaries(t *testing.T) {
	isolateSteerTestRoot(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unsupported format xml", []string{"status", "-f", "xml"}, "unsupported --format"},
		{"unsupported format usage hint", []string{"status", "--format", "csv"}, "steer status"},
		{"unexpected positional arg", []string{"status", "extra"}, "unknown command"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewSteerCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tc.args)
			err := cmd.ExecuteContext(context.Background())
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
			if tc.name == "unexpected positional arg" {
				return
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got: %v", tc.want, err)
			}
		})
	}
}

func TestSteerHistoryCmd_EmptyLogAcrossFormats(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)

	// Text format
	cmd := NewSteerCmd()
	var textBuf bytes.Buffer
	cmd.SetOut(&textBuf)
	cmd.SetErr(&textBuf)
	cmd.SetArgs([]string{"history"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history empty text failed: %v", err)
	}
	if !strings.Contains(textBuf.String(), "No matching steering receipts recorded.") {
		t.Fatalf("expected empty history banner, got:\n%s", textBuf.String())
	}

	// JSON format
	cmdJSON := NewSteerCmd()
	var jsonBuf bytes.Buffer
	cmdJSON.SetOut(&jsonBuf)
	cmdJSON.SetErr(&jsonBuf)
	cmdJSON.SetArgs([]string{"history", "-f", "json"})
	if err := cmdJSON.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history empty json failed: %v", err)
	}
	if !strings.Contains(jsonBuf.String(), `"receipts": []`) {
		t.Fatalf("expected empty receipts array in json, got:\n%s", jsonBuf.String())
	}
	var report SteerHistoryReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid history json: %v\nraw:\n%s", err, jsonBuf.String())
	}
	if report.Total != 0 || report.Matched != 0 || report.Returned != 0 || report.Truncated {
		t.Fatalf("unexpected empty history report: %+v", report)
	}

	// YAML format
	cmdYAML := NewSteerCmd()
	var yamlBuf bytes.Buffer
	cmdYAML.SetOut(&yamlBuf)
	cmdYAML.SetErr(&yamlBuf)
	cmdYAML.SetArgs([]string{"history", "-f", "yaml"})
	if err := cmdYAML.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history empty yaml failed: %v", err)
	}
	var yamlReport SteerHistoryReport
	if err := yaml.Unmarshal(yamlBuf.Bytes(), &yamlReport); err != nil {
		t.Fatalf("invalid history yaml: %v\nraw:\n%s", err, yamlBuf.String())
	}
	if yamlReport.Total != 0 || yamlReport.Returned != 0 {
		t.Fatalf("unexpected empty yaml history report: %+v", yamlReport)
	}
}

func TestSteerHistoryCmd_FilteringLimitAndFormatParity(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", root)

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

	// 1. Filter by --agent-id and --limit 2 (verify newest-first + truncated=true)
	cmdJSON := NewSteerCmd()
	var jsonBuf bytes.Buffer
	cmdJSON.SetOut(&jsonBuf)
	cmdJSON.SetErr(&jsonBuf)
	cmdJSON.SetArgs([]string{"history", "--agent-id", "seat-tpm", "--limit", "2", "-f", "json"})
	if err := cmdJSON.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history agent+limit json failed: %v", err)
	}
	var report SteerHistoryReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v\nraw:\n%s", err, jsonBuf.String())
	}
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
	cmdSince := NewSteerCmd()
	var sinceBuf bytes.Buffer
	cmdSince.SetOut(&sinceBuf)
	cmdSince.SetErr(&sinceBuf)
	cmdSince.SetArgs([]string{"history", "--to-agent-id", "seat-worker-1", "--since", "30m", "-f", "json"})
	if err := cmdSince.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history to-agent+since json failed: %v", err)
	}
	var sinceReport SteerHistoryReport
	if err := json.Unmarshal(sinceBuf.Bytes(), &sinceReport); err != nil {
		t.Fatalf("invalid since json: %v", err)
	}
	if sinceReport.Matched != 1 || sinceReport.Returned != 1 || sinceReport.Truncated {
		t.Fatalf("expected 1 match for to-agent-id+since, got %+v", sinceReport)
	}
	if sinceReport.Receipts[0].ReceiptID != "STR-004" {
		t.Fatalf("expected STR-004, got %s", sinceReport.Receipts[0].ReceiptID)
	}

	// 3. Text output with truncation notice
	cmdText := NewSteerCmd()
	var textBuf bytes.Buffer
	cmdText.SetOut(&textBuf)
	cmdText.SetErr(&textBuf)
	cmdText.SetArgs([]string{"history", "--limit", "2"})
	if err := cmdText.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history text failed: %v", err)
	}
	textOut := textBuf.String()
	for _, want := range []string{"Steering Audit History (2/4 returned", "STR-004", "STR-003", "truncated: showing 2 of 4"} {
		if !strings.Contains(textOut, want) {
			t.Errorf("expected %q in history text output, got:\n%s", want, textOut)
		}
	}

	// 4. YAML parity
	cmdYAML := NewSteerCmd()
	var yamlBuf bytes.Buffer
	cmdYAML.SetOut(&yamlBuf)
	cmdYAML.SetErr(&yamlBuf)
	cmdYAML.SetArgs([]string{"history", "--agent-id", "seat-tpm", "--limit", "2", "-f", "yaml"})
	if err := cmdYAML.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("steer history yaml failed: %v", err)
	}
	var yamlReport SteerHistoryReport
	if err := yaml.Unmarshal(yamlBuf.Bytes(), &yamlReport); err != nil {
		t.Fatalf("invalid yaml: %v", err)
	}
	if yamlReport.Matched != 3 || yamlReport.Returned != 2 || !yamlReport.Truncated || yamlReport.Receipts[0].ReceiptID != "STR-004" {
		t.Fatalf("yaml/json parity mismatch: %+v", yamlReport)
	}
}

func TestSteerHistoryCmd_FailClosedBoundaries(t *testing.T) {
	isolateSteerTestRoot(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"limit zero", []string{"history", "--limit", "0"}, "invalid --limit"},
		{"limit negative", []string{"history", "--limit", "-3"}, "invalid --limit"},
		{"limit exceeds max", []string{"history", "--limit", "501"}, "invalid --limit"},
		{"negative since", []string{"history", "--since", "-5m"}, "invalid --since"},
		{"unsupported format", []string{"history", "-f", "csv"}, "unsupported --format"},
		{"usage hint on error", []string{"history", "--limit", "999"}, "steer history"},
		{"unexpected positional arg", []string{"history", "extra"}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewSteerCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tc.args)
			err := cmd.ExecuteContext(context.Background())
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got: %v", tc.want, err)
			}
		})
	}
}

func TestSteerObservability_ASTAuditor_ZeroHighMediumViolations(t *testing.T) {
	auditor := qa.NewASTAuditor()
	files := []string{
		"steer.go",
		"steer_route.go",
		"steer_observability.go",
		filepath.Join("..", "..", "..", "pkg", "steer", "audit.go"),
	}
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
