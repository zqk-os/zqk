package interceptor

import (
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSummarizeComplianceSince_HandlesLargeJSONLLine(t *testing.T) {
	root := t.TempDir()
	longCmd := "grep -rn pattern " + strings.Repeat("a", 80*1024)
	if err := RecordComplianceEvent(root, ComplianceEvent{
		Kind:                 ComplianceKindRawSearchIntercepted,
		Tool:                 "grep",
		Compliant:            false,
		CommandLine:          longCmd,
		EstimatedTokensSaved: 6000,
	}); err != nil {
		t.Fatalf("RecordComplianceEvent failed: %v", err)
	}
	if err := RecordComplianceEvent(root, ComplianceEvent{
		Kind:      ComplianceKindZgrep,
		Tool:      "zgrep",
		Compliant: true,
	}); err != nil {
		t.Fatalf("RecordComplianceEvent failed: %v", err)
	}

	summary, err := SummarizeCompliance(root)
	if err != nil {
		t.Fatalf("SummarizeCompliance failed on >64KiB line: %v", err)
	}
	if summary.TotalSearchInvocations != 2 || summary.ZgrepCompliantCount != 1 || summary.RawSearchNonCompliantCount != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
}

func TestParseSinceWindow_RejectsDayDurationOverflow(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	if _, err := ParseSinceWindow("1000000000d", now); err == nil {
		t.Fatal("expected error for overflowing day window 1000000000d")
	}
	if _, err := ParseSinceWindow("100001d", now); err == nil {
		t.Fatal("expected error for day window exceeding maxSinceWindowDays")
	}
	got, err := ParseSinceWindow("7d", now)
	if err != nil {
		t.Fatalf("expected valid 7d window, got %v", err)
	}
	if !got.Equal(now.Add(-7 * 24 * time.Hour)) {
		t.Fatalf("unexpected 7d timestamp: %v", got)
	}
}

func TestIsOutsideRepoTarget_RespectsSegmentBoundary(t *testing.T) {
	if !isOutsideRepoTarget("/tmp", "") || !isOutsideRepoTarget("/tmp/sub", "") {
		t.Fatal("expected /tmp and /tmp/sub to be classified as outside repo")
	}
	if isOutsideRepoTarget("/tmp_dir", "") || isOutsideRepoTarget("/var_custom", "") {
		t.Fatal("expected /tmp_dir and /var_custom NOT to match /tmp or /var prefix")
	}
}

func TestRecordComplianceEvent_RedactsSecretsAndEnforces0600Perms(t *testing.T) {
	root := t.TempDir()
	secrets := []string{
		"bearer-secret-token-1234",
		"json-client-secret-5678",
		"cli-pass-flag-9012",
		"x8Kp2mQ9vL4nR7wZ3jB6cY1fT5hD0eA",
	}
	err := RecordComplianceEvent(root, ComplianceEvent{
		Kind:             ComplianceKindRawSearchIntercepted,
		Tool:             "grep",
		Compliant:        false,
		CommandLine:      `curl -H "Authorization: Bearer ` + secrets[0] + `" -p ` + secrets[2] + ` -d '{"client_secret":"` + secrets[1] + `"}' ` + secrets[3],
		RewrittenCommand: "zqk grep --token " + secrets[0],
		SteeringNudge:    "password=" + secrets[2],
	})
	if err != nil {
		t.Fatalf("RecordComplianceEvent failed: %v", err)
	}

	logPath := ComplianceLogPath(root)
	info, err := fileutil.Stat(logPath)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
		t.Fatalf("expected 0600 permissions on zgrep_compliance.jsonl, got %o", perm)
	}
	rawBytes, err := fileutil.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	raw := string(rawBytes)
	for _, s := range secrets {
		if strings.Contains(raw, s) {
			t.Fatalf("unredacted secret %q leaked into zgrep_compliance.jsonl: %s", s, raw)
		}
	}
	if !strings.Contains(raw, secretpatterns.RedactedValue) {
		t.Fatalf("expected %q in zgrep_compliance.jsonl, got: %s", secretpatterns.RedactedValue, raw)
	}
}
