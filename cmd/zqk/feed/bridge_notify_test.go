package feed

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge/notify"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func withIsolatedBridgeNotifyHooks(
	t *testing.T,
	nowFn func() time.Time,
	getenv func(string) string,
	egressFn func() (*bridge.EgressRouter, []string, error),
) {
	t.Helper()
	prevNow := bridgeNotifyNow
	prevGetenv := bridgeNotifyGetenv
	prevEgress := bridgeNotifyEgressFn
	if nowFn != nil {
		bridgeNotifyNow = nowFn
	}
	if getenv != nil {
		bridgeNotifyGetenv = getenv
	}
	if egressFn != nil {
		bridgeNotifyEgressFn = egressFn
	}
	t.Cleanup(func() {
		bridgeNotifyNow = prevNow
		bridgeNotifyGetenv = prevGetenv
		bridgeNotifyEgressFn = prevEgress
	})
}

func writeSampleAlertRuleSet(t *testing.T, path string) {
	t.Helper()
	rs := &notify.RuleSet{
		Version:       1,
		DigestEnabled: true,
		Rules: []notify.AlertRule{
			{
				ID:          "RULE-OPS-1",
				Name:        "Ops Gate Alert https://hooks." + "slack.com/services/T000/B000/SECRET_TOKEN_XYZ",
				Enabled:     true,
				EventKinds:  []notify.EventKind{notify.EventKindGateBlocked, notify.EventKindDaemonUnhealthy},
				MinSeverity: notify.SeverityWarning,
				Channels:    []bridge.Channel{bridge.ChannelSlack, bridge.ChannelSMS},
				Recipients: map[bridge.Channel]string{
					bridge.ChannelSlack: "https://hooks." + "slack.com/services/T000/B000/SECRET_WEBHOOK_ABC",
					bridge.ChannelSMS:   "+15551234567",
				},
				Cooldown:         5 * time.Minute,
				RateLimitPerHour: 20,
				QuietHours: &notify.QuietHours{
					Enabled:        true,
					StartHour:      22,
					EndHour:        7,
					Timezone:       "UTC",
					BypassCritical: true,
				},
			},
			{
				ID:          "RULE-DISABLED",
				Name:        "Disabled PR Alert",
				Enabled:     false,
				EventKinds:  []notify.EventKind{notify.EventKindPRMerged},
				MinSeverity: notify.SeverityInfo,
				Channels:    []bridge.Channel{bridge.ChannelSlack},
			},
		},
	}
	if err := notify.SaveRuleSet(path, rs); err != nil {
		t.Fatalf("SaveRuleSet(%s): %v", path, err)
	}
}

func TestFeedBridgeRules_JSONTableAndRedaction(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	rulesPath := filepath.Join(root, "alert-rules.yaml")
	writeSampleAlertRuleSet(t, rulesPath)

	withIsolatedBridgeNotifyHooks(t, nil, mapEnv(map[string]string{}), nil)

	// 1. JSON output via --rules-file.
	out, err := executeFeedCommand(t, root, provider, "bridge", "rules", "--rules-file", rulesPath, "-f", "json")
	if err != nil {
		t.Fatalf("bridge rules json err = %v (out=%s)", err, out)
	}
	if strings.Contains(out, "SECRET_TOKEN_XYZ") || strings.Contains(out, "SECRET_WEBHOOK_ABC") || strings.Contains(out, "+15551234567") {
		t.Fatalf("bridge rules leaked raw secret/recipient: %s", out)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal bridge rules json: %v (out=%s)", err, out)
	}
	if parsed["credentials_redacted"] != true || parsed["total_rules"] != float64(2) || parsed["enabled_rules"] != float64(1) {
		t.Fatalf("unexpected bridge rules summary: %+v", parsed)
	}

	// 2. Table output via ZQK_BRIDGE_ALERT_RULES_FILE env fallback.
	withIsolatedBridgeNotifyHooks(t, nil, mapEnv(map[string]string{
		envBridgeAlertRulesFile: rulesPath,
	}), nil)
	tableOut, err := executeFeedCommand(t, root, provider, "bridge", "rules", "-f", "table")
	if err != nil {
		t.Fatalf("bridge rules table err = %v (out=%s)", err, tableOut)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}
	if strings.Contains(tableOut, "SECRET_TOKEN_XYZ") || strings.Contains(tableOut, "SECRET_WEBHOOK_ABC") {
		t.Fatalf("bridge rules table leaked secret: %s", tableOut)
	}
}

func TestFeedBridgeRules_FailClosedErrors(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	withIsolatedBridgeNotifyHooks(t, nil, mapEnv(map[string]string{}), nil)

	// 1. Missing --rules-file and env var.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "rules", "-f", "json"); err == nil {
		t.Fatal("expected error when rules file is omitted")
	}

	// 2. Nonexistent file.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "rules", "--rules-file", filepath.Join(root, "missing.yaml"), "-f", "json"); err == nil {
		t.Fatal("expected error for missing rules file")
	}

	// 3. NUL byte path.
	if _, err := executeFeedCommand(t, root, provider, "bridge", "rules", "--rules-file", "bad\x00rules.yaml", "-f", "json"); err == nil {
		t.Fatal("expected error for NUL byte path")
	}

	// 4. Invalid rule file contents.
	badPath := filepath.Join(root, "invalid-rules.json")
	if err := fileutil.WriteDurableSecureFile(badPath, []byte(`{"rules":[{"id":"","event_kinds":[],"min_severity":"bogus","channels":[]}]}`)); err != nil {
		t.Fatalf("write invalid rules: %v", err)
	}
	if _, err := executeFeedCommand(t, root, provider, "bridge", "rules", "--rules-file", badPath, "-f", "json"); err == nil {
		t.Fatal("expected error for invalid rules file")
	}
}

func TestFeedBridgeNotifyTest_DryRunAndQuietHours(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	rulesPath := filepath.Join(root, "alert-rules.json")
	writeSampleAlertRuleSet(t, rulesPath)

	var httpCalls atomic.Int32
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer mockSrv.Close()

	// Daytime (14:00 UTC) -> outside quiet hours (22..07 UTC), dry-run sends to recording stub with 0 HTTP calls.
	daytime := func() time.Time { return time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC) }
	withIsolatedBridgeNotifyHooks(t, daytime, mapEnv(map[string]string{
		envBridgeSlackWebhookURL: mockSrv.URL,
	}), nil)

	out, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "gate_blocked",
		"--severity", "warning",
		"--title", "CI gate blocked",
		"--dry-run",
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("notify-test dry-run err = %v (out=%s)", err, out)
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("dry-run made %d external HTTP calls, want 0", httpCalls.Load())
	}
	if strings.Contains(out, "SECRET_WEBHOOK_ABC") {
		t.Fatalf("notify-test leaked raw webhook URL: %s", out)
	}

	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal notify-test json: %v (out=%s)", err, out)
	}
	if rep["dry_run"] != true || rep["credentials_redacted"] != true || rep["matched_rules"] != float64(1) || rep["sent"] != float64(2) {
		t.Fatalf("unexpected dry-run report: %+v", rep)
	}

	// Nighttime (23:00 UTC) -> warning suppressed by quiet hours, critical bypasses quiet hours.
	nighttime := func() time.Time { return time.Date(2026, 12, 15, 23, 0, 0, 0, time.UTC) }
	withIsolatedBridgeNotifyHooks(t, nighttime, mapEnv(map[string]string{}), nil)

	outQuiet, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "gate_blocked",
		"--severity", "warning",
		"--dry-run",
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("notify-test quiet hours err = %v (out=%s)", err, outQuiet)
	}
	rep = map[string]any{}
	if err := json.Unmarshal([]byte(outQuiet), &rep); err != nil {
		t.Fatalf("unmarshal quiet report: %v", err)
	}
	if rep["suppressed_quiet_hours"] != float64(2) || rep["sent"] != float64(0) {
		t.Fatalf("expected quiet-hours suppression: %+v", rep)
	}

	// Table output during critical bypass.
	tableOut, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "gate_blocked",
		"--severity", "critical",
		"--title", "",
		"--dry-run",
		"-f", "table",
	)
	if err != nil {
		t.Fatalf("notify-test table err = %v (out=%s)", err, tableOut)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty table output")
	}
}

func TestFeedBridgeNotifyTest_LiveDispatchAndFailClosed(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	rulesPath := filepath.Join(root, "live-rules.yaml")
	rs := &notify.RuleSet{
		Version: 1,
		Rules: []notify.AlertRule{
			{
				ID:          "RULE-LIVE-SLACK",
				Name:        "Live Slack Alert",
				Enabled:     true,
				EventKinds:  []notify.EventKind{notify.EventKindPRMerged},
				MinSeverity: notify.SeverityInfo,
				Channels:    []bridge.Channel{bridge.ChannelSlack},
			},
		},
	}
	if err := notify.SaveRuleSet(rulesPath, rs); err != nil {
		t.Fatalf("save live rules: %v", err)
	}

	var received atomic.Int32
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		received.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockSrv.Close()

	daytime := func() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) }
	withIsolatedBridgeNotifyHooks(t, daytime, mapEnv(map[string]string{
		envBridgeSlackWebhookURL: mockSrv.URL,
	}), nil)

	// 1. Live dispatch succeeds against mock HTTP server.
	out, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "pr_merged",
		"--severity", "info",
		"--title", "PR #123 merged",
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("notify-test live err = %v (out=%s)", err, out)
	}
	if received.Load() != 1 {
		t.Fatalf("expected 1 live HTTP dispatch, got %d", received.Load())
	}
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal live report: %v (out=%s)", err, out)
	}
	if rep["dry_run"] != false || rep["sent"] != float64(1) || rep["failed"] != float64(0) {
		t.Fatalf("unexpected live report: %+v", rep)
	}

	// 2. Live mode with no egress configured fails closed.
	withIsolatedBridgeNotifyHooks(t, daytime, mapEnv(map[string]string{}), nil)
	if _, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "pr_merged",
		"--severity", "info",
		"-f", "json",
	); err == nil {
		t.Fatal("expected fail-closed error when live mode has no egress router configured")
	}

	// 3. Live mode with failing HTTP transport records failed outcome with redacted error.
	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal error"))
	}))
	defer failingSrv.Close()
	withIsolatedBridgeNotifyHooks(t, daytime, mapEnv(map[string]string{
		envBridgeSlackWebhookURL: failingSrv.URL,
	}), nil)
	failOut, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "pr_merged",
		"--severity", "info",
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("notify-test failing transport err = %v (out=%s)", err, failOut)
	}
	var failRep map[string]any
	if err := json.Unmarshal([]byte(failOut), &failRep); err != nil {
		t.Fatalf("unmarshal failing report: %v (out=%s)", err, failOut)
	}
	if failRep["failed"] != float64(1) || failRep["sent"] != float64(0) {
		t.Fatalf("expected 1 failed outcome on HTTP 500: %+v", failRep)
	}

	// 4. Live mode with invalid egress env config fails closed.
	withIsolatedBridgeNotifyHooks(t, daytime, mapEnv(map[string]string{
		envBridgeTwilioAccountSID: "AC12345",
		envBridgeTwilioAuthToken:  "twilio-secret-never-leak",
	}), nil)
	if _, err := executeFeedCommand(t, root, provider,
		"bridge", "notify-test",
		"--rules-file", rulesPath,
		"--event", "pr_merged",
		"--severity", "info",
		"-f", "json",
	); err == nil || strings.Contains(err.Error(), "twilio-secret-never-leak") {
		t.Fatalf("expected fail-closed redacted error on invalid egress env, got %v", err)
	}

	// 5. Invalid event kind, wildcard event kind, and invalid severity fail closed.
	for _, args := range [][]string{
		{"bridge", "notify-test", "--rules-file", rulesPath, "--event", "bogus_event", "--dry-run", "-f", "json"},
		{"bridge", "notify-test", "--rules-file", rulesPath, "--event", "*", "--dry-run", "-f", "json"},
		{"bridge", "notify-test", "--rules-file", rulesPath, "--event", "pr_merged", "--severity", "urgent", "--dry-run", "-f", "json"},
	} {
		if _, err := executeFeedCommand(t, root, provider, args...); err == nil {
			t.Fatalf("expected fail-closed error for args %v", args)
		}
	}
}

func TestFeedServe_InvalidAlertRulesFileFailsClosed(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	missingPath := filepath.Join(root, "does-not-exist-alert-rules.yaml")
	_, err := executeFeedCommand(t, root, provider, "serve", "--listen", "127.0.0.1:0", "--alert-rules-file", missingPath)
	if err == nil {
		t.Fatal("expected zqk feed serve to fail closed on missing --alert-rules-file")
	}
	if !strings.Contains(err.Error(), "alert router") {
		t.Fatalf("expected alert router error, got: %v", err)
	}
}
