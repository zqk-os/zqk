package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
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

func doBridgeRequest(h http.Handler, method, target, token, contentType string, body io.Reader) *httptest.ResponseRecorder {
	req := newLoopbackRequest(method, target, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestServer_BridgeIngress_AdversarialValidation(t *testing.T) {
	t.Parallel()
	h := newFeedTestHandler(t, "AGF-bridge", "bridge-secret")

	// 401 Unauthorized without Bearer token
	if rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/slack", "", "", bytes.NewBufferString(`{"text":"hello"}`)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth: want 401, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 405 Method Not Allowed on GET
	if rr := doBridgeRequest(h, http.MethodGet, "http://127.0.0.1/v1/bridge/slack", "bridge-secret", "", nil); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET bridge: want 405, got %d", rr.Code)
	}

	// 400 Bad Request on invalid channel paths
	for _, p := range []string{"/v1/bridge/", "/v1/bridge/slack/extra", "/v1/bridge/-flag", "/v1/bridge/unknown_channel"} {
		if rr := doBridgeRequest(h, http.MethodPost, p, "bridge-secret", "application/json", bytes.NewBufferString(`{"text":"hi"}`)); rr.Code != http.StatusBadRequest {
			t.Fatalf("path %q: want 400, got %d (%s)", p, rr.Code, rr.Body.String())
		}
	}

	// 400 Bad Request on invalid bodies
	badBodies := []struct {
		name, channel, body string
	}{
		{"empty", "generic", "   "},
		{"malformed", "slack", "{not-json"},
		{"missing_text", "slack", `{"type":"event_callback","event":{"user":"U1"}}`},
		{"reserved_agent_id", "generic", `{"text":"spoof","agent_id":"kernel"}`},
	}
	for _, tc := range badBodies {
		if rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/"+tc.channel, "bridge-secret", "application/json", bytes.NewBufferString(tc.body)); rr.Code != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d (%s)", tc.name, rr.Code, rr.Body.String())
		}
	}

	// 413 Request Entity Too Large on > 1 MiB payload
	oversized := append(append([]byte(`{"text":"`), bytes.Repeat([]byte("a"), maxBodyBytes+10)...), []byte(`"}`)...)
	if rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/generic", "bridge-secret", "application/json", bytes.NewReader(oversized)); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: want 413, got %d (%s)", rr.Code, rr.Body.String())
	}

	// 415 Unsupported Media Type on text/plain
	if rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/slack", "bridge-secret", "text/plain", bytes.NewBufferString(`{"text":"hi"}`)); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content-type: want 415, got %d", rr.Code)
	}
}

func TestServer_BridgeIngress_PositiveAndFailureModes(t *testing.T) {
	t.Parallel()
	h := newFeedTestHandler(t, "AGF-bridge-pos", "bridge-secret")

	// Positive Slack webhook ingress
	slackBody := `{"type":"event_callback","event_id":"Ev01","event":{"type":"app_mention","user":"U123","text":"deploy v0.15.0","channel":"C999","ts":"1700000001.000100","thread_ts":"1700000000.000050"}}`
	rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/slack", "bridge-secret", "application/json", bytes.NewBufferString(slackBody))
	if rr.Code != http.StatusOK {
		t.Fatalf("slack ingress: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	out := decodeTestJSONMap(t, rr.Body.Bytes())
	if out[objects.FieldKeyStatus] != objects.ObjectStatusSuccess || out[agentfeed.JSONFieldEventID] == "" {
		t.Fatalf("unexpected slack receipt status/id: %v", out)
	}
	if out[agentfeed.JSONFieldSender] != agentfeed.FeedSenderMessagingBridge+"_slack" || out[objects.FieldKeyEventType] != agentfeed.FeedEventTypeSteering {
		t.Fatalf("unexpected slack sender/event_type: %v", out)
	}
	if out["channel"] != "slack" || out["external_id"] != "Ev01" || out["from_user"] != "U123" || out["thread_id"] != "1700000000.000050" || out[agentfeed.JSONFieldInReplyTo] != "ext:slack:Ev01" {
		t.Fatalf("unexpected bridge metadata: %v", out)
	}

	// Positive Telegram webhook ingress
	tgBody := `{"update_id":42,"message":{"message_id":77,"text":"status check","from":{"id":9,"username":"ops_lead"},"chat":{"id":500}}}`
	if rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/telegram", "bridge-secret", "application/json", bytes.NewBufferString(tgBody)); rr.Code != http.StatusOK {
		t.Fatalf("telegram ingress: want 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	// Body read error returns 400
	if rr := doBridgeRequest(h, http.MethodPost, "http://127.0.0.1/v1/bridge/generic", "bridge-secret", "application/json", errReader{}); rr.Code != http.StatusBadRequest {
		t.Fatalf("body read error: want 400, got %d", rr.Code)
	}

	// Disabled feed returns 400 on AppendEvent failure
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
	if rr := doBridgeRequest(disabledSrv.Handler(), http.MethodPost, "http://127.0.0.1/v1/bridge/generic", "bridge-secret", "application/json", bytes.NewBufferString(`{"text":"should fail"}`)); rr.Code != http.StatusBadRequest {
		t.Fatalf("disabled feed: want 400, got %d", rr.Code)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestServer_FeedStream_AuthValidationAndFlusherGuard(t *testing.T) {
	t.Parallel()
	h := newFeedTestHandler(t, "AGF-stream-guard", "stream-secret")

	// 401 without auth
	if rr := doBridgeRequest(h, http.MethodGet, pathFeedStream, "", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth: want 401, got %d", rr.Code)
	}

	// 405 on POST
	if rr := doBridgeRequest(h, http.MethodPost, pathFeedStream, "stream-secret", "application/json", bytes.NewBufferString(`{}`)); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST stream: want 405, got %d", rr.Code)
	}

	// 400 on bad since / bad limit
	for _, qs := range []string{"?since=../bad", "?limit=-1", "?limit=notanint"} {
		if rr := doBridgeRequest(h, http.MethodGet, pathFeedStream+qs, "stream-secret", "", nil); rr.Code != http.StatusBadRequest {
			t.Fatalf("query %q: want 400, got %d (%s)", qs, rr.Code, rr.Body.String())
		}
	}

	// 500 when ResponseWriter does not implement http.Flusher
	req := newLoopbackRequest(http.MethodGet, pathFeedStream, nil)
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

func seedStreamBacklogEvents(t *testing.T, root string) (string, string) {
	t.Helper()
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
	return ev1.EventID, ev2.EventID
}

func openSSEStream(t *testing.T, ctx context.Context, client *http.Client, streamURL, token string) (*http.Response, <-chan string, <-chan struct{}) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		t.Fatalf("want text/event-stream, got %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		resp.Body.Close()
		t.Fatalf("want Cache-Control: no-cache, got %q", cc)
	}

	linesCh := make(chan string, 64)
	doneRead := make(chan struct{})
	goroutinelabels.NewGoroutine("test_sse_reader", "read SSE lines in test").StartSimple(func() {
		defer close(doneRead)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			select {
			case linesCh <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	})
	return resp, linesCh, doneRead
}

func postLiveBridgeMessage(t *testing.T, client *http.Client, baseURL, token, body string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/bridge/generic", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("bridge req: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("bridge POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bridge POST status=%d", resp.StatusCode)
	}
}

func TestServer_FeedStream_LiveTailSinceLimitKeepaliveAndCancel(t *testing.T) {
	t.Parallel()
	root := setupFeedTestRoot(t, "AGF-stream-live")
	ev1ID, ev2ID := seedStreamBacklogEvents(t, root)

	srv, err := New(Config{
		ProjectRoot:             root,
		Token:                   "live-secret",
		AllowArbitraryAgentID:   true,
		SkipMCPProbe:            true,
		StreamPollInterval:      15 * time.Millisecond,
		StreamKeepaliveInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	streamURL := ts.URL + pathFeedStream + "?since=" + ev1ID + "&limit=10"
	resp, linesCh, doneRead := openSSEStream(t, ctx, ts.Client(), streamURL, "live-secret")
	defer resp.Body.Close()

	postLiveBridgeMessage(t, ts.Client(), ts.URL, "live-secret", `{"text":"live bridge msg","external_id":"gen-1"}`)

	var sawEv1, sawEv2, sawLive, sawKeepalive bool
	deadline := time.After(3 * time.Second)
	for !sawEv2 || !sawLive || !sawKeepalive {
		select {
		case line := <-linesCh:
			sawEv1 = sawEv1 || strings.Contains(line, ev1ID)
			sawEv2 = sawEv2 || strings.Contains(line, ev2ID)
			sawLive = sawLive || strings.Contains(line, "live bridge msg")
			sawKeepalive = sawKeepalive || line == ": keepalive"
		case <-deadline:
			t.Fatalf("timed out waiting for SSE frames (sawEv2=%v sawLive=%v sawKeepalive=%v)", sawEv2, sawLive, sawKeepalive)
		}
	}
	if sawEv1 {
		t.Fatalf("event before ?since=%s should not have been replayed", ev1ID)
	}

	cancel()
	select {
	case <-doneRead:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE reader did not exit after context cancellation")
	}
}

func TestServer_OpenAPI_IncludesStreamAndBridge(t *testing.T) {
	t.Parallel()
	rr := doAuthedJSON(newDefaultTestServer(t).Handler(), http.MethodGet, pathOpenAPI, "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("openapi: %d", rr.Code)
	}
	spec := decodeTestJSONMap(t, rr.Body.Bytes())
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

func TestStreamHelpers_ParseAndSelectBacklog(t *testing.T) {
	t.Parallel()

	if got := sanitizeSSEField("  ev\r\n123  "); got != "ev123" {
		t.Fatalf("sanitizeSSEField=%q", got)
	}

	raw := []byte("\nnot-json\n{\"event_id\":\"E1\",\"event_type\":\"steering\"}\n{\"partial\":")
	parsed, consumed := parseCompleteFeedLines(raw, 0)
	if len(parsed) != 1 || parsed[0].EventID != "E1" {
		t.Fatalf("parsed=%+v", parsed)
	}
	if want := int64(len(raw) - len("{\"partial\":")); consumed != want {
		t.Fatalf("consumed=%d want=%d", consumed, want)
	}

	items := []parsedFeedLine{
		{EventID: "E1", RawJSON: []byte(`{}`)},
		{EventID: "E2", RawJSON: []byte(`{}`)},
		{EventID: "E3", RawJSON: []byte(`{}`)},
	}
	if got, gap := selectBacklogLines(nil, "", 10, false); got != nil || gap != nil {
		t.Fatalf("empty input: %v %+v", got, gap)
	}
	if got, gap := selectBacklogLines(items, "", 0, true); got != nil || gap != nil {
		t.Fatalf("limit=0: %v %+v", got, gap)
	}
	if got, gap := selectBacklogLines(items, "", 2, true); len(got) != 2 || got[0].EventID != "E2" || gap != nil {
		t.Fatalf("limit=2: %+v %+v", got, gap)
	}
	if got, gap := selectBacklogLines(items, "MISSING", 10, false); len(got) != 3 || gap == nil || gap.Reason != gapReasonUnknownID {
		t.Fatalf("missing since: %+v %+v", got, gap)
	}
	if got, gap := selectBacklogLines(items, "E3", 10, false); got != nil || gap != nil {
		t.Fatalf("since at end: %+v %+v", got, gap)
	}
	if got, gap := selectBacklogLines(items, "E1", 1, true); len(got) != 1 || got[0].EventID != "E3" || gap == nil || gap.Skipped != 1 {
		t.Fatalf("since+limit=1: %+v %+v", got, gap)
	}
	if got, gap := selectBacklogLines(items, "E1", 0, true); got != nil || gap != nil {
		t.Fatalf("since+limit=0: %+v %+v", got, gap)
	}
}

func TestStreamHelpers_ReadDeltaAndWriteSSE(t *testing.T) {
	t.Parallel()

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
	if added2, off2 := readFeedDelta(tmpFile, off); len(added2) != 0 || off2 != off {
		t.Fatalf("unchanged: added=%d off=%d", len(added2), off2)
	}
	shortLine := []byte("{\"event_id\":\"B\"}\n")
	if err := fileutil.WriteStandardFile(tmpFile, shortLine); err != nil {
		t.Fatal(err)
	}
	added3, off3 := readFeedDelta(tmpFile, off+100)
	if len(added3) != 1 || added3[0].EventID != "B" || off3 != int64(len(shortLine)) {
		t.Fatalf("truncated: added=%+v off=%d", added3, off3)
	}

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
}

func TestStreamHelpers_DefaultsAndEmptyStreamCancel(t *testing.T) {
	t.Parallel()

	defaultSrv := newDefaultTestServer(t)
	if defaultSrv.streamPollInterval() != defaultStreamPollInterval {
		t.Fatalf("poll interval=%v", defaultSrv.streamPollInterval())
	}
	if defaultSrv.streamKeepaliveInterval() != defaultStreamKeepaliveInterval {
		t.Fatalf("keepalive interval=%v", defaultSrv.streamKeepaliveInterval())
	}
	if lines, off := readInitialFeedLines(t.TempDir() + "/nonexistent.jsonl"); lines != nil || off != 0 {
		t.Fatalf("missing initial: lines=%v off=%d", lines, off)
	}

	emptyHandler := newFeedTestHandler(t, "AGF-stream-empty", "tok")
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	req := newLoopbackRequest(http.MethodGet, pathFeedStream+"?limit=9999", nil).WithContext(cctx)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Last-Event-ID", "AFE-last")
	rr := httptest.NewRecorder()
	emptyHandler.ServeHTTP(rr, req)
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
