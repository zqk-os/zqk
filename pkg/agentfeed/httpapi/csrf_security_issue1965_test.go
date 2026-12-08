package httpapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
)

func TestServer_CSRFOriginHostContentTypeAndIdentityGuards_Issue1965(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeNotify,
		FeedID:        "AGF-csrf",
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := New(Config{ProjectRoot: root, Token: "test-token", SkipMCPProbe: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// 1. Cross-site Origin rejected with 403
	req := httptest.NewRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"x"}`))
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer test-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-site Origin status = %d, want 403 (%s)", rr.Code, rr.Body.String())
	}

	// 2. DNS-rebinding non-loopback Host rejected with 403
	req = httptest.NewRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"x"}`))
	req.Host = "evil.example:8787"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-loopback Host status = %d, want 403 (%s)", rr.Code, rr.Body.String())
	}

	// 3. text/plain Content-Type rejected with 415
	req = httptest.NewRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"x"}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer test-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain Content-Type status = %d, want 415 (%s)", rr.Code, rr.Body.String())
	}

	// 4. Reserved kernel/operator caller identity rejected with 400
	req = httptest.NewRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"spoof","agent_id":"kernel"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("reserved agent_id=kernel status = %d, want 400 (%s)", rr.Code, rr.Body.String())
	}

	// 5. Mismatched feed_id rejected with 409 before appending
	req = httptest.NewRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"wrong feed","feed_id":"nonexistent"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("mismatched feed_id status = %d, want 409 (%s)", rr.Code, rr.Body.String())
	}
}
