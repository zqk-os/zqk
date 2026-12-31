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
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFeedAuth_HTTPStrictBearerAndFailClosedRoutes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
		FeedID:        "AGF-http-auth",
	}))
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(root)
	countRows := func() int {
		data, err := fileutil.ReadFile(eventsPath)
		if fileutil.IsNotExist(err) {
			return 0
		}
		require.NoError(t, err)
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	// Static floor: server refuses to initialize without bearer token.
	_, err := New(Config{ProjectRoot: root, Token: "", SkipMCPProbe: true})
	require.Error(t, err)

	srv, err := New(Config{ProjectRoot: root, Token: "super-secret-token", TokenAgentID: "worker-a", SkipMCPProbe: true})
	require.NoError(t, err)
	h := srv.Handler()

	t.Run("negative_adversarial_boundary_rejects_missing_and_malformed_bearer_headers", func(t *testing.T) {
		badHeaders := []string{
			"",
			"super-secret-token",
			"Bearersuper-secret-token",
			"Basic super-secret-token",
			"Bearer wrong-token",
			"Bearer ",
		}
		routes := []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodPost, pathFeedSteer, `{"message":"blocked","agent_id":"worker-a"}`},
			{http.MethodPost, pathFeedAck, `{"in_reply_to":"AFE-1","agent_id":"worker-a","persona_ref":"PER-1"}`},
			{http.MethodPost, pathFeedWake, `{"message":"blocked","agent_id":"worker-a"}`},
			{http.MethodGet, pathFeedPending + "?agent_id=worker-a", ""},
			{http.MethodGet, pathFeedStream + "?limit=5", ""},
			{http.MethodPost, pathBridgePrefix + "generic", `{"message":"blocked"}`},
		}
		for _, authHeader := range badHeaders {
			for _, rt := range routes {
				req := newLoopbackRequest(rt.method, rt.path, bytes.NewBufferString(rt.body))
				if rt.method == http.MethodPost {
					req.Header.Set("Content-Type", "application/json")
				}
				if authHeader != "" {
					req.Header.Set("Authorization", authHeader)
				}
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, req)
				assert.Equal(t, http.StatusUnauthorized, rr.Code, "header=%q route=%s %s body=%s", authHeader, rt.method, rt.path, rr.Body.String())
			}
		}

		// Direct handleBridgeIngress invocation without withAuth or BridgeSecurity fails closed.
		directReq := newLoopbackRequest(http.MethodPost, pathBridgePrefix+"generic", bytes.NewBufferString(`{"message":"bypass"}`))
		directRR := httptest.NewRecorder()
		srv.handleBridgeIngress(directRR, directReq)
		assert.Equal(t, http.StatusUnauthorized, directRR.Code)

		assert.Equal(t, 0, countRows(), "unauthenticated HTTP calls must not append feed rows")
	})

	t.Run("negative_adversarial_boundary_pending_rejects_reserved_agent_id", func(t *testing.T) {
		req := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=kernel", nil)
		req.Header.Set("Authorization", "Bearer super-secret-token")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})

	t.Run("operational_dynamic_valid_bearer_succeeds", func(t *testing.T) {
		req := newLoopbackRequest(http.MethodPost, pathFeedSteer, bytes.NewBufferString(`{"message":"ok","agent_id":"worker-a"}`))
		req.Header.Set("Authorization", "Bearer super-secret-token")
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.GreaterOrEqual(t, countRows(), 1)

		pendingReq := newLoopbackRequest(http.MethodGet, pathFeedPending+"?agent_id=worker-a", nil)
		pendingReq.Header.Set("Authorization", "Bearer super-secret-token")
		pendingRR := httptest.NewRecorder()
		h.ServeHTTP(pendingRR, pendingReq)
		require.Equal(t, http.StatusOK, pendingRR.Code, pendingRR.Body.String())
	})
}

func TestHandleAck_ReturnsCompletedAwaits(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeLog,
		FeedID:        "AGF-http-ack-awaits",
	}))
	steer, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     "review request",
		AgentID:     "tpm-1",
		ToAgentID:   "worker-a",
		Sender:      agentfeed.FeedSenderHumanSteer,
		EventType:   agentfeed.FeedEventTypeSteering,
	})
	require.NoError(t, err)
	awaitRec, err := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
		EventID:     steer.EventID,
		FromAgentID: "tpm-1",
		ToAgentID:   "worker-a",
		Action:      agentfeed.AwaitActionWake,
	})
	require.NoError(t, err)

	srv, err := New(Config{ProjectRoot: root, Token: "ack-secret", TokenAgentID: "worker-a", SkipMCPProbe: true})
	require.NoError(t, err)
	body, err := json.Marshal(map[string]any{
		"in_reply_to": steer.EventID,
		"agent_id":    "worker-a",
		"persona_ref": "PER-COMMUNITY-SOFTWARE-ENGINEER",
		"summary":     "acked via http",
	})
	require.NoError(t, err)
	req := newLoopbackRequest(http.MethodPost, pathFeedAck, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer ack-secret")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var payload map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &payload))
	assert.Equal(t, []any{awaitRec.ID}, payload[agentfeed.JSONFieldAwaitsCompleted])
}
