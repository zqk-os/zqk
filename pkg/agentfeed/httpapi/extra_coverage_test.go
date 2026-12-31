// BLI-STARTER-COMMUNITY-029 / PRI-STARTER-COMMUNITY-029 coverage elevation
package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNew_DefaultListenAddr(t *testing.T) {
	t.Parallel()
	srv, err := New(Config{Token: "test-token", ProjectRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if srv.cfg.ListenAddr != "127.0.0.1:8787" {
		t.Fatalf("ListenAddr=%q", srv.cfg.ListenAddr)
	}
}

func TestServer_MethodNotAllowedAndValidation(t *testing.T) {
	t.Parallel()
	srv, err := New(Config{Token: "test-token", AllowArbitraryAgentID: true, ProjectRoot: t.TempDir(), SkipMCPProbe: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, newLoopbackRequest(http.MethodPost, pathHealth, nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("health POST %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, newLoopbackRequest(http.MethodPost, pathOpenAPI, nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("openapi POST %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":""}`))
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty steer %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{`))
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad json %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedSteer, nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("steer GET %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedPending, nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pending no agent %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=a&limit=-1", nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad limit %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedPending, nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("pending POST %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedWake, bytes.NewBufferString(`{"message":"  "}`))
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty wake %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedWake, nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("wake GET %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedAck, bytes.NewBufferString(`{"in_reply_to":"x"}`))
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("incomplete ack %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedAck, nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("ack GET %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=a&limit=0", nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusOK && rr.Code != http.StatusBadRequest {
		t.Fatalf("limit 0: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"x","nope":true}`))
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown field %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"hi","to_agent_id":"worker"}`))
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		if authReq.Header.Get("Content-Type") == "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("hourglass %d %s", rr.Code, rr.Body.String())
	}
}

func TestServer_ListenAndServeCancel(t *testing.T) {
	t.Parallel()
	srv, err := New(Config{Token: "test-token", ProjectRoot: t.TempDir(), ListenAddr: "127.0.0.1:0", SkipMCPProbe: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := srv.ListenAndServe(ctx); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}
}

func TestServer_PathTraversalAndInjectionRejected(t *testing.T) {
	t.Parallel()
	srv, err := New(Config{Token: "test-token", AllowArbitraryAgentID: true, ProjectRoot: t.TempDir(), SkipMCPProbe: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	traversalPayloads := []string{
		`{"message":"test", "agent_id":"../../etc/passwd"}`,
		`{"message":"test", "agent_id":"foo/bar"}`,
		`{"message":"test", "agent_id":"foo\\bar"}`,
		`{"message":"test", "agent_id":"-rf"}`,
		`{"message":"test", "to_agent_id":"../evil", "await_peer_ack":true}`,
		`{"message":"test", "feed_id":"../evil"}`,
	}

	for _, payload := range traversalPayloads {
		rr := httptest.NewRecorder()
		{
			authReq := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(payload))
			authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
			if authReq.Header.Get("Content-Type") == "" {
				authReq.Header.Set("Content-Type", "application/json")
			}
			h.ServeHTTP(rr, authReq)
		}
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for steer payload %s, got %d", payload, rr.Code)
		}
	}

	// Ack traversal rejection
	ackPayloads := []string{
		`{"in_reply_to":"../../etc/passwd", "agent_id":"agent1", "persona_ref":"per1"}`,
		`{"in_reply_to":"AFE-1", "agent_id":"../evil", "persona_ref":"per1"}`,
		`{"in_reply_to":"AFE-1", "agent_id":"agent1", "persona_ref":"../../evil"}`,
		`{"in_reply_to":"AFE-1", "agent_id":"-rf", "persona_ref":"per1"}`,
	}

	for _, payload := range ackPayloads {
		rr := httptest.NewRecorder()
		{
			authReq := newLoopbackRequest(http.MethodPost, pathFeedAck, bytes.NewBufferString(payload))
			authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
			if authReq.Header.Get("Content-Type") == "" {
				authReq.Header.Set("Content-Type", "application/json")
			}
			h.ServeHTTP(rr, authReq)
		}
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for ack payload %s, got %d", payload, rr.Code)
		}
	}

	// Wake traversal rejection
	wakePayloads := []string{
		`{"message":"test", "agent_id":"../../evil"}`,
		`{"message":"test", "to_agent_id":"../evil"}`,
		`{"message":"test", "agent_id":"-rf"}`,
	}

	for _, payload := range wakePayloads {
		rr := httptest.NewRecorder()
		{
			authReq := newLoopbackRequest(http.MethodPost, pathFeedWake, bytes.NewBufferString(payload))
			authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
			if authReq.Header.Get("Content-Type") == "" {
				authReq.Header.Set("Content-Type", "application/json")
			}
			h.ServeHTTP(rr, authReq)
		}
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for wake payload %s, got %d", payload, rr.Code)
		}
	}

	// Pending traversal rejection
	rr := httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=../bad", nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for pending bad agent_id, got %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	{
		authReq := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=valid&persona_ref=../bad", nil)
		authReq.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
		h.ServeHTTP(rr, authReq)
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for pending bad persona_ref, got %d", rr.Code)
	}
}
