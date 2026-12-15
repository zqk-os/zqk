package bridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func signTeamsTestHeader(t *testing.T, secretBase64 string, body []byte) string {
	t.Helper()
	secretBytes, err := base64.StdEncoding.DecodeString(secretBase64)
	if err != nil {
		t.Fatalf("decode test secret: %v", err)
	}
	mac := hmac.New(sha256.New, secretBytes)
	_, _ = mac.Write(body)
	return teamsHMACPrefix + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestVerifyTeamsHMAC_ValidAndAdversarialCases(t *testing.T) {
	t.Parallel()

	secretRaw := []byte("super-secret-teams-signing-key-32b!")
	secretB64 := base64.StdEncoding.EncodeToString(secretRaw)
	otherSecretB64 := base64.StdEncoding.EncodeToString([]byte("different-teams-signing-key-32b!!"))
	body := []byte(`{"type":"message","id":"msg-1","text":"deploy staging","from":{"id":"29:user-1","name":"Alice"}}`)
	validHeader := signTeamsTestHeader(t, secretB64, body)

	tests := []struct {
		name       string
		secret     string
		authHeader string
		body       []byte
		wantErr    error
	}{
		{
			name:       "valid signature",
			secret:     secretB64,
			authHeader: validHeader,
			body:       body,
			wantErr:    nil,
		},
		{
			name:       "tampered body fails closed",
			secret:     secretB64,
			authHeader: validHeader,
			body:       []byte(`{"type":"message","id":"msg-1","text":"deploy prod"}`),
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "wrong secret fails closed",
			secret:     otherSecretB64,
			authHeader: validHeader,
			body:       body,
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "missing secret fails closed",
			secret:     "   ",
			authHeader: validHeader,
			body:       body,
			wantErr:    ErrMissingSecret,
		},
		{
			name:       "invalid base64 secret fails closed",
			secret:     "!!!not-valid-base64!!!",
			authHeader: validHeader,
			body:       body,
			wantErr:    ErrMissingSecret,
		},
		{
			name:       "empty body fails closed",
			secret:     secretB64,
			authHeader: validHeader,
			body:       nil,
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "missing authorization header fails closed",
			secret:     secretB64,
			authHeader: "",
			body:       body,
			wantErr:    ErrMissingSignature,
		},
		{
			name:       "missing HMAC prefix fails closed",
			secret:     secretB64,
			authHeader: strings.TrimPrefix(validHeader, teamsHMACPrefix),
			body:       body,
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "bearer prefix rejected",
			secret:     secretB64,
			authHeader: "Bearer " + strings.TrimPrefix(validHeader, teamsHMACPrefix),
			body:       body,
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "empty digest after HMAC prefix fails closed",
			secret:     secretB64,
			authHeader: "HMAC    ",
			body:       body,
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "invalid base64 digest fails closed",
			secret:     secretB64,
			authHeader: "HMAC %%%not-base64%%%",
			body:       body,
			wantErr:    ErrInvalidSignature,
		},
		{
			name:       "truncated digest fails closed",
			secret:     secretB64,
			authHeader: "HMAC " + base64.StdEncoding.EncodeToString([]byte("short")),
			body:       body,
			wantErr:    ErrInvalidSignature,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := VerifyTeamsHMAC(tc.secret, tc.authHeader, tc.body)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("expected nil error, got %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error wrapping %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestTeamsSignatureVerifier_AndSecurityGate(t *testing.T) {
	t.Parallel()

	secretB64 := base64.StdEncoding.EncodeToString([]byte("teams-gate-secret-material"))
	body := []byte(`{"type":"message","id":"m-42","text":"status","from":{"id":"29:alice","name":"Alice"}}`)
	validAuth := signTeamsTestHeader(t, secretB64, body)

	allowlist := NewSenderAllowlist()
	if err := allowlist.Allow(ChannelTeams, "29:alice", IdentityBinding{
		AccountID:  "ACC-OPS-1",
		PersonaRef: "PER-OPERATOR",
		AgentID:    "agent-tpm",
	}); err != nil {
		t.Fatalf("allowlist.Allow failed: %v", err)
	}

	gate, err := NewSecurityGate(allowlist)
	if err != nil {
		t.Fatalf("NewSecurityGate failed: %v", err)
	}
	if err := gate.RegisterTeamsVerifier(secretB64); err != nil {
		t.Fatalf("RegisterTeamsVerifier failed: %v", err)
	}

	headers := http.Header{}
	headers.Set(HeaderTeamsAuthorization, validAuth)

	binding, err := gate.VerifyTeamsRequest(headers, body, "29:alice")
	if err != nil {
		t.Fatalf("VerifyTeamsRequest failed: %v", err)
	}
	if binding.AccountID != "ACC-OPS-1" || binding.AgentID != "agent-tpm" {
		t.Fatalf("unexpected identity binding: %+v", binding)
	}

	// Valid HMAC but unallowlisted sender must fail closed.
	if _, err := gate.VerifyTeamsRequest(headers, body, "29:mallory"); !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("expected ErrSenderNotAllowed, got %v", err)
	}

	// Invalid HMAC with allowlisted sender must fail closed.
	badHeaders := http.Header{}
	badHeaders.Set(HeaderTeamsAuthorization, "HMAC "+base64.StdEncoding.EncodeToString([]byte("bad-mac-bytes-0123456789abcdef01")))
	if _, err := gate.VerifyTeamsRequest(badHeaders, body, "29:alice"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Nil receiver guards.
	var nilVerifier *TeamsSignatureVerifier
	if err := nilVerifier.Verify(WebhookVerifyInput{}); !errors.Is(err, ErrVerifierNotConfigured) {
		t.Fatalf("expected ErrVerifierNotConfigured for nil verifier, got %v", err)
	}
	var nilGate *SecurityGate
	if err := nilGate.RegisterTeamsVerifier(secretB64); !errors.Is(err, ErrVerifierNotConfigured) {
		t.Fatalf("expected ErrVerifierNotConfigured for nil gate, got %v", err)
	}

	// Concurrent verification under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("teams-verify-worker", "concurrent teams HMAC verification").StartSimple(func() {
			defer wg.Done()
			got, verifyErr := gate.VerifyTeamsRequest(headers, body, "29:alice")
			if verifyErr != nil || got.AccountID != "ACC-OPS-1" {
				t.Errorf("concurrent VerifyTeamsRequest failed: binding=%+v err=%v", got, verifyErr)
			}
		})
	}
	wg.Wait()
}

func TestNewTeamsEgressAdapter_Validation(t *testing.T) {
	t.Parallel()

	invalidURLs := []string{
		"",
		"   ",
		"://missing-scheme",
		"ftp://example.com/webhook",
		"javascript:alert(1)",
		"https:///no-host",
	}
	for _, raw := range invalidURLs {
		if _, err := NewTeamsEgressAdapter(TeamsEgressConfig{WebhookURL: raw}); err == nil {
			t.Fatalf("expected error for invalid webhook URL %q", raw)
		}
	}

	adapter, err := NewTeamsEgressAdapter(TeamsEgressConfig{
		WebhookURL:   "https://outlook.office.com/webhook/secret-token-xyz",
		MaxBodyRunes: MaxTeamsCardRunes + 5000,
	})
	if err != nil {
		t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
	}
	if adapter.Channel() != ChannelTeams {
		t.Fatalf("expected ChannelTeams, got %q", adapter.Channel())
	}
	if adapter.maxBodyRunes != MaxTeamsCardRunes {
		t.Fatalf("expected maxBodyRunes capped at %d, got %d", MaxTeamsCardRunes, adapter.maxBodyRunes)
	}
	if adapter.httpClient == nil || adapter.httpClient.Timeout != DefaultTeamsHTTPTimeout {
		t.Fatalf("expected default bounded HTTP timeout %s, got %+v", DefaultTeamsHTTPTimeout, adapter.httpClient)
	}
}

func TestTeamsEgressAdapter_SendAdaptiveCardSuccess(t *testing.T) {
	t.Parallel()

	var (
		gotMethod      string
		gotContentType string
		gotEnvelope    teamsWebhookEnvelope
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotContentType = r.Header.Get(headerContentType)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusInternalServerError)
			return
		}
		if err := json.Unmarshal(raw, &gotEnvelope); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	adapter, err := NewTeamsEgressAdapter(TeamsEgressConfig{
		WebhookURL: srv.URL + "/workflows/abc/invoke?sig=top-secret-sig",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
	}

	// Verify compatibility with EgressRegistry.
	reg := NewEgressRegistry()
	if err := reg.Register(adapter); err != nil {
		t.Fatalf("reg.Register failed: %v", err)
	}
	lookedUp, err := reg.Lookup(ChannelTeams)
	if err != nil {
		t.Fatalf("reg.Lookup failed: %v", err)
	}

	err = lookedUp.Send(context.Background(), EgressMessage{
		EventID:   "evt-100",
		Channel:   ChannelTeams,
		Target:    "eng-alerts",
		Recipient: "29:alice",
		AgentID:   "agent-craftsman",
		EventType: "status_update",
		Summary:   "Build green on v0.20.0",
		Body:      "All bridge tests passed with -race enabled.",
		Metadata: map[string]string{
			"plan": "PRI-001",
			"bli":  "BLI-8e967225",
		},
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("expected POST, got %q", gotMethod)
	}
	if gotContentType != contentTypeJSONUTF8 {
		t.Fatalf("expected Content-Type %q, got %q", contentTypeJSONUTF8, gotContentType)
	}
	if gotEnvelope.Type != teamsEnvelopeTypeMessage || len(gotEnvelope.Attachments) != 1 {
		t.Fatalf("unexpected envelope: %+v", gotEnvelope)
	}
	att := gotEnvelope.Attachments[0]
	if att.ContentType != teamsAdaptiveContentType {
		t.Fatalf("expected attachment contentType %q, got %q", teamsAdaptiveContentType, att.ContentType)
	}
	card := att.Content
	if card.Schema != teamsAdaptiveSchemaURL || card.Type != teamsAdaptiveCardType || card.Version != teamsAdaptiveCardVersion {
		t.Fatalf("unexpected Adaptive Card metadata: %+v", card)
	}
	if len(card.Body) != 3 {
		t.Fatalf("expected 3 card body components (title, body, factset), got %d", len(card.Body))
	}
	if card.Body[0].Text != "Build green on v0.20.0" || card.Body[0].Weight != teamsTextWeightBolder {
		t.Fatalf("unexpected title block: %+v", card.Body[0])
	}
	if card.Body[1].Text != "All bridge tests passed with -race enabled." {
		t.Fatalf("unexpected body block: %+v", card.Body[1])
	}
	if card.Body[2].Type != teamsElementFactSet || len(card.Body[2].Facts) != 7 {
		t.Fatalf("expected 7 facts (5 standard + 2 sorted metadata), got %+v", card.Body[2])
	}
	if card.Body[2].Facts[5].Title != "bli" || card.Body[2].Facts[6].Title != "plan" {
		t.Fatalf("expected deterministic sorted metadata facts, got %+v", card.Body[2].Facts)
	}
}

func TestTeamsEgressAdapter_TruncationAndBodyOnlyFallback(t *testing.T) {
	t.Parallel()

	var captured teamsWebhookEnvelope
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("1"))
	}))
	defer srv.Close()

	adapter, err := NewTeamsEgressAdapter(TeamsEgressConfig{
		WebhookURL:   srv.URL + "/webhook/ok",
		HTTPClient:   srv.Client(),
		MaxBodyRunes: 20,
		Title:        "Custom Teams Title",
	})
	if err != nil {
		t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
	}

	// Multibyte UTF-8 body exceeding MaxBodyRunes.
	longBody := strings.Repeat("🚀", 35)
	if err := adapter.Send(context.Background(), EgressMessage{Body: longBody}); err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	cardBody := captured.Attachments[0].Content.Body
	if len(cardBody) != 2 {
		t.Fatalf("expected 2 components (title + body), got %d", len(cardBody))
	}
	if cardBody[0].Text != "Custom Teams Title" {
		t.Fatalf("expected fallback title, got %q", cardBody[0].Text)
	}
	gotBody := cardBody[1].Text
	if !utf8.ValidString(gotBody) {
		t.Fatalf("truncated body is not valid UTF-8: %q", gotBody)
	}
	if utf8.RuneCountInString(gotBody) != 20 || !strings.HasSuffix(gotBody, teamsTruncatedSuffix) {
		t.Fatalf("expected 20-rune truncated body ending with %q, got %q (%d runes)", teamsTruncatedSuffix, gotBody, utf8.RuneCountInString(gotBody))
	}

	// Also cover small truncation limit <= suffix length.
	if got := truncateRunes("abcdef", 2, teamsTruncatedSuffix); got != "ab" {
		t.Fatalf("expected %q for small limit, got %q", "ab", got)
	}
}

func TestTeamsEgressAdapter_ErrorsAndSecretRedaction(t *testing.T) {
	t.Parallel()

	const (
		secretPathSegment = "/workflows/secret-workflow-id/triggers/manual/paths/invoke"
		secretQueryToken  = "sig=super-secret-teams-sig-999"
	)

	t.Run("nil adapter and empty message fail closed", func(t *testing.T) {
		t.Parallel()
		var nilAdapter *TeamsEgressAdapter
		if err := nilAdapter.Send(context.Background(), EgressMessage{Summary: "hi"}); err == nil {
			t.Fatalf("expected error for nil adapter")
		}
		a, err := NewTeamsEgressAdapter(TeamsEgressConfig{WebhookURL: "https://example.com/hook"})
		if err != nil {
			t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
		}
		if err := a.Send(context.Background(), EgressMessage{}); err == nil {
			t.Fatalf("expected error for empty summary and body")
		}
	})

	t.Run("4xx and 5xx redact webhook URL and secret tokens", func(t *testing.T) {
		t.Parallel()
		for _, status := range []int{http.StatusBadRequest, http.StatusTooManyRequests, http.StatusInternalServerError} {
			status := status
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				// Adversarial server echoing back full path + query secret + oversized body.
				_, _ = w.Write([]byte("failed for " + r.URL.RequestURI() + " " + strings.Repeat("x", maxTeamsErrorBodyBytes*2)))
			}))
			webhookURL := srv.URL + secretPathSegment + "?" + secretQueryToken
			adapter, err := NewTeamsEgressAdapter(TeamsEgressConfig{
				WebhookURL: webhookURL,
				HTTPClient: srv.Client(),
			})
			if err != nil {
				srv.Close()
				t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
			}
			sendErr := adapter.Send(context.Background(), EgressMessage{Summary: "alert"})
			srv.Close()

			if sendErr == nil {
				t.Fatalf("expected error for HTTP %d", status)
			}
			errMsg := sendErr.Error()
			if strings.Contains(errMsg, "secret-workflow-id") || strings.Contains(errMsg, "super-secret-teams-sig-999") {
				t.Fatalf("webhook secret leaked in HTTP %d error: %s", status, errMsg)
			}
			if !strings.Contains(errMsg, redactedSecretToken) {
				t.Fatalf("expected %s token in error: %s", redactedSecretToken, errMsg)
			}
		}
	})

	t.Run("5xx with empty body returns clean status error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer srv.Close()

		adapter, err := NewTeamsEgressAdapter(TeamsEgressConfig{
			WebhookURL: srv.URL + secretPathSegment + "?" + secretQueryToken,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
		}
		err = adapter.Send(context.Background(), EgressMessage{Summary: "alert"})
		if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
			t.Fatalf("expected HTTP 502 error, got %v", err)
		}
	})

	t.Run("transport error redacts webhook URL and secret tokens", func(t *testing.T) {
		t.Parallel()
		// Closed test server guarantees deterministic connection-refused *url.Error containing the full URL.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		webhookURL := srv.URL + secretPathSegment + "?" + secretQueryToken
		srv.Close()

		adapter, err := NewTeamsEgressAdapter(TeamsEgressConfig{
			WebhookURL: webhookURL,
			HTTPClient: &http.Client{Timeout: 2 * time.Second},
		})
		if err != nil {
			t.Fatalf("NewTeamsEgressAdapter failed: %v", err)
		}
		sendErr := adapter.Send(context.Background(), EgressMessage{Summary: "alert"})
		if sendErr == nil {
			t.Fatalf("expected transport error against closed server")
		}
		errMsg := sendErr.Error()
		if strings.Contains(errMsg, "secret-workflow-id") || strings.Contains(errMsg, "super-secret-teams-sig-999") {
			t.Fatalf("webhook secret leaked in transport error: %s", errMsg)
		}
		if !strings.Contains(errMsg, redactedSecretToken) {
			t.Fatalf("expected %s token in transport error: %s", redactedSecretToken, errMsg)
		}
	})
}
