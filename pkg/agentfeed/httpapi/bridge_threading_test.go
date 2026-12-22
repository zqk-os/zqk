package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type captureThreadEgressAdapter struct {
	ch   bridge.Channel
	mu   sync.Mutex
	msgs []bridge.EgressMessage
}

func (c *captureThreadEgressAdapter) Channel() bridge.Channel { return c.ch }

func (c *captureThreadEgressAdapter) Send(_ context.Context, msg bridge.EgressMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, msg)
	return nil
}

func (c *captureThreadEgressAdapter) last() (bridge.EgressMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.msgs) == 0 {
		return bridge.EgressMessage{}, false
	}
	return c.msgs[len(c.msgs)-1], true
}

func postBridgeJSON(t *testing.T, srv *Server, channel, payload string) *httptest.ResponseRecorder {
	t.Helper()
	req := newLoopbackRequest(http.MethodPost, pathBridgePrefix+channel, bytes.NewBufferString(payload))
	req.Header.Set(headerContentType, "application/json")
	if srv.cfg.BridgeSecurity == nil && strings.TrimSpace(srv.cfg.Token) != "" {
		req.Header.Set("Authorization", "Bearer "+srv.cfg.Token)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func readLastFeedEvent(t *testing.T, projectRoot string) map[string]any {
	t.Helper()
	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		t.Fatalf("read feed config: %v", err)
	}
	evPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
	raw, err := fileutil.ReadFile(evPath)
	if err != nil {
		t.Fatalf("read feed events: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var ev map[string]any
		if uerr := json.Unmarshal([]byte(lines[i]), &ev); uerr != nil {
			continue
		}
		if ev["event_type"] == agentfeed.FeedEventTypeSteering {
			return ev
		}
	}
	t.Fatalf("no steering event found in %s", evPath)
	return nil
}

func TestServer_ThreadStoreAccessor(t *testing.T) {
	t.Parallel()

	var nilSrv *Server
	if nilSrv.ThreadStore() != nil {
		t.Fatal("expected nil ThreadStore on nil Server")
	}

	root := setupFeedTestRoot(t, "AGF-threadstore-accessor")
	store, err := bridge.NewBoundedThreadStore(bridge.ThreadStoreConfig{})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore: %v", err)
	}
	srv, err := New(Config{Token: "test-token",
		ProjectRoot:  root,
		SkipMCPProbe: true,
		ThreadStore:  store,
	})
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	if srv.ThreadStore() != store {
		t.Fatal("Server.ThreadStore() did not return configured ThreadStore")
	}
}

func TestBridgeThreading_OmnichannelIngressAndEgressCorrelation(t *testing.T) {
	t.Parallel()

	root := setupFeedTestRoot(t, "AGF-bridge-threading-omnichannel")
	store, err := bridge.NewBoundedThreadStore(bridge.ThreadStoreConfig{})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore: %v", err)
	}

	reg := bridge.NewEgressRegistry()
	captures := map[bridge.Channel]*captureThreadEgressAdapter{
		bridge.ChannelSlack:   {ch: bridge.ChannelSlack},
		bridge.ChannelDiscord: {ch: bridge.ChannelDiscord},
		bridge.ChannelTeams:   {ch: bridge.ChannelTeams},
		bridge.ChannelSMS:     {ch: bridge.ChannelSMS},
		bridge.ChannelWebChat: {ch: bridge.ChannelWebChat},
	}
	for _, capAdapter := range captures {
		if rerr := reg.Register(capAdapter); rerr != nil {
			t.Fatalf("register egress %s: %v", capAdapter.ch, rerr)
		}
	}
	router := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
	})

	srv, err := New(Config{Token: "test-token",
		ProjectRoot:  root,
		SkipMCPProbe: true,
		ThreadStore:  store,
		EgressRouter: router,
		BridgeReplyHook: func(_ context.Context, msg bridge.IngressMessage, _ bridge.IdentityBinding, eventID string) *bridge.EgressMessage {
			return &bridge.EgressMessage{
				EventID: eventID,
				Channel: msg.Channel,
				Target:  msg.FromUser,
				Body:    "ack: " + msg.Text,
			}
		},
	})
	if err != nil {
		t.Fatalf("New server: %v", err)
	}

	// 1. Slack: thread_ts correlation + repeat message reuses feed_thread_id
	slackPayload1 := `{"type":"event_callback","event_id":"Ev-S1","event":{"type":"message","user":"U-SLK","text":"deploy staging","channel":"C-OPS","ts":"1700000100.000100","thread_ts":"1700000000.000001"}}`
	rr1 := postBridgeJSON(t, srv, "slack", slackPayload1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("slack 1 status=%d body=%s", rr1.Code, rr1.Body.String())
	}
	var out1 map[string]any
	if err := json.Unmarshal(rr1.Body.Bytes(), &out1); err != nil {
		t.Fatalf("decode slack 1: %v", err)
	}
	slackFeedThread, _ := out1[agentfeed.JSONFieldFeedThreadID].(string)
	if slackFeedThread == "" {
		t.Fatalf("expected feed_thread_id in slack 1 response: %v", out1)
	}
	if created, _ := out1[agentfeed.JSONFieldThreadCreated].(bool); !created {
		t.Fatalf("expected thread_created=true on first slack message")
	}
	ev1 := readLastFeedEvent(t, root)
	if ev1[agentfeed.JSONFieldFeedThreadID] != slackFeedThread {
		t.Fatalf("persisted event feed_thread_id=%v want %s", ev1[agentfeed.JSONFieldFeedThreadID], slackFeedThread)
	}
	if meta, ok := ev1[agentfeed.JSONFieldMetadata].(map[string]any); !ok || meta[agentfeed.JSONFieldFeedThreadID] != slackFeedThread {
		t.Fatalf("persisted event metadata missing feed_thread_id: %v", ev1[agentfeed.JSONFieldMetadata])
	}
	slackReply, ok := captures[bridge.ChannelSlack].last()
	if !ok || slackReply.ThreadID != "1700000000.000001" || slackReply.Metadata[bridge.MetaKeyThreadTS] != "1700000000.000001" {
		t.Fatalf("slack egress reply missing thread_ts: %+v", slackReply)
	}

	slackPayload2 := `{"type":"event_callback","event_id":"Ev-S2","event":{"type":"message","user":"U-SLK","text":"follow up","channel":"C-OPS","ts":"1700000200.000200","thread_ts":"1700000000.000001"}}`
	rr2 := postBridgeJSON(t, srv, "slack", slackPayload2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("slack 2 status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	var out2 map[string]any
	_ = json.Unmarshal(rr2.Body.Bytes(), &out2)
	if out2[agentfeed.JSONFieldFeedThreadID] != slackFeedThread {
		t.Fatalf("slack 2 feed_thread_id=%v want %s", out2[agentfeed.JSONFieldFeedThreadID], slackFeedThread)
	}
	if created, _ := out2[agentfeed.JSONFieldThreadCreated].(bool); created {
		t.Fatalf("expected thread_created=false on repeat slack thread")
	}

	// 2. Discord: message_reference correlation
	discordPayload := `{"id":"disc-msg-2","channel_id":"chan-55","content":"check build","author":{"id":"u-disc"},"message_reference":{"message_id":"disc-root-99","channel_id":"chan-55"}}`
	rrDisc := postBridgeJSON(t, srv, "discord", discordPayload)
	if rrDisc.Code != http.StatusOK {
		t.Fatalf("discord status=%d body=%s", rrDisc.Code, rrDisc.Body.String())
	}
	var outDisc map[string]any
	_ = json.Unmarshal(rrDisc.Body.Bytes(), &outDisc)
	discFeedThread, _ := outDisc[agentfeed.JSONFieldFeedThreadID].(string)
	if discFeedThread == "" {
		t.Fatalf("expected feed_thread_id for discord: %v", outDisc)
	}
	discReply, ok := captures[bridge.ChannelDiscord].last()
	if !ok || discReply.ThreadID != "disc-root-99" || discReply.Metadata[bridge.MetaKeyDiscordMessageReference] != "disc-root-99" {
		t.Fatalf("discord egress reply missing message_reference: %+v", discReply)
	}

	// 3. Teams: replyToId correlation
	teamsPayload := `{"type":"message","id":"teams-m2","replyToId":"teams-root-42","text":"approve release","from":{"id":"29:u1","name":"Ada"},"conversation":{"id":"19:conv"}}`
	rrTeams := postBridgeJSON(t, srv, "teams", teamsPayload)
	if rrTeams.Code != http.StatusOK {
		t.Fatalf("teams status=%d body=%s", rrTeams.Code, rrTeams.Body.String())
	}
	teamsReply, ok := captures[bridge.ChannelTeams].last()
	if !ok || teamsReply.ThreadID != "teams-root-42" || teamsReply.Metadata[bridge.MetaKeyTeamsReplyToID] != "teams-root-42" {
		t.Fatalf("teams egress reply missing replyToId: %+v", teamsReply)
	}

	// 4. SMS: correlation token [#t:<short>] ingress + outbound token prefix + reply round-trip
	smsPayload1 := `{"from":"+15551234567","to":"+15550009999","body":"[#t:sms77] status","message_id":"SM-1"}`
	rrSMS1 := postBridgeJSON(t, srv, "sms", smsPayload1)
	if rrSMS1.Code != http.StatusOK {
		t.Fatalf("sms 1 status=%d body=%s", rrSMS1.Code, rrSMS1.Body.String())
	}
	var outSMS1 map[string]any
	_ = json.Unmarshal(rrSMS1.Body.Bytes(), &outSMS1)
	smsFeedThread, _ := outSMS1[agentfeed.JSONFieldFeedThreadID].(string)
	if smsFeedThread == "" {
		t.Fatalf("expected feed_thread_id for sms 1: %v", outSMS1)
	}
	smsReply, ok := captures[bridge.ChannelSMS].last()
	expectedSMSTok := bridge.FormatSMSCorrelationToken(smsFeedThread)
	if !ok || !strings.HasPrefix(smsReply.Body, expectedSMSTok+" ") || smsReply.Metadata[bridge.MetaKeySMSCorrelationToken] != expectedSMSTok {
		t.Fatalf("sms egress reply missing correlation token prefix %q: %+v", expectedSMSTok, smsReply)
	}

	// Reply via SMS referencing the emitted [#t:<feed_thread_id>] token resolves to the exact same feed_thread_id.
	smsPayload2 := `{"from":"+15551234567","to":"+15550009999","body":"` + expectedSMSTok + ` approve 42","message_id":"SM-2"}`
	rrSMS2 := postBridgeJSON(t, srv, "sms", smsPayload2)
	if rrSMS2.Code != http.StatusOK {
		t.Fatalf("sms 2 status=%d body=%s", rrSMS2.Code, rrSMS2.Body.String())
	}
	var outSMS2 map[string]any
	_ = json.Unmarshal(rrSMS2.Body.Bytes(), &outSMS2)
	if outSMS2[agentfeed.JSONFieldFeedThreadID] != smsFeedThread {
		t.Fatalf("sms 2 feed_thread_id=%v want %s", outSMS2[agentfeed.JSONFieldFeedThreadID], smsFeedThread)
	}
	if created, _ := outSMS2[agentfeed.JSONFieldThreadCreated].(bool); created {
		t.Fatalf("expected thread_created=false on correlated SMS reply")
	}

	// 5. Web Chat: thread_id correlation
	webPayload := `{"text":"ping webchat","from_user":"operator-web","thread_id":"web-session-9","external_id":"wc-1"}`
	rrWeb := postBridgeJSON(t, srv, "webchat", webPayload)
	if rrWeb.Code != http.StatusOK {
		t.Fatalf("webchat status=%d body=%s", rrWeb.Code, rrWeb.Body.String())
	}
	webReply, ok := captures[bridge.ChannelWebChat].last()
	if !ok || webReply.ThreadID != "web-session-9" || webReply.Metadata[bridge.MetaKeyThreadID] != "web-session-9" {
		t.Fatalf("webchat egress reply missing thread_id: %+v", webReply)
	}
}

func TestBridgeThreading_AdversarialBoundariesAndCrossChannelIsolation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		defer clockMu.Unlock()
		now = now.Add(d)
	}

	store, err := bridge.NewBoundedThreadStore(bridge.ThreadStoreConfig{
		TTL:   5 * time.Minute,
		Clock: clock,
	})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore: %v", err)
	}

	root := setupFeedTestRoot(t, "AGF-bridge-threading-adversarial")
	srv, err := New(Config{Token: "test-token",
		ProjectRoot:  root,
		SkipMCPProbe: true,
		ThreadStore:  store,
	})
	if err != nil {
		t.Fatalf("New server: %v", err)
	}

	// Seed a Slack thread.
	rec, _, err := store.ResolveOrCreate("slack", "1700000999.000111", "C-SEC", "U-SEC", map[string]string{
		bridge.MetaKeyThreadTS: "1700000999.000111",
		"api_key":              "super-secret-value-must-not-leak",
	})
	if err != nil {
		t.Fatalf("ResolveOrCreate: %v", err)
	}

	// 1. Cross-channel lookup rejected without mutating outbound message.
	crossMsg := &bridge.EgressMessage{
		Channel: bridge.ChannelDiscord,
		Target:  "chan-attacker",
		Body:    "forged reply",
	}
	if AttachReplyThreadContext(store, crossMsg, rec.FeedThreadID) {
		t.Fatal("expected AttachReplyThreadContext to reject cross-channel lookup")
	}
	if crossMsg.ThreadID != "" || crossMsg.Metadata != nil {
		t.Fatalf("cross-channel rejection must not mutate message: %+v", crossMsg)
	}

	// 2. Nil/blank guards fail closed.
	if AttachReplyThreadContext(nil, crossMsg, rec.FeedThreadID) {
		t.Fatal("expected false for nil store")
	}
	if AttachReplyThreadContext(store, nil, rec.FeedThreadID) {
		t.Fatal("expected false for nil message")
	}
	if AttachReplyThreadContext(store, &bridge.EgressMessage{Body: "x"}, rec.FeedThreadID) {
		t.Fatal("expected false for empty channel")
	}

	// 3. SMS summary fallback & Telegram reply_to_message_id propagation.
	smsRec, _, err := store.ResolveOrCreate("sms", "+15559990000", "SM-9", "+15559990000", nil)
	if err != nil {
		t.Fatalf("ResolveOrCreate sms: %v", err)
	}
	smsSummaryMsg := &bridge.EgressMessage{Channel: bridge.ChannelSMS, Summary: "build green"}
	if !AttachReplyThreadContext(store, smsSummaryMsg, smsRec.FeedThreadID) {
		t.Fatal("expected AttachReplyThreadContext true for sms summary")
	}
	if !strings.HasPrefix(smsSummaryMsg.Summary, bridge.FormatSMSCorrelationToken(smsRec.FeedThreadID)+" ") {
		t.Fatalf("expected token prefix on sms summary, got %q", smsSummaryMsg.Summary)
	}
	// Re-attaching must not double-prefix.
	beforeSummary := smsSummaryMsg.Summary
	if !AttachReplyThreadContext(store, smsSummaryMsg, smsRec.FeedThreadID) || smsSummaryMsg.Summary != beforeSummary {
		t.Fatalf("re-attaching SMS token double-prefixed summary: %q vs %q", smsSummaryMsg.Summary, beforeSummary)
	}

	tgRec, _, err := store.ResolveOrCreate("telegram", "-10099", "42", "bob", nil)
	if err != nil {
		t.Fatalf("ResolveOrCreate telegram: %v", err)
	}
	tgMsg := &bridge.EgressMessage{Channel: bridge.ChannelTelegram, Body: "ack"}
	if !AttachReplyThreadContext(store, tgMsg, tgRec.FeedThreadID) {
		t.Fatal("expected AttachReplyThreadContext true for telegram")
	}
	if tgMsg.Metadata[bridge.MetaKeyReplyToMessageID] != "42" {
		t.Fatalf("telegram reply_to_message_id=%q want 42", tgMsg.Metadata[bridge.MetaKeyReplyToMessageID])
	}

	// 4. Expired thread rejected cleanly.
	advance(10 * time.Minute)
	expiredMsg := &bridge.EgressMessage{Channel: bridge.ChannelSlack, Body: "too late"}
	if AttachReplyThreadContext(store, expiredMsg, rec.FeedThreadID) {
		t.Fatal("expected expired thread lookup to fail closed")
	}
	if expiredMsg.ThreadID != "" || expiredMsg.Metadata != nil {
		t.Fatalf("expired lookup must not mutate message: %+v", expiredMsg)
	}

	// 5. NUL/control-char and oversized thread IDs fail closed with 400 and zero secret leakage.
	const canarySecret = "SECRET_CANARY_TOKEN_987654321"
	badPayloads := []struct {
		name    string
		payload string
	}{
		{
			name:    "nul_byte_thread_id",
			payload: `{"text":"hello","thread_id":"thr\u0000` + canarySecret + `"}`,
		},
		{
			name:    "newline_control_char",
			payload: `{"text":"hello","thread_id":"thr\n` + canarySecret + `"}`,
		},
		{
			name:    "oversized_thread_id",
			payload: `{"text":"hello","thread_id":"` + canarySecret + strings.Repeat("x", bridge.MaxThreadIDLength+16) + `"}`,
		},
		{
			name:    "whitespace_blank_thread_id",
			payload: `{"text":"hello","thread_id":"   "}`,
		},
	}
	for _, tc := range badPayloads {
		rr := postBridgeJSON(t, srv, "webchat", tc.payload)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d want 400 body=%s", tc.name, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), canarySecret) {
			t.Fatalf("%s: 400 error response leaked canary secret: %s", tc.name, rr.Body.String())
		}
	}

	if got := classifyBridgeThreadError(bridge.ErrThreadExpired); got != errMsgThreadRejected {
		t.Fatalf("classifyBridgeThreadError(default)=%q want %q", got, errMsgThreadRejected)
	}
	if _, hasThread, _, err := resolveBridgeIngressThread(store, bridge.IngressMessage{Channel: bridge.ChannelWebChat, Text: "no thread"}); err != nil || hasThread {
		t.Fatalf("expected no thread when ThreadID empty: hasThread=%v err=%v", hasThread, err)
	}
}

func TestBridgeThreading_ConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	store, err := bridge.NewBoundedThreadStore(bridge.ThreadStoreConfig{MaxEntries: 128})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore: %v", err)
	}

	channels := []bridge.Channel{
		bridge.ChannelSlack,
		bridge.ChannelDiscord,
		bridge.ChannelTeams,
		bridge.ChannelSMS,
		bridge.ChannelWebChat,
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		worker := g
		goroutinelabels.NewGoroutine("bridge_thread_race", "concurrent thread correlation race test").
			WithWaitGroup(&wg).
			StartSimple(func() {
				ch := channels[worker%len(channels)]
				extID := "thread-race-" + string(ch)
				for i := 0; i < 20; i++ {
					rec, _, rerr := store.ResolveOrCreate(string(ch), extID, "ext-1", "u-race", nil)
					if rerr != nil {
						t.Errorf("ResolveOrCreate(%s): %v", ch, rerr)
						return
					}
					out := &bridge.EgressMessage{Channel: ch, Body: "pong"}
					if !AttachReplyThreadContext(store, out, rec.FeedThreadID) {
						t.Errorf("AttachReplyThreadContext(%s) returned false", ch)
						return
					}
				}
			})
	}
	wg.Wait()
}

func TestBridgeThreading_ASTAuditor_ZeroViolations(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	files := []string{
		filepath.Join("..", "bridge", "egress_threading.go"),
		"bridge_threading.go",
	}
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", f, err)
		}
		if len(violations) > 0 {
			t.Fatalf("ASTAuditor reported %d violations in %s: %+v", len(violations), f, violations)
		}
	}
}
