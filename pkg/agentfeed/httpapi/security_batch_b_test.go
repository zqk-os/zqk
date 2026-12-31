package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
)

func setupBatchBRoot(t *testing.T, feedID string) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
		FeedID:        feedID,
	}))
	return root
}

func TestSecurityBatchB_TokenIdentityBindingAndPeerAckSpoofBlocked(t *testing.T) {
	t.Parallel()

	root := setupBatchBRoot(t, "AGF-batch-b-bind")
	steer, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "review this",
		AgentID:     "tpm-1",
		ToAgentID:   "worker-a",
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeSteering,
	})
	require.NoError(t, err)

	srv, err := New(Config{
		ProjectRoot: root,
		Token:       "generic-token",
		TokenIdentities: map[string]TokenIdentity{
			"tok-worker-a": {AgentID: "worker-a"},
			"tok-worker-b": {AgentID: "worker-b"},
		},
		SkipMCPProbe: true,
	})
	require.NoError(t, err)
	h := srv.Handler()

	// Generic token (bound to http_api) cannot spoof worker-a on steer or ack.
	rr := doAuthedJSON(h, http.MethodPost, pathFeedSteer, "generic-token", []byte(`{"message":"spoof","agent_id":"worker-a"}`))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	ackBody, err := json.Marshal(map[string]any{
		"in_reply_to": steer.EventID,
		"agent_id":    "worker-a",
		"persona_ref": "PER-DEFAULT-AGENT",
	})
	require.NoError(t, err)
	rr = doAuthedJSON(h, http.MethodPost, pathFeedAck, "generic-token", ackBody)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// worker-b token cannot spoof worker-a on peer_ack or pending.
	rr = doAuthedJSON(h, http.MethodPost, pathFeedAck, "tok-worker-b", ackBody)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	rr = doAuthedJSON(h, http.MethodGet, pathFeedPending+"?agent_id=worker-a", "tok-worker-b", nil)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// worker-a token with empty agent_id binds automatically to worker-a and succeeds.
	ackSelfBody, err := json.Marshal(map[string]any{
		"in_reply_to": steer.EventID,
		"persona_ref": "PER-DEFAULT-AGENT",
		"summary":     "acked by bound seat",
	})
	require.NoError(t, err)
	rr = doAuthedJSON(h, http.MethodPost, pathFeedAck, "tok-worker-a", ackSelfBody)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"agent_id":"worker-a"`)
}

func TestSecurityBatchB_StreamScopingAndPathRedaction(t *testing.T) {
	t.Parallel()

	root := setupBatchBRoot(t, "AGF-batch-b-stream")
	_, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "secret for worker-b only",
		AgentID:     "tpm-1",
		ToAgentID:   "worker-b",
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeSteering,
		Metadata:    map[string]any{agentfeed.JSONFieldEventPath: "/Users/host/secret/path.jsonl"},
	})
	require.NoError(t, err)

	_, err = agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "task for worker-a",
		AgentID:     "tpm-1",
		ToAgentID:   "worker-a",
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeSteering,
	})
	require.NoError(t, err)

	// Verify parseCompleteFeedLines strips event_path and project_root.
	rawRow := []byte(`{"event_id":"AFE-1","event_type":"steering","agent_id":"worker-a","event_path":"/Users/host/secret/events.jsonl","project_root":"/Users/host/secret","message":"hi"}` + "\n")
	parsed, nextOffset := parseCompleteFeedLines(rawRow, 0)
	assert.Positive(t, nextOffset)
	require.Len(t, parsed, 1)
	assert.NotContains(t, string(parsed[0].RawJSON), "/Users/host/secret")
	assert.NotContains(t, string(parsed[0].RawJSON), "event_path")
	assert.NotContains(t, string(parsed[0].RawJSON), "project_root")

	// Verify replay scoping for worker-a excludes worker-b events.
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(root)
	var buf bytes.Buffer
	_, _, err = writeStreamReplayScoped(&buf, eventsPath, "", 50, false, "worker-a")
	require.NoError(t, err)
	streamed := buf.String()
	assert.Contains(t, streamed, "task for worker-a")
	assert.NotContains(t, streamed, "secret for worker-b only")
}

func TestSecurityBatchB_ReceiverAllowListMaxPayloadAndRateLimit(t *testing.T) {
	t.Parallel()

	root := setupBatchBRoot(t, "AGF-batch-b-limits")
	srv, err := New(Config{
		ProjectRoot:        root,
		Token:              "tok-a",
		TokenAgentID:       "worker-a",
		AllowedSenders:     []string{agentfeed.FeedSenderHTTPAPI},
		AllowedEventTypes:  []string{agentfeed.FeedEventTypeMeshStatus},
		MaxPayloadBytes:    128,
		RateLimitPerMinute: 60,
		RateLimitBurst:     3,
		SkipMCPProbe:       true,
	})
	require.NoError(t, err)
	h := srv.Handler()

	// 1. Disallowed sender/event_type on /v1/feed/ack returns 403.
	rr := doAuthedJSON(h, http.MethodPost, pathFeedAck, "tok-a", []byte(`{"in_reply_to":"AFE-1","persona_ref":"PER-1"}`))
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	// 2. Oversized payload returns 413.
	bigMsg := strings.Repeat("a", 256)
	rr = doAuthedJSON(h, http.MethodPost, pathFeedSteer, "tok-a", []byte(`{"message":"`+bigMsg+`"}`))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())

	// 3. Valid request consumes 3rd burst token (succeeds), 4th returns 429 Too Many Requests.
	rr = doAuthedJSON(h, http.MethodPost, pathFeedSteer, "tok-a", []byte(`{"message":"ok"}`))
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	rr = doAuthedJSON(h, http.MethodPost, pathFeedSteer, "tok-a", []byte(`{"message":"rate-limited"}`))
	assert.Equal(t, http.StatusTooManyRequests, rr.Code, rr.Body.String())
	assert.Equal(t, "1", rr.Header().Get("Retry-After"))
}

func TestSecurityBatchB_StrictHostAndOriginValidation(t *testing.T) {
	t.Parallel()

	root := setupBatchBRoot(t, "AGF-batch-b-host")
	srv, err := New(Config{
		ProjectRoot:      root,
		ListenAddr:       "127.0.0.1:8787",
		Token:            "host-tok",
		DisableRateLimit: true,
		SkipMCPProbe:     true,
	})
	require.NoError(t, err)
	h := srv.Handler()

	badHosts := []string{
		"",
		"evil.example:8787",
		"127.0.0.1:9999",
		"user@127.0.0.1:8787",
		"127.0.0.1/evil",
	}
	for _, host := range badHosts {
		req := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"x"}`))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer host-tok")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusForbidden, rr.Code, "host=%q body=%s", host, rr.Body.String())
	}

	// Matching port and localhost without port succeed.
	for _, host := range []string{"127.0.0.1:8787", "localhost:8787", "localhost"} {
		req := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"ok"}`))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer host-tok")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusOK, rr.Code, "host=%q body=%s", host, rr.Body.String())
	}
}
