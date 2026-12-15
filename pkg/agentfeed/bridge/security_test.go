package bridge

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Matches Twilio webhook signing spec in test vector generation.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func testFixedNow() time.Time {
	return time.Date(2026, time.December, 14, 17, 0, 0, 0, time.UTC)
}

func signGenericTest(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(body)
	return genericSignaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

func signSlackTest(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(slackSignatureVersion + ":" + ts + ":"))
	_, _ = mac.Write(body)
	return slackSignaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

func signTwilioTest(authToken, fullURL string, params url.Values) string {
	payload := buildTwilioSigningPayload(fullURL, params)
	mac := hmac.New(sha1.New, []byte(authToken))
	_, _ = mac.Write(payload)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestConstantTimeEqualMAC_FailClosed(t *testing.T) {
	t.Parallel()
	if ConstantTimeEqualMAC(nil, nil) {
		t.Fatal("expected false for nil MACs")
	}
	if ConstantTimeEqualMAC([]byte{}, []byte{}) {
		t.Fatal("expected false for empty MACs")
	}
	if ConstantTimeEqualMAC([]byte("abc"), []byte("abd")) {
		t.Fatal("expected false for mismatched MACs")
	}
	if !ConstantTimeEqualMAC([]byte("abc"), []byte("abc")) {
		t.Fatal("expected true for identical MACs")
	}
}

func TestReplayWindowValidator(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	validator := ReplayWindowValidator{
		Window: DefaultReplayWindow,
		Now:    func() time.Time { return now },
	}

	validTS := strconv.FormatInt(now.Add(-2*time.Minute).Unix(), 10)
	if err := validator.ValidateUnixSeconds(validTS); err != nil {
		t.Fatalf("expected valid timestamp within window, got: %v", err)
	}

	expiredTS := strconv.FormatInt(now.Add(-DefaultReplayWindow-time.Second).Unix(), 10)
	if err := validator.ValidateUnixSeconds(expiredTS); !errors.Is(err, ErrReplayWindowExpired) {
		t.Fatalf("expected ErrReplayWindowExpired for expired timestamp, got: %v", err)
	}

	futureTS := strconv.FormatInt(now.Add(DefaultReplayWindow+time.Second).Unix(), 10)
	if err := validator.ValidateUnixSeconds(futureTS); !errors.Is(err, ErrReplayWindowExpired) {
		t.Fatalf("expected ErrReplayWindowExpired for future-skewed timestamp, got: %v", err)
	}

	if err := validator.ValidateUnixSeconds(""); !errors.Is(err, ErrMissingTimestamp) {
		t.Fatalf("expected ErrMissingTimestamp, got: %v", err)
	}
	if err := validator.ValidateUnixSeconds("not-a-number"); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("expected ErrInvalidTimestamp, got: %v", err)
	}
	if err := validator.ValidateUnixSeconds("0"); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("expected ErrInvalidTimestamp for zero timestamp, got: %v", err)
	}

	// Default window & default clock path
	defaultValidator := ReplayWindowValidator{}
	nowTS := strconv.FormatInt(time.Now().Unix(), 10)
	if err := defaultValidator.ValidateUnixSeconds(nowTS); err != nil {
		t.Fatalf("expected current timestamp to pass default validator, got: %v", err)
	}
}

func TestGenericHMACVerifier(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	secret := "zqk-generic-secret-001"
	body := []byte(`{"text":"ship release","channel":"generic"}`)
	ts := strconv.FormatInt(now.Unix(), 10)

	verifier := NewGenericHMACVerifier(secret, ReplayWindowValidator{
		Window: DefaultReplayWindow,
		Now:    func() time.Time { return now },
	})
	if verifier.Channel() != ChannelGeneric {
		t.Fatalf("expected ChannelGeneric, got %q", verifier.Channel())
	}

	headers := http.Header{}
	headers.Set(HeaderZQKTimestamp, ts)
	headers.Set(HeaderZQKSignature, signGenericTest(secret, ts, body))

	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelGeneric,
		Headers: headers,
		Body:    body,
	}); err != nil {
		t.Fatalf("expected valid generic webhook signature, got: %v", err)
	}

	// Tampered body
	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelGeneric,
		Headers: headers,
		Body:    []byte(`{"text":"tampered","channel":"generic"}`),
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered body, got: %v", err)
	}

	// Wrong secret
	wrongSecretHeaders := http.Header{}
	wrongSecretHeaders.Set(HeaderZQKTimestamp, ts)
	wrongSecretHeaders.Set(HeaderZQKSignature, signGenericTest("wrong-secret", ts, body))
	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelGeneric,
		Headers: wrongSecretHeaders,
		Body:    body,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong secret, got: %v", err)
	}

	// Missing signature header
	missingSigHeaders := http.Header{}
	missingSigHeaders.Set(HeaderZQKTimestamp, ts)
	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelGeneric,
		Headers: missingSigHeaders,
		Body:    body,
	}); !errors.Is(err, ErrMissingSignature) {
		t.Fatalf("expected ErrMissingSignature, got: %v", err)
	}

	// Bad prefix & bad hex
	badPrefixHeaders := http.Header{}
	badPrefixHeaders.Set(HeaderZQKTimestamp, ts)
	badPrefixHeaders.Set(HeaderZQKSignature, "md5=deadbeef")
	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelGeneric,
		Headers: badPrefixHeaders,
		Body:    body,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad prefix, got: %v", err)
	}

	badHexHeaders := http.Header{}
	badHexHeaders.Set(HeaderZQKTimestamp, ts)
	badHexHeaders.Set(HeaderZQKSignature, "sha256=not-hex!!")
	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelGeneric,
		Headers: badHexHeaders,
		Body:    body,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad hex, got: %v", err)
	}

	// Empty secret fail-closed
	emptySecretVerifier := NewGenericHMACVerifier("   ", ReplayWindowValidator{Now: func() time.Time { return now }})
	if err := emptySecretVerifier.Verify(WebhookVerifyInput{Headers: headers, Body: body}); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret, got: %v", err)
	}
}

func TestSlackSignatureVerifier(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	secret := "slack-signing-secret-xyz"
	body := []byte(`{"event":{"user":"U012AB3CD","text":"approve deploy"}}`)
	ts := strconv.FormatInt(now.Add(-1*time.Minute).Unix(), 10)

	verifier := NewSlackSignatureVerifier(secret, ReplayWindowValidator{
		Window: DefaultReplayWindow,
		Now:    func() time.Time { return now },
	})
	if verifier.Channel() != ChannelSlack {
		t.Fatalf("expected ChannelSlack, got %q", verifier.Channel())
	}

	headers := http.Header{}
	headers.Set(HeaderSlackTimestamp, ts)
	headers.Set(HeaderSlackSignature, signSlackTest(secret, ts, body))

	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelSlack,
		Headers: headers,
		Body:    body,
	}); err != nil {
		t.Fatalf("expected valid Slack signature, got: %v", err)
	}

	// Expired replay window (>5m)
	expiredTS := strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10)
	expiredHeaders := http.Header{}
	expiredHeaders.Set(HeaderSlackTimestamp, expiredTS)
	expiredHeaders.Set(HeaderSlackSignature, signSlackTest(secret, expiredTS, body))
	if err := verifier.Verify(WebhookVerifyInput{
		Channel: ChannelSlack,
		Headers: expiredHeaders,
		Body:    body,
	}); !errors.Is(err, ErrReplayWindowExpired) {
		t.Fatalf("expected ErrReplayWindowExpired, got: %v", err)
	}

	// Empty secret fail-closed
	emptyVerifier := NewSlackSignatureVerifier("", ReplayWindowValidator{Now: func() time.Time { return now }})
	if err := emptyVerifier.Verify(WebhookVerifyInput{Headers: headers, Body: body}); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret, got: %v", err)
	}
}

func TestTwilioSignatureVerifier(t *testing.T) {
	t.Parallel()
	authToken := "twilio-auth-token-12345"
	fullURL := "https://bridge.example.com/webhooks/twilio/sms"
	// Unsorted keys to verify canonical alphabetical sorting.
	params := url.Values{
		"To":         {"+14155550100"},
		"From":       {"+14155550199"},
		"Body":       {"status check"},
		"MessageSid": {"SM0001"},
	}
	verifier := NewTwilioSignatureVerifier(authToken)
	if verifier.Channel() != ChannelSMS {
		t.Fatalf("expected ChannelSMS, got %q", verifier.Channel())
	}

	headers := http.Header{}
	headers.Set(HeaderTwilioSignature, signTwilioTest(authToken, fullURL, params))

	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    headers,
		RequestURL: fullURL,
		FormParams: params,
	}); err != nil {
		t.Fatalf("expected valid Twilio signature with FormParams, got: %v", err)
	}

	// Form-encoded Body fallback when FormParams is nil
	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    headers,
		RequestURL: fullURL,
		Body:       []byte(params.Encode()),
	}); err != nil {
		t.Fatalf("expected valid Twilio signature from form Body, got: %v", err)
	}

	// Empty params (URL-only signature)
	urlOnlyHeaders := http.Header{}
	urlOnlyHeaders.Set(HeaderTwilioSignature, signTwilioTest(authToken, fullURL, nil))
	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    urlOnlyHeaders,
		RequestURL: fullURL,
	}); err != nil {
		t.Fatalf("expected valid Twilio URL-only signature, got: %v", err)
	}

	// Tampered parameter value
	tampered := url.Values{
		"To":         {"+14155550100"},
		"From":       {"+14155550199"},
		"Body":       {"drop database"},
		"MessageSid": {"SM0001"},
	}
	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    headers,
		RequestURL: fullURL,
		FormParams: tampered,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered Twilio params, got: %v", err)
	}

	// Invalid base64 signature
	badB64Headers := http.Header{}
	badB64Headers.Set(HeaderTwilioSignature, "%%%not-base64%%%")
	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    badB64Headers,
		RequestURL: fullURL,
		FormParams: params,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for malformed base64, got: %v", err)
	}

	// Missing signature header
	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		RequestURL: fullURL,
		FormParams: params,
	}); !errors.Is(err, ErrMissingSignature) {
		t.Fatalf("expected ErrMissingSignature, got: %v", err)
	}

	// Missing RequestURL
	if err := verifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    headers,
		FormParams: params,
	}); !errors.Is(err, ErrMissingRequestURL) {
		t.Fatalf("expected ErrMissingRequestURL, got: %v", err)
	}

	// Empty auth token fail-closed
	emptyVerifier := NewTwilioSignatureVerifier("")
	if err := emptyVerifier.Verify(WebhookVerifyInput{
		Channel:    ChannelSMS,
		Headers:    headers,
		RequestURL: fullURL,
		FormParams: params,
	}); !errors.Is(err, ErrMissingSecret) {
		t.Fatalf("expected ErrMissingSecret, got: %v", err)
	}
}

func TestSenderAllowlist_NormalizationAndFailClosed(t *testing.T) {
	t.Parallel()
	allowlist := NewSenderAllowlist()

	// SMS phone normalization
	smsBinding := IdentityBinding{
		AccountID:  "ACC-OPERATOR-001",
		PersonaRef: "PER-OPERATOR-PRINCIPAL",
		AgentID:    "tpm",
	}
	if err := allowlist.Allow(ChannelSMS, "+1 (415) 555-0199", smsBinding); err != nil {
		t.Fatalf("Allow SMS failed: %v", err)
	}
	gotSMS, err := allowlist.Resolve(ChannelSMS, "+14155550199")
	if err != nil {
		t.Fatalf("Resolve normalized SMS failed: %v", err)
	}
	if gotSMS != smsBinding {
		t.Fatalf("unexpected SMS binding: %+v", gotSMS)
	}

	// Exact case-sensitive Slack / Telegram IDs
	slackBinding := IdentityBinding{
		AccountID:  "ACC-ENG-002",
		PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
	}
	if err := allowlist.Allow(ChannelSlack, "U012AB3CD", slackBinding); err != nil {
		t.Fatalf("Allow Slack failed: %v", err)
	}
	if _, err := allowlist.Resolve(ChannelSlack, "u012ab3cd"); !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("expected case-sensitive rejection for Slack sender, got: %v", err)
	}
	gotSlack, err := allowlist.Resolve(ChannelSlack, "U012AB3CD")
	if err != nil || gotSlack != slackBinding {
		t.Fatalf("expected exact Slack binding, got %+v err=%v", gotSlack, err)
	}

	// Reject wildcards and malformed bindings
	if err := allowlist.Allow(ChannelSlack, "*", slackBinding); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("expected ErrInvalidBinding for wildcard sender, got: %v", err)
	}
	if err := allowlist.Allow(ChannelSlack, "U999", IdentityBinding{AccountID: "USER-123"}); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("expected ErrInvalidBinding for non-ACC account id, got: %v", err)
	}
	if err := allowlist.Allow("", "U999", slackBinding); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("expected ErrInvalidBinding for empty channel, got: %v", err)
	}
	if err := allowlist.Allow(ChannelSMS, "abc-not-a-phone", smsBinding); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("expected ErrInvalidBinding for invalid phone, got: %v", err)
	}

	// Revoke fails closed
	allowlist.Revoke(ChannelSlack, "U012AB3CD")
	if _, err := allowlist.Resolve(ChannelSlack, "U012AB3CD"); !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("expected ErrSenderNotAllowed after revoke, got: %v", err)
	}

	// Nil allowlist fail-closed
	var nilAllowlist *SenderAllowlist
	if _, err := nilAllowlist.Resolve(ChannelSlack, "U012AB3CD"); !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("expected ErrSenderNotAllowed on nil allowlist, got: %v", err)
	}
	if err := nilAllowlist.Allow(ChannelSlack, "U012AB3CD", slackBinding); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("expected ErrInvalidBinding on nil allowlist, got: %v", err)
	}
}

func TestSecurityGate_AuthorizeEndToEnd(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	slackSecret := "slack-gate-secret"
	twilioToken := "twilio-gate-token"

	allowlist := NewSenderAllowlist()
	expectedSlack := IdentityBinding{
		AccountID:  "ACC-SLACK-01",
		PersonaRef: "PER-TPM-01",
		AgentID:    "tpm",
	}
	expectedSMS := IdentityBinding{
		AccountID:  "ACC-SMS-01",
		PersonaRef: "PER-ONCALL-01",
		AgentID:    "oncall",
	}
	if err := allowlist.Allow(ChannelSlack, "U100", expectedSlack); err != nil {
		t.Fatal(err)
	}
	if err := allowlist.Allow(ChannelSMS, "+14155550199", expectedSMS); err != nil {
		t.Fatal(err)
	}

	gate, err := NewSecurityGate(
		allowlist,
		NewSlackSignatureVerifier(slackSecret, ReplayWindowValidator{Now: func() time.Time { return now }}),
		NewTwilioSignatureVerifier(twilioToken),
	)
	if err != nil {
		t.Fatalf("NewSecurityGate failed: %v", err)
	}

	// Valid Slack request from allowlisted sender
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"text":"go"}`)
	slackHeaders := http.Header{}
	slackHeaders.Set(HeaderSlackTimestamp, ts)
	slackHeaders.Set(HeaderSlackSignature, signSlackTest(slackSecret, ts, body))

	binding, err := gate.Authorize(WebhookVerifyInput{
		Channel:  ChannelSlack,
		Headers:  slackHeaders,
		Body:     body,
		SenderID: "U100",
	})
	if err != nil {
		t.Fatalf("Authorize valid Slack failed: %v", err)
	}
	if binding != expectedSlack {
		t.Fatalf("unexpected Slack binding: %+v", binding)
	}

	// Valid signature but unallowlisted sender -> rejected fail-closed
	if _, err := gate.Authorize(WebhookVerifyInput{
		Channel:  ChannelSlack,
		Headers:  slackHeaders,
		Body:     body,
		SenderID: "U999-UNTRUSTED",
	}); !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("expected ErrSenderNotAllowed, got: %v", err)
	}

	// Unconfigured channel -> rejected fail-closed
	if _, err := gate.Authorize(WebhookVerifyInput{
		Channel:  ChannelTelegram,
		SenderID: "42",
	}); !errors.Is(err, ErrVerifierNotConfigured) {
		t.Fatalf("expected ErrVerifierNotConfigured, got: %v", err)
	}

	// Nil allowlist rejected by constructor
	if _, err := NewSecurityGate(nil); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("expected ErrInvalidBinding for nil allowlist, got: %v", err)
	}

	// Nil gate fails closed
	var nilGate *SecurityGate
	if _, err := nilGate.Authorize(WebhookVerifyInput{Channel: ChannelSlack}); !errors.Is(err, ErrVerifierNotConfigured) {
		t.Fatalf("expected ErrVerifierNotConfigured on nil gate, got: %v", err)
	}
}

func TestSecurityGate_ConcurrentAccess(t *testing.T) {
	t.Parallel()
	now := testFixedNow()
	secret := "concurrent-secret"
	allowlist := NewSenderAllowlist()
	verifier := NewGenericHMACVerifier(secret, ReplayWindowValidator{Now: func() time.Time { return now }})
	gate, err := NewSecurityGate(allowlist, verifier)
	if err != nil {
		t.Fatal(err)
	}

	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"text":"ping"}`)
	headers := http.Header{}
	headers.Set(HeaderZQKTimestamp, ts)
	headers.Set(HeaderZQKSignature, signGenericTest(secret, ts, body))

	const workers = 16
	const iterations = 40
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		workerID := i
		goroutinelabels.NewGoroutine("bridge-security-concurrent-test", "exercise concurrent allowlist and security gate access").StartSimple(func() {
			defer wg.Done()
			sender := fmt.Sprintf("user-%d", workerID)
			binding := IdentityBinding{
				AccountID:  fmt.Sprintf("ACC-CONC-%02d", workerID),
				PersonaRef: "PER-CONC",
			}
			for j := 0; j < iterations; j++ {
				if err := allowlist.Allow(ChannelGeneric, sender, binding); err != nil {
					t.Errorf("Allow failed: %v", err)
					return
				}
				got, err := gate.Authorize(WebhookVerifyInput{
					Channel:  ChannelGeneric,
					Headers:  headers,
					Body:     body,
					SenderID: sender,
				})
				if err != nil {
					t.Errorf("Authorize failed: %v", err)
					return
				}
				if got.AccountID != binding.AccountID {
					t.Errorf("account mismatch: got %q want %q", got.AccountID, binding.AccountID)
					return
				}
				if j%5 == 0 {
					allowlist.Revoke(ChannelGeneric, sender)
				}
			}
		})
	}
	wg.Wait()
}

func TestSecurityGate_ListChannels(t *testing.T) {
	t.Parallel()

	var nilGate *SecurityGate
	if got := nilGate.ListChannels(); got != nil {
		t.Fatalf("nil gate ListChannels: expected nil, got %v", got)
	}

	gate, err := NewSecurityGate(
		NewSenderAllowlist(),
		NewTwilioSignatureVerifier("twilio-secret"),
		NewGenericHMACVerifier("generic-secret", ReplayWindowValidator{}),
		NewSlackSignatureVerifier("slack-secret", ReplayWindowValidator{}),
	)
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}
	got := gate.ListChannels()
	want := []Channel{ChannelGeneric, ChannelSlack, ChannelSMS}
	if len(got) != len(want) {
		t.Fatalf("ListChannels len=%d, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ListChannels[%d]=%q, want %q", i, got[i], want[i])
		}
	}
}
