package community

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func signedWebhookRequest(t *testing.T, secret, method string, body []byte, timestamp int64, signatureHeader string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, "/webhook", strings.NewReader(string(body)))
	req.Header.Set(HeaderWebhookTimestamp, strconv.FormatInt(timestamp, 10))
	req.Header.Set(signatureHeader, "sha256="+ComputeHMACSignature(secret, body, timestamp))
	return req
}

func TestReleaseCoverageExtraWebhookGateway(t *testing.T) {
	secret := "release-coverage-secret"
	gateway := NewWebhookGateway(secret, WithMaxTimestampSkew(5*time.Minute))
	var delivered []WebhookEvent
	gateway.RegisterHandler(func(_ context.Context, event WebhookEvent) error {
		delivered = append(delivered, event)
		return nil
	})

	methodResponse := httptest.NewRecorder()
	gateway.ServeHTTP(methodResponse, httptest.NewRequest(http.MethodGet, "/webhook", nil))
	if methodResponse.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d", methodResponse.Code)
	}

	unsigned := httptest.NewRecorder()
	gateway.ServeHTTP(unsigned, httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{}`)))
	if unsigned.Code != http.StatusUnauthorized {
		t.Errorf("unsigned status = %d, body %s", unsigned.Code, unsigned.Body.String())
	}

	now := time.Now().Unix()
	body := []byte(`{"id":"evt-release-1","type":"deployment.triggered","source":"ci"}`)
	accepted := httptest.NewRecorder()
	gateway.ServeHTTP(accepted, signedWebhookRequest(t, secret, http.MethodPost, body, now, "X-Hub-Signature-256"))
	if accepted.Code != http.StatusAccepted || !strings.Contains(accepted.Body.String(), `"result":"accepted"`) {
		t.Fatalf("accepted status = %d, body %s", accepted.Code, accepted.Body.String())
	}
	if len(delivered) != 1 || delivered[0].ID != "evt-release-1" || delivered[0].Timestamp.IsZero() {
		t.Fatalf("delivered events = %+v", delivered)
	}

	duplicate := httptest.NewRecorder()
	gateway.ServeHTTP(duplicate, signedWebhookRequest(t, secret, http.MethodPost, body, now, HeaderWebhookSignature))
	if duplicate.Code != http.StatusOK || !strings.Contains(duplicate.Body.String(), "duplicate_ignored") {
		t.Fatalf("duplicate status = %d, body %s", duplicate.Code, duplicate.Body.String())
	}
	if len(delivered) != 1 {
		t.Fatalf("duplicate event was delivered: %+v", delivered)
	}

	invalidJSON := []byte(`{"id":`)
	badJSON := httptest.NewRecorder()
	gateway.ServeHTTP(badJSON, signedWebhookRequest(t, secret, http.MethodPost, invalidJSON, now, HeaderWebhookSignature))
	if badJSON.Code != http.StatusBadRequest || !strings.Contains(badJSON.Body.String(), "invalid JSON body") {
		t.Fatalf("invalid JSON status = %d, body %s", badJSON.Code, badJSON.Body.String())
	}

	expired := httptest.NewRecorder()
	old := time.Now().Add(-time.Hour).Unix()
	gateway.ServeHTTP(expired, signedWebhookRequest(t, secret, http.MethodPost, body, old, HeaderWebhookSignature))
	if expired.Code != http.StatusForbidden {
		t.Fatalf("expired status = %d, body %s", expired.Code, expired.Body.String())
	}

	invalidSignature := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(string(body)))
	req.Header.Set(HeaderWebhookTimestamp, strconv.FormatInt(now, 10))
	req.Header.Set(HeaderWebhookSignature, "sha256=00")
	gateway.ServeHTTP(invalidSignature, req)
	if invalidSignature.Code != http.StatusUnauthorized {
		t.Fatalf("invalid signature status = %d", invalidSignature.Code)
	}

	generated := httptest.NewRecorder()
	generatedBody := []byte(`{"type":"generated"}`)
	gateway.ServeHTTP(generated, signedWebhookRequest(t, secret, http.MethodPost, generatedBody, now, HeaderWebhookSignature))
	if generated.Code != http.StatusAccepted {
		t.Fatalf("generated ID status = %d, body %s", generated.Code, generated.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(generated.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if id, _ := response["event_id"].(string); !strings.HasPrefix(id, "evt") {
		t.Errorf("generated event id = %q", id)
	}

	small := NewWebhookGateway(secret, WithMaxBodyBytes(8))
	tooLarge := httptest.NewRecorder()
	small.ServeHTTP(tooLarge, signedWebhookRequest(t, secret, http.MethodPost, body, now, HeaderWebhookSignature))
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, body %s", tooLarge.Code, tooLarge.Body.String())
	}

	emptySecret := NewWebhookGateway("")
	badSecret := httptest.NewRecorder()
	emptySecret.ServeHTTP(badSecret, signedWebhookRequest(t, secret, http.MethodPost, body, now, HeaderWebhookSignature))
	if badSecret.Code != http.StatusBadRequest {
		t.Fatalf("empty secret status = %d, body %s", badSecret.Code, badSecret.Body.String())
	}
}

func TestReleaseCoverageExtraWebhookSubscriptions(t *testing.T) {
	dispatcher := NewWebhookDispatcher(nil)
	if err := dispatcher.RegisterSubscription(WebhookSubscription{URL: "ftp://example.com"}); err == nil {
		t.Fatal("invalid subscription URL was accepted")
	}
	if err := dispatcher.RegisterSubscription(WebhookSubscription{URL: "https://example.com/hook"}); err != nil {
		t.Fatalf("register subscription: %v", err)
	}
	if len(dispatcher.subscriptions) != 1 {
		t.Fatalf("subscriptions = %d", len(dispatcher.subscriptions))
	}
	for id, sub := range dispatcher.subscriptions {
		if !strings.HasPrefix(id, "sub") || sub.RetryLimit != 3 || sub.Timeout != 5*time.Second || len(sub.Events) != 1 || sub.Events[0] != "*" {
			t.Errorf("subscription defaults = %s %+v", id, sub)
		}
		if !dispatcher.UnregisterSubscription(id) {
			t.Errorf("subscription %s was not removed", id)
		}
	}
	if dispatcher.UnregisterSubscription("missing") {
		t.Error("missing subscription was reported as removed")
	}
}
