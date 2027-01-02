package feed

import (
	"bufio"
	"context"
	"crypto/sha1" //nolint:gosec // RFC 6455 Sec-WebSocket-Accept requires SHA-1.
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/agentfeed/httpapi"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

const (
	testWSGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	testWSFinText    = 0x81
	testWSOpMask     = 0x0f
	testWSMaskBit    = 0x80
	testWSLenMask    = 0x7f
	testWSLen16      = 126
	testWSLen64      = 127
	testWSOpClose    = 0x8
	testWSOpText     = 0x1
	testGatewayHello = 10
	testGatewayIdent = 2
	testGatewayDisp  = 0
)

type testMockWSConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
}

func (m *testMockWSConn) Close() error { return m.conn.Close() }

func (m *testMockWSConn) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	var hdr []byte
	hdr = append(hdr, testWSFinText)
	n := len(raw)
	switch {
	case n < testWSLen16:
		hdr = append(hdr, byte(n))
	case n <= int(^uint16(0)):
		hdr = append(hdr, testWSLen16)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		hdr = append(hdr, ext[:]...)
	default:
		hdr = append(hdr, testWSLen64)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, ext[:]...)
	}
	if _, err := m.conn.Write(hdr); err != nil {
		return err
	}
	_, err = m.conn.Write(raw)
	return err
}

func (m *testMockWSConn) readTextFrame() ([]byte, error) {
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(m.br, hdr[:]); err != nil {
			return nil, err
		}
		op := hdr[0] & testWSOpMask
		masked := hdr[1]&testWSMaskBit != 0
		length := uint64(hdr[1] & testWSLenMask)
		switch length {
		case testWSLen16:
			var ext [2]byte
			if _, err := io.ReadFull(m.br, ext[:]); err != nil {
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case testWSLen64:
			var ext [8]byte
			if _, err := io.ReadFull(m.br, ext[:]); err != nil {
				return nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}
		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(m.br, maskKey[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(m.br, payload); err != nil {
			return nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}
		if op == testWSOpClose {
			return nil, io.EOF
		}
		if op == testWSOpText {
			return payload, nil
		}
	}
}

func startMockDiscordGatewayServer(t *testing.T, handler func(*testMockWSConn)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secKey := r.Header.Get("Sec-WebSocket-Key")
		if secKey == "" {
			http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, brw, err := hijacker.Hijack()
		if err != nil {
			return
		}
		sum := sha1.Sum([]byte(secKey + testWSGUID)) //nolint:gosec // RFC 6455 handshake digest.
		accept := base64.StdEncoding.EncodeToString(sum[:])
		resp := fmt.Sprintf(
			"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
			accept,
		)
		if _, err := brw.WriteString(resp); err != nil {
			_ = conn.Close()
			return
		}
		if err := brw.Flush(); err != nil {
			_ = conn.Close()
			return
		}
		ws := &testMockWSConn{conn: conn, br: brw.Reader}
		defer func() { _ = ws.Close() }()
		handler(ws)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/?v=10&encoding=json"
}

func TestBuildDiscordGatewayWithStoreAndRoot_BoundariesAndFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Absent bot token -> nil client without error.
	gw, summary, err := buildDiscordGatewayWithStoreAndRoot(ctx, newScopedMemoryStore(t), "", nil, nil, nil, nil, mapEnv(map[string]string{}))
	if err != nil || gw != nil || summary.AllowlistFiltered {
		t.Fatalf("expected nil gateway when unconfigured, got gw=%v summary=%+v err=%v", gw, summary, err)
	}

	// 2. Failing SecretStore fails closed without leaking secret.
	const leaked = "secret-gw-leak-check"
	_, _, err = buildDiscordGatewayWithStoreAndRoot(ctx, failingSecretStore{err: errors.New("boom " + leaked)}, "", nil, nil, nil, nil, mapEnv(map[string]string{}))
	if err == nil || strings.Contains(err.Error(), leaked) {
		t.Fatalf("expected redacted store error, got %v", err)
	}

	// 3. Invalid gateway URL fails closed with bot token redacted.
	const secretTok = "discord-bot-token-redact-me"
	store := newScopedMemoryStore(t)
	if err := store.Set(ctx, secretKeyBridgeDiscordBotToken, secretTok); err != nil {
		t.Fatalf("store.Set: %v", err)
	}
	_, _, err = buildDiscordGatewayWithStoreAndRoot(ctx, store, "", nil, nil, nil, nil, mapEnv(map[string]string{
		envBridgeDiscordGatewayURL: "http://not-websocket.invalid",
	}))
	if err == nil || strings.Contains(err.Error(), secretTok) {
		t.Fatalf("expected redacted gateway URL error, got %v", err)
	}

	// 4. AllowedGuildIDs / AllowedChannelIDs / SecurityGate summary populated cleanly.
	gate, _, err := buildBridgeSecurityWithStore(ctx, store, mapEnv(map[string]string{
		envBridgeAllowlist: "discord:user-1=ACC-1|PER-ops|agent_1",
	}))
	if err != nil {
		t.Fatalf("buildBridgeSecurityWithStore: %v", err)
	}
	gw, summary, err = buildDiscordGatewayWithStoreAndRoot(ctx, store, t.TempDir(), gate, nil, nil, nil, mapEnv(map[string]string{
		envBridgeDiscordGatewayURL:        "wss://gateway.discord.gg/?v=10&encoding=json",
		envBridgeDiscordAllowedGuildIDs:   "g1, g2, g1",
		envBridgeDiscordAllowedChannelIDs: "c1, c2",
	}))
	if err != nil || gw == nil {
		t.Fatalf("expected configured gateway, got gw=%v err=%v", gw, err)
	}
	if len(summary.AllowedGuildIDs) != 2 || len(summary.AllowedChannelIDs) != 2 || !summary.AllowlistFiltered {
		t.Fatalf("unexpected gateway summary: %+v", summary)
	}
}

func TestDiscordGatewayE2E_MessageCreateSteerAndEgressReplyCorrelation(t *testing.T) {
	root, _, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const (
		keychainBotToken = "discord-e2e-keychain-bot-token"
		allowedUserID    = "usr-allow-42"
		deniedUserID     = "usr-denied-99"
		allowedGuildID   = "guild-allow-1"
		allowedChannelID = "chan-allow-1"
		triggerMsgID     = "msg-e2e-1"
	)

	store := newScopedMemoryStore(t)
	if err := store.Set(ctx, secretKeyBridgeDiscordBotToken, keychainBotToken); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	// Mock Discord REST API for EgressRouter outbound replies.
	type restCall struct {
		auth string
		path string
		body map[string]any
	}
	restCh := make(chan restCall, 4)
	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		restCh <- restCall{
			auth: r.Header.Get("Authorization"),
			path: r.URL.Path,
			body: body,
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"reply-msg-1"}`))
	}))
	defer restSrv.Close()

	// Mock Discord Gateway v10 WebSocket server.
	identSeen := make(chan string, 1)
	wsURL := startMockDiscordGatewayServer(t, func(ws *testMockWSConn) {
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayHello,
			"d":  map[string]any{"heartbeat_interval": 30000},
		})
		identRaw, err := ws.readTextFrame()
		if err != nil {
			return
		}
		var ident struct {
			Op int `json:"op"`
			D  struct {
				Token string `json:"token"`
			} `json:"d"`
		}
		_ = json.Unmarshal(identRaw, &ident)
		if ident.Op == testGatewayIdent {
			select {
			case identSeen <- ident.D.Token:
			default:
			}
		}
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayDisp,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"session_id": "ses-e2e-1",
				"user":       map[string]any{"id": "bot-self-1", "bot": true},
			},
		})

		// 1. Unauthorized sender -> must be dropped fail-closed.
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayDisp,
			"s":  2,
			"t":  "MESSAGE_CREATE",
			"d": map[string]any{
				"id":         "msg-denied",
				"channel_id": allowedChannelID,
				"guild_id":   allowedGuildID,
				"content":    "unauthorized steer attempt",
				"author":     map[string]any{"id": deniedUserID, "username": "eve"},
			},
		})

		// 2. Wrong channel -> must be ignored.
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayDisp,
			"s":  3,
			"t":  "MESSAGE_CREATE",
			"d": map[string]any{
				"id":         "msg-wrong-chan",
				"channel_id": "chan-other",
				"guild_id":   allowedGuildID,
				"content":    "wrong channel message",
				"author":     map[string]any{"id": allowedUserID, "username": "alice"},
			},
		})

		// 3. Authorized MESSAGE_CREATE -> must steer into agent_feed with thread correlation.
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayDisp,
			"s":  4,
			"t":  "MESSAGE_CREATE",
			"d": map[string]any{
				"id":         triggerMsgID,
				"channel_id": allowedChannelID,
				"guild_id":   allowedGuildID,
				"content":    "Please deploy Plan 387",
				"author":     map[string]any{"id": allowedUserID, "username": "alice"},
			},
		})

		// 4. Authorized slash command /status -> must dispatch and reply via EgressRouter.
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayDisp,
			"s":  5,
			"t":  "MESSAGE_CREATE",
			"d": map[string]any{
				"id":         "msg-cmd-1",
				"channel_id": allowedChannelID,
				"guild_id":   allowedGuildID,
				"content":    "/status",
				"author":     map[string]any{"id": allowedUserID, "username": "alice"},
			},
		})

		// Keep socket open until client closes on ctx cancel.
		for {
			if _, rerr := ws.readTextFrame(); rerr != nil {
				return
			}
		}
	})

	env := mapEnv(map[string]string{
		envBridgeDiscordBotToken:         "env-token-overridden-by-keychain",
		envBridgeDiscordGatewayURL:       wsURL,
		envBridgeDiscordBaseURL:          restSrv.URL,
		envBridgeDiscordGuildID:          allowedGuildID,
		envBridgeDiscordDefaultChannelID: allowedChannelID,
		envBridgeAllowlist:               "discord:" + allowedUserID + "=ACC-discord-ops|PER-ops|discord_agent",
		envBridgeCommandAllowlist:        "discord:" + allowedUserID,
	})

	secGate, _, err := buildBridgeSecurityWithStore(ctx, store, env)
	if err != nil {
		t.Fatalf("buildBridgeSecurityWithStore: %v", err)
	}
	egressRouter, _, err := buildEgressRouterWithStoreAndRoot(ctx, store, root, env)
	if err != nil {
		t.Fatalf("buildEgressRouterWithStoreAndRoot: %v", err)
	}
	cmdDispatcher, _, err := buildCommandDispatcherFromEnv(root, env)
	if err != nil {
		t.Fatalf("buildCommandDispatcherFromEnv: %v", err)
	}
	threadStore, err := bridge.NewBoundedThreadStore(bridge.ThreadStoreConfig{})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore: %v", err)
	}
	discordGW, _, err := buildDiscordGatewayWithStoreAndRoot(
		ctx, store, root, secGate, egressRouter, cmdDispatcher, threadStore, env,
	)
	if err != nil {
		t.Fatalf("buildDiscordGatewayWithStoreAndRoot: %v", err)
	}

	srv, err := httpapi.New(httpapi.Config{
		ProjectRoot:    root,
		ListenAddr:     "127.0.0.1:0",
		Token:          "test-http-bearer-token",
		BridgeSecurity: secGate,
		EgressRouter:   egressRouter,
		ThreadStore:    threadStore,
		SkipMCPProbe:   true,
	})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}

	loopDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_feed_serve_loop", "run feed serve loop in E2E test").
		StartSimple(func() {
			loopDone <- runFeedServeLoop(ctx, srv, discordGW, nil)
		})

	select {
	case tok := <-identSeen:
		if tok != keychainBotToken {
			t.Fatalf("gateway Identify token=%q want %q", tok, keychainBotToken)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Discord Gateway Identify")
	}

	// Wait for the steered event in agent_feed.
	var matchedEvent *agentfeed.TailEvent
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	checkFeed := func() bool {
		res, readErr := agentfeed.TailEvents(root, agentfeed.TailFilter{Limit: 50})
		if readErr != nil {
			return false
		}
		for i := range res.Events {
			if res.Events[i].InReplyTo == "ext:discord:"+triggerMsgID {
				ev := res.Events[i]
				matchedEvent = &ev
				return true
			}
			if strings.Contains(res.Events[i].Message, "unauthorized steer attempt") ||
				strings.Contains(res.Events[i].Message, "wrong channel message") {
				t.Fatalf("unexpected unauthorized/filtered message steered into feed: %+v", res.Events[i])
			}
		}
		return false
	}

	for !checkFeed() {
		select {
		case <-timeout.C:
			t.Fatal("timed out waiting for MESSAGE_CREATE to steer into agent_feed")
		case <-ticker.C:
		}
	}
	if matchedEvent.AgentID != "discord_agent" || matchedEvent.PersonaRef != "PER-ops" {
		t.Fatalf("unexpected steered event attributes: %+v", *matchedEvent)
	}
	threadRec, foundThread := threadStore.LookupByExternal(string(bridge.ChannelDiscord), allowedChannelID)
	if !foundThread || threadRec.FeedThreadID == "" {
		t.Fatalf("expected ThreadStore entry for discord channel %q: found=%v rec=%+v", allowedChannelID, foundThread, threadRec)
	}

	// Verify /status slash command dispatched an outbound EgressRouter reply.
	select {
	case call := <-restCh:
		if call.auth != "Bot "+keychainBotToken {
			t.Fatalf("slash command egress auth=%q want %q", call.auth, "Bot "+keychainBotToken)
		}
		if call.path != "/channels/"+allowedChannelID+"/messages" {
			t.Fatalf("slash command egress path=%q want /channels/%s/messages", call.path, allowedChannelID)
		}
		if content, _ := call.body["content"].(string); !strings.Contains(content, "ZQK bridge status") {
			t.Fatalf("unexpected slash command reply content: %+v", call.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for slash command EgressRouter dispatch")
	}

	// Verify EgressRouter reply correlation using the steered FeedThreadID.
	reply := bridge.EgressMessage{
		Channel: bridge.ChannelDiscord,
		Body:    "Plan 387 deployed successfully",
	}
	if ok := bridge.AttachReplyThreadContext(threadStore, &reply, threadRec.FeedThreadID); !ok {
		t.Fatalf("AttachReplyThreadContext failed for feed_thread_id=%q", threadRec.FeedThreadID)
	}
	if err := egressRouter.Dispatch(ctx, reply); err != nil {
		t.Fatalf("egressRouter.Dispatch correlated reply: %v", err)
	}
	select {
	case call := <-restCh:
		ref, _ := call.body["message_reference"].(map[string]any)
		if ref == nil || ref["message_id"] != triggerMsgID {
			t.Fatalf("expected correlated message_reference.message_id=%q, got %+v", triggerMsgID, call.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for correlated EgressRouter reply")
	}

	// Verify graceful shutdown on context cancellation.
	cancel()
	select {
	case lerr := <-loopDone:
		if lerr != nil {
			t.Fatalf("runFeedServeLoop returned unexpected error on shutdown: %v", lerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown of runFeedServeLoop")
	}
}

func TestFeedDoctor_DiscordLiveGatewayAndSecretStoreReadiness(t *testing.T) {
	root, provider, cleanup := setupFeedTestProjectWithStorage(t)
	defer cleanup()
	seedFeedSupportObjects(t, provider)

	const botToken = "doctor-ws-keychain-token"
	store := newScopedMemoryStore(t)
	if err := store.Set(context.Background(), secretKeyBridgeDiscordBotToken, botToken); err != nil {
		t.Fatalf("store.Set: %v", err)
	}
	if _, _, err := persistDiscordMetadataIfSet(root, "guild-doc-1", "chan-doc-1", bridge.DiscordBotUser{}, time.Now()); err != nil {
		t.Fatalf("persistDiscordMetadataIfSet: %v", err)
	}

	restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/@me" || r.Header.Get("Authorization") != "Bot "+botToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"bot-doc-1","username":"zqk-doc-bot","bot":true}`))
	}))
	defer restSrv.Close()

	wsURL := startMockDiscordGatewayServer(t, func(ws *testMockWSConn) {
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayHello,
			"d":  map[string]any{"heartbeat_interval": 30000},
		})
		if _, err := ws.readTextFrame(); err != nil {
			return
		}
		_ = ws.writeJSON(map[string]any{
			"op": testGatewayDisp,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"session_id": "ses-doc-1",
				"user":       map[string]any{"id": "bot-doc-1", "bot": true},
			},
		})
		_, _ = ws.readTextFrame()
	})

	docCmd := newDoctorCmdWithOptions(doctorDiscordOptions{
		OpenStore:  func() secretstore.Store { return store },
		HTTPClient: restSrv.Client(),
		Getenv: mapEnv(map[string]string{
			envBridgeDiscordBaseURL:    restSrv.URL,
			envBridgeDiscordGatewayURL: wsURL,
			envBridgeAllowlist:         "discord:usr-1=ACC-1",
		}),
	})
	out, err := executeCustomFeedSubcommand(t, root, provider, docCmd, "doctor", "--check-discord", "-f", "json")
	if err != nil {
		t.Fatalf("doctor --check-discord err = %v (out=%s)", err, out)
	}
	if strings.Contains(out, botToken) {
		t.Fatalf("raw bot token leaked in doctor output: %s", out)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal doctor output: %v", err)
	}
	discordMap, _ := parsed["discord_bridge"].(map[string]any)
	if discordMap["configured"] != true ||
		discordMap["gateway_ready"] != true ||
		discordMap["gateway_filter_configured"] != true ||
		discordMap["rest_ok"] != true ||
		discordMap["gateway_ok"] != true {
		t.Fatalf("unexpected discord_bridge readiness output: %+v", discordMap)
	}
}
