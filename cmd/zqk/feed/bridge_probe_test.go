package feed

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Verify Twilio HMAC-SHA1 signature in test
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func withFrozenBridgeProbeTime(t *testing.T, ts time.Time) {
	t.Helper()
	prev := bridgeProbeNow
	bridgeProbeNow = func() time.Time { return ts }
	t.Cleanup(func() { bridgeProbeNow = prev })
}

func TestFeedBridgeTestWebhook_DryRunAllProvidersAndCryptoSignatures(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	fixedTime := time.Unix(1735689600, 0).UTC()
	withFrozenBridgeProbeTime(t, fixedTime)

	const secretEnvName = "ZQK_TEST_PROBE_SECRET_VALUE"
	const secretVal = "synthetic-hmac-signing-secret-98765"
	t.Setenv(secretEnvName, secretVal)

	t.Run("generic default dry-run and valid HMAC-SHA256", func(t *testing.T) {
		out, err := executeFeedCommand(t, root, provider,
			"bridge", "test-webhook",
			"--channel", "generic",
			"--secret-env", secretEnvName,
			"--from", "ops-lead",
			"--message", "hello generic",
			"-f", "json",
		)
		if err != nil {
			t.Fatalf("generic test-webhook err = %v (out=%s)", err, out)
		}
		if strings.Contains(out, secretVal) {
			t.Fatalf("raw signing secret leaked in output: %s", out)
		}

		var res map[string]any
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal generic output: %v", err)
		}
		if res["dry_run"] != true || res["channel"] != "generic" || res["secret_redacted"] != true || res["credentials_redacted"] != true {
			t.Fatalf("unexpected generic response: %+v", res)
		}

		headers := res["headers"].(map[string]any)
		bodyStr := res["body"].(string)
		tsStr := headers[probeHeaderZQKTimestamp].(string)
		if tsStr != "1735689600" {
			t.Fatalf("unexpected timestamp %q", tsStr)
		}

		mac := hmac.New(sha256.New, []byte(secretVal))
		_, _ = mac.Write([]byte(tsStr + "." + bodyStr))
		wantSig := probeSigPrefixSHA256 + hex.EncodeToString(mac.Sum(nil))
		if gotSig := headers[probeHeaderZQKSignature].(string); gotSig != wantSig {
			t.Fatalf("generic signature mismatch: got %q, want %q", gotSig, wantSig)
		}

		parsed, err := bridge.Parse("generic", []byte(bodyStr))
		if err != nil {
			t.Fatalf("bridge.Parse(generic) failed: %v", err)
		}
		if parsed.Text != "hello generic" || parsed.FromUser != "ops-lead" {
			t.Fatalf("unexpected parsed generic message: %+v", parsed)
		}
	})

	t.Run("slack dry-run and valid v0 HMAC-SHA256", func(t *testing.T) {
		out, err := executeFeedCommand(t, root, provider,
			"bridge", "test-webhook",
			"--channel", "slack",
			"--secret-env", secretEnvName,
			"--from", "U_OPERATOR",
			"--message", "hello slack",
			"-f", "json",
		)
		if err != nil {
			t.Fatalf("slack test-webhook err = %v (out=%s)", err, out)
		}
		if strings.Contains(out, secretVal) {
			t.Fatalf("raw signing secret leaked in slack output: %s", out)
		}

		var res map[string]any
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal slack output: %v", err)
		}
		headers := res["headers"].(map[string]any)
		bodyStr := res["body"].(string)
		tsStr := headers[probeHeaderSlackTimestamp].(string)

		mac := hmac.New(sha256.New, []byte(secretVal))
		_, _ = mac.Write([]byte("v0:" + tsStr + ":" + bodyStr))
		wantSig := "v0=" + hex.EncodeToString(mac.Sum(nil))
		if gotSig := headers[probeHeaderSlackSignature].(string); gotSig != wantSig {
			t.Fatalf("slack signature mismatch: got %q, want %q", gotSig, wantSig)
		}

		parsed, err := bridge.Parse("slack", []byte(bodyStr))
		if err != nil {
			t.Fatalf("bridge.Parse(slack) failed: %v", err)
		}
		if parsed.Text != "hello slack" || parsed.FromUser != "U_OPERATOR" {
			t.Fatalf("unexpected parsed slack message: %+v", parsed)
		}
	})

	t.Run("twilio dry-run with URL and valid HMAC-SHA1", func(t *testing.T) {
		probeURL := "https://bridge.example.com/webhooks/twilio"
		out, err := executeFeedCommand(t, root, provider,
			"bridge", "test-webhook",
			"--channel", "twilio",
			"--url", probeURL,
			"--dry-run",
			"--secret-env", secretEnvName,
			"--from", "+15550100",
			"--message", "hello twilio",
			"-f", "json",
		)
		if err != nil {
			t.Fatalf("twilio test-webhook err = %v (out=%s)", err, out)
		}
		if strings.Contains(out, secretVal) {
			t.Fatalf("raw signing secret leaked in twilio output: %s", out)
		}

		var res map[string]any
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal twilio output: %v", err)
		}
		if res["dry_run"] != true || res["channel"] != "twilio" {
			t.Fatalf("unexpected twilio response: %+v", res)
		}

		headers := res["headers"].(map[string]any)
		if headers[probeHeaderContentType] != probeContentTypeForm {
			t.Fatalf("unexpected twilio content-type: %v", headers[probeHeaderContentType])
		}
		bodyStr := res["body"].(string)
		vals, err := url.ParseQuery(bodyStr)
		if err != nil {
			t.Fatalf("parse twilio form body: %v", err)
		}
		if vals.Get("Body") != "hello twilio" || vals.Get("From") != "+15550100" {
			t.Fatalf("unexpected twilio form values: %+v", vals)
		}

		canonical := probeURL + "Body" + vals.Get("Body") + "From" + vals.Get("From") + "MessageSid" + vals.Get("MessageSid")
		mac := hmac.New(sha1.New, []byte(secretVal)) //nolint:gosec // Twilio HMAC-SHA1 verification
		_, _ = mac.Write([]byte(canonical))
		wantSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if gotSig := headers[probeHeaderTwilioSignature].(string); gotSig != wantSig {
			t.Fatalf("twilio signature mismatch: got %q, want %q", gotSig, wantSig)
		}
	})

	t.Run("table format output works", func(t *testing.T) {
		tableOut, err := executeFeedCommand(t, root, provider,
			"bridge", "test-webhook",
			"--secret-env", secretEnvName,
			"-f", "table",
		)
		if err != nil {
			t.Fatalf("table output err = %v", err)
		}
		if strings.TrimSpace(tableOut) == "" {
			t.Fatal("expected non-empty table output")
		}
		if strings.Contains(tableOut, secretVal) {
			t.Fatalf("raw secret leaked in table output: %s", tableOut)
		}
	})
}

func TestFeedBridgeTestWebhook_LiveHTTPPostAndRedaction(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	fixedTime := time.Unix(1735689650, 0).UTC()
	withFrozenBridgeProbeTime(t, fixedTime)

	const secretEnvName = "ZQK_TEST_LIVE_PROBE_SECRET"
	const secretVal = "synthetic-live-secret-abc123"
	t.Setenv(secretEnvName, secretVal)

	var gotMethod string
	var gotSig string
	var gotTS string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotSig = r.Header.Get(probeHeaderZQKSignature)
		gotTS = r.Header.Get(probeHeaderZQKTimestamp)
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("accepted Bearer synthetic-upstream-token-777 " + secretVal))
	}))
	defer srv.Close()

	// Include a secret query param in URL to verify URL redaction in CLI output.
	targetURL := srv.URL + "/webhooks/generic?token=synthetic-query-secret-999"
	out, err := executeFeedCommand(t, root, provider,
		"bridge", "test-webhook",
		"--channel", "generic",
		"--url", targetURL,
		"--secret-env", secretEnvName,
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("live probe err = %v (out=%s)", err, out)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("expected POST, got %q", gotMethod)
	}
	mac := hmac.New(sha256.New, []byte(secretVal))
	_, _ = mac.Write([]byte(gotTS + "." + string(gotBody)))
	wantSig := probeSigPrefixSHA256 + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("server received invalid signature: got %q, want %q", gotSig, wantSig)
	}

	// Verify strict secret redaction across output, URL, and echoed response body.
	for _, sensitive := range []string{secretVal, "synthetic-upstream-token-777", "synthetic-query-secret-999"} {
		if strings.Contains(out, sensitive) {
			t.Fatalf("sensitive material %q leaked in live probe output: %s", sensitive, out)
		}
	}

	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal live probe output: %v", err)
	}
	if res["dry_run"] != false || res["http_status"] != float64(http.StatusAccepted) || res["ok"] != true {
		t.Fatalf("unexpected live probe result: %+v", res)
	}
	if _, hasLatency := res["latency_ms"]; !hasLatency {
		t.Fatalf("expected latency_ms in live probe output: %+v", res)
	}

	// Non-2xx status reports ok=false without crashing.
	rejectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid signature"))
	}))
	defer rejectSrv.Close()

	out, err = executeFeedCommand(t, root, provider,
		"bridge", "test-webhook",
		"--channel", "generic",
		"--url", rejectSrv.URL,
		"--secret-env", secretEnvName,
		"-f", "json",
	)
	if err != nil {
		t.Fatalf("non-2xx live probe err = %v", err)
	}
	res = map[string]any{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal non-2xx output: %v", err)
	}
	if res["http_status"] != float64(http.StatusUnauthorized) || res["ok"] != false {
		t.Fatalf("expected ok=false for 401 response, got: %+v", res)
	}

	// Closed server fails closed and redacts secret material from error messages.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	closedURL := closedSrv.URL + "/hook?token=" + secretVal
	closedSrv.Close()
	_, err = executeFeedCommand(t, root, provider,
		"bridge", "test-webhook",
		"--channel", "generic",
		"--url", closedURL,
		"--secret-env", secretEnvName,
		"-f", "json",
	)
	if err == nil {
		t.Fatal("expected connection error against closed server")
	}
	if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("raw secret leaked in connection error: %v", err)
	}
}

func TestFeedBridgeTestWebhook_FailClosedValidation(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	const secretEnvName = "ZQK_TEST_FAILCLOSED_SECRET"
	t.Setenv(secretEnvName, "synthetic-failclosed-secret-123")

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "unsupported channel",
			args: []string{"bridge", "test-webhook", "--channel", "discord", "--secret-env", secretEnvName},
		},
		{
			name: "missing secret-env flag",
			args: []string{"bridge", "test-webhook", "--channel", "generic"},
		},
		{
			name: "unset secret env var",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", "ZQK_DEFINITELY_UNSET_SECRET_999"},
		},
		{
			name: "invalid url scheme ftp",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", secretEnvName, "--url", "ftp://example.com/hook"},
		},
		{
			name: "invalid url scheme file",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", secretEnvName, "--url", "file:///etc/passwd"},
		},
		{
			name: "url missing host",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", secretEnvName, "--url", "https:///no-host"},
		},
		{
			name: "url with NUL byte",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", secretEnvName, "--url", "https://example.com/\x00bad"},
		},
		{
			name: "malformed url parse error",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", secretEnvName, "--url", "http://[::1]:badport"},
		},
		{
			name: "empty url with explicit dry-run=false",
			args: []string{"bridge", "test-webhook", "--channel", "generic", "--secret-env", secretEnvName, "--dry-run=false"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := executeFeedCommand(t, root, provider, tc.args...); err == nil {
				t.Fatalf("expected fail-closed error for %s, got nil", tc.name)
			}
		})
	}

	if _, err := buildSignedWebhookProbe("unsupported", "", "secret", "op", "hi", time.Now()); err == nil {
		t.Fatal("expected error for unsupported channel in buildSignedWebhookProbe")
	}
	merged := mergeUniqueBridgeChannels([]bridge.Channel{"", "Slack", "generic"}, []bridge.Channel{"slack", "teams"})
	if len(merged) != 3 || merged[0] != "generic" || merged[1] != "slack" || merged[2] != "teams" {
		t.Fatalf("unexpected merged channels: %v", merged)
	}
}

func TestFeedDoctor_BridgeHealthHealthyPopulatedAndDegraded(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	reg := bridge.NewEgressRegistry()
	if err := reg.Register(&testCLIEgressAdapter{ch: bridge.ChannelSlack}); err != nil {
		t.Fatalf("register egress: %v", err)
	}
	withIsolatedBridgeEgressRegistry(t, reg)

	// 1. Default missing DLQ -> bridge_health healthy with depth 0.
	out, err := executeFeedCommand(t, root, provider, "doctor", "-f", "json")
	if err != nil {
		t.Fatalf("feed doctor healthy err = %v (out=%s)", err, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal doctor JSON: %v", err)
	}
	bh, ok := res["bridge_health"].(map[string]any)
	if !ok {
		t.Fatalf("expected bridge_health object in doctor output: %+v", res)
	}
	if bh["status"] != bridgeStatusHealthy || bh["healthy"] != true || bh["dlq_depth"] != float64(0) || bh["credentials_redacted"] != true {
		t.Fatalf("unexpected healthy bridge_health: %+v", bh)
	}
	channels, ok := bh["registered_channels"].([]any)
	if !ok || len(channels) == 0 {
		t.Fatalf("expected non-empty registered_channels, got: %+v", bh)
	}

	// 2. Populated default DLQ -> bridge_health reports exact dlq_depth and works in table output.
	dlqPath := bridge.DefaultDLQPath(root)
	seed := []bridge.DeadLetterEntry{
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelSlack,
			Attempts:       2,
			Error:          "503",
			Message:        bridge.EgressMessage{EventID: "EVT-DOC-1", Channel: bridge.ChannelSlack, Summary: "one"},
		},
		{
			DeadLetteredAt: time.Now().UTC(),
			Channel:        bridge.ChannelTeams,
			Attempts:       1,
			Error:          "timeout",
			Message:        bridge.EgressMessage{EventID: "EVT-DOC-2", Channel: bridge.ChannelTeams, Summary: "two"},
		},
	}
	if err := bridge.WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("seed default DLQ: %v", err)
	}

	out, err = executeFeedCommand(t, root, provider, "doctor", "-f", "json")
	if err != nil {
		t.Fatalf("feed doctor populated DLQ err = %v", err)
	}
	res = map[string]any{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal populated doctor JSON: %v", err)
	}
	bh = res["bridge_health"].(map[string]any)
	if bh["status"] != bridgeStatusHealthy || bh["dlq_depth"] != float64(2) || bh["dlq_exists"] != true {
		t.Fatalf("unexpected populated bridge_health: %+v", bh)
	}

	tableOut, err := executeFeedCommand(t, root, provider, "doctor", "-f", "table")
	if err != nil {
		t.Fatalf("feed doctor table err = %v", err)
	}
	if strings.TrimSpace(tableOut) == "" {
		t.Fatal("expected non-empty doctor table output")
	}

	// 3. Malformed default DLQ -> bridge_health degraded + issue surfaced + redacted.
	if err := fileutil.WriteDurableSecureFile(dlqPath, []byte("{malformed-json-Bearer synthetic-dlq-secret-888\n")); err != nil {
		t.Fatalf("write corrupt default DLQ: %v", err)
	}
	out, err = executeFeedCommand(t, root, provider, "doctor", "-f", "json")
	if err != nil {
		t.Fatalf("feed doctor corrupt DLQ err = %v", err)
	}
	if strings.Contains(out, "synthetic-dlq-secret-888") {
		t.Fatalf("secret leaked in doctor corrupt DLQ output: %s", out)
	}
	res = map[string]any{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal corrupt doctor JSON: %v", err)
	}
	bh = res["bridge_health"].(map[string]any)
	if bh["status"] != bridgeStatusDegraded || bh["healthy"] != false || bh["dlq_error"] == nil {
		t.Fatalf("expected degraded bridge_health on malformed DLQ: %+v", bh)
	}
	issues, ok := res["issues"].([]any)
	if !ok || len(issues) == 0 {
		t.Fatalf("expected bridge_dlq_degraded issue in doctor output: %+v", res)
	}
	var foundBridgeIssue bool
	for _, raw := range issues {
		if s, ok := raw.(string); ok && strings.HasPrefix(s, "bridge_dlq_degraded:") {
			foundBridgeIssue = true
		}
	}
	if !foundBridgeIssue {
		t.Fatalf("expected bridge_dlq_degraded issue in %v", issues)
	}
}
