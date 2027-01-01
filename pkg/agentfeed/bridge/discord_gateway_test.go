package bridge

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
)

type mockGatewayServer struct {
	server *httptest.Server
	url    string
}

func newMockDiscordGateway(t *testing.T, handler func(*mockWSConn, int)) *mockGatewayServer {
	t.Helper()
	var (
		mu      sync.Mutex
		connSeq int
	)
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
		accept := computeTestWSAccept(secKey)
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

		mu.Lock()
		connSeq++
		attempt := connSeq
		mu.Unlock()

		ws := &mockWSConn{conn: conn, br: brw.Reader}
		defer func() { _ = ws.Close() }()
		handler(ws, attempt)
	}))
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/?v=10&encoding=json"
	return &mockGatewayServer{server: srv, url: wsURL}
}

func computeTestWSAccept(secKey string) string {
	sum := sha1.Sum([]byte(secKey + wsGUID)) //nolint:gosec // RFC 6455 handshake digest.
	return base64.StdEncoding.EncodeToString(sum[:])
}

type mockWSConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
}

func (m *mockWSConn) Close() error {
	return m.conn.Close()
}

func (m *mockWSConn) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return m.writeFrame(wsOpText, raw)
}

func (m *mockWSConn) writeClose(code uint16, reason string) error {
	payload := make([]byte, wsCloseCodeBytes+len(reason))
	binary.BigEndian.PutUint16(payload[:wsCloseCodeBytes], code)
	copy(payload[wsCloseCodeBytes:], reason)
	return m.writeFrame(wsOpClose, payload)
}

func (m *mockWSConn) writeFrame(opcode byte, payload []byte) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	var hdr []byte
	hdr = append(hdr, wsFinBit|(opcode&wsOpcodeMask))
	n := len(payload)
	switch {
	case n < wsLen16Marker:
		hdr = append(hdr, byte(n))
	case n <= int(^uint16(0)):
		hdr = append(hdr, wsLen16Marker)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		hdr = append(hdr, ext[:]...)
	default:
		hdr = append(hdr, wsLen64Marker)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, ext[:]...)
	}
	if _, err := m.conn.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := m.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockWSConn) readFrame() (opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(m.br, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode = hdr[0] & wsOpcodeMask
	masked := hdr[1]&wsMaskBit != 0
	length := uint64(hdr[1] & wsLenMask)
	switch length {
	case wsLen16Marker:
		var ext [2]byte
		if _, err := io.ReadFull(m.br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case wsLen64Marker:
		var ext [8]byte
		if _, err := io.ReadFull(m.br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var maskKey [wsMaskKeyBytes]byte
	if masked {
		if _, err := io.ReadFull(m.br, maskKey[:]); err != nil {
			return 0, nil, err
		}
	}
	payload = make([]byte, int(length))
	if _, err := io.ReadFull(m.br, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		applyWebSocketMask(payload, maskKey)
	}
	return opcode, payload, nil
}

func (m *mockWSConn) readPayload() (gatewayPayload, error) {
	for {
		op, raw, err := m.readFrame()
		if err != nil {
			return gatewayPayload{}, err
		}
		if op == wsOpClose {
			return gatewayPayload{}, io.EOF
		}
		if op == wsOpPing {
			_ = m.writeFrame(wsOpPong, raw)
			continue
		}
		var frame gatewayPayload
		if err := json.Unmarshal(raw, &frame); err != nil {
			return gatewayPayload{}, err
		}
		return frame, nil
	}
}

func TestDiscordGateway_HelloIdentifyReadyAndMessageCreate(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var (
		identifyMu sync.Mutex
		identified gatewayIdentifyData
	)

	srv := newMockDiscordGateway(t, func(ws *mockWSConn, _ int) {
		_ = ws.writeJSON(gatewayOutbound{
			Op: discordGatewayOpHello,
			D:  gatewayHelloData{HeartbeatInterval: 60000},
		})

		frame, err := ws.readPayload()
		if err != nil || frame.Op != discordGatewayOpIdentify {
			return
		}
		identifyMu.Lock()
		_ = json.Unmarshal(frame.D, &identified)
		identifyMu.Unlock()

		seq1 := int64(1)
		_ = ws.writeJSON(gatewayPayload{
			Op: discordGatewayOpDispatch,
			S:  &seq1,
			T:  discordEventReady,
			D: mustMarshalJSON(t, gatewayReadyData{
				SessionID:        "sess-100",
				ResumeGatewayURL: "ws://example.invalid",
				User:             &gatewayUserInfo{ID: "bot-999", Bot: true},
			}),
		})

		seq2 := int64(2)
		_ = ws.writeJSON(gatewayPayload{
			Op: discordGatewayOpDispatch,
			S:  &seq2,
			T:  discordEventMessageCreate,
			D: mustMarshalJSON(t, gatewayMessageCreate{
				ID:        "msg-42",
				ChannelID: "chan-1",
				ThreadID:  "thread-7",
				GuildID:   "guild-1",
				Content:   "deploy release candidate",
				Author:    &gatewayUserInfo{ID: "user-123", Username: "alice"},
			}),
		})

		// Wait until client disconnects on cancel.
		_, _ = ws.readPayload()
	})

	received := make(chan IngressMessage, 1)
	client, err := NewDiscordGatewayClient(DiscordGatewayConfig{
		BotToken:   "secret-bot-token",
		GatewayURL: srv.url,
		JitterFn:   func(time.Duration) time.Duration { return time.Hour },
		OnMessage: func(_ context.Context, msg IngressMessage) error {
			received <- msg
			cancel()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDiscordGatewayClient failed: %v", err)
	}

	err = client.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	select {
	case msg := <-received:
		if msg.Channel != ChannelDiscord {
			t.Fatalf("expected channel discord, got %q", msg.Channel)
		}
		if msg.ExternalID != "msg-42" || msg.FromUser != "user-123" || msg.ThreadID != "thread-7" {
			t.Fatalf("unexpected message fields: %+v", msg)
		}
		if msg.Text != "deploy release candidate" {
			t.Fatalf("unexpected text: %q", msg.Text)
		}
		if msg.Metadata[MetaKeyDiscordChannelID] != "chan-1" ||
			msg.Metadata[MetaKeyDiscordGuildID] != "guild-1" ||
			msg.Metadata[MetaKeyDiscordThreadID] != "thread-7" {
			t.Fatalf("unexpected metadata: %+v", msg.Metadata)
		}
	default:
		t.Fatal("expected IngressMessage to be dispatched")
	}

	identifyMu.Lock()
	defer identifyMu.Unlock()
	if identified.Token != "secret-bot-token" {
		t.Fatalf("expected Identify token, got %q", identified.Token)
	}
	if identified.Intents != DefaultDiscordGatewayIntents {
		t.Fatalf("expected default intents %d, got %d", DefaultDiscordGatewayIntents, identified.Intents)
	}

	st := client.State()
	if st.SessionID != "sess-100" || st.SelfBotUserID != "bot-999" || st.Sequence != 2 {
		t.Fatalf("unexpected gateway state: %+v", st)
	}
}

func TestDiscordGateway_FiltersBotSelfGuildChannelAndAllowlist(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	allowlist := NewSenderAllowlist()
	if err := allowlist.Allow(ChannelDiscord, "user-allowed", IdentityBinding{
		AccountID: "ACC-OPS-1",
		AgentID:   "seat-ops",
	}); err != nil {
		t.Fatalf("allowlist.Allow: %v", err)
	}
	gate, err := NewSecurityGate(allowlist)
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	srv := newMockDiscordGateway(t, func(ws *mockWSConn, _ int) {
		_ = ws.writeJSON(gatewayOutbound{
			Op: discordGatewayOpHello,
			D:  gatewayHelloData{HeartbeatInterval: 60000},
		})
		if _, err := ws.readPayload(); err != nil {
			return
		}

		seq := int64(1)
		_ = ws.writeJSON(gatewayPayload{
			Op: discordGatewayOpDispatch,
			S:  &seq,
			T:  discordEventReady,
			D: mustMarshalJSON(t, gatewayReadyData{
				SessionID:        "sess-filter",
				ResumeGatewayURL: "ws://example.invalid",
				User:             &gatewayUserInfo{ID: "bot-self"},
			}),
		})

		cases := []gatewayMessageCreate{
			// 1. Bot flag true -> ignored
			{ID: "m1", ChannelID: "chan-ok", GuildID: "guild-ok", Content: "bot echo", Author: &gatewayUserInfo{ID: "other-bot", Bot: true}},
			// 2. Self bot user ID -> ignored
			{ID: "m2", ChannelID: "chan-ok", GuildID: "guild-ok", Content: "self echo", Author: &gatewayUserInfo{ID: "bot-self", Bot: false}},
			// 3. Disallowed guild -> ignored
			{ID: "m3", ChannelID: "chan-ok", GuildID: "guild-bad", Content: "wrong guild", Author: &gatewayUserInfo{ID: "user-allowed"}},
			// 4. Disallowed channel -> ignored
			{ID: "m4", ChannelID: "chan-bad", GuildID: "guild-ok", Content: "wrong chan", Author: &gatewayUserInfo{ID: "user-allowed"}},
			// 5. Sender not in allowlist -> ignored
			{ID: "m5", ChannelID: "chan-ok", GuildID: "guild-ok", Content: "stranger", Author: &gatewayUserInfo{ID: "user-stranger"}},
			// 6. Valid allowlisted message -> dispatched
			{ID: "m6", ChannelID: "chan-ok", GuildID: "guild-ok", Content: "approved command", Author: &gatewayUserInfo{ID: "user-allowed"}},
		}

		for i, mc := range cases {
			s := int64(i + 2)
			_ = ws.writeJSON(gatewayPayload{
				Op: discordGatewayOpDispatch,
				S:  &s,
				T:  discordEventMessageCreate,
				D:  mustMarshalJSON(t, mc),
			})
		}

		_, _ = ws.readPayload()
	})

	var (
		mu         sync.Mutex
		dispatched []IngressMessage
	)
	client, err := NewDiscordGatewayClient(DiscordGatewayConfig{
		BotToken:          "filter-token",
		GatewayURL:        srv.url,
		AllowedGuildIDs:   []string{"guild-ok"},
		AllowedChannelIDs: []string{"chan-ok"},
		SecurityGate:      gate,
		JitterFn:          func(time.Duration) time.Duration { return time.Hour },
		OnMessage: func(_ context.Context, msg IngressMessage) error {
			mu.Lock()
			dispatched = append(dispatched, msg)
			mu.Unlock()
			cancel()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDiscordGatewayClient failed: %v", err)
	}

	_ = client.Run(ctx)

	mu.Lock()
	defer mu.Unlock()
	if len(dispatched) != 1 {
		t.Fatalf("expected exactly 1 dispatched message, got %d: %+v", len(dispatched), dispatched)
	}
	if dispatched[0].ExternalID != "m6" || dispatched[0].AgentID != "seat-ops" {
		t.Fatalf("unexpected dispatched message: %+v", dispatched[0])
	}
}

func TestDiscordGateway_HeartbeatACKAndResumeOnReconnect(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var (
		mu         sync.Mutex
		resumeData gatewayResumeData
		gotResume  bool
		gotHB      bool
		srvURL     string
	)

	srv := newMockDiscordGateway(t, func(ws *mockWSConn, attempt int) {
		_ = ws.writeJSON(gatewayOutbound{
			Op: discordGatewayOpHello,
			D:  gatewayHelloData{HeartbeatInterval: 40},
		})

		frame, err := ws.readPayload()
		if err != nil {
			return
		}

		if attempt == 1 {
			if frame.Op != discordGatewayOpIdentify {
				return
			}
			seq1 := int64(7)
			_ = ws.writeJSON(gatewayPayload{
				Op: discordGatewayOpDispatch,
				S:  &seq1,
				T:  discordEventReady,
				D: mustMarshalJSON(t, gatewayReadyData{
					SessionID:        "sess-resume-1",
					ResumeGatewayURL: srvURL,
					User:             &gatewayUserInfo{ID: "bot-1"},
				}),
			})

			// Expect heartbeat and reply with HeartbeatACK.
			hb, err := ws.readPayload()
			if err == nil && hb.Op == discordGatewayOpHeartbeat {
				mu.Lock()
				gotHB = true
				mu.Unlock()
				_ = ws.writeJSON(gatewayOutbound{Op: discordGatewayOpHeartbeatACK})
			}

			// Ask client to reconnect.
			_ = ws.writeJSON(gatewayOutbound{Op: discordGatewayOpReconnect})
			_, _ = ws.readPayload()
			return
		}

		// Attempt 2: expect OP 6 Resume with session_id and seq=7.
		if frame.Op == discordGatewayOpResume {
			mu.Lock()
			_ = json.Unmarshal(frame.D, &resumeData)
			gotResume = true
			mu.Unlock()

			seq8 := int64(8)
			_ = ws.writeJSON(gatewayPayload{
				Op: discordGatewayOpDispatch,
				S:  &seq8,
				T:  discordEventResumed,
			})
			_ = ws.writeJSON(gatewayPayload{
				Op: discordGatewayOpDispatch,
				S:  &seq8,
				T:  discordEventMessageCreate,
				D: mustMarshalJSON(t, gatewayMessageCreate{
					ID:        "msg-after-resume",
					ChannelID: "chan-1",
					Content:   "resumed ok",
					Author:    &gatewayUserInfo{ID: "u1"},
				}),
			})
		}
		_, _ = ws.readPayload()
	})
	srvURL = srv.url

	resumedMsg := make(chan IngressMessage, 1)
	client, err := NewDiscordGatewayClient(DiscordGatewayConfig{
		BotToken:       "resume-token",
		GatewayURL:     srv.url,
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     50 * time.Millisecond,
		JitterFn:       func(time.Duration) time.Duration { return 5 * time.Millisecond },
		OnMessage: func(_ context.Context, msg IngressMessage) error {
			resumedMsg <- msg
			cancel()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDiscordGatewayClient failed: %v", err)
	}

	_ = client.Run(ctx)

	select {
	case msg := <-resumedMsg:
		if msg.ExternalID != "msg-after-resume" {
			t.Fatalf("unexpected resumed message: %+v", msg)
		}
	default:
		t.Fatal("expected message after resume")
	}

	mu.Lock()
	defer mu.Unlock()
	if !gotHB {
		t.Fatal("expected heartbeat on first connection")
	}
	if !gotResume {
		t.Fatal("expected OP 6 Resume on reconnect")
	}
	if resumeData.SessionID != "sess-resume-1" || resumeData.Seq != 7 || resumeData.Token != "resume-token" {
		t.Fatalf("unexpected Resume payload: %+v", resumeData)
	}
}

func TestDiscordGateway_TokenRedactionAndValidation(t *testing.T) {
	t.Parallel()

	secretToken := "super-secret-discord-token-xyz"
	if _, err := NewDiscordGatewayClient(DiscordGatewayConfig{
		BotToken:   secretToken,
		GatewayURL: "http://invalid-scheme.local/" + secretToken,
		OnMessage:  func(context.Context, IngressMessage) error { return nil },
	}); err == nil {
		t.Fatal("expected error for unsupported scheme")
	} else if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error leaked bot token: %v", err)
	}

	redacted := redactTokenError(errors.New("dial failed with token "+secretToken), secretToken)
	if strings.Contains(redacted.Error(), secretToken) {
		t.Fatalf("redactTokenError failed to redact token: %v", redacted)
	}
	if !strings.Contains(redacted.Error(), gatewayTokenRedacted) {
		t.Fatalf("expected redacted placeholder, got %v", redacted)
	}

	// Fatal auth close (4004) stops Run without leaking token.
	srv := newMockDiscordGateway(t, func(ws *mockWSConn, _ int) {
		_ = ws.writeJSON(gatewayOutbound{
			Op: discordGatewayOpHello,
			D:  gatewayHelloData{HeartbeatInterval: 60000},
		})
		_, _ = ws.readPayload()
		_ = ws.writeClose(discordCloseAuthFailed, "auth failed "+secretToken)
	})

	client, err := NewDiscordGatewayClient(DiscordGatewayConfig{
		BotToken:       secretToken,
		GatewayURL:     srv.url,
		InitialBackoff: 10 * time.Millisecond,
		JitterFn:       func(time.Duration) time.Duration { return time.Hour },
		OnMessage:      func(context.Context, IngressMessage) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewDiscordGatewayClient failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runErr := client.Run(ctx)
	if !errors.Is(runErr, errGatewayFatalClose) {
		t.Fatalf("expected errGatewayFatalClose, got %v", runErr)
	}
	if strings.Contains(runErr.Error(), secretToken) {
		t.Fatalf("Run error leaked bot token: %v", runErr)
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	return raw
}
