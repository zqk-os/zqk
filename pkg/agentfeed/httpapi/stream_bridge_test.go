package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupFeedTestRoot(t *testing.T, feedID string) string {
	t.Helper()
	root := t.TempDir()
	writeStubWakeScripts(t, root)
	if err := datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeNotify,
		FeedID:        feedID,
	}); err != nil {
		t.Fatalf("WriteAgentChatChannelConfig: %v", err)
	}
	return root
}

func TestServer_BridgeIngress_PositiveAndAdversarial(t *testing.T) {
	t.Parallel()
	root := setupFeedTestRoot(t, "AGF-bridge")
	srv, err := New(Config{ProjectRoot: root, Token: "bridge-secret", SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	// 1. 401 Unauthorized without Bearer token
	req := newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewBufferString(`{"text":"hello"}`))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth: want 401, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 2. 405 Method Not Allowed on GET
	req = newLoopbackRequest(http.MethodGet, "http://127.0.0.1/v1/bridge/slack", nil)
	req.Header.Set("Authorization", "Bearer bridge-secret")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET bridge: want 405, got %d", rr.Code)
	}

	// 3. 400 Bad Request on unknown channel, empty channel, nested path, flag-like channel
	badPaths := []string{
		"/v1/bridge/",
		"/v1/bridge/slack/extra",
		"/v1/bridge/-flag",
		"/v1/bridge/unknown_channel",
	}
	for _, p := range badPaths {
		req = newLoopbackRequest(http.MethodPost, p, bytes.NewBufferString(`{"text":"hi"}`))
		req.Header.Set("Authorization", "Bearer bridge-secret")
		req.Header.Set("Content-Type", "application/json")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("path %q: want 400, got %d (%s)", p, rr.Code, rr.Body.String())
		}
	}

	// 4. 400 Bad Request on empty body, malformed JSON, missing text, reserved agent_id
	badBodies := []struct {
		name    string
		channel string
		body    string
	}{
		{"empty", "generic", "   "},
		{"malformed", "slack", "{not-json"},
		{"missing_text", "slack", `{"type":"event_callback","event":{"user":"U1"}}`},
		{"reserved_agent_id", "generic", `{"text":"spoof","agent_id":"kernel"}`},
	}
	for _, tc := range badBodies {
		req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/"+tc.channel, bytes.NewBufferString(tc.body))
		req.Header.Set("Authorization", "Bearer bridge-secret")
		req.Header.Set("Content-Type", "application/json")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d (%s)", tc.name, rr.Code, rr.Body.String())
		}
	}

	// 5. 413 Request Entity Too Large on > 1 MiB payload
	oversized := append([]byte(`{"text":"`), bytes.Repeat([]byte("a"), maxBodyBytes+10)...)
	oversized = append(oversized, []byte(`"}`)...)
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/generic", bytes.NewReader(oversized))
	req.Header.Set("Authorization", "Bearer bridge-secret")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: want 413, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 6. 415 Unsupported Media Type on text/plain
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewBufferString(`{"text":"hi"}`))
	req.Header.Set("Authorization", "Bearer bridge-secret")
	req.Header.Set("Content-Type", "text/plain")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content-type: want 415, got %d", rr.Code)
	}

	// 7. Positive Slack webhook ingress
	slackBody := `{"type":"event_callback","event_id":"Ev01","event":{"type":"app_mention","user":"U123","text":"deploy v0.15.0","channel":"C999","ts":"1700000001.000100","thread_ts":"1700000000.000050"}}`
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/slack", bytes.NewBufferString(slackBody))
	req.Header.Set("Authorization", "Bearer bridge-secret")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("slack ingress: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal slack receipt: %v", err)
	}
	if out[objects.FieldKeyStatus] != objects.ObjectStatusSuccess {
		t.Fatalf("status=%v", out[objects.FieldKeyStatus])
	}
	if out[agentfeed.JSONFieldEventID] == "" {
		t.Fatalf("missing event_id: %v", out)
	}
	if out[agentfeed.JSONFieldSender] != agentfeed.FeedSenderMessagingBridge+"_slack" {
		t.Fatalf("sender=%v", out[agentfeed.JSONFieldSender])
	}
	if out[objects.FieldKeyEventType] != agentfeed.FeedEventTypeSteering {
		t.Fatalf("event_type=%v", out[objects.FieldKeyEventType])
	}
	if out["channel"] != "slack" || out["external_id"] != "Ev01" || out["from_user"] != "U123" || out["thread_id"] != "1700000000.000050" {
		t.Fatalf("unexpected bridge metadata: %v", out)
	}
	if out[agentfeed.JSONFieldInReplyTo] != "ext:slack:Ev01" {
		t.Fatalf("in_reply_to=%v", out[agentfeed.JSONFieldInReplyTo])
	}

	// 8. Positive Telegram webhook ingress
	tgBody := `{"update_id":42,"message":{"message_id":77,"text":"status check","from":{"id":9,"username":"ops_lead"},"chat":{"id":500}}}`
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/telegram", bytes.NewBufferString(tgBody))
	req.Header.Set("Authorization", "Bearer bridge-secret")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("telegram ingress: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 9. Body read error returns 400
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/generic", errReader{})
	req.Header.Set("Authorization", "Bearer bridge-secret")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("body read error: want 400, got %d", rr.Code)
	}

	// 10. Disabled feed returns 400 on AppendEvent failure
	disabledRoot := t.TempDir()
	if err := datacell.WriteAgentChatChannelConfig(disabledRoot, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       false,
		DeliveryMode:  datacell.DeliveryModeOff,
		FeedID:        "AGF-disabled",
	}); err != nil {
		t.Fatalf("WriteAgentChatChannelConfig disabled: %v", err)
	}
	disabledSrv, err := New(Config{ProjectRoot: disabledRoot, Token: "bridge-secret", SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New disabledSrv: %v", err)
	}
	req = newLoopbackRequest(http.MethodPost, "http://127.0.0.1/v1/bridge/generic", bytes.NewBufferString(`{"text":"should fail"}`))
	req.Header.Set("Authorization", "Bearer bridge-secret")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	disabledSrv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("disabled feed: want 400, got %d", rr.Code)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestServer_FeedStream_AuthValidationAndFlusherGuard(t *testing.T) {
	t.Parallel()
	root := setupFeedTestRoot(t, "AGF-stream-guard")
	srv, err := New(Config{ProjectRoot: root, Token: "stream-secret", SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	// 401 without auth
	req := newLoopbackRequest(http.MethodGet, pathFeedStream, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth: want 401, got %d", rr.Code)
	}

	// 405 on POST
	req = newLoopbackRequest(http.MethodPost, pathFeedStream, bytes.NewBufferString(`{}`))
	req.Header.Set("Authorization", "Bearer stream-secret")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST stream: want 405, got %d", rr.Code)
	}

	// 400 on bad since / bad limit
	for _, qs := range []string{"?since=../bad", "?limit=-1", "?limit=notanint"} {
		req = newLoopbackRequest(http.MethodGet, pathFeedStream+qs, nil)
		req.Header.Set("Authorization", "Bearer stream-secret")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("query %q: want 400, got %d (%s)", qs, rr.Code, rr.Body.String())
		}
	}

	// 500 when ResponseWriter does not implement http.Flusher
	req = newLoopbackRequest(http.MethodGet, pathFeedStream, nil)
	req.Header.Set("Authorization", "Bearer stream-secret")
	nf := &nonFlusherWriter{header: make(http.Header)}
	h.ServeHTTP(nf, req)
	if nf.code != http.StatusInternalServerError {
		t.Fatalf("non-flusher: want 500, got %d", nf.code)
	}
}

type nonFlusherWriter struct {
	header http.Header
	code   int
	buf    bytes.Buffer
}

func (n *nonFlusherWriter) Header() http.Header         { return n.header }
func (n *nonFlusherWriter) Write(p []byte) (int, error) { return n.buf.Write(p) }
func (n *nonFlusherWriter) WriteHeader(statusCode int)  { n.code = statusCode }

func TestServer_FeedStream_LiveTailSinceLimitKeepaliveAndCancel(t *testing.T) {
	t.Parallel()
	root := setupFeedTestRoot(t, "AGF-stream-live")

	// Seed two events before connecting.
	ev1, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "first backlog event",
		AgentID:     "coord",
		Sender:      agentfeed.FeedSenderHTTPAPI,
		EventType:   agentfeed.FeedEventTypeSteering,
		SelfACK:     false,
	})
	if err != nil {
		t.Fatalf("AppendEvent 1: %v", err)
	}
	ev2, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "second backlog event",
		AgentID:     "coord",
		Sender:      agentfeed.FeedSenderHTTPAPI,
		EventType:   agentfeed.FeedEventTypeMeshStatus,
		SelfACK:     false,
	})
	if err != nil {
		t.Fatalf("AppendEvent 2: %v", err)
	}

	srv, err := New(Config{
		ProjectRoot:             root,
		Token:                   "live-secret",
		SkipMCPProbe:            true,
		StreamPollInterval:      15 * time.Millisecond,
		StreamKeepaliveInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Connect with ?since=ev1.EventID&limit=10 — should replay ev2, receive keepalive,
	// then receive a live event appended via POST /v1/bridge/generic, then cancel cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+pathFeedStream+"?since="+ev1.EventID+"&limit=10", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer live-secret")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("want text/event-stream, got %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("want Cache-Control: no-cache, got %q", cc)
	}

	linesCh := make(chan string, 64)
	doneRead := make(chan struct{})
	goroutinelabels.NewGoroutine("test_sse_reader", "read SSE lines in test").StartSimple(func() {
		defer close(doneRead)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			linesCh <- sc.Text()
		}
	})

	// Trigger a live bridge event once stream is open.
	bridgeReq, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/bridge/generic", bytes.NewBufferString(`{"text":"live bridge msg","external_id":"gen-1"}`))
	if err != nil {
		t.Fatalf("bridge req: %v", err)
	}
	bridgeReq.Header.Set("Authorization", "Bearer live-secret")
	bridgeReq.Header.Set("Content-Type", "application/json")
	bridgeResp, err := ts.Client().Do(bridgeReq)
	if err != nil {
		t.Fatalf("bridge POST: %v", err)
	}
	bridgeResp.Body.Close()
	if bridgeResp.StatusCode != http.StatusOK {
		t.Fatalf("bridge POST status=%d", bridgeResp.StatusCode)
	}

	var sawEv1, sawEv2, sawLive, sawKeepalive bool
	deadline := time.After(3 * time.Second)
	for !sawEv2 || !sawLive || !sawKeepalive {
		select {
		case line := <-linesCh:
			if strings.Contains(line, ev1.EventID) {
				sawEv1 = true
			}
			if strings.Contains(line, ev2.EventID) {
				sawEv2 = true
			}
			if strings.Contains(line, "live bridge msg") {
				sawLive = true
			}
			if line == ": keepalive" {
				sawKeepalive = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE frames (sawEv2=%v sawLive=%v sawKeepalive=%v)", sawEv2, sawLive, sawKeepalive)
		}
	}
	if sawEv1 {
		t.Fatalf("event before ?since=%s should not have been replayed", ev1.EventID)
	}

	// Cancel context and confirm stream closes promptly.
	cancel()
	select {
	case <-doneRead:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE reader did not exit after context cancellation")
	}
}

func TestServer_OpenAPI_IncludesStreamAndBridge(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srv, err := New(Config{Token: "test-token", ProjectRoot: root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, newLoopbackRequest(http.MethodGet, pathOpenAPI, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("openapi: %d", rr.Code)
	}
	var spec map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &spec); err != nil {
		t.Fatalf("unmarshal openapi: %v", err)
	}
	pathsMap, ok := spec["paths"].(map[string]any)
	if !ok {
		t.Fatalf("missing paths in openapi spec")
	}
	if _, ok := pathsMap["/v1/feed/stream"]; !ok {
		t.Fatalf("openapi missing /v1/feed/stream")
	}
	if _, ok := pathsMap["/v1/bridge/{channel}"]; !ok {
		t.Fatalf("openapi missing /v1/bridge/{channel}")
	}
}

func TestStreamHelpers_EdgeCases(t *testing.T) {
	t.Parallel()

	// sanitizeSSEField strips CR/LF
	if got := sanitizeSSEField("  ev\r\n123  "); got != "ev123" {
		t.Fatalf("sanitizeSSEField=%q", got)
	}

	// parseCompleteFeedLines skips blank/malformed lines and preserves trailing partial line
	raw := []byte("\nnot-json\n{\"event_id\":\"E1\",\"event_type\":\"steering\"}\n{\"partial\":")
	parsed, consumed := parseCompleteFeedLines(raw)
	if len(parsed) != 1 || parsed[0].EventID != "E1" {
		t.Fatalf("parsed=%+v", parsed)
	}
	if want := int64(len(raw) - len("{\"partial\":")); consumed != want {
		t.Fatalf("consumed=%d want=%d", consumed, want)
	}

	// selectBacklogLines variations
	items := []parsedFeedLine{
		{EventID: "E1", RawJSON: []byte(`{}`)},
		{EventID: "E2", RawJSON: []byte(`{}`)},
		{EventID: "E3", RawJSON: []byte(`{}`)},
	}
	if got := selectBacklogLines(nil, "", 10, false); got != nil {
		t.Fatalf("empty input: %v", got)
	}
	if got := selectBacklogLines(items, "", 0, true); got != nil {
		t.Fatalf("limit=0: %v", got)
	}
	if got := selectBacklogLines(items, "", 2, true); len(got) != 2 || got[0].EventID != "E2" {
		t.Fatalf("limit=2: %+v", got)
	}
	if got := selectBacklogLines(items, "MISSING", 10, false); got != nil {
		t.Fatalf("missing since: %+v", got)
	}
	if got := selectBacklogLines(items, "E3", 10, false); got != nil {
		t.Fatalf("since at end: %+v", got)
	}
	if got := selectBacklogLines(items, "E1", 1, true); len(got) != 1 || got[0].EventID != "E3" {
		t.Fatalf("since+limit=1: %+v", got)
	}
	if got := selectBacklogLines(items, "E1", 0, true); got != nil {
		t.Fatalf("since+limit=0: %+v", got)
	}

	// readFeedDelta handles missing file, unchanged size, and truncation reset
	tmpFile := t.TempDir() + "/events.jsonl"
	if added, off := readFeedDelta(tmpFile, 0); len(added) != 0 || off != 0 {
		t.Fatalf("missing file: added=%d off=%d", len(added), off)
	}
	line1 := []byte("{\"event_id\":\"A1\"}\n")
	if err := fileutil.WriteStandardFile(tmpFile, line1); err != nil {
		t.Fatal(err)
	}
	added, off := readFeedDelta(tmpFile, 0)
	if len(added) != 1 || off != int64(len(line1)) {
		t.Fatalf("first read: added=%d off=%d", len(added), off)
	}
	// Unchanged size
	if added2, off2 := readFeedDelta(tmpFile, off); len(added2) != 0 || off2 != off {
		t.Fatalf("unchanged: added=%d off=%d", len(added2), off2)
	}
	// Truncation recovery (file smaller than previous offset)
	shortLine := []byte("{\"event_id\":\"B\"}\n")
	if err := fileutil.WriteStandardFile(tmpFile, shortLine); err != nil {
		t.Fatal(err)
	}
	added3, off3 := readFeedDelta(tmpFile, off+100)
	if len(added3) != 1 || added3[0].EventID != "B" || off3 != int64(len(shortLine)) {
		t.Fatalf("truncated: added=%+v off=%d", added3, off3)
	}

	// writeSSEEvent default event name + write error propagation
	var buf bytes.Buffer
	if err := writeSSEEvent(&buf, parsedFeedLine{RawJSON: []byte(`{"x":1}`)}); err != nil {
		t.Fatalf("writeSSEEvent: %v", err)
	}
	if !strings.Contains(buf.String(), "event: feed_event\ndata: {\"x\":1}\n\n") {
		t.Fatalf("unexpected SSE output: %q", buf.String())
	}
	if err := writeSSEEvent(errWriter{}, parsedFeedLine{EventID: "E1", RawJSON: []byte(`{}`)}); err == nil {
		t.Fatal("expected write error on id")
	}
	if err := writeSSEEvent(&failAfterNWriter{allow: 1}, parsedFeedLine{EventID: "E1", RawJSON: []byte(`{}`)}); err == nil {
		t.Fatal("expected write error on event")
	}
	if err := writeSSEEvent(&failAfterNWriter{allow: 2}, parsedFeedLine{EventID: "E1", RawJSON: []byte(`{}`)}); err == nil {
		t.Fatal("expected write error on data")
	}

	// Default intervals and missing initial file
	defaultSrv, err := New(Config{Token: "test-token", ProjectRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("New defaultSrv: %v", err)
	}
	if defaultSrv.streamPollInterval() != defaultStreamPollInterval {
		t.Fatalf("poll interval=%v", defaultSrv.streamPollInterval())
	}
	if defaultSrv.streamKeepaliveInterval() != defaultStreamKeepaliveInterval {
		t.Fatalf("keepalive interval=%v", defaultSrv.streamKeepaliveInterval())
	}
	if lines, off := readInitialFeedLines(t.TempDir() + "/nonexistent.jsonl"); lines != nil || off != 0 {
		t.Fatalf("missing initial: lines=%v off=%d", lines, off)
	}

	// Last-Event-ID + limit capping (> maxStreamLimit) + empty file connect + immediate cancel
	emptyRoot := setupFeedTestRoot(t, "AGF-stream-empty")
	emptySrv, err := New(Config{ProjectRoot: emptyRoot, Token: "tok", SkipMCPProbe: true})
	if err != nil {
		t.Fatalf("New emptySrv: %v", err)
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	req := newLoopbackRequest(http.MethodGet, pathFeedStream+"?limit=9999", nil).WithContext(cctx)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Last-Event-ID", "AFE-last")
	rr := httptest.NewRecorder()
	emptySrv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("empty stream: want 200, got %d", rr.Code)
	}
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

type failAfterNWriter struct {
	allow int
	count int
}

func (f *failAfterNWriter) Write(p []byte) (int, error) {
	f.count++
	if f.count > f.allow {
		return 0, errors.New("write failed after N")
	}
	return len(p), nil
}
